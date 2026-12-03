// Package web_test — G1 (Elprof APK): public JSON storefront API +
// customer JSON API.
//
// Drives the real HTTP server (httptest) against a fresh DB per test,
// like storefront_test.go / m6_customer_test.go. The seeded DB already
// carries the 13-product seed catalog, the نجع حمادي fee-0 zone, the
// "Elprof Store" profile and the 3 seeded home slides — tests that
// need an exact catalog also call storefrontSeed (which ADDS its 6
// rows on top of the seed catalog).
package web_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"cashierpos-go/internal/store"
)

// g1CustomerLogin logs a customer in via the HTML form login and
// returns a following client carrying the customer cookie.
func g1CustomerLogin(t *testing.T, e *e2eEnv, phone, password string) *http.Client {
	t.Helper()
	c := newClient(t, false)
	st, loc, _ := e.postFormLoc(c, "/customer/login", url.Values{
		"phone": {phone}, "password": {password},
	})
	if st != http.StatusSeeOther || loc != "/customer/account" {
		t.Fatalf("customer login %s: want 303 /customer/account, got %d loc %q", phone, st, loc)
	}
	return newClientFollow(t, c)
}

// g1Register registers a customer via the JSON API and returns the
// token + customer object.
func g1Register(t *testing.T, e *e2eEnv, phone, password string) (string, map[string]any) {
	t.Helper()
	guest := newClient(t, true)
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "عميل اختبار", "phone": phone, "password": password,
	})
	if code != http.StatusCreated || body["ok"] != true {
		t.Fatalf("register %s: want 201 ok=true, got %d body=%v", phone, code, body)
	}
	token, _ := body["token"].(string)
	if len(token) != 64 {
		t.Fatalf("register %s: token len = %d, want 64", phone, len(token))
	}
	cust, _ := body["customer"].(map[string]any)
	return token, cust
}

// g1BearerGet GETs a path with only an Authorization: Bearer header
// (no cookies) — the L0 rule says this must NOT authenticate a
// customer endpoint.
func g1BearerGet(t *testing.T, e *e2eEnv, path, token string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.base+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("GET %s: body is not JSON: %v", path, err)
	}
	return resp.StatusCode, out
}

func g1Products(t *testing.T, body map[string]any) []any {
	t.Helper()
	prods, _ := body["products"].([]any)
	return prods
}

func TestG1StoreProducts(t *testing.T) {
	e := newEnv(t, false)
	storefrontSeed(t, e)
	guest := newClient(t, true)

	// Full catalog: 13 seeded + tea/sugar/rice (milk expired, cheese
	// weighted, coffee inactive are all hidden).
	code, body := e.getJSON(guest, "/api/store/products")
	expectOK(t, "GET /api/store/products", code, body)
	if total, _ := body["total"].(float64); total != 16 {
		t.Fatalf("catalog total = %v, want 16 (13 seed + tea/sugar/rice)", total)
	}
	// No cost/supplier leak anywhere in the payload.
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "مورد سري") {
		t.Fatalf("catalog JSON leaks the supplier")
	}
	// Stock-0 rice is listed (unbuyable, not hidden).
	found := map[string]bool{}
	for _, p := range g1Products(t, body) {
		m, _ := p.(map[string]any)
		found[m["name"].(string)] = true
		if m["name"] == "أرز" {
			if m["available"].(float64) != 0 {
				t.Fatalf("rice available = %v, want 0", m["available"])
			}
		}
		if m["name"] == "شاي" {
			if m["price"].(float64) != 800 || m["original"].(float64) != 800 {
				t.Fatalf("tea price/original = %v/%v, want 800/800", m["price"], m["original"])
			}
			// storefrontSeed rows carry no barcode — the field is
			// present but empty (seed catalog rows do have one).
			if m["barcode"] != "" {
				t.Fatalf("tea barcode = %v, want empty (fixture row)", m["barcode"])
			}
		}
		if m["name"] == "iPhone 15 Pro" && m["barcode"] != "6220000010001" {
			t.Fatalf("iPhone barcode = %v, want 6220000010001", m["barcode"])
		}
	}
	for _, hidden := range []string{"لبن", "جبنة", "قهوة"} {
		if found[hidden] {
			t.Fatalf("catalog must hide %s", hidden)
		}
	}
	// Search + category + sort + maxPrice, same rules as the home page.
	code, body = e.getJSON(guest, "/api/store/products?search=شاي")
	expectOK(t, "products?search", code, body)
	if total, _ := body["total"].(float64); total != 1 {
		t.Fatalf("search=شاي total = %v, want 1", total)
	}
	code, body = e.getJSON(guest, "/api/store/products?category=مشروبات")
	expectOK(t, "products?category", code, body)
	if total, _ := body["total"].(float64); total != 1 {
		t.Fatalf("category=مشروبات total = %v, want 1 (coffee inactive)", total)
	}
	code, body = e.getJSON(guest, "/api/store/products?category="+url.QueryEscape("مواد غذائية"))
	expectOK(t, "products?category=food", code, body)
	if total, _ := body["total"].(float64); total != 2 {
		t.Fatalf("category=مواد غذائية total = %v, want 2 (sugar+rice)", total)
	}
	code, body = e.getJSON(guest, "/api/store/products?sort=price_desc")
	expectOK(t, "products?sort", code, body)
	first := g1Products(t, body)[0].(map[string]any)
	if first["name"] != "iPhone 15 Pro" || first["price"].(float64) != 6500000 {
		t.Fatalf("price_desc first = %v %v, want iPhone 15 Pro 6500000", first["name"], first["price"])
	}
	code, body = e.getJSON(guest, "/api/store/products?maxPrice=10")
	expectOK(t, "products?maxPrice", code, body)
	if total, _ := body["total"].(float64); total != 1 {
		t.Fatalf("maxPrice=10 total = %v, want 1 (tea only)", total)
	}
	// Unknown sort falls back to the default instead of erroring.
	code, body = e.getJSON(guest, "/api/store/products?sort=bogus")
	expectOK(t, "products?sort=bogus", code, body)
}

func TestG1StoreProductDetail(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	guest := newClient(t, true)

	code, body := e.getJSON(guest, "/api/store/products/"+strconv.FormatInt(ids["tea"], 10))
	expectOK(t, "GET product tea", code, body)
	prod, _ := body["product"].(map[string]any)
	if prod["name"] != "شاي" || prod["id"].(float64) != float64(ids["tea"]) {
		t.Fatalf("product detail = %v", body["product"])
	}
	for _, bad := range []int64{ids["milk"], ids["cheese"], ids["coffee"], 999999} {
		code, body = e.getJSON(guest, "/api/store/products/"+strconv.FormatInt(bad, 10))
		if code != http.StatusNotFound || body["ok"] != false {
			t.Fatalf("GET product %d: want 404 ok=false, got %d %v", bad, code, body)
		}
	}
	// Non-numeric id is the same generic 404.
	code, body = e.getJSON(guest, "/api/store/products/abc")
	if code != http.StatusNotFound || body["ok"] != false {
		t.Fatalf("GET product abc: want 404 ok=false, got %d %v", code, body)
	}
}

func TestG1StoreCategoriesZonesInfo(t *testing.T) {
	e := newEnv(t, false)
	storefrontSeed(t, e)
	guest := newClient(t, true)

	code, body := e.getJSON(guest, "/api/store/categories")
	expectOK(t, "GET categories", code, body)
	cats, _ := body["categories"].([]any)
	if len(cats) != 7 {
		t.Fatalf("categories = %v, want 7 (5 seed + مشروبات + مواد غذائية)", cats)
	}
	// Sorted.
	for i := 1; i < len(cats); i++ {
		if cats[i-1].(string) > cats[i].(string) {
			t.Fatalf("categories not sorted: %v", cats)
		}
	}

	code, body = e.getJSON(guest, "/api/store/zones")
	expectOK(t, "GET zones", code, body)
	zones, _ := body["zones"].([]any)
	// storefrontSeed sets the zones fixture: نجع حمادي fee 0 + قنا.
	if len(zones) != 2 {
		t.Fatalf("zones = %v, want the 2 fixture zones", zones)
	}
	byName := map[string]map[string]any{}
	for _, z := range zones {
		zm, _ := z.(map[string]any)
		byName[zm["name"].(string)] = zm
	}
	if byName["نجع حمادي"]["fee"].(float64) != 0 || byName["نجع حمادي"]["active"] != true {
		t.Fatalf("نجع حمادي zone = %v, want fee 0 active", byName["نجع حمادي"])
	}
	if byName["قنا"]["fee"].(float64) != 1500 || byName["قنا"]["active"] != true {
		t.Fatalf("قنا zone = %v, want fee 1500 active", byName["قنا"])
	}

	code, body = e.getJSON(guest, "/api/store/info")
	expectOK(t, "GET info", code, body)
	info, _ := body["store"].(map[string]any)
	if info["name"] != "Elprof Store" || info["address"] != "نجع حمادي" {
		t.Fatalf("store info = %v", info)
	}
	// Unset contact fields are empty, never invented.
	for _, k := range []string{"phone", "hotline", "email", "whatsapp"} {
		if info[k] != "" {
			t.Fatalf("store info %s = %q, want empty on a fresh DB", k, info[k])
		}
	}
}

func TestG1StoreOffers(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)

	// No offers on a fresh DB.
	code, body := e.getJSON(guest, "/api/store/offers")
	expectOK(t, "GET offers (empty)", code, body)
	if offers, _ := body["offers"].([]any); len(offers) != 0 {
		t.Fatalf("offers = %v, want empty", offers)
	}

	// One live product_pct offer (no targets needed for the listing).
	now := time.Now()
	start := now.AddDate(0, 0, -1).Format("2006-01-02 15:04:05")
	end := now.AddDate(0, 0, 1).Format("2006-01-02 15:04:05")
	if _, err := e.store.DB.Exec(`INSERT INTO Offers(Name,Type,Value,Threshold,FreeQty,StartAt,EndAt,IsActive,CreatedBy,CreatedAt)
		VALUES('خصم 10%','product_pct','10','0','0',?,?,1,'admin',?)`, start, end, store.Now()); err != nil {
		t.Fatalf("seed offer: %v", err)
	}
	// An expired offer must NOT appear.
	if _, err := e.store.DB.Exec(`INSERT INTO Offers(Name,Type,Value,Threshold,FreeQty,StartAt,EndAt,IsActive,CreatedBy,CreatedAt)
		VALUES('منتهي','product_pct','10','0','0','2020-01-01 00:00:00','2020-01-02 00:00:00',1,'admin',?)`, store.Now()); err != nil {
		t.Fatalf("seed expired offer: %v", err)
	}
	code, body = e.getJSON(guest, "/api/store/offers")
	expectOK(t, "GET offers (one live)", code, body)
	offers, _ := body["offers"].([]any)
	if len(offers) != 1 {
		t.Fatalf("offers = %v, want exactly the 1 live offer", offers)
	}
	o := offers[0].(map[string]any)
	if o["name"] != "خصم 10%" || o["status"] != "نشط" || o["type"] != "product_pct" {
		t.Fatalf("offer = %v", o)
	}

	// The staff gate on GET /api/offers is UNCHANGED: anonymous → 401.
	code, body = e.getJSON(guest, "/api/offers")
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("GET /api/offers anon: want 401 ok=false, got %d %v", code, body)
	}
}

func TestG1StoreHome(t *testing.T) {
	e := newEnv(t, false)
	storefrontSeed(t, e)
	guest := newClient(t, true)

	code, body := e.getJSON(guest, "/api/store/home")
	expectOK(t, "GET /api/store/home", code, body)
	if body["store"] == nil {
		t.Fatalf("home lacks store block")
	}
	// Seeded admin slides win.
	slides, _ := body["slides"].([]any)
	if body["slides_source"] != "admin" || len(slides) != 3 {
		t.Fatalf("slides = %v source %v, want 3 admin slides", slides, body["slides_source"])
	}
	if body["hero_image_url"] == "" {
		t.Fatalf("hero_image_url empty")
	}
	// No sales yet → fallback flag false, newest in-stock first (cap 8).
	if body["bestsellers_ranked"] != false {
		t.Fatalf("bestsellers_ranked = %v, want false on a fresh DB", body["bestsellers_ranked"])
	}
	best, _ := body["bestsellers"].([]any)
	if len(best) != 8 {
		t.Fatalf("bestsellers = %d items, want 8", len(best))
	}
	if best[0].(map[string]any)["name"] != "سكر" {
		t.Fatalf("first bestseller = %v, want سكر (newest in-stock)", best[0].(map[string]any)["name"])
	}
	// Category sections, IQ order, cap 8, each non-empty.
	sections, _ := body["sections"].([]any)
	if len(sections) == 0 {
		t.Fatalf("home sections empty")
	}
	for _, s := range sections {
		sec, _ := s.(map[string]any)
		prods, _ := sec["products"].([]any)
		if len(prods) == 0 || len(prods) > 8 {
			t.Fatalf("section %q has %d products", sec["title"], len(prods))
		}
		if sec["all_href"] == "" {
			t.Fatalf("section %q lacks all_href", sec["title"])
		}
	}
	if body["has_offers"] != false {
		t.Fatalf("has_offers = %v, want false with no offers", body["has_offers"])
	}
	faq, _ := body["faq"].([]any)
	if len(faq) == 0 {
		t.Fatalf("home FAQ empty — the seeded FAQ should render")
	}
	trust, _ := body["trust_bar"].([]any)
	if len(trust) != 3 {
		t.Fatalf("trust_bar = %v, want the 3 fixed cells (no hotline on fresh DB)", trust)
	}
}

func TestG1StoreCheckoutCash(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	guest := newClient(t, true)

	code, body := e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "شارع الجمهورية 1", "zone": "نجع حمادي",
		"payment_method": "Cash",
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 2}},
	})
	expectOK(t, "POST checkout cash", code, body)
	orderID, _ := body["order_id"].(float64)
	if orderID <= 0 {
		t.Fatalf("checkout order_id = %v", body["order_id"])
	}
	token, _ := body["token"].(string)
	if len(token) != 32 {
		t.Fatalf("checkout token len = %d, want 32 (guest token)", len(token))
	}
	if body["payment_status"] != "PENDING" {
		t.Fatalf("checkout payment_status = %v, want PENDING", body["payment_status"])
	}
	// The returned guest token tracks the order, like the web flow.
	code, body = e.getJSON(guest, "/api/store/track?order_id="+strconv.FormatFloat(orderID, 'f', -1, 64)+"&token="+token)
	expectOK(t, "track with checkout token", code, body)
	ord, _ := body["order"].(map[string]any)
	if ord["total"].(float64) != 1600 {
		t.Fatalf("tracked total = %v, want 1600 (2 x 800 + fee 0)", ord["total"])
	}

	// Validation mirrors the form handler.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "123", "address": "x", "zone": "نجع حمادي",
		"payment_method": "Cash", "items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("bad phone checkout: want 400 ok=false, got %d %v", code, body)
	}
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "نجع حمادي",
		"payment_method": "Cash", "items": []map[string]any{{"product_id": ids["tea"], "qty": 1.5}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("fractional qty checkout: want 400 ok=false, got %d %v", code, body)
	}
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "منطقة وهمية",
		"payment_method": "Cash", "items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("bad zone checkout: want 400 ok=false, got %d %v", code, body)
	}
	// Stock-0 rice is unbuyable.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "نجع حمادي",
		"payment_method": "Cash", "items": []map[string]any{{"product_id": ids["rice"], "qty": 1}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("OOS checkout: want 400 ok=false, got %d %v", code, body)
	}
}

func TestG1StoreCheckoutEPayment(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	guest := newClient(t, true)
	receipt := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("fake-png-bytes"))

	// E-payment without receipt is refused BEFORE any order is created.
	code, body := e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REF1",
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 2}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("e-payment without receipt: want 400 ok=false, got %d %v", code, body)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM OnlineOrders`); n != 0 {
		t.Fatalf("orders after refused checkout = %d, want 0", n)
	}
	// E-payment without amount is refused too.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "نجع حمادي",
		"payment_method": "VodafoneCash", "reference_number": "REF1", "receipt": receipt,
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 2}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("e-payment without amount: want 400 ok=false, got %d %v", code, body)
	}
	// Full e-payment: order lands AWAITING_VERIFICATION.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REF1",
		"receipt": receipt,
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 2}},
	})
	expectOK(t, "POST checkout e-payment", code, body)
	if body["payment_status"] != "AWAITING_VERIFICATION" {
		t.Fatalf("e-payment status = %v, want AWAITING_VERIFICATION", body["payment_status"])
	}
	if _, ok := body["evidence_missing"]; ok {
		t.Fatalf("evidence_missing present on a successful receipt store: %v", body)
	}
	// Bare base64 + filename hint works too.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01022222222", "address": "x", "zone": "نجع حمادي",
		"payment_method": "VodafoneCash", "transfer_amount": 16, "reference_number": "REF2",
		"receipt": base64.StdEncoding.EncodeToString([]byte("fake-pdf-bytes")),
		"receipt_filename": "receipt.pdf",
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	expectOK(t, "POST checkout e-payment (bare base64)", code, body)
	if body["payment_status"] != "AWAITING_VERIFICATION" {
		t.Fatalf("bare-base64 e-payment status = %v", body["payment_status"])
	}
}

func TestG1StoreCheckoutEPaymentJpgReceipt(t *testing.T) {
	// R1 M2: data:image/jpg (and non-lowercase mime) receipts are JPGs
	// and must be accepted; webp must still be rejected.
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	guest := newClient(t, true)
	jpg := "data:image/jpg;base64," + base64.StdEncoding.EncodeToString([]byte("fake-jpg-bytes"))
	code, body := e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01011111111", "address": "x", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REFJPG",
		"receipt": jpg,
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	expectOK(t, "POST checkout e-payment (image/jpg receipt)", code, body)
	if body["payment_status"] != "AWAITING_VERIFICATION" {
		t.Fatalf("image/jpg e-payment status = %v, want AWAITING_VERIFICATION", body["payment_status"])
	}
	upper := "data:IMAGE/JPEG;base64," + base64.StdEncoding.EncodeToString([]byte("fake-jpg-bytes"))
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01022222222", "address": "x", "zone": "نجع حمادي",
		"payment_method": "VodafoneCash", "transfer_amount": "16.00", "reference_number": "REFUP",
		"receipt": upper,
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	expectOK(t, "POST checkout e-payment (IMAGE/JPEG receipt)", code, body)
	// R2 F3: uppercase DATA: scheme prefix must be accepted too.
	upperScheme := "DATA:IMAGE/JPEG;base64," + base64.StdEncoding.EncodeToString([]byte("fake-jpg-bytes"))
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01044444444", "address": "x", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REFUPSCHEME",
		"receipt": upperScheme,
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	expectOK(t, "POST checkout e-payment (DATA:IMAGE/JPEG receipt)", code, body)
	if body["payment_status"] != "AWAITING_VERIFICATION" {
		t.Fatalf("DATA:IMAGE/JPEG e-payment status = %v, want AWAITING_VERIFICATION", body["payment_status"])
	}
	webp := "data:image/webp;base64," + base64.StdEncoding.EncodeToString([]byte("fake-webp-bytes"))
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01033333333", "address": "x", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REFWEBP",
		"receipt": webp,
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("webp receipt: want 400 ok=false, got %d %v", code, body)
	}
}

func TestG1CustomerRegister(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)

	// Bad phone → 400, short password → 400.
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "x", "phone": "123", "password": "Secret123",
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("bad phone register: want 400, got %d %v", code, body)
	}
	code, body = e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "x", "phone": "01033333333", "password": "12345",
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("short password register: want 400, got %d %v", code, body)
	}
	// Happy path: 201, token, customerId 0 (no Customers debt-row —
	// exactly like a staff-created account).
	token, cust := g1Register(t, e, "01033333333", "Secret123")
	if cust["customerId"] != float64(0) {
		t.Fatalf("registered customerId = %v, want 0 (unlinked, like staff-created)", cust["customerId"])
	}
	if cust["phone"] != "01033333333" || cust["fullName"] != "عميل اختبار" {
		t.Fatalf("registered customer = %v", cust)
	}
	// The new account logs in through the website login path, and the
	// phone form (+20) normalises to the same account.
	code, body = e.postJSON(guest, "/api/customer/login", map[string]any{
		"phone": "+201033333333", "password": "Secret123",
	})
	expectOK(t, "login after register", code, body)
	if body["token"] == token {
		t.Fatalf("second login must mint a fresh token")
	}
	// Duplicate phone → 409.
	code, body = e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "y", "phone": "+201033333333", "password": "Other123",
	})
	if code != http.StatusConflict || body["ok"] != false {
		t.Fatalf("duplicate register: want 409 ok=false, got %d %v", code, body)
	}
	// Bearer alone must NOT authenticate customer endpoints (L0 rule).
	code, body = g1BearerGet(t, e, "/api/customer/orders", token)
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("Bearer customer token: want 401 ok=false, got %d %v", code, body)
	}
}

// TestG1CustomerRegisterInactiveReactivates — R1 M1: a phone held only
// by an INACTIVE user does not block signup. Re-registering the same
// phone reactivates the dormant row (same UserID, new password) and
// returns 201; the new password logs in, the old one does not; an
// ACTIVE duplicate still returns 409.
func TestG1CustomerRegisterInactiveReactivates(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)
	phone := "01055555555"
	_, _ = g1Register(t, e, phone, "Secret123")
	idBefore := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, phone)
	if _, err := e.store.DB.Exec(`UPDATE Users SET IsActive=0 WHERE UserName=?`, phone); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "عميل معاد تفعيله", "phone": phone, "password": "NewPass123",
	})
	if code != http.StatusCreated || body["ok"] != true {
		t.Fatalf("re-register inactive phone: want 201 ok=true, got %d %v", code, body)
	}
	idAfter := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, phone)
	if idAfter != idBefore {
		t.Fatalf("reactivated UserID = %d, want %d (same dormant row)", idAfter, idBefore)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM Users WHERE UserName=?`, phone); n != 1 {
		t.Fatalf("Users rows for phone = %d, want 1", n)
	}
	// New password logs in; old password no longer works.
	code, body = e.postJSON(guest, "/api/customer/login", map[string]any{
		"phone": phone, "password": "NewPass123",
	})
	expectOK(t, "login after reactivation (new password)", code, body)
	code, body = e.postJSON(guest, "/api/customer/login", map[string]any{
		"phone": phone, "password": "Secret123",
	})
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("login with old password: want 401 ok=false, got %d %v", code, body)
	}
	// Active duplicate still 409.
	code, body = e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "y", "phone": phone, "password": "Other123",
	})
	if code != http.StatusConflict || body["ok"] != false {
		t.Fatalf("duplicate active register: want 409 ok=false, got %d %v", code, body)
	}
}

// TestG1CustomerRegisterInactiveStaffNotConverted — R2 F1: an INACTIVE
// staff row whose username is a phone must NOT be converted by the
// public register endpoint. Registering that phone answers 409 (the
// same error as the active-taken path, no leak that the row is staff),
// and the row is untouched: Role still staff, password hash unchanged,
// still inactive, still exactly one row.
func TestG1CustomerRegisterInactiveStaffNotConverted(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)
	phone := "01066666666"
	oldHash := sha256Hex("OldPass123")
	if _, err := e.store.DB.Exec(`INSERT INTO Users(UserName,Password,FullName,Role,Phone,CustomerID,IsActive,MustChangePassword,CreatedDate)
		VALUES(?,?,'Staff Dormant','cashier',?,NULL,0,0,?)`, phone, oldHash, phone, store.Today()); err != nil {
		t.Fatalf("seed inactive staff %s: %v", phone, err)
	}
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "Hijacked", "phone": phone, "password": "NewPass123",
	})
	if code != http.StatusConflict || body["ok"] != false {
		t.Fatalf("register inactive staff phone: want 409 ok=false, got %d %v", code, body)
	}
	if body["error"] != "رقم الهاتف مستخدم بالفعل" {
		t.Fatalf("register inactive staff phone: error = %v, want the generic taken message", body["error"])
	}
	var role, pw string
	var active int
	if err := e.store.DB.QueryRow(`SELECT Role, Password, IsActive FROM Users WHERE UserName=?`, phone).Scan(&role, &pw, &active); err != nil {
		t.Fatalf("read staff row after register: %v", err)
	}
	if role != "cashier" || pw != oldHash || active != 0 {
		t.Fatalf("staff row changed: role=%q password-changed=%v active=%d, want cashier/unchanged/0", role, pw != oldHash, active)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM Users WHERE UserName=?`, phone); n != 1 {
		t.Fatalf("Users rows for phone = %d, want 1", n)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM CustomerSessions WHERE UserName=?`, phone); n != 0 {
		t.Fatalf("customer sessions for staff phone = %d, want 0 (no session minted)", n)
	}
}

// TestG1CustomerRegisterInactiveLinkedPreservesCustomerID — R2 F2: a
// deactivated customer WITH a linked Customers debt-row keeps the link
// across reactivation. Re-registering returns 201, the response
// customerId is the preserved link (not 0), and the DB row still
// carries it; the new password logs in.
func TestG1CustomerRegisterInactiveLinkedPreservesCustomerID(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)
	phone := "01055555554"
	_, _ = g1Register(t, e, phone, "Secret123")
	idBefore := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, phone)
	res, err := e.store.DB.Exec(`INSERT INTO Customers(CustomerName,Phone,Address,Balance,CreditLimit,IsActive,CreatedDate)
		VALUES('عميل مديون',?,'',0,0,1,?)`, phone, store.Today())
	if err != nil {
		t.Fatalf("seed Customers row: %v", err)
	}
	linkedID, _ := res.LastInsertId()
	if _, err := e.store.DB.Exec(`UPDATE Users SET CustomerID=?, IsActive=0 WHERE UserID=?`, linkedID, idBefore); err != nil {
		t.Fatalf("link + deactivate: %v", err)
	}
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "عميل معاد تفعيله", "phone": phone, "password": "NewPass123",
	})
	if code != http.StatusCreated || body["ok"] != true {
		t.Fatalf("re-register linked inactive phone: want 201 ok=true, got %d %v", code, body)
	}
	cust, _ := body["customer"].(map[string]any)
	if cust["customerId"] != float64(linkedID) {
		t.Fatalf("re-registered customerId = %v, want %d (preserved link)", cust["customerId"], linkedID)
	}
	idAfter := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, phone)
	if idAfter != idBefore {
		t.Fatalf("reactivated UserID = %d, want %d (same dormant row)", idAfter, idBefore)
	}
	// CustomerID is non-NULL in the DB (queryInt would mask NULL as 0
	// via Scan into int64 only on success — read it as a string instead).
	var custIDStr string
	if err := e.store.DB.QueryRow(`SELECT COALESCE(CustomerID,'') FROM Users WHERE UserID=?`, idBefore).Scan(&custIDStr); err != nil {
		t.Fatalf("read CustomerID after reactivation: %v", err)
	}
	if custIDStr != strconv.FormatInt(linkedID, 10) {
		t.Fatalf("DB CustomerID after reactivation = %q, want %d", custIDStr, linkedID)
	}
	code, body = e.postJSON(guest, "/api/customer/login", map[string]any{
		"phone": phone, "password": "NewPass123",
	})
	expectOK(t, "login after linked reactivation (new password)", code, body)
}

// TestG1CustomerRegisterInactiveStaffIsActive2NotConverted — R3 L1: the
// F1 role gate must fire for ANY non-1 IsActive value, not just 0. A
// staff row with IsActive=2 (reachable only by direct DB manipulation —
// no app writer produces it, the schema has no CHECK) must still 409
// with the row untouched. An IsActive=2 CUSTOMER row still reactivates
// to 201 (the role check, not the active value, is what saves it).
func TestG1CustomerRegisterInactiveStaffIsActive2NotConverted(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)

	// Staff row with IsActive=2 → 409, row untouched.
	staffPhone := "01066666667"
	oldHash := sha256Hex("OldPass123")
	if _, err := e.store.DB.Exec(`INSERT INTO Users(UserName,Password,FullName,Role,Phone,CustomerID,IsActive,MustChangePassword,CreatedDate)
		VALUES(?,?,'Staff Dormant 2','cashier',?,NULL,2,0,?)`, staffPhone, oldHash, staffPhone, store.Today()); err != nil {
		t.Fatalf("seed IsActive=2 staff %s: %v", staffPhone, err)
	}
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "Hijacked2", "phone": staffPhone, "password": "NewPass123",
	})
	if code != http.StatusConflict || body["ok"] != false {
		t.Fatalf("register IsActive=2 staff phone: want 409 ok=false, got %d %v", code, body)
	}
	if body["error"] != "رقم الهاتف مستخدم بالفعل" {
		t.Fatalf("register IsActive=2 staff phone: error = %v, want the generic taken message", body["error"])
	}
	var role, pw string
	var active int
	if err := e.store.DB.QueryRow(`SELECT Role, Password, IsActive FROM Users WHERE UserName=?`, staffPhone).Scan(&role, &pw, &active); err != nil {
		t.Fatalf("read staff row after register: %v", err)
	}
	if role != "cashier" || pw != oldHash || active != 2 {
		t.Fatalf("staff row changed: role=%q password-changed=%v active=%d, want cashier/unchanged/2", role, pw != oldHash, active)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM CustomerSessions WHERE UserName=?`, staffPhone); n != 0 {
		t.Fatalf("customer sessions for staff phone = %d, want 0 (no session minted)", n)
	}

	// Customer row with IsActive=2 still reactivates to 201.
	custPhone := "01077777778"
	_, _ = g1Register(t, e, custPhone, "Secret123")
	idBefore := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, custPhone)
	if _, err := e.store.DB.Exec(`UPDATE Users SET IsActive=2 WHERE UserName=?`, custPhone); err != nil {
		t.Fatalf("set IsActive=2 on customer: %v", err)
	}
	code, body = e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "عميل معاد تفعيله", "phone": custPhone, "password": "NewPass123",
	})
	if code != http.StatusCreated || body["ok"] != true {
		t.Fatalf("re-register IsActive=2 customer phone: want 201 ok=true, got %d %v", code, body)
	}
	if idAfter := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, custPhone); idAfter != idBefore {
		t.Fatalf("reactivated UserID = %d, want %d (same dormant row)", idAfter, idBefore)
	}
	if active := e.queryInt(`SELECT IsActive FROM Users WHERE UserName=?`, custPhone); active != 1 {
		t.Fatalf("reactivated IsActive = %d, want 1", active)
	}
	code, body = e.postJSON(guest, "/api/customer/login", map[string]any{
		"phone": custPhone, "password": "NewPass123",
	})
	expectOK(t, "login after IsActive=2 reactivation (new password)", code, body)
}

// TestG1CustomerRegisterReactivationAuditCustomerID — R3 L2: when a
// LINKED customer re-registers, the AuditLog row for that registration
// must carry the preserved CustomerID (not 0/NULL). The fresh-insert
// audit row (no link yet) still records 0.
func TestG1CustomerRegisterReactivationAuditCustomerID(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)
	phone := "01055555553"
	_, _ = g1Register(t, e, phone, "Secret123")
	idBefore := e.queryInt(`SELECT UserID FROM Users WHERE UserName=?`, phone)
	res, err := e.store.DB.Exec(`INSERT INTO Customers(CustomerName,Phone,Address,Balance,CreditLimit,IsActive,CreatedDate)
		VALUES('عميل مديون',?,'',0,0,1,?)`, phone, store.Today())
	if err != nil {
		t.Fatalf("seed Customers row: %v", err)
	}
	linkedID, _ := res.LastInsertId()
	if _, err := e.store.DB.Exec(`UPDATE Users SET CustomerID=?, IsActive=0 WHERE UserID=?`, linkedID, idBefore); err != nil {
		t.Fatalf("link + deactivate: %v", err)
	}
	code, body := e.postJSON(guest, "/api/customer/register", map[string]any{
		"full_name": "عميل معاد تفعيله", "phone": phone, "password": "NewPass123",
	})
	if code != http.StatusCreated || body["ok"] != true {
		t.Fatalf("re-register linked inactive phone: want 201 ok=true, got %d %v", code, body)
	}
	// Fresh-insert audit row (CustomerName 'عميل اختبار', from
	// g1Register) records CustomerID 0; the reactivation row (CustomerName
	// 'عميل معاد تفعيله') must record the preserved link.
	if got := e.queryInt(`SELECT COALESCE(CustomerID,0) FROM AuditLog WHERE ActionType='customer_register' AND CustomerName='عميل اختبار' ORDER BY LogID DESC LIMIT 1`); got != 0 {
		t.Fatalf("fresh-insert audit CustomerID = %d, want 0", got)
	}
	if got := e.queryInt(`SELECT COALESCE(CustomerID,0) FROM AuditLog WHERE ActionType='customer_register' AND CustomerName='عميل معاد تفعيله' ORDER BY LogID DESC LIMIT 1`); got != linkedID {
		t.Fatalf("reactivation audit CustomerID = %d, want %d (preserved link)", got, linkedID)
	}
}

func TestG1CustomerOrdersProfile(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	guest := newClient(t, true)
	_, _ = g1Register(t, e, "01044444444", "Secret123")
	cust := g1CustomerLogin(t, e, "01044444444", "Secret123")

	// Empty history first.
	code, body := e.getJSON(cust, "/api/customer/orders")
	expectOK(t, "GET orders (empty)", code, body)
	if orders, _ := body["orders"].([]any); len(orders) != 0 {
		t.Fatalf("orders = %v, want empty", orders)
	}
	// A guest checkout with the account phone lands in the history.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01044444444", "address": "x", "zone": "نجع حمادي",
		"payment_method": "Cash", "items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	expectOK(t, "checkout for history", code, body)
	orderID, _ := body["order_id"].(float64)
	// An order under another phone does NOT appear.
	code, body = e.postJSON(guest, "/api/store/checkout", map[string]any{
		"phone": "01055555555", "address": "x", "zone": "نجع حمادي",
		"payment_method": "Cash", "items": []map[string]any{{"product_id": ids["tea"], "qty": 1}},
	})
	expectOK(t, "checkout other phone", code, body)
	otherID, _ := body["order_id"].(float64)

	code, body = e.getJSON(cust, "/api/customer/orders")
	expectOK(t, "GET orders (one)", code, body)
	orders, _ := body["orders"].([]any)
	if len(orders) != 1 {
		t.Fatalf("orders = %d, want 1", len(orders))
	}
	ord := orders[0].(map[string]any)
	if ord["order_id"].(float64) != orderID || ord["total"].(float64) != 800 {
		t.Fatalf("history order = %v", ord)
	}
	if _, hasToken := ord["token"]; hasToken {
		t.Fatalf("history order must never expose the guest token: %v", ord)
	}
	if _, hasGuestToken := ord["guest_token"]; hasGuestToken {
		t.Fatalf("history order must never expose the guest token: %v", ord)
	}
	code, body = e.getJSON(cust, "/api/customer/orders/"+strconv.FormatFloat(orderID, 'f', -1, 64))
	expectOK(t, "GET order detail", code, body)
	code, body = e.getJSON(cust, "/api/customer/orders/"+strconv.FormatFloat(otherID, 'f', -1, 64))
	if code != http.StatusNotFound || body["ok"] != false {
		t.Fatalf("other customer's order: want 404, got %d %v", code, body)
	}

	// Profile read/update.
	code, body = e.getJSON(cust, "/api/customer/profile")
	expectOK(t, "GET profile", code, body)
	prof, _ := body["customer"].(map[string]any)
	if prof["phone"] != "01044444444" || prof["fullName"] != "عميل اختبار" {
		t.Fatalf("profile = %v", prof)
	}
	code, body = e.putJSON(cust, "/api/customer/profile", map[string]any{"full_name": "اسم جديد"})
	expectOK(t, "PUT profile", code, body)
	code, body = e.getJSON(cust, "/api/customer/profile")
	expectOK(t, "GET profile after PUT", code, body)
	if body["customer"].(map[string]any)["fullName"] != "اسم جديد" {
		t.Fatalf("profile after PUT = %v", body["customer"])
	}
	code, body = e.putJSON(cust, "/api/customer/profile", map[string]any{"full_name": ""})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("empty name PUT: want 400, got %d %v", code, body)
	}
	// Anonymous profile/orders are 401 JSON.
	anon := newClient(t, true)
	code, body = e.getJSON(anon, "/api/customer/orders")
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("anon orders: want 401, got %d %v", code, body)
	}
	code, body = e.getJSON(anon, "/api/customer/profile")
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("anon profile: want 401, got %d %v", code, body)
	}
}

func TestG1CustomerAddresses(t *testing.T) {
	e := newEnv(t, false)
	_, _ = g1Register(t, e, "01066666666", "Secret123")
	cust := g1CustomerLogin(t, e, "01066666666", "Secret123")
	anon := newClient(t, true)

	code, body := e.getJSON(anon, "/api/customer/addresses")
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("anon addresses: want 401, got %d %v", code, body)
	}
	code, body = e.getJSON(cust, "/api/customer/addresses")
	expectOK(t, "GET addresses (empty)", code, body)
	if addrs, _ := body["addresses"].([]any); len(addrs) != 0 {
		t.Fatalf("addresses = %v, want empty", addrs)
	}
	// Bad zone is refused.
	code, body = e.postJSON(cust, "/api/customer/addresses", map[string]any{
		"label": "x", "address": "شارع 1", "zone": "منطقة وهمية",
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("bad zone address: want 400, got %d %v", code, body)
	}
	// Empty address is refused.
	code, body = e.postJSON(cust, "/api/customer/addresses", map[string]any{
		"label": "x", "address": "  ", "zone": "نجع حمادي",
	})
	if code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("empty address: want 400, got %d %v", code, body)
	}
	code, body = e.postJSON(cust, "/api/customer/addresses", map[string]any{
		"label": "المنزل", "address": "شارع الجمهورية 1", "zone": "نجع حمادي",
		"phone": "+201066666666", "is_default": true,
	})
	if code != http.StatusCreated || body["ok"] != true {
		t.Fatalf("POST address: want 201, got %d %v", code, body)
	}
	addr, _ := body["address"].(map[string]any)
	addrID, _ := addr["id"].(float64)
	if addr["phone"] != "01066666666" || addr["is_default"] != true {
		t.Fatalf("address = %v (phone must normalise, default must stick)", addr)
	}
	// A second default clears the first.
	code, body = e.postJSON(cust, "/api/customer/addresses", map[string]any{
		"label": "الشغل", "address": "شارع 2", "zone": "نجع حمادي", "is_default": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("POST second address: want 201, got %d %v", code, body)
	}
	code, body = e.getJSON(cust, "/api/customer/addresses")
	expectOK(t, "GET addresses (two)", code, body)
	addrs, _ := body["addresses"].([]any)
	if len(addrs) != 2 {
		t.Fatalf("addresses = %d, want 2", len(addrs))
	}
	defaults := 0
	for _, a := range addrs {
		if a.(map[string]any)["is_default"] == true {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("defaults = %d, want exactly 1", defaults)
	}
	// Delete is owner-scoped: own id works, repeat is 404.
	code, body = e.deleteJSON(cust, "/api/customer/addresses/"+strconv.FormatFloat(addrID, 'f', -1, 64))
	expectOK(t, "DELETE address", code, body)
	code, body = e.deleteJSON(cust, "/api/customer/addresses/"+strconv.FormatFloat(addrID, 'f', -1, 64))
	if code != http.StatusNotFound || body["ok"] != false {
		t.Fatalf("DELETE again: want 404, got %d %v", code, body)
	}
	// Another customer's address is invisible: 404, not 403.
	_, _ = g1Register(t, e, "01077777777", "Secret123")
	other := g1CustomerLogin(t, e, "01077777777", "Secret123")
	code, body = e.getJSON(other, "/api/customer/addresses")
	expectOK(t, "other GET addresses", code, body)
	if addrs, _ := body["addresses"].([]any); len(addrs) != 0 {
		t.Fatalf("other customer sees %d addresses, want 0", len(addrs))
	}
}

func TestG1CustomerNotifications(t *testing.T) {
	e := newEnv(t, false)
	_, _ = g1Register(t, e, "01088888888", "Secret123")
	cust := g1CustomerLogin(t, e, "01088888888", "Secret123")
	anon := newClient(t, true)

	code, body := e.getJSON(anon, "/api/customer/notifications")
	if code != http.StatusUnauthorized || body["ok"] != false {
		t.Fatalf("anon notifications: want 401, got %d %v", code, body)
	}
	code, body = e.getJSON(cust, "/api/customer/notifications")
	expectOK(t, "GET notifications (empty)", code, body)
	if body["unread"] != float64(0) {
		t.Fatalf("unread = %v, want 0", body["unread"])
	}
	// One inbox row for this customer (username == phone).
	res, err := e.store.DB.Exec(`INSERT INTO Notifications(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
		VALUES('offer','عرض جديد','خصم 10%',0,'all','01088888888',0,?,?,'sent')`, store.Now(), store.Now())
	if err != nil {
		t.Fatalf("seed notification: %v", err)
	}
	notifID, _ := res.LastInsertId()
	// One row for someone else must not leak in.
	if _, err := e.store.DB.Exec(`INSERT INTO Notifications(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
		VALUES('offer','عرض آخر','x',0,'all','01099999999',0,?,?,'sent')`, store.Now(), store.Now()); err != nil {
		t.Fatalf("seed other notification: %v", err)
	}
	code, body = e.getJSON(cust, "/api/customer/notifications")
	expectOK(t, "GET notifications (one)", code, body)
	notifs, _ := body["notifications"].([]any)
	if len(notifs) != 1 {
		t.Fatalf("notifications = %d, want 1 (own only)", len(notifs))
	}
	if body["unread"] != float64(1) {
		t.Fatalf("unread = %v, want 1", body["unread"])
	}
	if notifs[0].(map[string]any)["title"] != "عرض جديد" {
		t.Fatalf("notification = %v", notifs[0])
	}
	// Read it: unread drops to 0.
	code, body = e.postJSON(cust, "/api/customer/notifications/"+strconv.FormatInt(notifID, 10)+"/read", nil)
	expectOK(t, "POST notification read", code, body)
	code, body = e.getJSON(cust, "/api/customer/notifications")
	expectOK(t, "GET notifications after read", code, body)
	if body["unread"] != float64(0) {
		t.Fatalf("unread after read = %v, want 0", body["unread"])
	}
	if notifs, _ := body["notifications"].([]any); notifs[0].(map[string]any)["is_read"] != true {
		t.Fatalf("notification after read = %v", notifs[0])
	}
	// Unknown id (or another customer's) → 404.
	code, body = e.postJSON(cust, "/api/customer/notifications/999999/read", nil)
	if code != http.StatusNotFound || body["ok"] != false {
		t.Fatalf("read unknown: want 404, got %d %v", code, body)
	}
}
