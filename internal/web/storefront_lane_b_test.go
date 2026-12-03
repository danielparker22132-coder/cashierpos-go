// Package web_test — Lane B (storefront rebuild) tests: catalog query
// params, hero image, phone validation, e-payment checkout + receipt
// upload + evidence-missing retry, guest tracking, free-delivery
// preview data, policy pages, no-zone blocking.
package web_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// laneBOrderRow reads the bits of an OnlineOrders row a test needs.
func laneBOrderRow(t *testing.T, e *e2eEnv, id int64) (token, payStatus, evidenceRef, method string) {
	t.Helper()
	if err := e.store.DB.QueryRow(`SELECT GuestToken,PaymentStatus,EvidenceRef,PaymentMethod
		FROM OnlineOrders WHERE OrderID=?`, id).Scan(&token, &payStatus, &evidenceRef, &method); err != nil {
		t.Fatalf("order %d row: %v", id, err)
	}
	return token, payStatus, evidenceRef, method
}

// laneBCheckoutMultipart posts a multipart checkout form (needed for
// the receipt file) with a no-redirect client.
func laneBCheckoutMultipart(t *testing.T, e *e2eEnv, fields map[string]string, fileField, fileName string, fileBody []byte) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	if fileField != "" {
		fw, err := mw.CreateFormFile(fileField, fileName)
		if err != nil {
			t.Fatalf("create file field: %v", err)
		}
		if _, err := fw.Write(fileBody); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, e.base+"/checkout", &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := newClient(t, false).Do(req)
	if err != nil {
		t.Fatalf("POST /checkout multipart: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

// laneBUpload posts a multipart receipt upload to the public endpoint.
func laneBUpload(t *testing.T, e *e2eEnv, fields map[string]string, fileName string, fileBody []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	fw, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create file field: %v", err)
	}
	if _, err := fw.Write(fileBody); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, e.base+"/api/store/upload-payment-evidence", &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := newClient(t, true).Do(req)
	if err != nil {
		t.Fatalf("POST upload-payment-evidence: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("upload response not JSON: status %d body=%q", resp.StatusCode, truncate(string(raw), 300))
	}
	return resp.StatusCode, out
}

func TestStorefrontLaneB_HomeParams(t *testing.T) {
	e := newEnv(t, false)
	_ = storefrontSeed(t, e)
	anon := newClient(t, true)
	// search: name substring, case-insensitive.
	_, body := e.get(anon, "/?search="+url.QueryEscape("شاي"))
	if !strings.Contains(body, "شاي") || strings.Contains(body, "سكر") {
		t.Fatalf("search=شاي body wrong: %q", truncate(body, 400))
	}
	// category filter.
	_, body = e.get(anon, "/?category="+url.QueryEscape("مشروبات"))
	if !strings.Contains(body, "شاي") || strings.Contains(body, "سكر") {
		t.Fatalf("category=مشروبات body wrong: %q", truncate(body, 400))
	}
	// sort price_desc: سكر (15.00) before شاي (8.00).
	_, body = e.get(anon, "/?sort=price_desc")
	if i, j := strings.Index(body, "سكر"), strings.Index(body, "شاي"); i < 0 || j < 0 || i > j {
		t.Fatalf("sort=price_desc order wrong (sugar %d, tea %d): %q", i, j, truncate(body, 400))
	}
	// sort price_asc: شاي before سكر.
	_, body = e.get(anon, "/?sort=price_asc")
	if i, j := strings.Index(body, "شاي"), strings.Index(body, "سكر"); i < 0 || j < 0 || i > j {
		t.Fatalf("sort=price_asc order wrong (tea %d, sugar %d)", i, j)
	}
	// maxPrice=10 (EGP): only شاي (8.00) survives; سكر (15.00) drops.
	_, body = e.get(anon, "/?maxPrice=10")
	if !strings.Contains(body, "شاي") || strings.Contains(body, "سكر") {
		t.Fatalf("maxPrice=10 body wrong: %q", truncate(body, 400))
	}
	// maxPrice default (100000): both; count line shows the filtered count.
	_, body = e.get(anon, "/")
	if !strings.Contains(body, "2") || !strings.Contains(body, "منتج متاح") {
		t.Fatalf("default home lacks count line: %q", truncate(body, 400))
	}
	// inStock=1: both listed products are in stock.
	_, body = e.get(anon, "/?inStock=1")
	if !strings.Contains(body, "شاي") || !strings.Contains(body, "سكر") {
		t.Fatalf("inStock=1 body wrong: %q", truncate(body, 400))
	}
	// Unknown sort / bad maxPrice fall back to defaults, still 100000.
	code, _ := e.get(anon, "/?sort=bogus&maxPrice=abc")
	if code != http.StatusOK {
		t.Fatalf("bad params: want 200, got %d", code)
	}
}

func TestStorefrontLaneB_HeroAndImage(t *testing.T) {
	e := newEnv(t, false)
	// Lane S2 seeds 3 active admin slides on a fresh DB; this test
	// pins the lane M fallback hero, which only renders with none
	// active — clear them first.
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("clear slides: %v", err)
	}
	ids := storefrontSeed(t, e)
	clearSeedPhotos(t, e)
	anon := newClient(t, true)
	// Elprof: the hero product is a phone — the iPhone fixture carries
	// an Unsplash photo (fixture URL; the test asserts the string, it
	// never loads the image).
	if _, err := e.store.DB.Exec(`UPDATE Products SET ProductName='iPhone 15 Pro', Category='موبايلات',
		ImageURL='https://images.unsplash.com/photo-1592750475338-74b7b21085ab?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["sugar"]); err != nil {
		t.Fatalf("set image: %v", err)
	}
	_, body := e.get(anon, "/")
	// Hero: the iPhone photo rewritten to w=1200 (HTML-escaped &amp;).
	if !strings.Contains(body, "w=1200") {
		t.Fatalf("home lacks hero w=1200: %q", truncate(body, 600))
	}
	// Card image present for the iPhone; honest tile for tea (no image).
	if !strings.Contains(body, "photo-1592750475338-74b7b21085ab") {
		t.Fatalf("home lacks the product image URL: %q", truncate(body, 600))
	}
	if !strings.Contains(body, "لا توجد صورة") {
		t.Fatalf("home lacks the honest no-image tile: %q", truncate(body, 600))
	}
	// Stock line shows the exact count (D1): tea stock is 10 units.
	if !strings.Contains(body, "متوفر الآن (10 متوفرة)") {
		t.Fatalf("home lacks exact stock line: %q", truncate(body, 600))
	}
	// Hero is gated: with a category selected it is not supplied.
	_, catBody := e.get(anon, "/?category="+url.QueryEscape("مشروبات"))
	if strings.Contains(catBody, "w=1200") {
		t.Fatalf("category page must not carry the hero: %q", truncate(catBody, 400))
	}
	// Product detail page shows the image + stock line too.
	code, detail := e.get(anon, "/store/product/"+strconv.FormatInt(ids["sugar"], 10))
	if code != http.StatusOK || !strings.Contains(detail, "photo-1592750475338-74b7b21085ab") {
		t.Fatalf("detail: want 200 + image, got %d body=%q", code, truncate(detail, 300))
	}
}

func TestStorefrontLaneB_PhoneValidation(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	// +20 form is accepted and stored canonical.
	st, loc := storefrontCheckout(t, e, url.Values{
		"name": {"أحمد"}, "phone": {"+201012345678"}, "address": {"شارع"}, "zone": {"نجع حمادي"},
		"item_id": {strconv.FormatInt(ids["tea"], 10)}, "item_qty": {"2"}})
	if st != http.StatusSeeOther {
		t.Fatalf("+20 checkout: want 303, got %d (Location %q)", st, loc)
	}
	var phone string
	if err := e.store.DB.QueryRow(`SELECT CustomerPhone FROM OnlineOrders WHERE OrderID=?`,
		storefrontOrderID(t, loc)).Scan(&phone); err != nil || phone != "01012345678" {
		t.Fatalf("stored phone = %q, %v, want canonical 01012345678", phone, err)
	}
	// Bad phones are refused, no order created.
	for _, bad := range []string{"0111234567", "01912345678", "01312345678", "12345"} {
		st, _ := storefrontCheckout(t, e, url.Values{
			"name": {"أحمد"}, "phone": {bad}, "address": {"شارع"}, "zone": {"نجع حمادي"},
			"item_id": {strconv.FormatInt(ids["tea"], 10)}, "item_qty": {"2"}})
		if st != http.StatusOK {
			t.Fatalf("bad phone %q: want re-rendered form 200, got %d", bad, st)
		}
	}
	if n := storefrontOrderCount(t, e); n != 1 {
		t.Fatalf("bad phones created orders: count = %d, want 1", n)
	}
}

func TestStorefrontLaneB_EPaymentCheckout(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	ids := storefrontSeed(t, e)
	tea := strconv.FormatInt(ids["tea"], 10)
	receipt := []byte("%PDF-1.4 fake receipt")
	// E-payment without a receipt is refused (no order created).
	st, _ := laneBCheckoutMultipart(t, e, map[string]string{
		"name": "أحمد", "phone": "01012345678", "address": "شارع", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "31.00", "reference_number": "REF1",
		"item_id": tea, "item_qty": "2",
	}, "", "", nil)
	if st != http.StatusOK {
		t.Fatalf("e-payment without receipt: want 200, got %d", st)
	}
	if n := storefrontOrderCount(t, e); n != 0 {
		t.Fatalf("e-payment without receipt created %d orders, want 0", n)
	}
	// E-payment without amount/reference is refused too.
	st, _ = laneBCheckoutMultipart(t, e, map[string]string{
		"name": "أحمد", "phone": "01012345678", "address": "شارع", "zone": "نجع حمادي",
		"payment_method": "InstaPay",
		"item_id": tea, "item_qty": "2",
	}, "receipt", "receipt.pdf", receipt)
	if st != http.StatusOK {
		t.Fatalf("e-payment without amount/ref: want 200, got %d", st)
	}
	// With receipt + amount + reference: 303, file on disk, order
	// AWAITING_VERIFICATION, and the staff pending-evidence count is 1.
	st, loc := laneBCheckoutMultipart(t, e, map[string]string{
		"name": "أحمد", "phone": "01012345678", "address": "شارع", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REF1",
		"item_id": tea, "item_qty": "2",
	}, "receipt", "receipt.pdf", receipt)
	if st != http.StatusSeeOther {
		t.Fatalf("e-payment checkout: want 303, got %d (Location %q)", st, loc)
	}
	oid := storefrontOrderID(t, loc)
	token, payStatus, evidenceRef, method := laneBOrderRow(t, e, oid)
	if method != "InstaPay" || payStatus != store.PayAwaitingVerification {
		t.Fatalf("e-payment order: method=%s pay=%s, want InstaPay/AWAITING_VERIFICATION", method, payStatus)
	}
	if evidenceRef == "" {
		t.Fatalf("e-payment order has no stored evidence path")
	}
	if _, err := os.Stat(evidenceRef); err != nil {
		t.Fatalf("evidence file %q missing on disk: %v", evidenceRef, err)
	}
	if token == "" || len(token) != 32 {
		t.Fatalf("order token = %q, want 32 hex chars", token)
	}
	// Confirmation page shows the token + the receipt-received note.
	anon := newClient(t, true)
	code, body := e.get(anon, "/store/order/"+strconv.FormatInt(oid, 10)+"?phone=01012345678")
	if code != http.StatusOK || !strings.Contains(body, token) || !strings.Contains(body, "قيد المراجعة") {
		t.Fatalf("confirmation: want 200 + token + review note, got %d body=%q", code, truncate(body, 400))
	}
	// Staff pending-evidence API picks the order up.
	admin := e.adminClient()
	code, out := e.getJSON(admin, "/api/staff/orders/pending-evidence")
	if code != http.StatusOK || out["pendingEvidence"] != float64(1) {
		t.Fatalf("pending-evidence: want 1, got %d %+v", code, out)
	}
}

func TestStorefrontLaneB_EvidenceMissingRetry(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	tea := strconv.FormatInt(ids["tea"], 10)
	// Break the evidence directory: point it at a regular file, so
	// MkdirAll fails AFTER the order is created.
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	old := store.StoreEvidenceDir
	store.StoreEvidenceDir = blocker
	defer func() { store.StoreEvidenceDir = old }()
	st, loc := laneBCheckoutMultipart(t, e, map[string]string{
		"name": "أحمد", "phone": "01012345678", "address": "شارع", "zone": "نجع حمادي",
		"payment_method": "VodafoneCash", "transfer_amount": "16.00", "reference_number": "VC1",
		"item_id": tea, "item_qty": "2",
	}, "receipt", "receipt.jpg", []byte("fake jpg"))
	if st != http.StatusSeeOther {
		t.Fatalf("e-payment with broken evidence dir: want 303, got %d (Location %q)", st, loc)
	}
	if !strings.Contains(loc, "evidence_missing=1") {
		t.Fatalf("Location %q lacks evidence_missing=1", loc)
	}
	oid := storefrontOrderID(t, loc)
	token, payStatus, evidenceRef, _ := laneBOrderRow(t, e, oid)
	if payStatus != store.PayPending || evidenceRef != "" {
		t.Fatalf("evidence-missing order: pay=%s ref=%q, want PENDING + empty", payStatus, evidenceRef)
	}
	// The confirmation page shows the red panel.
	anon := newClient(t, true)
	code, body := e.get(anon, "/store/order/"+strconv.FormatInt(oid, 10)+"?phone=01012345678")
	if code != http.StatusOK || !strings.Contains(body, "لكن رفع إيصال التحويل فشل") {
		t.Fatalf("confirmation lacks red panel: got %d body=%q", code, truncate(body, 400))
	}
	// Retry via the upload endpoint (dir fixed) succeeds and flips
	// the order to AWAITING_VERIFICATION.
	store.StoreEvidenceDir = filepath.Join(dir, "evidence")
	code2, out := laneBUpload(t, e, map[string]string{
		"orderId": strconv.FormatInt(oid, 10), "paymentMethod": "VodafoneCash",
		"amount": "16.00", "referenceNumber": "VC1", "guestAccessToken": token,
	}, "receipt.jpg", []byte("fake jpg"))
	if code2 != http.StatusOK || out["ok"] != true {
		t.Fatalf("upload retry: want 200 ok, got %d %+v", code2, out)
	}
	_, payStatus, evidenceRef, _ = laneBOrderRow(t, e, oid)
	if payStatus != store.PayAwaitingVerification || evidenceRef == "" {
		t.Fatalf("after retry: pay=%s ref=%q, want AWAITING_VERIFICATION + path", payStatus, evidenceRef)
	}
	if _, err := os.Stat(evidenceRef); err != nil {
		t.Fatalf("retried evidence file missing: %v", err)
	}
	// Wrong token on the upload endpoint is refused.
	code2, out = laneBUpload(t, e, map[string]string{
		"orderId": strconv.FormatInt(oid, 10), "paymentMethod": "VodafoneCash",
		"amount": "16.00", "referenceNumber": "VC1", "guestAccessToken": "00000000000000000000000000000000",
	}, "receipt.jpg", []byte("fake jpg"))
	if code2 == http.StatusOK || out["ok"] == true {
		t.Fatalf("wrong-token upload: want refusal, got %d %+v", code2, out)
	}
}

func TestStorefrontLaneB_Tracking(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	// Checkout WITH a note, so the tracking note round-trips.
	st, loc := storefrontCheckout(t, e, url.Values{
		"name": {"أحمد"}, "phone": {"01012345678"}, "address": {"شارع"}, "zone": {"نجع حمادي"},
		"notes": {"اتصل قبل الوصول"},
		"item_id": {strconv.FormatInt(ids["tea"], 10), strconv.FormatInt(ids["sugar"], 10)},
		"item_qty": {"2", "1"}})
	if st != http.StatusSeeOther {
		t.Fatalf("checkout: want 303, got %d", st)
	}
	oid := storefrontOrderID(t, loc)
	token, _, _, _ := laneBOrderRow(t, e, oid)
	anon := newClient(t, true)
	// Token lookup round-trips; status is the D10 live label.
	code, out := e.getJSON(anon, "/api/store/track?order_id="+strconv.FormatInt(oid, 10)+"&token="+token)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("token track: want 200 ok, got %d %+v", code, out)
	}
	ord := out["order"].(map[string]any)
	if ord["status"] != "CREATED" || ord["status_ar"] != "تم الإنشاء" {
		t.Fatalf("track status = %+v, want CREATED/تم الإنشاء", ord)
	}
	if ord["total"] != float64(3100) || ord["delivery_fee"] != float64(0) {
		t.Fatalf("track totals = %+v, want 3100/0", ord)
	}
	if ord["note"] != "اتصل قبل الوصول" {
		t.Fatalf("track note = %q, want the order note", ord["note"])
	}
	if ord["cancel_reason"] != "" || ord["return_reason"] != "" {
		t.Fatalf("track reasons = %q/%q, want empty (Go stores none)", ord["cancel_reason"], ord["return_reason"])
	}
	// Wrong token → 404 with the token error.
	code, out = e.getJSON(anon, "/api/store/track?order_id="+strconv.FormatInt(oid, 10)+"&token=00000000000000000000000000000000")
	if code != http.StatusNotFound {
		t.Fatalf("wrong token: want 404, got %d %+v", code, out)
	}
	// Phone lookup round-trips, including the +20 form.
	code, out = e.getJSON(anon, "/api/store/track-by-phone?order_id="+strconv.FormatInt(oid, 10)+"&phone=01012345678")
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("phone track: want 200 ok, got %d %+v", code, out)
	}
	code, out = e.getJSON(anon, "/api/store/track-by-phone?order_id="+strconv.FormatInt(oid, 10)+"&phone=%2B201012345678")
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("+20 phone track: want 200 ok, got %d %+v", code, out)
	}
	// Wrong phone → 404; bad phone → 400.
	code, _ = e.getJSON(anon, "/api/store/track-by-phone?order_id="+strconv.FormatInt(oid, 10)+"&phone=01099999999")
	if code != http.StatusNotFound {
		t.Fatalf("wrong phone: want 404, got %d", code)
	}
	code, _ = e.getJSON(anon, "/api/store/track-by-phone?order_id="+strconv.FormatInt(oid, 10)+"&phone=123")
	if code != http.StatusBadRequest {
		t.Fatalf("bad phone: want 400, got %d", code)
	}
}

func TestStorefrontLaneB_FreeDeliveryPreview(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	tea := strconv.FormatInt(ids["tea"], 10)
	preview := func(body string) map[string]any {
		t.Helper()
		resp, err := newClient(t, true).Post(e.base+"/api/store/cart-preview", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST cart-preview: %v", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("preview decode: %v body=%q", err, truncate(string(raw), 300))
		}
		if resp.StatusCode != http.StatusOK || out["ok"] != true {
			t.Fatalf("preview: want 200 ok, got %d %+v", resp.StatusCode, out)
		}
		return out
	}
	// Below 200 EGP on قنا (fee 1500): fee stays, remaining 16900.
	out := preview(`{"items":[{"product_id":` + tea + `,"qty":2},{"product_id":` + strconv.FormatInt(ids["sugar"], 10) + `,"qty":1}],"zone":"قنا"}`)
	if out["zone_fee"] != float64(1500) || out["grand_total"] != float64(4600) {
		t.Fatalf("below threshold preview: fee=%v grand=%v, want 1500/4600", out["zone_fee"], out["grand_total"])
	}
	if out["free_delivery_threshold"] != float64(20000) || out["free_delivery_remaining"] != float64(16900) || out["free_delivery_eligible"] != false {
		t.Fatalf("below threshold progress: %+v", out)
	}
	if out["zone_fee_original"] != float64(1500) {
		t.Fatalf("zone_fee_original = %v, want 1500", out["zone_fee_original"])
	}
	// At 200 EGP (10 x tea 800 + 8 x sugar 1500 = 20000 — both within
	// their 10-unit stock): fee waived, grand = 20000.
	out = preview(`{"items":[{"product_id":` + tea + `,"qty":10},{"product_id":` + strconv.FormatInt(ids["sugar"], 10) + `,"qty":8}],"zone":"قنا"}`)
	if out["zone_fee"] != float64(0) || out["grand_total"] != float64(20000) {
		t.Fatalf("at threshold preview: fee=%v grand=%v, want 0/20000", out["zone_fee"], out["grand_total"])
	}
	if out["free_delivery_eligible"] != true || out["free_delivery_remaining"] != float64(0) {
		t.Fatalf("at threshold progress: %+v", out)
	}
	// Checkout charges the same: preview total == charged total.
	st, loc := storefrontCheckout(t, e, url.Values{
		"name": {"أحمد"}, "phone": {"01012345678"}, "address": {"شارع"}, "zone": {"قنا"},
		"item_id": {tea, strconv.FormatInt(ids["sugar"], 10)}, "item_qty": {"10", "8"}})
	if st != http.StatusSeeOther {
		t.Fatalf("free-delivery checkout: want 303, got %d", st)
	}
	if got := storefrontOrderTotal(t, e, storefrontOrderID(t, loc)); got != 20000 {
		t.Fatalf("free-delivery charged %d, want 20000", got)
	}
	// Below-min preview is refused (min 5 on tea here).
	if _, err := e.store.DB.Exec(`UPDATE Products SET MinQuantity=5000 WHERE ProductID=?`, ids["tea"]); err != nil {
		t.Fatalf("set min qty: %v", err)
	}
	code, body := storefrontPreviewRaw(t, e, `{"items":[{"product_id":`+tea+`,"qty":2}],"zone":"نجع حمادي"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "الحد الأدنى") {
		t.Fatalf("below-min preview: want 400 + الحد الأدنى, got %d body=%q", code, truncate(body, 300))
	}
}

func TestStorefrontLaneB_PolicyPages(t *testing.T) {
	e := newEnv(t, false)
	_ = storefrontSeed(t, e)
	anon := newClient(t, true)
	for _, path := range []string{"/returns.html", "/privacy.html", "/terms.html", "/delivery.html"} {
		code, body := e.get(anon, path)
		if code != http.StatusOK {
			t.Fatalf("GET %s: want 200, got %d", path, code)
		}
		_ = body
	}
	// Delivery page renders the live zone table (seed zones).
	_, body := e.get(anon, "/delivery.html")
	if !strings.Contains(body, "نجع حمادي") || !strings.Contains(body, "قنا") {
		t.Fatalf("delivery page lacks live zones: %q", truncate(body, 400))
	}
	if !strings.Contains(body, "مجاني") {
		t.Fatalf("delivery page lacks the free fee-0 zone: %q", truncate(body, 400))
	}
}

func TestStorefrontLaneB_NoZoneBlockedHTTP(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	if err := e.store.SetSetting("delivery_zones", `[]`); err != nil {
		t.Fatalf("clear zones: %v", err)
	}
	anon := newClient(t, true)
	_, body := e.get(anon, "/checkout")
	if !strings.Contains(body, "لم يفعّل المدير أي منطقة توصيل بعد") {
		t.Fatalf("checkout with no zones lacks the reference wording: %q", truncate(body, 400))
	}
	st, _ := storefrontCheckout(t, e, storefrontCheckoutCart(ids["tea"], ids["sugar"]))
	if st != http.StatusOK {
		t.Fatalf("no-zone checkout: want re-rendered form 200, got %d", st)
	}
	if n := storefrontOrderCount(t, e); n != 0 {
		t.Fatalf("no-zone checkout created %d orders, want 0", n)
	}
}
