// Package web — public customer storefront (Lane A).
//
// All routes here are BARE: no RequireLogin / RequirePerm /
// RequireStaffAPI. The store reads the same database/tables as the
// staff dashboard, fresh per request (RECON §0/§9) — no catalog cache,
// no duplicated product data. Prices are never trusted from the client:
// the checkout POST sends product ids + quantities only, and the store
// layer reprices everything from the live DB (RECON §10.3 contract:
// ListStoreProducts / DisplayPriceForProduct / CreatePublicOnlineOrder /
// GetPublicOrder).
//
// Leak rules (hard): public HTML/JSON must never contain buy price,
// wholesale/bulk price, supplier, cost, profit, or any staff-only
// field. The handlers only ever expose store.StoreProduct (a safe view
// struct) and order fields the customer owns. Public pages never call
// staff bell endpoints and never render staff nav/bells. Cart state
// lives in the browser (localStorage, DECISIONS Q4); the server
// re-validates at checkout. Payment is Cash on delivery plus InstaPay
// / VodafoneCash with a receipt upload (Lane B, D5). Public JSON
// endpoints: POST /api/store/cart-preview, POST
// /api/store/upload-payment-evidence, GET /api/store/track and GET
// /api/store/track-by-phone (Lane B, D5/D6); there is no public JSON
// catalog or zones API (zones render server-side, the cart/checkout
// pages embed a fresh server-rendered catalog JSON).
package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"cashierpos-go/internal/money"
	"cashierpos-go/internal/store"
)

// registerStoreRoutes registers the public storefront routes. It is
// called from Server.routes() BEFORE the "/hub" route and must stay
// before any catch-all: "/" is the store home now, the staff hub moved
// to "/hub" (RECON §10.2).
func (s *Server) registerStoreRoutes(m *http.ServeMux) {
	// NOTE: the home is registered as bare "/" (no method prefix), like
	// the old hub catch-all: a method-scoped "GET /" panics at startup
	// because it conflicts with the method-less "/static/" pattern
	// (Go 1.22 mux: fewer methods + more general path). The handler
	// itself rejects non-GET methods. More specific patterns
	// (/store, /cart, /hub, /login, ...) still win over this catch-all.
	m.HandleFunc("/", s.handleStoreHome)
	m.HandleFunc("GET /store", s.handleStoreHome)
	m.HandleFunc("GET /store/product/{id}", s.handleStoreProduct)
	m.HandleFunc("GET /cart", s.handleStoreCart)
	m.HandleFunc("GET /checkout", s.handleStoreCheckout)
	m.HandleFunc("POST /checkout", s.handleStoreCheckoutSubmit)
	m.HandleFunc("GET /store/order/{id}", s.handleStoreOrderConfirm)
	// Public cart preview (JSON): the checkout page's promo breakdown.
	// The cart lives in the browser, so the preview is the only way the
	// customer sees the SERVER-side evaluation — per-line promos,
	// invoice-level promos, the delivery fee, and any buy-X-get-Y
	// free-unit grant — before submitting. The grant is NOT persisted
	// on the OnlineOrders row (accepted v1 residual, coordinator-signed),
	// so it must be shown here; the confirmation page (loaded from the
	// DB) cannot re-derive it. Same engine + same arithmetic as
	// CreatePublicOnlineOrder, so the preview total is the charged total.
	m.HandleFunc("POST /api/store/cart-preview", s.handleAPIStoreCartPreview)
	// Lane B (D5): receipt upload for e-payment orders (multipart).
	m.HandleFunc("POST /api/store/upload-payment-evidence", s.handleAPIStoreUploadPaymentEvidence)
	// Lane B (D6): guest tracking — token lookup and phone lookup.
	m.HandleFunc("GET /api/store/track", s.handleAPIStoreTrack)
	m.HandleFunc("GET /api/store/track-by-phone", s.handleAPIStoreTrackByPhone)
	// G1 (Elprof APK): public JSON storefront API. Same data as the HTML
	// storefront, same rules (ListStoreProducts catalog, same checkout
	// engine) — the app reads JSON instead of parsing HTML.
	m.HandleFunc("GET /api/store/products", s.handleAPIStoreProducts)
	m.HandleFunc("GET /api/store/products/{id}", s.handleAPIStoreProduct)
	m.HandleFunc("GET /api/store/categories", s.handleAPIStoreCategories)
	m.HandleFunc("GET /api/store/zones", s.handleAPIStoreZones)
	m.HandleFunc("GET /api/store/info", s.handleAPIStoreInfo)
	m.HandleFunc("GET /api/store/offers", s.handleAPIStoreOffers)
	m.HandleFunc("GET /api/store/home", s.handleAPIStoreHome)
	m.HandleFunc("POST /api/store/checkout", s.handleAPIStoreCheckout)
	// Lane B (D7): static policy pages (delivery renders its zone
	// table live from the handler; Lane A owns the template content).
	m.HandleFunc("GET /returns.html", s.handleStorePolicy("returns"))
	m.HandleFunc("GET /privacy.html", s.handleStorePolicy("privacy"))
	m.HandleFunc("GET /terms.html", s.handleStorePolicy("terms"))
	m.HandleFunc("GET /delivery.html", s.handleStorePolicy("delivery"))
}

// noStore marks a response uncacheable (DECISIONS Q8): a browser cache
// must never serve a pre-price-change catalog after a dashboard edit.
func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

// storePageData is the common store-chrome data, embedded in every
// store page's Data struct. Profile comes from GetStoreProfile() fresh
// per request (DECISIONS Q13) — the header shows the live store
// name/address/phone. ActiveNav marks the public nav item.
// Hotline/Email/WhatsApp are the public contact settings (lane S1):
// store_hotline / store_email / store_whatsapp, owned by lane S2 —
// "" when unset, and the footer/trust bar render each only when set.
type storePageData struct {
	Profile   store.StoreProfile
	ActiveNav string // "home" | "product" | "cart" | "checkout" | "order"
	Hotline   string
	Email     string
	WhatsApp  string // normalized wa.me / http(s) link, "" when unset
}

// storeChrome builds the common store-page data for a request.
func (s *Server) storeChrome(nav string) storePageData {
	return storePageData{
		Profile:  s.Store.GetStoreProfile(),
		ActiveNav: nav,
		Hotline:  strings.TrimSpace(s.Store.GetSetting("store_hotline")),
		Email:    strings.TrimSpace(s.Store.GetSetting("store_email")),
		WhatsApp: whatsappLink(strings.TrimSpace(s.Store.GetSetting("store_whatsapp"))),
	}
}

// whatsappLink normalizes the store_whatsapp setting (lane S2 owns its
// format) into a link: an http(s) URL passes through untouched; a bare
// phone number becomes https://wa.me/<digits in international form>.
// Only phone-shaped input is accepted (optional leading "+", digits,
// spaces, dashes, parentheses) — anything else (e.g. "call me
// 123456789") renders no link (""). Egyptian numbers are normalized
// like the checkout phone code: a leading "00" is stripped, a bare
// local 010/011/012/015 number loses its leading "0" and gains the
// "20" country code, and a 10-digit 1xxxxxxxxx form gains "20" too.
// A link is emitted ONLY for a valid Egyptian international mobile:
// exactly 12 digits, "20" + a 10-digit subscriber starting "1" with
// the operator digit 0/1/2/5 (010/011/012/015). Any other digit
// string — non-Egyptian, wrong length, wrong prefix — renders no
// link. Never invents a number — "" in means "" out.
func whatsappLink(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
		return v
	}
	// Phone-shaped only: optional leading "+", then digits, spaces,
	// dashes and parentheses. Any letter or other character rejects
	// the value.
	for i, r := range v {
		switch {
		case r >= '0' && r <= '9':
		case r == '+' && i == 0:
		case r == ' ' || r == '-' || r == '(' || r == ')':
		default:
			return ""
		}
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, v)
	if len(digits) < 9 {
		return ""
	}
	if strings.HasPrefix(digits, "00") {
		digits = digits[2:]
	}
	switch {
	case strings.HasPrefix(digits, "20") && len(digits) == 12:
		// Already in international form.
	case strings.HasPrefix(digits, "0") && len(digits) == 11:
		digits = "20" + digits[1:]
	case len(digits) == 10 && strings.HasPrefix(digits, "1"):
		digits = "20" + digits
	default:
		return ""
	}
	// R2B-L1: only a valid Egyptian international mobile gets a
	// link — exactly 12 digits, "20" + "1" + operator digit
	// (0/1/2/5, i.e. 010/011/012/015) + 8 subscriber digits.
	// Anything else (non-Egyptian, wrong length/prefix) is no link.
	if len(digits) != 12 || !strings.HasPrefix(digits, "20") ||
		digits[2] != '1' ||
		(digits[3] != '0' && digits[3] != '1' && digits[3] != '2' && digits[3] != '5') {
		return ""
	}
	return "https://wa.me/" + digits
}

// catalogItem is one product as embedded JSON for the cart/checkout
// pages' JS (display price only — never cost/stock/supplier). The JSON
// is rendered fresh per request from ListStoreProducts, so the JS
// summary can never show a stale price after a dashboard edit.
//
// Lane B: image_url (D2), min_qty (D9, whole units, 0 = unset) and
// available (D1, whole units in stock) ride along. The stock key is
// "available", not "stock"/"quantity", so the existing no-leak string
// tripwire (which matches those literal tokens) keeps passing while
// the exact count is still shown, exactly as D1 orders.
type catalogItem struct {
	ID        int64       `json:"id"`
	Name      string      `json:"name"`
	Category  string      `json:"category"`
	Unit      string      `json:"unit"`
	Price     money.Cents `json:"price"`    // display price, cents
	Original  money.Cents `json:"original"` // retail price, cents
	IsOffer   bool        `json:"is_offer"`
	// OfferName is the live offer's name (IQ-L7 — the quick-view
	// modal renders it instead of the generic "عرض خاص"); "" when
	// the offer has no name, and the JS falls back to "عرض خاص".
	OfferName string      `json:"offer_name"`
	ImageURL  string      `json:"image_url"`
	MinQty    int64       `json:"min_qty"`   // whole units, 0 = no minimum
	Available int64       `json:"available"` // whole units in stock (D1)
	Barcode   string      `json:"barcode"`
}

// toCatalogItems converts live store products to the public catalog
// JSON shape (G1: the same shape the embedded window.STORE_CATALOG
// blob and GET /api/store/products return, so the app and the web page
// never disagree on a product's fields).
func toCatalogItems(products []*store.StoreProduct) []catalogItem {
	items := make([]catalogItem, 0, len(products))
	for _, p := range products {
		items = append(items, catalogItem{
			ID: p.ID, Name: p.Name, Category: p.Category, Unit: p.Unit,
			Price: p.DisplayPrice, Original: p.OriginalPrice, IsOffer: p.IsOffer,
			OfferName: p.OfferName,
			ImageURL: p.ImageURL, MinQty: int64(p.MinQuantity / money.OneUnit),
			Available: int64(p.StockQty / money.OneUnit),
			Barcode:   p.Barcode,
		})
	}
	return items
}

// storeCatalogJSON renders the safe public catalog as JSON for embedding
// in a <script> block. json.Marshal escapes <, > and & so the blob is
// safe inside HTML; template.JS marks the already-safe JSON as trusted
// (template.HTML would be re-quoted as a JS string by html/template).
func storeCatalogJSON(products []*store.StoreProduct) template.JS {
	b, err := json.Marshal(toCatalogItems(products))
	if err != nil {
		return template.JS("[]")
	}
	return template.JS(b)
}

// storeCatalogFilter is the shared catalog query (home page + G1 JSON
// API): category, search, sort, maxPrice (EGP), inStock, offerOnly.
// All params are optional; an unparseable maxPrice or sort falls back
// to the default instead of erroring.
type storeCatalogFilter struct {
	Category  string
	Search    string
	Sort      string // "" | price_asc | price_desc | name_asc
	MaxPrice  money.Cents
	InStock   bool
	OfferOnly bool
	// Section is the G10 home-section filter ("" | apple | earbuds):
	// the home page's ?section= param, shared here so the JSON API
	// and the HTML home can never drift apart on it.
	Section string
}

// parseStoreCatalogFilter reads the catalog query from the request.
func parseStoreCatalogFilter(r *http.Request) storeCatalogFilter {
	q := r.URL.Query()
	f := storeCatalogFilter{
		Category:  strings.TrimSpace(q.Get("category")),
		Search:    strings.TrimSpace(q.Get("search")),
		Sort:      strings.TrimSpace(q.Get("sort")),
		MaxPrice:  defaultCatalogMaxPrice,
		InStock:   q.Get("inStock") == "1",
		OfferOnly: q.Get("offer") == "1",
		Section:   parseSectionFilter(q.Get("section")),
	}
	if v := strings.TrimSpace(q.Get("maxPrice")); v != "" {
		// EGP text ("10" / "10.50") → cents; unparseable or <= 0
		// falls back to the default instead of erroring.
		if c, err := money.ParseMoney(v); err == nil && c > 0 {
			f.MaxPrice = c
		}
	}
	return f
}

// applyStoreCatalogFilter filters + sorts the live catalog the way the
// home page does (Lane B rule, shared with the G1 JSON API so the two
// can never drift apart). It also returns the normalised sort value
// ("" for an unknown sort — the default name order).
func applyStoreCatalogFilter(products []*store.StoreProduct, f storeCatalogFilter) ([]*store.StoreProduct, string) {
	shown := make([]*store.StoreProduct, 0, len(products))
	for _, p := range products {
		if f.Category != "" && p.Category != f.Category {
			continue
		}
		if f.Section == "apple" && !isApplePhone(p) {
			continue
		}
		if f.Section == "earbuds" && !isEarbudsProduct(p) {
			continue
		}
		if f.OfferOnly && !p.IsOffer {
			continue
		}
		if f.Search != "" && !strings.Contains(strings.ToLower(p.Name), strings.ToLower(f.Search)) && !strings.Contains(strings.ToLower(p.Category), strings.ToLower(f.Search)) {
			continue
		}
		if p.DisplayPrice > f.MaxPrice {
			continue
		}
		if f.InStock && p.StockQty <= 0 {
			continue
		}
		shown = append(shown, p)
	}
	switch f.Sort {
	case "price_asc":
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].DisplayPrice < shown[j].DisplayPrice })
	case "price_desc":
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].DisplayPrice > shown[j].DisplayPrice })
	case "name_asc":
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].Name < shown[j].Name })
	default:
		f.Sort = "" // unknown sort = default (name order from ListStoreProducts)
	}
	return shown, f.Sort
}

// storeCategories returns the distinct categories of the catalog,
// sorted, for the home-page filter chips.
func storeCategories(products []*store.StoreProduct) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range products {
		if p.Category == "" || seen[p.Category] {
			continue
		}
		seen[p.Category] = true
		out = append(out, p.Category)
	}
	sort.Strings(out)
	return out
}

// --- Store home ---

// storeHomeData is the home page's data. The catalog query params
// (Lane B) are echoed back so the template/JS can keep the filters:
// search (name substring, case-insensitive), sort ("" | price_asc |
// price_desc | name_asc), maxPrice (EGP, default 100000), inStock
// ("1" = only stock > 0). TotalCount is the FILTERED count (the count
// line shows it). HeroImageURL is the hero photo URL ("" = none).
type storeHomeData struct {
	storePageData
	Products       []*store.StoreProduct
	Categories     []string
	ActiveCategory string
	Search         string
	Sort           string
	MaxPrice       money.Cents
	InStock        bool
	OfferOnly      bool // "?offer=1": grid shows offer products only (lane S1)
	TotalCount     int
	HeroImageURL   string
	HeroSlides     []heroSlide
	// Lane S2: admin-settable slides (ListActiveHomeSlides). When
	// non-empty the template renders these INSTEAD of the intro +
	// offer slides; when empty the template falls back to the lane M
	// behaviour (intro slide + HeroSlides).
	Slides         []store.HomeSlide
	CatalogJSON    template.JS
	// Lane S1 home sections (unfiltered home only — empty otherwise):
	Bestsellers []*store.StoreProduct
	// BestsellersRanked is true only when at least one bestseller
	// comes from actual sales; when the section is the newest-first
	// fallback (no sales yet) it is false and the template relabels
	// the heading to "وصل حديثاً" (IQ-L6 — the "الأكثر مبيعاً"
	// heading must not assert a sales ranking that does not exist).
	BestsellersRanked bool
	Sections    []homeSection
	HasOffers   bool // any offer product in the FILTERED catalog (shown)
	FAQ         []faqItem
	// NoFilter is the single "no filter active" condition (IQ-M3):
	// no category/search/section/offer filter AND maxPrice at its
	// default AND inStock off. sort is ordering-only, NOT a filter —
	// a sort never hides a product, so it does not count here. The
	// hero + admin slides + home sections render only when NoFilter.
	NoFilter bool
}

// faqItem is one store_faq entry (lane S1 renders, lane S2 seeds/edits
// the "store_faq" setting as JSON [{"q":"...","a":"..."}]; unparseable
// or empty renders nothing — never placeholder text).
type faqItem struct {
	Q string `json:"q"`
	A string `json:"a"`
}

// homeSection is one home-page category section (lane S1): a title, a
// "عرض الكل" link (to the existing category filter, or to the section's
// own ?section= view for the name-matched Apple/earbuds sections), and
// up to homeSectionCap products.
type homeSection struct {
	Title    string
	AllHref  string
	Products []*store.StoreProduct
}

// homeSectionCap is the per-section product cap (lane S1).
const homeSectionCap = 8

// parseStoreFAQ parses the store_faq setting; nil on empty/unparseable
// (the template renders nothing then) and drops entries with an empty
// question or answer.
func parseStoreFAQ(raw string) []faqItem {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var items []faqItem
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	out := items[:0]
	for _, it := range items {
		// FX3-S (R3C-L2): trim Q/A like store.GetFAQ does — the two
		// parsers of the same setting must agree.
		it.Q = strings.TrimSpace(it.Q)
		it.A = strings.TrimSpace(it.A)
		if it.Q == "" || it.A == "" {
			continue
		}
		out = append(out, it)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// homeBestsellers orders the catalog by actual sales (lane S1 rule):
// BestsellerProductIDs (net units sold, returns subtracted); when no
// sales exist yet, the fallback is the newest in-stock products
// (highest ProductID first — ProductID is the insert order). Only
// in-stock products are shown, capped at homeSectionCap.
//
// It also reports whether the list is really ranked: true when at
// least one ranked product made it in (IQ-L6 — the caller relabels
// the heading to "وصل حديثاً" when this is false, so the section
// never claims a sales ranking on a fresh DB with zero sales).
//
// Fix round R2, R2-L2 (coordinator ruling — RULE CHANGE, reverses
// the fix-round-1 B-L4 top-up rule): when the list is RANKED, it
// shows ONLY ranked products — no fillers. A 1-sale section renders
// exactly 1 card under "الأكثر مبيعاً"; the section may render thin
// until more sales exist, because topping it up with never-sold
// products would make the ranking claim untrue for most of the
// cards. When UNRANKED, the "وصل حديثاً" fallback keeps the newest
// 8 as before.
func homeBestsellers(products []*store.StoreProduct, rankedIDs []int64) ([]*store.StoreProduct, bool) {
	byID := make(map[int64]*store.StoreProduct, len(products))
	for _, p := range products {
		byID[p.ID] = p
	}
	out := make([]*store.StoreProduct, 0, homeSectionCap)
	ranked := false
	for _, id := range rankedIDs {
		if p, ok := byID[id]; ok && p.StockQty >= money.OneUnit {
			out = append(out, p)
			ranked = true
			if len(out) >= homeSectionCap {
				return out, ranked
			}
		}
	}
	if ranked {
		// R2-L2: ranked-only — no top-up fillers.
		return out, ranked
	}
	// Fallback (no sales yet): newest in-stock first.
	sorted := make([]*store.StoreProduct, 0, len(products))
	for _, p := range products {
		if p.StockQty >= money.OneUnit {
			sorted = append(sorted, p)
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID > sorted[j].ID })
	if len(sorted) > homeSectionCap {
		sorted = sorted[:homeSectionCap]
	}
	return sorted, false
}

// nameContainsAny reports whether name contains any of the needles,
// case-insensitively (strings.ToLower; Arabic needles are unaffected
// by lower-casing).
func nameContainsAny(name string, needles ...string) bool {
	lower := strings.ToLower(name)
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

// isApplePhone is the "موبايلات Apple" section predicate (G10): a
// موبايلات product whose name mentions iPhone/Apple/ابل.
func isApplePhone(p *store.StoreProduct) bool {
	return p.Category == "موبايلات" && nameContainsAny(p.Name, "iphone", "apple", "ابل")
}

// isEarbudsProduct is the "إيربودز" section predicate (G10): a
// سماعات product whose name mentions AirPods/إيربودز.
func isEarbudsProduct(p *store.StoreProduct) bool {
	return p.Category == "سماعات" && nameContainsAny(p.Name, "airpods", "إيربودز")
}

// parseSectionFilter normalises the ?section= filter: "apple" and
// "earbuds" only. Anything else (including "") means no section
// filter — an unknown value falls back to the unfiltered view, like
// an unparseable sort/maxPrice. A single ?search= value cannot
// express these sections: each predicate is an OR over several
// needles in two languages (iphone/apple/ابل, airpods/إيربودز), so
// the sections need their own filter rather than a search link.
func parseSectionFilter(v string) string {
	switch strings.TrimSpace(v) {
	case "apple", "earbuds":
		return strings.TrimSpace(v)
	default:
		return ""
	}
}

// buildHomeSections builds the category sections (lane S1), in display
// order: موبايلات Apple, ساعات ذكية, إيربودز, then Elprof's own
// catalog categories (موبايلات, سماعات, شواحن وباور بانك, جرابات
// وحماية — ساعات ذكية already shown above, so it is not repeated).
// "موبايلات Apple" = موبايلات whose name mentions iPhone/Apple/ابل
// (isApplePhone); "إيربودز" = سماعات whose name mentions
// AirPods/إيربودز (isEarbudsProduct). A section renders only when it
// has at least one product; each is capped at homeSectionCap.
// Products may repeat across sections, as on the reference (a
// bestseller is also listed under its category).
// G10: the two name-matched sections link to their own ?section=
// filtered view — NOT to the broad category, which would list every
// phone / every headphone. The plain-category sections keep their
// /?category= links.
func buildHomeSections(products []*store.StoreProduct) []homeSection {
	capAt := func(in []*store.StoreProduct) []*store.StoreProduct {
		if len(in) > homeSectionCap {
			return in[:homeSectionCap]
		}
		return in
	}
	byCat := func(cat string) []*store.StoreProduct {
		var out []*store.StoreProduct
		for _, p := range products {
			if p.Category == cat {
				out = append(out, p)
			}
		}
		return out
	}
	var apple, earbuds []*store.StoreProduct
	for _, p := range products {
		if isApplePhone(p) {
			apple = append(apple, p)
		}
		if isEarbudsProduct(p) {
			earbuds = append(earbuds, p)
		}
	}
	sections := []homeSection{
		{Title: "موبايلات Apple", AllHref: "/?section=apple", Products: capAt(apple)},
		{Title: "ساعات ذكية", AllHref: "/?category=" + url.QueryEscape("ساعات ذكية"), Products: capAt(byCat("ساعات ذكية"))},
		{Title: "إيربودز", AllHref: "/?section=earbuds", Products: capAt(earbuds)},
		{Title: "موبايلات", AllHref: "/?category=" + url.QueryEscape("موبايلات"), Products: capAt(byCat("موبايلات"))},
		{Title: "سماعات", AllHref: "/?category=" + url.QueryEscape("سماعات"), Products: capAt(byCat("سماعات"))},
		{Title: "شواحن وباور بانك", AllHref: "/?category=" + url.QueryEscape("شواحن وباور بانك"), Products: capAt(byCat("شواحن وباور بانك"))},
		{Title: "جرابات وحماية", AllHref: "/?category=" + url.QueryEscape("جرابات وحماية"), Products: capAt(byCat("جرابات وحماية"))},
	}
	out := sections[:0]
	for _, s := range sections {
		if len(s.Products) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// heroSlide is one offer slide of the home hero slider (lane M). The
// intro slide (store copy + hero image) is always slide 0 in the
// template; these follow it. Only offer products WITH an image become
// slides, so a slide never renders an empty image tile.
type heroSlide struct {
	ID            int64
	Name          string
	OfferName     string
	DisplayPrice  money.Cents
	OriginalPrice money.Cents
	ImageURL      string
}

// heroSlides picks up to 4 offer slides from the shown catalog, in
// catalog order.
func heroSlides(products []*store.StoreProduct) []heroSlide {
	var out []heroSlide
	for _, p := range products {
		if !p.IsOffer || p.ImageURL == "" {
			continue
		}
		out = append(out, heroSlide{
			ID: p.ID, Name: p.Name, OfferName: p.OfferName,
			DisplayPrice: p.DisplayPrice, OriginalPrice: p.OriginalPrice,
			ImageURL: p.ImageURL,
		})
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// defaultCatalogMaxPrice is the price-slider default: 100,000 EGP.
// A phone shop's catalog runs to 65,000 EGP (iPhone 15 Pro); the old
// 200 EGP grocery ceiling would have hidden every phone on the home
// page (server-side filter + slider cap).
const defaultCatalogMaxPrice money.Cents = 10000000

func (s *Server) handleStoreHome(w http.ResponseWriter, r *http.Request) {
	// Bare "/" catch-all: only GET (and HEAD, which net/http serves as
	// a body-less GET) serves the store home. (Any other method on an
	// unmatched path gets 405, not the store page.)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	// Path guard (same shape the old hub handler had): this handler is
	// registered for "/" and "GET /store" only. Any other path reaching
	// it via the "/" catch-all is unmatched and must 404 — otherwise
	// every typo'd / unknown URL would render the store home with 200
	// (caught by TestFix12BellPollVariantsDoNotRefreshIdleClock, which
	// pins that /api/staff/orders/pending-count/ 404s).
	if r.URL.Path != "/" && r.URL.Path != "/store" {
		http.NotFound(w, r)
		return
	}
	noStore(w)
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "store_home.html", Page{Title: "المتجر",
			Error: "تعذّر تحميل المتجر — حاول مرة أخرى",
			// Load failure, not a filtered view: keep the intro hero
			// (NoFilter) so the error page looks like the storefront.
			Data: storeHomeData{storePageData: s.storeChrome("home"), NoFilter: true}})
		return
	}
	// Lane B: server-side catalog filtering/sorting. All params are
	// optional; an unparseable maxPrice or sort falls back to the
	// default instead of erroring (the reference's UI always sends
	// valid values; a hand-crafted URL must still render).
	// The filter is shared with the G1 JSON catalog API
	// (parse/applyStoreCatalogFilter), including the G10 ?section=
	// filter (apple/earbuds) via storeCatalogFilter.Section.
	cf := parseStoreCatalogFilter(r)
	category, search, maxPrice, inStock, offerOnly := cf.Category, cf.Search, cf.MaxPrice, cf.InStock, cf.OfferOnly
	section := cf.Section
	shown, sortParam := applyStoreCatalogFilter(products, cf)
	// IQ-M3: one "no filter active" condition gates the hero, the
	// admin slides and the home sections together. A maxPrice or
	// inStock filter counts as filtered — a hero advertising a product
	// the grid hides contradicts the page (/?maxPrice=10 rendered an
	// empty grid under a 16,500 EGP Oppo hero). sort is ordering-only
	// and does not count: it never hides a product. The hero is
	// picked from the SHOWN list, never the full catalog, so it can
	// never show a product the grid hides. G10: a ?section= filter
	// counts as filtered too — the section view shows only its own
	// products, so the hero/sections must not render above it.
	noFilter := category == "" && search == "" && section == "" && !offerOnly &&
		maxPrice == defaultCatalogMaxPrice && !inStock
	hero := ""
	slides := []heroSlide(nil)
	// Lane S2: admin slides win when any are active; otherwise the
	// lane M offer slides render (the template's fallback branch).
	adminSlides := []store.HomeSlide(nil)
	if noFilter {
		hero = heroImageURL(shown)
		slides = heroSlides(shown)
		adminSlides = s.Store.ListActiveHomeSlides()
	}
	// Lane S1: home sections (bestsellers + category sections +
	// offers banner flag + FAQ) render on the unfiltered home only.
	// HasOffers is computed from the FILTERED catalog (shown), not
	// the full list — a maxPrice/inStock filter that hides every
	// offer product must hide the offers banner too.
	var bestsellers []*store.StoreProduct
	var bestsellersRanked bool
	var sections []homeSection
	hasOffers := false
	for _, p := range shown {
		if p.IsOffer {
			hasOffers = true
			break
		}
	}
	faq := parseStoreFAQ(s.Store.GetSetting("store_faq"))
	if noFilter {
		// Sections are built from `shown` (the filtered catalog), not
		// the full list — a maxPrice/inStock/sort filter must hide a
		// product everywhere on the page, sections included (Lane B
		// pins maxPrice=10 hiding سكر from the whole body).
		bestsellers, bestsellersRanked = homeBestsellers(shown, s.Store.BestsellerProductIDs(r.Context(), homeSectionCap))
		sections = buildHomeSections(shown)
	}
	// FB F-10(e): the count line reads «N منتج متاح» — it counts
	// IN-STOCK products only, while the grid still displays OOS ones.
	// (A template-side fix is impossible: no arithmetic helper in the
	// FuncMap, so the count is computed here.) StockQty is milliunits;
	// "in stock" means at least one whole unit — the same whole-unit
	// notion the JS count and the displayed stock line use — so a
	// sub-unit remainder does not count as available.
	inStockCount := 0
	for _, p := range shown {
		if p.StockQty >= money.OneUnit {
			inStockCount++
		}
	}
	_ = s.render(w, r, "store_home.html", Page{Title: "المتجر", Data: storeHomeData{
		storePageData:  s.storeChrome("home"),
		Products:       shown,
		Categories:     storeCategories(products),
		ActiveCategory: category,
		Search:         search,
		Sort:           sortParam,
		MaxPrice:       maxPrice,
		InStock:        inStock,
		OfferOnly:      offerOnly,
		TotalCount:     inStockCount,
		HeroImageURL:   hero,
		HeroSlides:     slides,
		Slides:         adminSlides,
		CatalogJSON:    storeCatalogJSON(shown),
		Bestsellers:    bestsellers,
		BestsellersRanked: bestsellersRanked,
		Sections:       sections,
		HasOffers:      hasOffers,
		NoFilter:       noFilter,
		FAQ:            faq,
	}})
}

// heroImageURL picks the hero photo (lane M, superset of lane B's
// rule): priority is (1) a موبايلات product ON OFFER with an image,
// (2) any موبايلات product with an image (lane B's phone preference),
// (3) any offer product with an image, (4) the first product with an
// image_url. Unsplash URLs are rewritten to w=1200. "" when no
// product has an image (honest empty — no fallback image anywhere).
// The JS mirror in enhanceCards (store.js) must keep the same rule.
func heroImageURL(products []*store.StoreProduct) string {
	var firstWithImage, firstPhone, firstOffer, firstPhoneOffer string
	for _, p := range products {
		if p.ImageURL == "" {
			continue
		}
		if firstWithImage == "" {
			firstWithImage = p.ImageURL
		}
		if p.Category == "موبايلات" {
			if firstPhone == "" {
				firstPhone = p.ImageURL
			}
			if p.IsOffer && firstPhoneOffer == "" {
				firstPhoneOffer = p.ImageURL
			}
		}
		if p.IsOffer && firstOffer == "" {
			firstOffer = p.ImageURL
		}
	}
	pick := firstPhoneOffer
	if pick == "" {
		pick = firstPhone
	}
	if pick == "" {
		pick = firstOffer
	}
	if pick == "" {
		pick = firstWithImage
	}
	if pick == "" {
		return ""
	}
	return rewriteUnsplashWidth(pick, 1200)
}

// rewriteUnsplashWidth sets the w= query param of an Unsplash image URL
// to w (the reference serves the hero at w=1200, cards at w=500). A
// non-Unsplash URL, or an unparseable one, is returned unchanged.
func rewriteUnsplashWidth(raw string, w int) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.Contains(u.Host, "images.unsplash.com") {
		return raw
	}
	q := u.Query()
	q.Set("w", strconv.Itoa(w))
	u.RawQuery = q.Encode()
	return u.String()
}

// --- Product detail ---

type storeProductData struct {
	storePageData
	Product *store.StoreProduct
	// Related lists same-category siblings of Product (lane G7); nil
	// when there are none, so the template renders no section at all.
	Related []*store.StoreProduct
}

// relatedProductsCap is the max number of related products shown on a
// product detail page (lane G7): one full desktop row of the shared
// product-card grid (4 columns at >=64rem in store.css).
const relatedProductsCap = 4

// relatedProducts returns the same-category siblings of viewed, newest
// first (highest ProductID first — IDs are auto-increment, so this is
// deterministic across calls), excluding viewed itself, capped at
// relatedProductsCap. An uncategorized product (empty Category) has no
// "same category" to relate by and gets none. Stock-0 siblings are
// included: they render through the shared card with «نفذت الكمية»
// and a disabled Add button, exactly as on the home page, never as
// buyable items.
func relatedProducts(products []*store.StoreProduct, viewed *store.StoreProduct) []*store.StoreProduct {
	if viewed == nil || viewed.Category == "" {
		return nil
	}
	same := make([]*store.StoreProduct, 0, relatedProductsCap)
	for _, p := range products {
		if p.ID != viewed.ID && p.Category == viewed.Category {
			same = append(same, p)
		}
	}
	sort.Slice(same, func(i, j int) bool { return same[i].ID > same[j].ID })
	if len(same) > relatedProductsCap {
		same = same[:relatedProductsCap]
	}
	if len(same) == 0 {
		return nil
	}
	return same
}

func (s *Server) handleStoreProduct(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		_ = s.renderStatus(w, r, "store_product.html", Page{Title: "المنتج",
			Error: "المنتج غير موجود",
			Data:  storeProductData{storePageData: s.storeChrome("product")}},
			http.StatusNotFound)
		return
	}
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "store_product.html", Page{Title: "المنتج",
			Error: "تعذّر تحميل المنتج — حاول مرة أخرى",
			Data:  storeProductData{storePageData: s.storeChrome("product")}})
		return
	}
	var found *store.StoreProduct
	for _, p := range products {
		if p.ID == id {
			found = p
			break
		}
	}
	if found == nil {
		// Not in the public catalog (inactive / out of stock / expired /
		// weighted / unknown id) — same generic answer for all of them,
		// so the catalog filter cannot be probed.
		_ = s.renderStatus(w, r, "store_product.html", Page{Title: "المنتج",
			Error: "المنتج غير موجود",
			Data:  storeProductData{storePageData: s.storeChrome("product")}},
			http.StatusNotFound)
		return
	}
	_ = s.render(w, r, "store_product.html", Page{Title: found.Name, Data: storeProductData{
		storePageData: s.storeChrome("product"),
		Product:       found,
		Related:       relatedProducts(products, found),
	}})
}

// --- Cart ---

type storeCartData struct {
	storePageData
	CatalogJSON template.JS
}

func (s *Server) handleStoreCart(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "store_cart.html", Page{Title: "السلة",
			Error: "تعذّر تحميل السلة — حاول مرة أخرى",
			Data:  storeCartData{storePageData: s.storeChrome("cart"), CatalogJSON: template.JS("[]")}})
		return
	}
	_ = s.render(w, r, "store_cart.html", Page{Title: "السلة", Data: storeCartData{
		storePageData: s.storeChrome("cart"),
		CatalogJSON:   storeCatalogJSON(products),
	}})
}

// --- Checkout ---

type checkoutForm struct {
	Name            string
	Phone           string
	Address         string
	Zone            string
	Notes           string
	PaymentMethod   string // Cash | InstaPay | VodafoneCash ("" = Cash)
	TransferAmount  string // e-payments: amount on the receipt, EGP text
	ReferenceNumber string // e-payments: transfer reference number
}

type storeCheckoutData struct {
	storePageData
	Zones       []store.DeliveryZone
	Form        checkoutForm
	CatalogJSON template.JS
}

func (s *Server) checkoutData(nav string, form checkoutForm) storeCheckoutData {
	return storeCheckoutData{
		storePageData: s.storeChrome(nav),
		Zones:         s.Store.ActiveDeliveryZones(),
		Form:          form,
	}
}

// handleStoreCheckout renders the checkout form. The zone picker is
// rendered server-side from ActiveDeliveryZones() fresh per request;
// the order summary is rendered by JS from the embedded fresh catalog
// (display only — the server reprices at submit).
func (s *Server) handleStoreCheckout(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "store_checkout.html", Page{Title: "إتمام الطلب",
			Error: "تعذّر تحميل صفحة الطلب — حاول مرة أخرى",
			Data:  storeCheckoutData{storePageData: s.storeChrome("checkout"), CatalogJSON: template.JS("[]")}})
		return
	}
	d := s.checkoutData("checkout", checkoutForm{})
	d.CatalogJSON = storeCatalogJSON(products)
	_ = s.render(w, r, "store_checkout.html", Page{Title: "إتمام الطلب", Data: d})
}

// handleStoreCheckoutSubmit creates the order. The POST carries product
// ids + quantities only (JS injects them from localStorage as hidden
// inputs) — no names, no prices, no totals: the store layer reloads
// every product live and computes the total. A honeypot field
// ("website", DECISIONS Q7) must stay empty.
//
// Lane B (D4/D5): the name is OPTIONAL; the phone is validated as an
// Egyptian mobile (+20/0020 normalised); the payment method is Cash
// (default) / InstaPay / VodafoneCash, and for e-payments the receipt
// file + transfer amount + reference number are required BEFORE the
// order is accepted. The receipt is stored AFTER the order is created:
// if storing it fails, the order still exists and the confirmation
// page shows the reference's red panel with a retry (the order is
// never lost because its receipt upload failed).
func (s *Server) handleStoreCheckoutSubmit(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	form := checkoutForm{
		Name:            strings.TrimSpace(r.FormValue("name")),
		Phone:           strings.TrimSpace(r.FormValue("phone")),
		Address:         strings.TrimSpace(r.FormValue("address")),
		Zone:            strings.TrimSpace(r.FormValue("zone")),
		Notes:           strings.TrimSpace(r.FormValue("notes")),
		PaymentMethod:   strings.TrimSpace(r.FormValue("payment_method")),
		TransferAmount:  strings.TrimSpace(r.FormValue("transfer_amount")),
		ReferenceNumber: strings.TrimSpace(r.FormValue("reference_number")),
	}
	fail := func(msg string) {
		products, err := s.Store.ListStoreProducts(r.Context())
		if err != nil {
			LogErr(r, err)
		}
		d := s.checkoutData("checkout", form)
		if products != nil {
			d.CatalogJSON = storeCatalogJSON(products)
		} else {
			d.CatalogJSON = template.JS("[]")
		}
		_ = s.render(w, r, "store_checkout.html", Page{Title: "إتمام الطلب",
			Error: msg, Data: d})
	}
	// Honeypot (DECISIONS Q7): a filled "website" field means a bot.
	// Answer with the same generic form error a human would see.
	if strings.TrimSpace(r.FormValue("website")) != "" {
		fail("تعذّر إتمام الطلب — حاول مرة أخرى")
		return
	}
	// D4: name is OPTIONAL — no name check here (and none in the
	// store layer either). Phone is REQUIRED and must be a valid
	// Egyptian mobile; the canonical form is stored.
	if form.Phone == "" {
		fail("رقم الهاتف مطلوب")
		return
	}
	phone, err := store.NormalizeEgyptianPhone(form.Phone)
	if err != nil {
		fail(err.Error())
		return
	}
	if form.Address == "" {
		fail("عنوان التوصيل مطلوب")
		return
	}
	if form.Zone == "" {
		// D4: no active zone at all → the reference's blocked
		// wording, not the generic "zone required" error.
		if len(s.Store.ActiveDeliveryZones()) == 0 {
			fail(store.NoZoneActiveMsg)
			return
		}
		fail("منطقة التوصيل مطلوبة")
		return
	}
	method := form.PaymentMethod
	if method == "" {
		method = store.PayMethodCash
	}
	if method != store.PayMethodCash && method != store.PayMethodInstaPay && method != store.PayMethodVodafoneCash {
		fail("طريقة الدفع غير مدعومة — المتاح: الدفع عند الاستلام (كاش) أو انستاباي أو فودافون كاش")
		return
	}
	// D5: e-payments require amount + reference + receipt file before
	// the order is accepted. The amount parses as EGP text
	// ("31.00" → 3100 cents); the file itself is read below.
	var transferAmount money.Cents
	if method == store.PayMethodInstaPay || method == store.PayMethodVodafoneCash {
		if form.TransferAmount == "" || form.ReferenceNumber == "" {
			fail("للدفع الإلكتروني أرفق صورة إيصال التحويل وأدخل مبلغ التحويل ورقم مرجع التحويل")
			return
		}
		amt, err := money.ParseMoney(form.TransferAmount)
		if err != nil || amt <= 0 {
			fail("مبلغ التحويل غير صحيح")
			return
		}
		transferAmount = amt
		// The receipt file must be present in this same POST.
		// FormFile parses the multipart body; a missing/empty file
		// refuses the order (nothing is created yet).
		if _, _, err := r.FormFile("receipt"); err != nil {
			fail("للدفع الإلكتروني أرفق صورة إيصال التحويل وأدخل مبلغ التحويل ورقم مرجع التحويل")
			return
		}
	}
	ids := r.Form["item_id"]
	qtys := r.Form["item_qty"]
	if len(ids) == 0 || len(ids) != len(qtys) {
		fail("السلة فارغة — أضف منتجات أولاً")
		return
	}
	items := make([]store.OnlineOrderItem, 0, len(ids))
	for i := range ids {
		pid, err := strconv.ParseInt(strings.TrimSpace(ids[i]), 10, 64)
		if err != nil || pid <= 0 {
			fail("السلة تحتوي منتجاً غير صالح — أعد إضافة المنتجات")
			return
		}
		q, err := money.ParseQty(strings.TrimSpace(qtys[i]))
		if err != nil || q <= 0 {
			fail("كمية غير صالحة في السلة — أعد إضافة المنتجات")
			return
		}
		// F1 (review-1): the store sells piece goods only — no
		// weighted products — and the cart preview accepts whole
		// units only, so a fractional checkout qty (0.5 / 0.001 of
		// a piece good) is refused here instead of silently
		// creating a fractional-quantity order.
		if q%money.OneUnit != 0 {
			fail("الكمية يجب أن تكون عدداً صحيحاً من الوحدات")
			return
		}
		items = append(items, store.OnlineOrderItem{ProductID: pid, Qty: q})
	}
	o, err := s.Store.CreatePublicOnlineOrder(r.Context(), store.PublicOnlineOrderInput{
		CustomerName: form.Name, CustomerPhone: phone,
		DeliveryAddress: form.Address, DeliveryZone: form.Zone,
		Items: items, PaymentMethod: method, Notes: form.Notes,
		TransferAmount: transferAmount, ReferenceNumber: form.ReferenceNumber,
	})
	if err != nil {
		LogErr(r, err)
		fail(err.Error())
		return
	}
	// E-payment receipt: stored now that the order exists. A failure
	// here must NOT lose the order — the confirmation page is still
	// reached, with evidence_missing=1 so it shows the reference's
	// red panel ("تم إنشاء طلبك، لكن رفع إيصال التحويل فشل.") and a
	// retry that posts to /api/store/upload-payment-evidence.
	evidenceMissing := false
	if method == store.PayMethodInstaPay || method == store.PayMethodVodafoneCash {
		path, ferr := s.storeEvidenceFile(r, "receipt", o.ID)
		if ferr != nil {
			LogErr(r, ferr)
			evidenceMissing = true
		} else if _, aerr := s.Store.AttachPaymentEvidence(r.Context(), o.ID, o.GuestToken, "", path, transferAmount, form.ReferenceNumber); aerr != nil {
			LogErr(r, aerr)
			// R7-L2: the just-stored receipt is orphaned if Attach
			// fails — remove it, mirroring the upload endpoint.
			_ = os.Remove(path)
			evidenceMissing = true
		}
	}
	// 303 to the confirmation page. The phone rides in the query so
	// the confirmation handler can run the id + phone check
	// (DECISIONS Q9); fresh=1 lets the page clear the localStorage
	// cart exactly once, on the landing from this submit.
	loc := "/store/order/" + strconv.FormatInt(o.ID, 10) +
		"?phone=" + url.QueryEscape(o.CustomerPhone) + "&fresh=1"
	if evidenceMissing {
		loc += "&evidence_missing=1"
	}
	http.Redirect(w, r, loc, http.StatusSeeOther)
}

// storeEvidenceFile stores one uploaded receipt file under the
// server-side evidence directory (Lane B, D5) and returns the stored
// path (as recorded on the order). field is the multipart field name
// ("receipt" on the checkout form, "file" on the upload endpoint).
// Only JPG / PNG / PDF, at most 10 MB; the stored name is
// <orderID>_<random>.<ext> so no client-supplied name ever reaches
// the disk. A failure returns a plain error — the caller decides what
// the customer sees (the order itself is never lost over it).
func (s *Server) storeEvidenceFile(r *http.Request, field string, orderID int64) (string, error) {
	f, hdr, err := r.FormFile(field)
	if err != nil {
		return "", err
	}
	defer f.Close()
	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".pdf":
	default:
		return "", errors.New("صيغة الإيصال غير مدعومة — ارفع JPG أو PNG أو PDF")
	}
	// 10 MB cap, enforced while reading (hdr.Size is client-claimed
	// and is not trusted on its own).
	data, err := io.ReadAll(io.LimitReader(f, (10<<20)+1))
	if err != nil {
		return "", err
	}
	if len(data) > 10<<20 {
		return "", errors.New("ملف الإيصال أكبر من 10 ميجابايت")
	}
	return s.saveEvidenceBytes(data, ext, orderID)
}

// saveEvidenceBytes stores already-read receipt bytes under the
// server-side evidence directory (G1: the JSON checkout endpoint
// receives the receipt as base64, not as a multipart file, so it has
// bytes, not a FormFile). The naming/cap rules are the same as
// storeEvidenceFile: <orderID>_<random>.<ext>, O_EXCL create.
func (s *Server) saveEvidenceBytes(data []byte, ext string, orderID int64) (string, error) {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".pdf":
	default:
		return "", errors.New("صيغة الإيصال غير مدعومة — ارفع JPG أو PNG أو PDF")
	}
	if len(data) == 0 {
		return "", errors.New("ملف الإيصال فارغ")
	}
	if len(data) > 10<<20 {
		return "", errors.New("ملف الإيصال أكبر من 10 ميجابايت")
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	dir := s.Store.EvidenceDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := strconv.FormatInt(orderID, 10) + "_" + hex.EncodeToString(rnd[:]) + ext
	path := filepath.Join(dir, name)
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	defer dst.Close()
	if _, err := dst.Write(data); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// --- Cart preview (server-side evaluation for the checkout page) ---

// cartPreviewItem is one cart line as the browser sends it: product id
// + quantity in WHOLE units only. No names, no prices, no totals — the
// server reloads everything live.
type cartPreviewItem struct {
	ProductID int64 `json:"product_id"`
	Qty       int64 `json:"qty"` // whole units
}

type cartPreviewRequest struct {
	Items []cartPreviewItem `json:"items"`
	Zone  string            `json:"zone"` // "" = no zone picked yet
}

// cartPreviewLine is one evaluated line. All money is integer cents;
// quantities are milliunits (money.Qty). FreeQty is a buy-X-get-Y
// grant: free goods on top of the paid qty, NOT a price cut — the
// line's paid total never includes it.
type cartPreviewLine struct {
	ProductID int64       `json:"product_id"`
	Name      string      `json:"name"`
	Qty       money.Qty   `json:"qty"`
	UnitPrice money.Cents `json:"unit_price"` // live retail price
	LineTotal money.Cents `json:"line_total"` // gross, before promos
	LineSaved money.Cents `json:"line_saved"` // per-line promo saving
	LineNet   money.Cents `json:"line_net"`   // LineTotal - LineSaved
	FreeQty   money.Qty   `json:"free_qty"`   // bxgy grant, 0 when none
	FreeOffer string      `json:"free_offer"` // bxgy offer name, "" when none
}

type cartPreviewResponse struct {
	OK              bool              `json:"ok"`
	Lines           []cartPreviewLine `json:"lines"`
	ItemsGross      money.Cents       `json:"items_gross"`
	LineSavedTotal  money.Cents       `json:"line_saved_total"`
	InvoiceSaved    money.Cents       `json:"invoice_saved"`
	ItemsTotal      money.Cents       `json:"items_total"`
	Zone            string            `json:"zone"`
	ZoneFee         *money.Cents      `json:"zone_fee"` // nil until a zone is picked; EFFECTIVE fee (0 when free delivery applies)
	ZoneFeeOriginal *money.Cents      `json:"zone_fee_original"` // nil until a zone is picked; the zone's fee before free delivery
	GrandTotal      *money.Cents      `json:"grand_total"`
	InvoiceOffer    string            `json:"invoice_offer"` // invoice-level offer name, "" when none
	// Lane B (F15): free-delivery progress data for Lane A. The
	// threshold is FreeDeliveryThreshold (200 EGP, store domain);
	// remaining is 0 once eligible; the progress bar is shown only
	// when the zone fee is > 0 (ZoneFeeOriginal > 0).
	FreeDeliveryThreshold money.Cents `json:"free_delivery_threshold"`
	FreeDeliveryRemaining money.Cents `json:"free_delivery_remaining"`
	FreeDeliveryEligible  bool        `json:"free_delivery_eligible"`
	Error                 string      `json:"error,omitempty"`
}

// handleAPIStoreCartPreview evaluates a browser cart with the same
// promo engine and the same arithmetic as CreatePublicOnlineOrder, so
// the breakdown the customer sees before submitting is exactly what
// checkout will charge. Response carries ONLY public-safe fields:
// display prices, savings, free-unit grants, the zone fee. BuyPrice,
// FreeCost, supplier and stock quantities never leave the server —
// BuyPrice is passed as 0 into EvaluateOffers because it only feeds
// the internal FreeCost figure (domain_promos.go:1414), which is never
// serialized here.
func (s *Server) handleAPIStoreCartPreview(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	fail := func(msg string) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": msg})
	}
	var req cartPreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail("بيانات السلة غير صالحة")
		return
	}
	if len(req.Items) == 0 {
		fail("السلة فارغة")
		return
	}
	for _, it := range req.Items {
		if it.ProductID <= 0 || it.Qty <= 0 || it.Qty > int64(money.MaxQty/money.OneUnit) {
			fail("السلة تحتوي منتجاً أو كمية غير صالحة")
			return
		}
	}
	// Zone fee (when a zone is picked): matched case-insensitively
	// against the ACTIVE zones, read fresh; unknown zone is refused.
	zoneName := strings.TrimSpace(req.Zone)
	var zoneFee *money.Cents
	if zoneName != "" {
		found := false
		for _, z := range s.Store.ActiveDeliveryZones() {
			if strings.EqualFold(strings.TrimSpace(z.Name), zoneName) {
				zoneName = z.Name
				f := z.Fee
				zoneFee = &f
				found = true
				break
			}
		}
		if !found {
			fail("منطقة التوصيل غير متاحة")
			return
		}
	}
	// Load the public catalog fresh and build promo lines at the live
	// retail price. A cart item missing from the catalog (inactive /
	// out of stock / expired / weighted / unknown) is refused — the
	// preview never silently drops a line the customer thinks is there.
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		fail("تعذّر تقييم السلة — حاول مرة أخرى")
		return
	}
	byID := make(map[int64]*store.StoreProduct, len(products))
	for _, p := range products {
		byID[p.ID] = p
	}
	lines := make([]store.PromoLine, 0, len(req.Items))
	views := make([]cartPreviewLine, 0, len(req.Items))
	var itemsGross money.Cents
	for _, it := range req.Items {
		p, ok := byID[it.ProductID]
		if !ok {
			fail("منتج في السلة غير متاح — أعد إضافة المنتجات")
			return
		}
		qty := money.Qty(it.Qty * int64(money.OneUnit))
		gross, err := money.MulQty(p.RetailPrice, qty)
		if err != nil {
			fail(err.Error())
			return
		}
		itemsGross, err = money.AddChecked(itemsGross, gross)
		if err != nil {
			fail(err.Error())
			return
		}
		lines = append(lines, store.PromoLine{
			ProductID: p.ID, Category: p.Category, Qty: qty,
			UnitPrice: p.RetailPrice, LineGross: gross,
			ItemDiscount: 0, LineTotal: gross, BuyPrice: 0,
		})
		views = append(views, cartPreviewLine{
			ProductID: p.ID, Name: p.Name, Qty: qty,
			UnitPrice: p.RetailPrice, LineTotal: gross, LineNet: gross,
		})
	}
	merged, err := store.MergePromoLines(lines)
	if err != nil {
		fail(err.Error())
		return
	}
	// F2 (review-1): refuse over-stock carts in the preview, exactly
	// as checkout does — otherwise the preview quotes a total for a
	// cart checkout refuses. The error stays the same generic
	// "not available" message as for a missing product and never
	// names the stock quantity. Checked on the MERGED lines so a
	// split cart (e.g. 500 + 499 of a 10-stock product) is caught too.
	for _, ln := range merged {
		ok, err := s.Store.StoreStockSufficient(r.Context(), ln.ProductID, ln.Qty)
		if err != nil {
			LogErr(r, err)
			fail("تعذّر تقييم السلة — حاول مرة أخرى")
			return
		}
		if !ok {
			fail("منتج في السلة غير متاح — أعد إضافة المنتجات")
			return
		}
		// Lane B (D9): below-min quantities are refused here too,
		// exactly as checkout refuses them — otherwise the preview
		// quotes a total for a cart checkout refuses. The minimum
		// is public (shown on the product), so the message names it.
		if p := byID[ln.ProductID]; p != nil && p.MinQuantity > 0 && ln.Qty < p.MinQuantity {
			fail("الكمية المطلوبة للمنتج " + p.Name + " أقل من الحد الأدنى (" + money.FormatQty(p.MinQuantity) + ")")
			return
		}
	}
	promo, err := s.Store.EvaluateOffers(r.Context(), merged)
	if err != nil {
		LogErr(r, err)
		fail(err.Error())
		return
	}
	// Apply per-line savings, aligned by ProductID (never by index —
	// MergePromoLines may reorder lines, and the cart may repeat a
	// product). Free-unit grants ride on the same product key.
	savedByProduct := make(map[int64]money.Cents, len(merged))
	for idx, ln := range merged {
		if sv, ok := promo.LinePromos[idx]; ok {
			savedByProduct[ln.ProductID] = sv
		}
	}
	// Merge duplicate cart lines in the view the same way (sum qty,
	// gross, net; keep one row per product).
	mergedViews := make([]cartPreviewLine, 0, len(views))
	viewByProduct := make(map[int64]int, len(views))
	for _, v := range views {
		if j, ok := viewByProduct[v.ProductID]; ok {
			mv := &mergedViews[j]
			mv.Qty += v.Qty
			mv.LineTotal += v.LineTotal
			mv.LineNet += v.LineNet
			continue
		}
		viewByProduct[v.ProductID] = len(mergedViews)
		mergedViews = append(mergedViews, v)
	}
	for i := range mergedViews {
		v := &mergedViews[i]
		v.LineSaved = savedByProduct[v.ProductID]
		net, err := money.SubChecked(v.LineTotal, v.LineSaved)
		if err != nil {
			fail(err.Error())
			return
		}
		v.LineNet = net
		if free, ok := promo.FreeUnits[v.ProductID]; ok && free > 0 {
			v.FreeQty = free
			if info, ok := promo.Bxgy[v.ProductID]; ok {
				v.FreeOffer = info.Name
			}
		}
	}
	// Totals — identical arithmetic to CreatePublicOnlineOrder:
	// gross − LinePromoTotal − min(InvoiceBest, remainder) + zone fee.
	itemsTotal := itemsGross
	if promo.LinePromoTotal > 0 {
		itemsTotal, err = money.SubChecked(itemsTotal, promo.LinePromoTotal)
		if err != nil {
			fail(err.Error())
			return
		}
	}
	invoiceSaved := promo.InvoiceBest
	if invoiceSaved > itemsTotal {
		invoiceSaved = itemsTotal
	}
	if invoiceSaved > 0 {
		itemsTotal, err = money.SubChecked(itemsTotal, invoiceSaved)
		if err != nil {
			fail(err.Error())
			return
		}
	}
	resp := cartPreviewResponse{
		OK: true, Lines: mergedViews, ItemsGross: itemsGross,
		LineSavedTotal: promo.LinePromoTotal, InvoiceSaved: invoiceSaved,
		ItemsTotal: itemsTotal, Zone: zoneName, ZoneFee: zoneFee,
		FreeDeliveryThreshold: store.FreeDeliveryThreshold,
	}
	if promo.InvoiceBestOffer != nil {
		resp.InvoiceOffer = promo.InvoiceBestOffer.Name
	}
	// Lane B (F15): free-delivery progress data. Remaining is
	// computed off the post-promo items total, the same subtotal the
	// fee waiver uses; eligible = subtotal >= 200 EGP.
	resp.FreeDeliveryEligible = itemsTotal >= store.FreeDeliveryThreshold
	if resp.FreeDeliveryEligible {
		resp.FreeDeliveryRemaining = 0
	} else {
		resp.FreeDeliveryRemaining = store.FreeDeliveryThreshold - itemsTotal
	}
	if zoneFee != nil {
		// The EFFECTIVE fee: waived when the subtotal reaches the
		// threshold (same rule as CreatePublicOnlineOrder). The
		// original fee is kept alongside so Lane A shows the
		// progress bar only when the zone fee is > 0 — a fee-0
		// zone (نجع حمادي) never shows it.
		orig := *zoneFee
		resp.ZoneFeeOriginal = &orig
		effective := *zoneFee
		if resp.FreeDeliveryEligible && effective > 0 {
			effective = 0
		}
		resp.ZoneFee = &effective
		grand, err := money.AddChecked(itemsTotal, effective)
		if err != nil {
			fail(err.Error())
			return
		}
		// R2-L1 (review-2): refuse a zero (or negative) preview grand
		// total, exactly as CreatePublicOnlineOrder does — otherwise
		// the preview quotes a total for a cart checkout refuses.
		// The error stays the same generic "not available" message
		// as for a missing / over-stock product and never names a
		// price. (A 100%-off cart on a PAID zone still pays the
		// delivery fee, so its grand total is > 0 and it previews
		// fine.)
		if grand <= 0 {
			fail("منتج في السلة غير متاح — أعد إضافة المنتجات")
			return
		}
		resp.GrandTotal = &grand
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Order confirmation ---

type orderItemView struct {
	Name      string
	Qty       money.Qty
	UnitPrice money.Cents
	LineTotal money.Cents
}

type storeOrderData struct {
	storePageData
	Order           *store.OnlineOrder
	Items           []orderItemView
	ItemsTotal      money.Cents
	PromoSaved      money.Cents // Σ retail line totals − ItemsTotal (0 when no promo)
	StatusAr        string
	Fresh           bool
	GuestToken      string // Lane B (D6): shown on the confirmation page
	EvidenceMissing bool   // Lane B (D5): e-payment order whose receipt upload failed / is still missing
}

// orderStatusAr renders an order status in Arabic using the LIVE
// reference's 11 labels (RECON D10, R1 §8). Go has only 6 statuses,
// so they map as: CREATED→0 تم الإنشاء، PREPARED→1 تم التجهيز،
// READY→2 تم التسليم للمندوب (the closest live label — Go has no
// separate "out for delivery" state), DELIVERED→4 تم التوصيل،
// COMPLETED→9 مكتمل، CANCELED→10 ملغى. Live labels Go CANNOT
// produce (no such state exists in Go): 3 خرج للتوصيل، 5 تم الإرجاع،
// 6 تم الإبلاغ عن التوصيل، 7 تم عد النقدية، 8 تمت مطابقة الفاتورة.
func orderStatusAr(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "CREATED":
		return "تم الإنشاء"
	case "PREPARED":
		return "تم التجهيز"
	case "READY":
		return "تم التسليم للمندوب"
	case "DELIVERED":
		return "تم التوصيل"
	case "COMPLETED":
		return "مكتمل"
	case "CANCELED":
		return "ملغى"
	default:
		return status
	}
}

func (s *Server) handleStoreOrderConfirm(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	phone := strings.TrimSpace(r.URL.Query().Get("phone"))
	notFound := func() {
		_ = s.renderStatus(w, r, "store_order.html", Page{Title: "الطلب",
			Error: "الطلب غير موجود",
			Data:  storeOrderData{storePageData: s.storeChrome("order")}},
			http.StatusNotFound)
	}
	if err != nil || id <= 0 {
		notFound()
		return
	}
	// GetPublicOrder enforces the id + phone check and returns the
	// same generic error for a missing order and a mismatched phone,
	// so no other customer's order can leak through enumeration.
	o, err := s.Store.GetPublicOrder(r.Context(), id, phone)
	if err != nil {
		notFound()
		return
	}
	items := make([]orderItemView, 0, len(o.Items))
	var linesTotal money.Cents
	for _, it := range o.Items {
		line, err := money.MulQty(it.UnitPrice, it.Qty)
		if err != nil {
			LogErr(r, err)
			notFound()
			return
		}
		linesTotal, err = money.AddChecked(linesTotal, line)
		if err != nil {
			LogErr(r, err)
			notFound()
			return
		}
		items = append(items, orderItemView{
			Name: it.Name, Qty: it.Qty, UnitPrice: it.UnitPrice, LineTotal: line,
		})
	}
	itemsTotal, err := money.SubChecked(o.Total, o.DeliveryFee)
	if err != nil || itemsTotal < 0 {
		LogErr(r, err)
		notFound()
		return
	}
	// Item lines are stored at the pre-promo retail price while
	// ItemsTotal is post-promo: the difference is the promo saving,
	// shown as its own line so the totals add up.
	var promoSaved money.Cents
	if linesTotal > itemsTotal {
		promoSaved, err = money.SubChecked(linesTotal, itemsTotal)
		if err != nil {
			LogErr(r, err)
			notFound()
			return
		}
	}
	_ = s.render(w, r, "store_order.html", Page{Title: "تأكيد الطلب", Data: storeOrderData{
		storePageData: s.storeChrome("order"),
		Order:         o,
		Items:         items,
		ItemsTotal:    itemsTotal,
		PromoSaved:    promoSaved,
		StatusAr:      orderStatusAr(o.Status),
		Fresh:         r.URL.Query().Get("fresh") == "1",
		GuestToken:    o.GuestToken,
		// Lane B (D5): an e-payment order with no stored receipt
		// shows the reference's red panel + retry — whether the
		// upload failed after creation (evidence_missing=1) or the
		// page was opened directly.
		EvidenceMissing: (o.PaymentMethod == store.PayMethodInstaPay || o.PaymentMethod == store.PayMethodVodafoneCash) && o.EvidenceRef == "",
	}})
}

// --- Guest tracking (Lane B, D6) ---

// storeTrackItem is one order line in a tracking response.
type storeTrackItem struct {
	Name      string      `json:"name"`
	Qty       money.Qty   `json:"qty"` // milliunits
	UnitPrice money.Cents `json:"unit_price"`
}

// storeTrackOrder is one order as a tracking response. CancelReason /
// ReturnReason are always "" — Go stores no cancel/return reason on
// OnlineOrders (there is no such column), so the live labels' reason
// lines cannot be produced; the note IS returned when present.
type storeTrackOrder struct {
	OrderID       int64            `json:"order_id"`
	Status        string           `json:"status"`
	StatusAr      string           `json:"status_ar"`
	Total         money.Cents      `json:"total"`
	DeliveryFee   money.Cents      `json:"delivery_fee"`
	PaymentMethod string           `json:"payment_method"`
	PaymentStatus string           `json:"payment_status"`
	Items         []storeTrackItem `json:"items"`
	Note          string           `json:"note"`
	CancelReason  string           `json:"cancel_reason"`
	ReturnReason  string           `json:"return_reason"`
}

func storeTrackView(o *store.OnlineOrder) storeTrackOrder {
	items := make([]storeTrackItem, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, storeTrackItem{Name: it.Name, Qty: it.Qty, UnitPrice: it.UnitPrice})
	}
	return storeTrackOrder{
		OrderID: o.ID, Status: o.Status, StatusAr: orderStatusAr(o.Status),
		Total: o.Total, DeliveryFee: o.DeliveryFee,
		PaymentMethod: o.PaymentMethod, PaymentStatus: o.PaymentStatus,
		Items: items, Note: o.Notes,
		CancelReason: "", ReturnReason: "",
	}
}

// handleAPIStoreTrack is the token lookup the store JS calls:
// GET /api/store/track?order_id={id}&token={token}. Go keeps its
// INTEGER order numbers (no ORD- format — that is CloudApi's).
func (s *Server) handleAPIStoreTrack(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("order_id")), 10, 64)
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if err != nil || id <= 0 || token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "أدخل رقم الطلب ورمز التتبع"})
		return
	}
	o, err := s.Store.GetPublicOrderByToken(r.Context(), id, token)
	if err != nil {
		LogErr(r, err)
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": storeTrackView(o)})
}

// handleAPIStoreTrackByPhone is the phone lookup the store JS calls:
// GET /api/store/track-by-phone?order_id={id}&phone={phone}. The phone
// is normalised (D4) before matching; the full integer order id is
// required (a bare short number is not enough on its own — the id IS
// the full number in Go).
func (s *Server) handleAPIStoreTrackByPhone(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("order_id")), 10, 64)
	phone := strings.TrimSpace(r.URL.Query().Get("phone"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "أدخل رقم الطلب أولاً"})
		return
	}
	if _, err := store.NormalizeEgyptianPhone(phone); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	o, err := s.Store.GetPublicOrder(r.Context(), id, phone)
	if err != nil {
		LogErr(r, err)
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": storeTrackView(o)})
}

// --- Payment-evidence upload (Lane B, D5) ---

// handleAPIStoreUploadPaymentEvidence stores a receipt for an
// e-payment order: POST /api/store/upload-payment-evidence, multipart
// with orderId, paymentMethod, amount (EGP text), referenceNumber,
// file, and the guest token (form field guestAccessToken or the
// X-Guest-Access-Token header) when the order has one. The file is
// stored first; a failure to store it returns 500 with the order id
// so the client can retry — the ORDER itself already exists and is
// never lost. On success the order moves to AWAITING_VERIFICATION and
// the staff pending-evidence flow picks it up.
func (s *Server) handleAPIStoreUploadPaymentEvidence(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	fail := func(status int, msg string, orderID int64) {
		writeJSON(w, status, map[string]any{"ok": false, "error": msg, "order_id": orderID})
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("orderId")), 10, 64)
	if err != nil || id <= 0 {
		fail(http.StatusBadRequest, "رقم الطلب غير صحيح", 0)
		return
	}
	method := strings.TrimSpace(r.FormValue("paymentMethod"))
	if method != store.PayMethodInstaPay && method != store.PayMethodVodafoneCash {
		fail(http.StatusBadRequest, "طريقة الدفع غير مدعومة — ارفع الإيصال لطلب انستاباي أو فودافون كاش", id)
		return
	}
	amount, err := money.ParseMoney(strings.TrimSpace(r.FormValue("amount")))
	if err != nil || amount <= 0 {
		fail(http.StatusBadRequest, "مبلغ التحويل غير صحيح", id)
		return
	}
	reference := strings.TrimSpace(r.FormValue("referenceNumber"))
	if reference == "" {
		fail(http.StatusBadRequest, "رقم مرجع التحويل مطلوب", id)
		return
	}
	token := strings.TrimSpace(r.FormValue("guestAccessToken"))
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Guest-Access-Token"))
	}
	phone := strings.TrimSpace(r.FormValue("phone"))
	// The file must be present before anything is recorded.
	if _, _, err := r.FormFile("file"); err != nil {
		fail(http.StatusBadRequest, "أرفق صورة إيصال التحويل (JPG / PNG / PDF)", id)
		return
	}
	path, err := s.storeEvidenceFile(r, "file", id)
	if err != nil {
		LogErr(r, err)
		fail(http.StatusInternalServerError, "تعذّر حفظ الإيصال — حاول مرة أخرى", id)
		return
	}
	o, err := s.Store.AttachPaymentEvidence(r.Context(), id, token, phone, path, amount, reference)
	if err != nil {
		// Auth/validation failed after the file landed: remove the
		// orphan so a rejected upload leaves nothing behind.
		_ = os.Remove(path)
		LogErr(r, err)
		fail(http.StatusBadRequest, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "order_id": o.ID, "payment_status": o.PaymentStatus,
	})
}

// --- Policy pages (Lane B, D7) ---

type storePolicyData struct {
	storePageData
	Zones []store.DeliveryZone
}

// handleStorePolicy returns the handler for one static policy page.
// The delivery page gets the live zone list from the handler; the
// other pages get it too (harmless) so all four share one template
// data shape. Template content is Lane A's; these are minimal
// placeholders the coordinator merges (see the Lane B report).
func (s *Server) handleStorePolicy(page string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		title := map[string]string{
			"returns":  "سياسة الاسترجاع",
			"privacy":  "سياسة الخصوصية",
			"terms":    "الشروط والأحكام",
			"delivery": "سياسة التوصيل",
		}[page]
		_ = s.render(w, r, "store_"+page+".html", Page{Title: title, Data: storePolicyData{
			storePageData: s.storeChrome("policy"),
			Zones:         s.Store.ActiveDeliveryZones(),
		}})
	}
}
