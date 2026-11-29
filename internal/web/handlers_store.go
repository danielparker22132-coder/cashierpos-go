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
// wholesale/bulk price, supplier, stock quantities, cost, profit, or
// any staff-only field. The handlers only ever expose
// store.StoreProduct (a safe view struct) and order fields the
// customer owns. Public pages never call staff bell endpoints and never
// render staff nav/bells. Cart state lives in the browser
// (localStorage, DECISIONS Q4); the server re-validates at checkout.
// Cash on delivery only (DECISIONS Q11). One public JSON endpoint
// exists — POST /api/store/cart-preview — because the checkout page
// must show the server-side promo breakdown (incl. any buy-X-get-Y
// free-unit grant) before submit; there is no public JSON catalog or
// zones API (zones render server-side, the cart/checkout pages embed a
// fresh server-rendered catalog JSON).
package web

import (
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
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
type storePageData struct {
	Profile   store.StoreProfile
	ActiveNav string // "home" | "product" | "cart" | "checkout" | "order"
}

// storeChrome builds the common store-page data for a request.
func (s *Server) storeChrome(nav string) storePageData {
	return storePageData{Profile: s.Store.GetStoreProfile(), ActiveNav: nav}
}

// catalogItem is one product as embedded JSON for the cart/checkout
// pages' JS (display price only — never cost/stock/supplier). The JSON
// is rendered fresh per request from ListStoreProducts, so the JS
// summary can never show a stale price after a dashboard edit.
type catalogItem struct {
	ID       int64       `json:"id"`
	Name     string      `json:"name"`
	Category string      `json:"category"`
	Unit     string      `json:"unit"`
	Price    money.Cents `json:"price"`    // display price, cents
	Original money.Cents `json:"original"` // retail price, cents
	IsOffer  bool        `json:"is_offer"`
}

// storeCatalogJSON renders the safe public catalog as JSON for embedding
// in a <script> block. json.Marshal escapes <, > and & so the blob is
// safe inside HTML; template.JS marks the already-safe JSON as trusted
// (template.HTML would be re-quoted as a JS string by html/template).
func storeCatalogJSON(products []*store.StoreProduct) template.JS {
	items := make([]catalogItem, 0, len(products))
	for _, p := range products {
		items = append(items, catalogItem{
			ID: p.ID, Name: p.Name, Category: p.Category, Unit: p.Unit,
			Price: p.DisplayPrice, Original: p.OriginalPrice, IsOffer: p.IsOffer,
		})
	}
	b, err := json.Marshal(items)
	if err != nil {
		return template.JS("[]")
	}
	return template.JS(b)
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

type storeHomeData struct {
	storePageData
	Products       []*store.StoreProduct
	Categories     []string
	ActiveCategory string
}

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
			Data:  storeHomeData{storePageData: s.storeChrome("home")}})
		return
	}
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	shown := products
	if category != "" {
		shown = nil
		for _, p := range products {
			if p.Category == category {
				shown = append(shown, p)
			}
		}
	}
	_ = s.render(w, r, "store_home.html", Page{Title: "المتجر", Data: storeHomeData{
		storePageData:  s.storeChrome("home"),
		Products:       shown,
		Categories:     storeCategories(products),
		ActiveCategory: category,
	}})
}

// --- Product detail ---

type storeProductData struct {
	storePageData
	Product *store.StoreProduct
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
	Name    string
	Phone   string
	Address string
	Zone    string
	Notes   string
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
// ("website", DECISIONS Q7) must stay empty. On success: 303 to the
// confirmation page.
func (s *Server) handleStoreCheckoutSubmit(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	form := checkoutForm{
		Name:    strings.TrimSpace(r.FormValue("name")),
		Phone:   strings.TrimSpace(r.FormValue("phone")),
		Address: strings.TrimSpace(r.FormValue("address")),
		Zone:    strings.TrimSpace(r.FormValue("zone")),
		Notes:   strings.TrimSpace(r.FormValue("notes")),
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
	if form.Name == "" {
		fail("اسم العميل مطلوب")
		return
	}
	if form.Phone == "" {
		fail("رقم الهاتف مطلوب")
		return
	}
	if form.Address == "" {
		fail("عنوان التوصيل مطلوب")
		return
	}
	if form.Zone == "" {
		fail("منطقة التوصيل مطلوبة")
		return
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
		CustomerName: form.Name, CustomerPhone: form.Phone,
		DeliveryAddress: form.Address, DeliveryZone: form.Zone,
		Items: items, PaymentMethod: "Cash", Notes: form.Notes,
	})
	if err != nil {
		LogErr(r, err)
		fail(err.Error())
		return
	}
	// 303 to the confirmation page. The phone rides in the query so
	// the confirmation handler can run the id + phone check
	// (DECISIONS Q9); fresh=1 lets the page clear the localStorage
	// cart exactly once, on the landing from this submit.
	http.Redirect(w, r, "/store/order/"+strconv.FormatInt(o.ID, 10)+
		"?phone="+url.QueryEscape(o.CustomerPhone)+"&fresh=1", http.StatusSeeOther)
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
	ZoneFee         *money.Cents      `json:"zone_fee"` // nil until a zone is picked
	GrandTotal      *money.Cents      `json:"grand_total"`
	InvoiceOffer    string            `json:"invoice_offer"` // invoice-level offer name, "" when none
	Error           string            `json:"error,omitempty"`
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
	}
	if promo.InvoiceBestOffer != nil {
		resp.InvoiceOffer = promo.InvoiceBestOffer.Name
	}
	if zoneFee != nil {
		grand, err := money.AddChecked(itemsTotal, *zoneFee)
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
	Order      *store.OnlineOrder
	Items      []orderItemView
	ItemsTotal money.Cents
	PromoSaved money.Cents // Σ retail line totals − ItemsTotal (0 when no promo)
	StatusAr   string
	Fresh      bool
}

// orderStatusAr renders an order status in Arabic (same labels as the
// staff orders list — no new wording invented).
func orderStatusAr(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "CREATED":
		return "تم الاستلام — قيد التجهيز"
	case "PREPARED":
		return "قيد التجهيز"
	case "READY":
		return "جاهز"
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
	}})
}
