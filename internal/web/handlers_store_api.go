// Package web — G1 (Elprof APK): public JSON storefront API.
//
// These endpoints expose, as JSON, exactly what the HTML storefront
// already renders: the catalog (GET /api/store/products*), the category
// list, the delivery zones, the store profile, the live offers, the
// home-page sections, and a JSON checkout. Every one reuses the
// homepage / checkout code paths (parse/applyStoreCatalogFilter,
// homeBestsellers, buildHomeSections, CreatePublicOnlineOrder) instead
// of reimplementing them, so the app and the website can never disagree
// on a price, a filter rule, or a total. Prices are never trusted from
// the client: checkout takes ids + quantities only and the store layer
// reprices from the live DB, exactly like the form POST /checkout.
//
// Envelope: {"ok": true, ...} / {"ok": false, "error": "<Arabic>"}.
// No idempotency contract on POST /api/store/checkout: the app guards
// double-submit client-side (see CONTRACT.md). Auth: none of these
// endpoints needs a session; a signed-in customer only supplies
// name/phone defaults at checkout.
package web

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cashierpos-go/internal/money"
	"cashierpos-go/internal/store"
)

// storeInfoJSON is the public store identity (GET /api/store/info and
// the "store" block of GET /api/store/home). Empty when unset — never
// invented. WhatsApp is the normalised wa.me link ("" when unset),
// exactly like the website footer.
type storeInfoJSON struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Phone    string `json:"phone"`
	Hotline  string `json:"hotline"`
	Email    string `json:"email"`
	WhatsApp string `json:"whatsapp"`
}

func (s *Server) storeInfo() storeInfoJSON {
	chrome := s.storeChrome("home")
	return storeInfoJSON{
		Name: chrome.Profile.Name, Address: chrome.Profile.Address,
		Phone: chrome.Profile.Phone, Hotline: chrome.Hotline,
		Email: chrome.Email, WhatsApp: chrome.WhatsApp,
	}
}

// handleAPIStoreProducts is GET /api/store/products — the public
// catalog as JSON, same shape as window.STORE_CATALOG. Query params
// are the home page's: ?search= &category= &sort= (price_asc /
// price_desc / name_asc) &maxPrice= (EGP, default 100000) &inStock=1
// &offer=1. Stock-0 products are listed (unbuyable at checkout), like
// the home grid.
func (s *Server) handleAPIStoreProducts(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		apiErrInternal(w, r, err)
		return
	}
	shown, _ := applyStoreCatalogFilter(products, parseStoreCatalogFilter(r))
	items := toCatalogItems(shown)
	if items == nil {
		items = []catalogItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "products": items, "total": len(items)})
}

// handleAPIStoreProduct is GET /api/store/products/{id} — one product,
// same shape. Unknown / inactive / expired / weighted ids answer the
// same generic 404, so the catalog filter cannot be probed.
func (s *Server) handleAPIStoreProduct(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "المنتج غير موجود"})
		return
	}
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		apiErrInternal(w, r, err)
		return
	}
	for _, p := range products {
		if p.ID == id {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "product": toCatalogItems([]*store.StoreProduct{p})[0]})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "المنتج غير موجود"})
}

// handleAPIStoreCategories is GET /api/store/categories — the distinct
// categories of the live catalog, sorted.
func (s *Server) handleAPIStoreCategories(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		apiErrInternal(w, r, err)
		return
	}
	cats := storeCategories(products)
	if cats == nil {
		cats = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "categories": cats})
}

// handleAPIStoreZones is GET /api/store/zones — the active delivery
// zones + fees, exactly as the checkout page renders them. نجع حمادي
// is fee 0 by the zones rule (G5). No active zones → an empty list,
// never an invented default.
func (s *Server) handleAPIStoreZones(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	zones := s.Store.ActiveDeliveryZones()
	if zones == nil {
		zones = []store.DeliveryZone{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "zones": zones})
}

// handleAPIStoreInfo is GET /api/store/info — the public store profile.
func (s *Server) handleAPIStoreInfo(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "store": s.storeInfo()})
}

// handleAPIStoreOffers is GET /api/store/offers — the PUBLIC active
// offers. It serves the same live-offers data as the staff-gated
// GET /api/offers (same shape, same "نشط" filter via IsOfferLive);
// the staff gate on GET /api/offers is NOT changed.
func (s *Server) handleAPIStoreOffers(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	offers, err := s.Store.ActiveStoreOffers(r.Context())
	if err != nil {
		LogErr(r, err)
		apiErrInternal(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(offers))
	for _, o := range offers {
		out = append(out, map[string]any{
			"id": o.ID, "name": o.Name, "type": o.Type, "type_ar": store.OfferTypeArabic(o.Type),
			"value": o.Value, "threshold": o.Threshold, "free_qty": o.FreeQty,
			"start_at": o.StartAt, "end_at": o.EndAt, "is_active": o.IsActive,
			"status": store.OfferStatus(o, store.Now()),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "offers": out})
}

// --- Home (one call) ---

// storeHomeSlideJSON is one hero slide. slides_source says what the
// ids are: "admin" → HomeSlides rows (admin-settable slides);
// "offers" → product ids of the offer slides the home page falls back
// to when no admin slide is active. subtitle is the offer name for
// offer slides ("" when the offer has no name — the app falls back to
// "عرض خاص", like the web quick-view).
type storeHomeSlideJSON struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	ImageURL string `json:"image_url"`
	LinkURL  string `json:"link_url"`
}

// storeHomeSectionJSON is one home category section (cap 8, IQ order).
type storeHomeSectionJSON struct {
	Title    string        `json:"title"`
	AllHref  string        `json:"all_href"`
	Products []catalogItem `json:"products"`
}

// trustBarItem is one trust-bar cell, exactly as the home template
// renders it: the three fixed cells plus the hotline cell only when a
// hotline is set.
type trustBarItem struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
}

func (s *Server) homeTrustBar() []trustBarItem {
	out := []trustBarItem{
		{Title: "ضمان الوكيل", Subtitle: "منتجات أصلية"},
		{Title: "شحن لكل المحافظات", Subtitle: "توصيل سريع"},
		{Title: "الفروع", Subtitle: "نجع حمادي"},
	}
	if hotline := strings.TrimSpace(s.Store.GetSetting("store_hotline")); hotline != "" {
		out = append(out, trustBarItem{Title: "الخط الساخن", Subtitle: hotline})
	}
	return out
}

// handleAPIStoreHome is GET /api/store/home — the whole home page in
// one call. It reuses the home handler's own computations verbatim:
// ListActiveHomeSlides (admin slides win, else the offer slides),
// heroImageURL, homeBestsellers + BestsellerProductIDs (with the
// bestsellers_ranked flag — false means the "وصل حديثاً" newest-first
// fallback, never a fake ranking), buildHomeSections (cap 8, IQ
// order), parseStoreFAQ, and the trust bar. No section is invented:
// a section renders only when it has at least one product, exactly
// like the HTML home.
func (s *Server) handleAPIStoreHome(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	products, err := s.Store.ListStoreProducts(r.Context())
	if err != nil {
		LogErr(r, err)
		apiErrInternal(w, r, err)
		return
	}
	adminSlides := s.Store.ListActiveHomeSlides()
	var slides []storeHomeSlideJSON
	source := "offers"
	if len(adminSlides) > 0 {
		source = "admin"
		for _, sl := range adminSlides {
			slides = append(slides, storeHomeSlideJSON{
				ID: sl.ID, Title: sl.Title, Subtitle: sl.Subtitle,
				ImageURL: sl.ImageURL, LinkURL: sl.LinkURL,
			})
		}
	} else {
		for _, hs := range heroSlides(products) {
			slides = append(slides, storeHomeSlideJSON{
				ID: hs.ID, Title: hs.Name, Subtitle: hs.OfferName,
				ImageURL: hs.ImageURL,
				LinkURL:  "/store/product/" + strconv.FormatInt(hs.ID, 10),
			})
		}
	}
	if slides == nil {
		slides = []storeHomeSlideJSON{}
	}
	bestsellers, ranked := homeBestsellers(products, s.Store.BestsellerProductIDs(r.Context(), homeSectionCap))
	bestItems := toCatalogItems(bestsellers)
	if bestItems == nil {
		bestItems = []catalogItem{}
	}
	sections := []storeHomeSectionJSON{}
	for _, sec := range buildHomeSections(products) {
		items := toCatalogItems(sec.Products)
		if items == nil {
			items = []catalogItem{}
		}
		sections = append(sections, storeHomeSectionJSON{Title: sec.Title, AllHref: sec.AllHref, Products: items})
	}
	hasOffers := false
	for _, p := range products {
		if p.IsOffer {
			hasOffers = true
			break
		}
	}
	faq := parseStoreFAQ(s.Store.GetSetting("store_faq"))
	if faq == nil {
		faq = []faqItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"store": s.storeInfo(),
		"slides": slides,
		"slides_source": source,
		"hero_image_url": heroImageURL(products),
		"bestsellers": bestItems,
		"bestsellers_ranked": ranked,
		"sections": sections,
		"has_offers": hasOffers,
		"faq": faq,
		"trust_bar": s.homeTrustBar(),
	})
}

// --- JSON checkout ---

// apiCheckoutItem is one JSON-checkout line: product id + WHOLE units
// only (no names/prices/totals — the server reprices live).
type apiCheckoutItem struct {
	ProductID int64       `json:"product_id"`
	Qty       json.Number `json:"qty"`
}

// apiCheckoutRequest is the POST /api/store/checkout body. transfer_amount
// is EGP (string "31.00" or JSON number, parsed by money.ParseMoney like
// the form field); receipt is base64 file bytes, optionally a data URL
// (data:image/png;base64,... / data:application/pdf;base64,...) — the
// receipt_filename hint supplies the extension for bare base64.
type apiCheckoutRequest struct {
	Name            string            `json:"name"`
	Phone           string            `json:"phone"`
	Address         string            `json:"address"`
	Zone            string            `json:"zone"`
	Notes           string            `json:"notes"`
	PaymentMethod   string            `json:"payment_method"`
	Items           []apiCheckoutItem `json:"items"`
	TransferAmount  any               `json:"transfer_amount"`
	ReferenceNumber string            `json:"reference_number"`
	Receipt         string            `json:"receipt"`
	ReceiptFilename string            `json:"receipt_filename"`
}

// checkoutAmountText normalises the transfer_amount JSON value to the
// EGP text money.ParseMoney expects: "" when absent.
func checkoutAmountText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return strings.TrimSpace(t.String())
	default:
		return ""
	}
}

// decodeReceiptB64 decodes the receipt field: a data URL
// (data:<mime>;base64,<bytes>) or bare base64. The extension comes
// from the data-URL mime, else from receipt_filename. Only JPG / PNG /
// PDF, at most 10 MB — the same rules as the multipart upload.
func decodeReceiptB64(raw, filename string) (data []byte, ext string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", errors.New("للدفع الإلكتروني أرفق صورة إيصال التحويل وأدخل مبلغ التحويل ورقم مرجع التحويل")
	}
	b64 := raw
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		comma := strings.Index(raw, ",")
		if comma < 0 {
			return nil, "", errors.New("صيغة الإيصال غير صالحة")
		}
		header := strings.ToLower(raw[:comma])
		b64 = raw[comma+1:]
		switch {
		case strings.Contains(header, "image/jpeg"):
			ext = ".jpg"
		case strings.Contains(header, "image/jpg"):
			ext = ".jpg"
		case strings.Contains(header, "image/png"):
			ext = ".png"
		case strings.Contains(header, "application/pdf"):
			ext = ".pdf"
		default:
			return nil, "", errors.New("صيغة الإيصال غير مدعومة — ارفع JPG أو PNG أو PDF")
		}
	} else {
		ext = strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
		switch ext {
		case ".jpg", ".jpeg", ".png", ".pdf":
		default:
			return nil, "", errors.New("صيغة الإيصال غير مدعومة — ارفع JPG أو PNG أو PDF")
		}
	}
	data, err = base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, "", errors.New("صيغة الإيصال غير صالحة")
	}
	if len(data) == 0 {
		return nil, "", errors.New("ملف الإيصال فارغ")
	}
	if len(data) > 10<<20 {
		return nil, "", errors.New("ملف الإيصال أكبر من 10 ميجابايت")
	}
	return data, ext, nil
}

// handleAPIStoreCheckout is POST /api/store/checkout — the JSON form of
// POST /checkout. Same engine (CreatePublicOnlineOrder), same validation
// order and messages as the form handler: guest + signed-in (a
// signed-in customer may omit name/phone — they default to the account),
// name optional, phone required + valid Egyptian mobile, address and
// zone required, e-payments require receipt + amount + reference UP
// FRONT (the receipt is decoded and validated BEFORE the order is
// created, so a bad receipt never creates an order). The response
// carries the same guest token the confirmation page shows, plus
// evidence_missing=true only when the receipt store failed after the
// order was created (the order still exists — retry via
// POST /api/store/upload-payment-evidence). NO idempotency contract:
// a retried request creates a second order; the app guards
// double-submit client-side (CONTRACT.md).
func (s *Server) handleAPIStoreCheckout(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	fail := func(msg string) {
		apiErr(w, http.StatusBadRequest, errors.New(msg))
	}
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	var req apiCheckoutRequest
	if err := dec.Decode(&req); err != nil {
		fail("طلب غير صحيح")
		return
	}
	// Signed-in defaults (guest callers must send both fields).
	if u := CurrentCustomer(r); u != nil {
		if strings.TrimSpace(req.Name) == "" {
			req.Name = u.FullName
		}
		if strings.TrimSpace(req.Phone) == "" {
			req.Phone = u.Phone
		}
	}
	name := strings.TrimSpace(req.Name)
	if strings.TrimSpace(req.Phone) == "" {
		fail("رقم الهاتف مطلوب")
		return
	}
	phone, err := store.NormalizeEgyptianPhone(strings.TrimSpace(req.Phone))
	if err != nil {
		fail(err.Error())
		return
	}
	if strings.TrimSpace(req.Address) == "" {
		fail("عنوان التوصيل مطلوب")
		return
	}
	zone := strings.TrimSpace(req.Zone)
	if zone == "" {
		if len(s.Store.ActiveDeliveryZones()) == 0 {
			fail(store.NoZoneActiveMsg)
			return
		}
		fail("منطقة التوصيل مطلوبة")
		return
	}
	method := strings.TrimSpace(req.PaymentMethod)
	if method == "" {
		method = store.PayMethodCash
	}
	if method != store.PayMethodCash && method != store.PayMethodInstaPay && method != store.PayMethodVodafoneCash {
		fail("طريقة الدفع غير مدعومة — المتاح: الدفع عند الاستلام (كاش) أو انستاباي أو فودافون كاش")
		return
	}
	// E-payments: amount + reference + receipt, all BEFORE the order
	// is accepted — same gate as the form handler.
	var transferAmount money.Cents
	var receiptData []byte
	var receiptExt string
	if method == store.PayMethodInstaPay || method == store.PayMethodVodafoneCash {
		amountText := checkoutAmountText(req.TransferAmount)
		reference := strings.TrimSpace(req.ReferenceNumber)
		if amountText == "" || reference == "" || strings.TrimSpace(req.Receipt) == "" {
			fail("للدفع الإلكتروني أرفق صورة إيصال التحويل وأدخل مبلغ التحويل ورقم مرجع التحويل")
			return
		}
		amt, err := money.ParseMoney(amountText)
		if err != nil || amt <= 0 {
			fail("مبلغ التحويل غير صحيح")
			return
		}
		transferAmount = amt
		data, ext, err := decodeReceiptB64(req.Receipt, req.ReceiptFilename)
		if err != nil {
			fail(err.Error())
			return
		}
		receiptData, receiptExt = data, ext
		req.ReferenceNumber = reference
	}
	if len(req.Items) == 0 {
		fail("السلة فارغة — أضف منتجات أولاً")
		return
	}
	items := make([]store.OnlineOrderItem, 0, len(req.Items))
	for _, it := range req.Items {
		if it.ProductID <= 0 {
			fail("السلة تحتوي منتجاً غير صالح — أعد إضافة المنتجات")
			return
		}
		q, err := money.ParseQty(strings.TrimSpace(it.Qty.String()))
		if err != nil || q <= 0 {
			fail("كمية غير صالحة في السلة — أعد إضافة المنتجات")
			return
		}
		if q%money.OneUnit != 0 {
			fail("الكمية يجب أن تكون عدداً صحيحاً من الوحدات")
			return
		}
		items = append(items, store.OnlineOrderItem{ProductID: it.ProductID, Qty: q})
	}
	o, err := s.Store.CreatePublicOnlineOrder(r.Context(), store.PublicOnlineOrderInput{
		CustomerName: name, CustomerPhone: phone,
		DeliveryAddress: strings.TrimSpace(req.Address), DeliveryZone: zone,
		Items: items, PaymentMethod: method, Notes: strings.TrimSpace(req.Notes),
		TransferAmount: transferAmount, ReferenceNumber: strings.TrimSpace(req.ReferenceNumber),
	})
	if err != nil {
		apiErrForStore(w, r, err, http.StatusBadRequest)
		return
	}
	// E-payment receipt: stored now that the order exists. A failure
	// here must NOT lose the order — the response still succeeds, with
	// evidence_missing=true, exactly like the form's
	// evidence_missing=1 redirect.
	payStatus := o.PaymentStatus
	evidenceMissing := false
	if method == store.PayMethodInstaPay || method == store.PayMethodVodafoneCash {
		path, ferr := s.saveEvidenceBytes(receiptData, receiptExt, o.ID)
		if ferr != nil {
			LogErr(r, ferr)
			evidenceMissing = true
		} else if attached, aerr := s.Store.AttachPaymentEvidence(r.Context(), o.ID, o.GuestToken, "", path, transferAmount, strings.TrimSpace(req.ReferenceNumber)); aerr != nil {
			LogErr(r, aerr)
			// The just-stored receipt is orphaned if Attach fails —
			// remove it, mirroring the form handler.
			_ = os.Remove(path)
			evidenceMissing = true
		} else {
			payStatus = attached.PaymentStatus
		}
	}
	resp := map[string]any{
		"ok": true, "order_id": o.ID, "token": o.GuestToken,
		"payment_status": payStatus,
	}
	if evidenceMissing {
		resp["evidence_missing"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}
