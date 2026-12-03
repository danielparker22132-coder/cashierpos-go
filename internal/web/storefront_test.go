// Package web_test — Lane C storefront tests (public store + hub move).
//
// Drives the real HTTP server (httptest) against a fresh DB per test.
// Covers the coordinator brief §1: public routes need no auth, no leaks,
// hidden products, preview==charged totals, checkout tamper, staff
// orders + bell, confirmation phone check, hub-move regressions, and a
// promo-duration form smoke check.
package web_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"cashierpos-go/internal/store"
)

// storefrontSeed inserts the Lane C catalog directly with SQL so the
// hidden states (out-of-stock / expired / weighted / inactive) are
// exact. All rows carry supplier "مورد سري" so a leak is detectable.
// Returns product ids by key.
func storefrontSeed(t *testing.T, e *e2eEnv) map[string]int64 {
	t.Helper()
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	rows := []struct {
		key      string
		name     string
		cat      string
		buy      int64
		retail   int64
		qty      int64 // milliunits
		expiry   string
		weighted int
		active   int
	}{
		{"tea", "شاي", "مشروبات", 500, 800, 10000, "", 0, 1},
		{"sugar", "سكر", "مواد غذائية", 900, 1500, 10000, "", 0, 1},
		{"rice", "أرز", "مواد غذائية", 1200, 2000, 0, "", 0, 1},
		{"milk", "لبن", "مواد غذائية", 800, 1200, 10000, yesterday, 0, 1},
		{"cheese", "جبنة", "مواد غذائية", 2000, 3000, 10000, "", 1, 1},
		{"coffee", "قهوة", "مشروبات", 600, 1000, 10000, "", 0, 0},
	}
	ids := map[string]int64{}
	for _, r := range rows {
		res, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Category,Supplier,BuyPrice,RetailPrice,
			WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,ExpiryDate,IsWeighted,IsActive,CreatedDate)
			VALUES(?,?,?,?,?,?,?,?,5,'قطعة',?,?,?,?)`,
			r.name, r.cat, "مورد سري", r.buy, r.retail, r.retail, r.retail,
			r.qty, r.expiry, r.weighted, r.active, store.Today())
		if err != nil {
			t.Fatalf("seed product %s: %v", r.name, err)
		}
		id, _ := res.LastInsertId()
		ids[r.key] = id
	}
	if err := e.store.SetSetting("delivery_zones",
		`[{"name":"نجع حمادي","fee":0,"active":true},{"name":"قنا","fee":1500,"active":true}]`); err != nil {
		t.Fatalf("set zones: %v", err)
	}
	return ids
}

// clearSeedPhotos removes the P2-seeded bundled photo URLs
// ("/static/img/...") from every product. P2 seeds real photos into
// every fresh DB, so a test that pins hero/fallback behaviour against
// a controlled catalog must clear the seed photos it does not own
// before setting its own fixture images. Only the bundled /static/img/
// URLs are cleared — a fixture Unsplash URL is never touched.
// (IQ P2+P3 gates: without this, HeroSlider, HeroPrefersPhones,
// HeroAndImage and FixE2EFA_Storefront all see the seeded Oppo photo
// as the hero instead of their fixture.)
func clearSeedPhotos(t *testing.T, e *e2eEnv) {
	t.Helper()
	if _, err := e.store.DB.Exec(`UPDATE Products SET ImageURL='' WHERE ImageURL LIKE '/static/img/%'`); err != nil {
		t.Fatalf("clear seed photos: %v", err)
	}
}

// storefrontOffer inserts one live offer (NULL start/end = always live)
// targeted at one product. Returns the offer id.
func storefrontOffer(t *testing.T, e *e2eEnv, name, typ, value string, productID int64) int64 {
	t.Helper()
	res, err := e.store.DB.Exec(`INSERT INTO Offers(Name,Type,Value,Threshold,FreeQty,StartAt,EndAt,
		IsActive,CreatedBy,CreatedAt) VALUES(?,?,?,?,?,NULL,NULL,1,'admin',?)`,
		name, typ, value, "0", "1", store.Today())
	if err != nil {
		t.Fatalf("seed offer %s: %v", name, err)
	}
	oid, _ := res.LastInsertId()
	if _, err := e.store.DB.Exec(`INSERT INTO OfferTargets(OfferID,TargetType,TargetID,TargetName,Qty)
		VALUES(?,'product',?,'','1000')`, oid, productID); err != nil {
		t.Fatalf("seed offer target %s: %v", name, err)
	}
	return oid
}

func storefrontOrderCount(t *testing.T, e *e2eEnv) int {
	t.Helper()
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&n); err != nil {
		t.Fatalf("order count: %v", err)
	}
	return n
}

func storefrontOrderTotal(t *testing.T, e *e2eEnv, id int64) int64 {
	t.Helper()
	var total int64
	if err := e.store.DB.QueryRow(`SELECT TotalAmount FROM OnlineOrders WHERE OrderID=?`, id).Scan(&total); err != nil {
		t.Fatalf("order %d total: %v", id, err)
	}
	return total
}

// storefrontCheckout posts the public checkout form with a no-redirect
// client and returns status + Location.
func storefrontCheckout(t *testing.T, e *e2eEnv, v url.Values) (int, string) {
	t.Helper()
	c := newClient(t, false)
	resp, err := c.PostForm(e.base+"/checkout", v)
	if err != nil {
		t.Fatalf("POST /checkout: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

func storefrontCheckoutCart(tea, sugar int64) url.Values {
	return url.Values{
		"name":     {"أحمد المتجر"},
		"phone":    {"01012345678"},
		"address":  {"شارع الجمهورية"},
		"zone":     {"نجع حمادي"},
		"item_id":  {strconv.FormatInt(tea, 10), strconv.FormatInt(sugar, 10)},
		"item_qty": {"2", "1"},
	}
}

// storefrontOrderID parses /store/order/{id}?… into the id.
func storefrontOrderID(t *testing.T, loc string) int64 {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location %q: %v", loc, err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "store" || parts[1] != "order" {
		t.Fatalf("unexpected checkout Location %q", loc)
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 {
		t.Fatalf("bad order id in Location %q: %v", loc, err)
	}
	return id
}

type storefrontPreviewResp struct {
	OK         bool   `json:"ok"`
	GrandTotal *int64 `json:"grand_total"`
	ItemsTotal int64  `json:"items_total"`
	Lines      []struct {
		FreeQty int64 `json:"free_qty"`
	} `json:"lines"`
}

func storefrontPreview(t *testing.T, e *e2eEnv, tea, sugar int64) storefrontPreviewResp {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"product_id": tea, "qty": 2}, {"product_id": sugar, "qty": 1}},
		"zone":  "نجع حمادي",
	})
	resp, err := newClient(t, true).Post(e.base+"/api/store/cart-preview", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST cart-preview: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cart-preview: want 200, got %d body=%q", resp.StatusCode, truncate(string(raw), 300))
	}
	var p storefrontPreviewResp
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("cart-preview decode: %v body=%q", err, truncate(string(raw), 300))
	}
	return p
}

func assertNoLeaks(t *testing.T, where, body string) {
	t.Helper()
	for _, leaked := range []string{"مورد سري", "BuyPrice", "buy_price", "supplier", "Supplier",
		"wholesale", "Wholesale", "bulk", "BulkPrice", "FreeCost", "free_cost",
		"profit", "الربح", `"quantity"`, `"stock"`, "Buy price", "سعر الشراء"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("%s leaks %q", where, leaked)
		}
	}
}

// (a) Public routes need no auth — 200 unauthenticated, never a
// redirect to /login.
func TestStorefront_PublicRoutesNoAuth(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	anon := newClient(t, false)
	for _, path := range []string{"/", "/store", "/store/product/" + strconv.FormatInt(ids["tea"], 10), "/cart", "/checkout"} {
		resp, err := anon.Get(e.base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("anon GET %s: want 200, got %d (Location %q) body=%q",
				path, resp.StatusCode, resp.Header.Get("Location"), truncate(string(b), 200))
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			t.Fatalf("anon GET %s: unexpected redirect to %q", path, loc)
		}
	}
	// Home is the store, not a login redirect, and is marked no-store.
	resp, err := anon.Get(e.base + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET / Cache-Control = %q, want no-store", cc)
	}
}

// (b) Public responses leak nothing.
func TestStorefront_NoLeaks(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	anon := newClient(t, true)
	for _, path := range []string{"/", "/store",
		"/store/product/" + strconv.FormatInt(ids["tea"], 10), "/cart", "/checkout"} {
		_, body := e.get(anon, path)
		assertNoLeaks(t, "GET "+path, body)
	}
	// Preview JSON too (raw bytes, not a rendered page).
	body, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"product_id": ids["tea"], "qty": 2}},
		"zone":  "نجع حمادي",
	})
	resp, err := anon.Post(e.base+"/api/store/cart-preview", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST cart-preview: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assertNoLeaks(t, "cart-preview JSON", string(raw))
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("cart-preview Cache-Control = %q, want no-store", cc)
	}
}

// (c) Hidden products never appear in the catalog and their detail
// pages 404 (same as unknown ids). F11 (frontend re-review): a stock-0
// product IS listed now — it renders «نفذت الكمية» + a disabled Add
// button — so rice is asserted visible + 200 here, while the truly
// hidden products (expired / weighted / inactive) still 404.
func TestStorefront_HiddenProducts(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	anon := newClient(t, true)
	_, home := e.get(anon, "/")
	for _, hidden := range []string{"لبن", "جبنة", "قهوة"} {
		if strings.Contains(home, hidden) {
			t.Fatalf("home shows hidden product %q", hidden)
		}
	}
	if !strings.Contains(home, "شاي") || !strings.Contains(home, "سكر") {
		t.Fatalf("home must show شاي and سكر")
	}
	if !strings.Contains(home, "أرز") {
		t.Fatalf("home must show stock-0 أرز (F11: نفذت الكمية)")
	}
	for _, key := range []string{"milk", "cheese", "coffee"} {
		code, body := e.get(anon, "/store/product/"+strconv.FormatInt(ids[key], 10))
		if code != http.StatusNotFound {
			t.Fatalf("GET /store/product/%s: want 404, got %d body=%q", key, code, truncate(body, 200))
		}
	}
	code, body := e.get(anon, "/store/product/"+strconv.FormatInt(ids["rice"], 10))
	if code != http.StatusOK {
		t.Fatalf("GET /store/product/rice: want 200 (F11: stock-0 listed), got %d body=%q", code, truncate(body, 200))
	}
	if !strings.Contains(body, "نفذت الكمية") {
		t.Fatalf("stock-0 rice detail must show نفذت الكمية, body=%q", truncate(body, 200))
	}
	code, _ = e.get(anon, "/store/product/999999")
	if code != http.StatusNotFound {
		t.Fatalf("GET /store/product/999999: want 404, got %d", code)
	}
}

// (d) Cart-preview grand total equals the charged total on a real
// checkout — plain, product_pct, bxgy.
func TestStorefront_PreviewEqualsChargedTotal(t *testing.T) {
	cases := []struct {
		name      string
		offer     string // "", "pct", "bxgy"
		wantGrand int64
		wantFree  int64
	}{
		{"plain", "", 3100, 0},       // 2x800 + 1500
		{"product_pct", "pct", 2940, 0}, // 2x720 + 1500
		{"bxgy", "bxgy", 3100, 1000},    // free unit grants no price cut
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, false)
			ids := storefrontSeed(t, e)
			switch tc.offer {
			case "pct":
				storefrontOffer(t, e, "خصم الشاي 10%", "product_pct", "10", ids["tea"])
			case "bxgy":
				storefrontOffer(t, e, "اشترِ 2 واحصل على 1 مجاناً", "buy_x_get_y", "2", ids["tea"])
			}
			p := storefrontPreview(t, e, ids["tea"], ids["sugar"])
			if !p.OK || p.GrandTotal == nil || *p.GrandTotal != tc.wantGrand {
				t.Fatalf("preview grand = %v, want %d (full=%+v)", p.GrandTotal, tc.wantGrand, p)
			}
			var free int64
			for _, ln := range p.Lines {
				free += ln.FreeQty
			}
			if free != tc.wantFree {
				t.Fatalf("preview free_qty total = %d, want %d", free, tc.wantFree)
			}
			st, loc := storefrontCheckout(t, e, storefrontCheckoutCart(ids["tea"], ids["sugar"]))
			if st != http.StatusSeeOther {
				t.Fatalf("checkout: want 303, got %d (Location %q)", st, loc)
			}
			oid := storefrontOrderID(t, loc)
			if got := storefrontOrderTotal(t, e, oid); got != tc.wantGrand {
				t.Fatalf("charged total = %d, want preview grand %d", got, tc.wantGrand)
			}
		})
	}
}

// (e) Checkout tamper — tampered prices ignored, over-qty / unknown
// product / empty name / honeypot → no order created.
func TestStorefront_CheckoutTamper(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	tea := strconv.FormatInt(ids["tea"], 10)
	sugar := strconv.FormatInt(ids["sugar"], 10)

	// Tampered price/total fields are ignored: server reprices.
	v := storefrontCheckoutCart(ids["tea"], ids["sugar"])
	v.Set("price", "1")
	v.Set("total", "1")
	v.Set("unit_price", "1")
	st, loc := storefrontCheckout(t, e, v)
	if st != http.StatusSeeOther {
		t.Fatalf("tampered-price checkout: want 303, got %d (Location %q)", st, loc)
	}
	if got := storefrontOrderTotal(t, e, storefrontOrderID(t, loc)); got != 3100 {
		t.Fatalf("tampered-price checkout charged %d, want server price 3100", got)
	}
	if n := storefrontOrderCount(t, e); n != 1 {
		t.Fatalf("order count after tampered-price checkout = %d, want 1", n)
	}

	refusals := []struct {
		name string
		form url.Values
	}{
		{"over-qty", url.Values{
			"name": {"أحمد"}, "phone": {"01012345678"}, "address": {"شارع"}, "zone": {"نجع حمادي"},
			"item_id": {tea}, "item_qty": {"999"}}},
		{"unknown-product", url.Values{
			"name": {"أحمد"}, "phone": {"01012345678"}, "address": {"شارع"}, "zone": {"نجع حمادي"},
			"item_id": {"999999"}, "item_qty": {"1"}}},
		{"honeypot", url.Values{
			"name": {"أحمد"}, "phone": {"01012345678"}, "address": {"شارع"}, "zone": {"نجع حمادي"},
			"website": {"http://spam.example"},
			"item_id": {tea, sugar}, "item_qty": {"2", "1"}}},
	}
	// Lane B (D4): the customer name is OPTIONAL now — the old
	// "empty-name" refusal case is gone; acceptance is checked
	// explicitly below (empty name → 303, order created).
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			st, loc := storefrontCheckout(t, e, tc.form)
			if st != http.StatusOK {
				t.Fatalf("%s: want re-rendered form 200, got %d (Location %q)", tc.name, st, loc)
			}
			if n := storefrontOrderCount(t, e); n != 1 {
				t.Fatalf("%s: order count = %d, want 1 (no order created)", tc.name, n)
			}
		})
	}

	// Lane B (D4): empty name is ACCEPTED now — 303, order created,
	// and the staff /orders display tolerates the empty name.
	st, loc = storefrontCheckout(t, e, url.Values{
		"name": {""}, "phone": {"01012345678"}, "address": {"شارع"}, "zone": {"نجع حمادي"},
		"item_id": {tea, sugar}, "item_qty": {"2", "1"}})
	if st != http.StatusSeeOther {
		t.Fatalf("empty-name checkout: want 303, got %d (Location %q)", st, loc)
	}
	if n := storefrontOrderCount(t, e); n != 2 {
		t.Fatalf("empty-name checkout: order count = %d, want 2", n)
	}
}

// (f) The order lands in staff /orders + the pending-count bell.
func TestStorefront_OrderInStaffOrdersAndBell(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	ids := storefrontSeed(t, e)
	st, loc := storefrontCheckout(t, e, storefrontCheckoutCart(ids["tea"], ids["sugar"]))
	if st != http.StatusSeeOther {
		t.Fatalf("checkout: want 303, got %d", st)
	}
	oid := storefrontOrderID(t, loc)
	admin := e.adminClient()
	// Bell: pending-count API must include the new CREATED order.
	resp, err := admin.Get(e.base + "/api/staff/orders/pending-count")
	if err != nil {
		t.Fatalf("GET pending-count: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var bell struct {
		PendingCount int `json:"pendingCount"`
	}
	if err := json.Unmarshal(raw, &bell); err != nil {
		t.Fatalf("pending-count decode: %v body=%q", err, truncate(string(raw), 200))
	}
	if bell.PendingCount != 1 {
		t.Fatalf("pendingCount = %d, want 1 after order %d", bell.PendingCount, oid)
	}
	// Staff /orders page lists the order.
	code, body := e.get(admin, "/orders")
	if code != http.StatusOK {
		t.Fatalf("GET /orders: want 200, got %d", code)
	}
	if !strings.Contains(body, "أحمد المتجر") {
		t.Fatalf("staff /orders does not list the new order's customer")
	}
	if !strings.Contains(body, "29.40") && !strings.Contains(body, "31.00") {
		t.Fatalf("staff /orders does not show the order total (body lacks 29.40/31.00)")
	}
}

// (g) Confirmation phone check — wrong/missing phone → generic
// not-found (404), right phone → 200.
func TestStorefront_ConfirmationPhoneCheck(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	st, loc := storefrontCheckout(t, e, storefrontCheckoutCart(ids["tea"], ids["sugar"]))
	if st != http.StatusSeeOther {
		t.Fatalf("checkout: want 303, got %d", st)
	}
	oid := storefrontOrderID(t, loc)
	anon := newClient(t, true)
	confirm := "/store/order/" + strconv.FormatInt(oid, 10)
	code, body := e.get(anon, confirm+"?phone=01012345678")
	if code != http.StatusOK {
		t.Fatalf("confirm right phone: want 200, got %d", code)
	}
	if !strings.Contains(body, "31.00") {
		t.Fatalf("confirmation body lacks total 31.00: %q", truncate(body, 300))
	}
	code, _ = e.get(anon, confirm+"?phone=01099999999")
	if code != http.StatusNotFound {
		t.Fatalf("confirm wrong phone: want 404, got %d", code)
	}
	code, _ = e.get(anon, confirm)
	if code != http.StatusNotFound {
		t.Fatalf("confirm missing phone: want 404, got %d", code)
	}
	code, _ = e.get(anon, "/store/order/999999?phone=01012345678")
	if code != http.StatusNotFound {
		t.Fatalf("confirm unknown order: want 404, got %d", code)
	}
}

// (h) Hub-move regressions.
func TestStorefront_HubMoveRegressions(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	anon := newClient(t, false)
	// Anonymous /hub → 303 /login.
	resp, err := anon.Get(e.base + "/hub")
	if err != nil {
		t.Fatalf("anon GET /hub: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("anon GET /hub: want 303 /login, got %d Location %q",
			resp.StatusCode, resp.Header.Get("Location"))
	}
	// Anonymous / is the public store now, never a login redirect.
	resp, err = anon.Get(e.base + "/")
	if err != nil {
		t.Fatalf("anon GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("anon GET /: want 200 (store), got %d Location %q",
			resp.StatusCode, resp.Header.Get("Location"))
	}
	// Login → 303 /hub.
	e.changeAdminPassword()
	st, loc, _ := e.loginPOST(newClient(t, false), "admin", adminNewPass)
	if st != http.StatusSeeOther || loc != "/hub" {
		t.Fatalf("admin login: want 303 /hub, got %d Location %q", st, loc)
	}
	// Logged-in /hub → 200, nav points at /hub, no staff href="/".
	admin := e.adminClient()
	code, body := e.get(admin, "/hub")
	if code != http.StatusOK {
		t.Fatalf("authed GET /hub: want 200, got %d", code)
	}
	if !strings.Contains(body, `href="/hub"`) {
		t.Fatalf("hub page has no href=\"/hub\" nav link")
	}
	if strings.Contains(body, `href="/"`) {
		t.Fatalf("hub page still contains a staff href=\"/\" link")
	}
	// Change-password success → /hub?changed=1.
	code, loc, _ = e.postFormLoc(admin, "/change-password", url.Values{
		"current": {adminNewPass}, "new": {"AdminNew456"}, "confirm": {"AdminNew456"},
	})
	if code != http.StatusSeeOther || loc != "/hub?changed=1" {
		t.Fatalf("POST /change-password: want 303 /hub?changed=1, got %d Location %q", code, loc)
	}
}

// storefrontPreviewRaw posts a raw cart-preview body and returns the
// HTTP status + raw response body (no Fatalf on non-200), so refusal
// cases can assert the exact status and error text.
func storefrontPreviewRaw(t *testing.T, e *e2eEnv, body string) (int, string) {
	t.Helper()
	resp, err := newClient(t, true).Post(e.base+"/api/store/cart-preview", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST cart-preview: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// Fix-1 (review-1 R1-L1/R1-L2): fractional checkout qty refused,
// 100%-off cart refused, preview over-qty refused with the generic
// 400 (no stock quantity leaked), valid carts still preview + charge.
func TestStorefront_Fix1_ZeroTotalAndPreviewStock(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	tea := strconv.FormatInt(ids["tea"], 10)
	sugar := strconv.FormatInt(ids["sugar"], 10)

	checkoutForm := func(itemID, qty string) url.Values {
		return url.Values{
			"name": {"أحمد المتجر"}, "phone": {"01012345678"},
			"address": {"شارع الجمهورية"}, "zone": {"نجع حمادي"},
			"item_id": {itemID}, "item_qty": {qty},
		}
	}
	// Fractional qty: 0.5 and 0.001 of tea (stock 10) -> re-rendered
	// form (200), no order created.
	for _, qty := range []string{"0.5", "0.001"} {
		st, loc := storefrontCheckout(t, e, checkoutForm(tea, qty))
		if st != http.StatusOK {
			t.Fatalf("fractional qty %s checkout: want re-rendered form 200, got %d (Location %q)", qty, st, loc)
		}
		if n := storefrontOrderCount(t, e); n != 0 {
			t.Fatalf("fractional qty %s checkout created order %d, want 0 orders", qty, n)
		}
	}
	// Preview over-qty: 999 x tea (stock 10) -> 400, generic error,
	// no stock quantity anywhere in the body.
	code, body := storefrontPreviewRaw(t, e, `{"items":[{"product_id":`+tea+`,"qty":999}],"zone":"نجع حمادي"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("preview qty 999: want 400, got %d body=%q", code, truncate(body, 300))
	}
	var perr struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &perr); err != nil {
		t.Fatalf("preview qty 999 decode: %v body=%q", err, truncate(body, 300))
	}
	if perr.OK || perr.Error != "منتج في السلة غير متاح — أعد إضافة المنتجات" {
		t.Fatalf("preview qty 999 error = %q, want the generic not-available message", perr.Error)
	}
	for _, leaked := range []string{"10000", "999000", `"quantity"`, `"stock"`} {
		if strings.Contains(body, leaked) {
			t.Fatalf("preview qty 999 body leaks %q: %q", leaked, truncate(body, 300))
		}
	}
	// Split over-qty (500 + 499 of a 10-stock product) is caught too:
	// the check runs on merged lines.
	code, body = storefrontPreviewRaw(t, e, `{"items":[{"product_id":`+tea+`,"qty":500},{"product_id":`+tea+`,"qty":499}],"zone":"نجع حمادي"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("preview split over-qty 500+499: want 400, got %d body=%q", code, truncate(body, 300))
	}

	// Valid cart still previews 200 and charges the same total
	// (preview grand == charged total).
	p := storefrontPreview(t, e, ids["tea"], ids["sugar"])
	if !p.OK || p.GrandTotal == nil || *p.GrandTotal != 3100 {
		t.Fatalf("valid preview grand = %v, want 3100 (full=%+v)", p.GrandTotal, p)
	}
	st, loc := storefrontCheckout(t, e, storefrontCheckoutCart(ids["tea"], ids["sugar"]))
	if st != http.StatusSeeOther {
		t.Fatalf("valid checkout: want 303, got %d (Location %q)", st, loc)
	}
	if got := storefrontOrderTotal(t, e, storefrontOrderID(t, loc)); got != 3100 {
		t.Fatalf("valid charged total = %d, want preview grand 3100", got)
	}

	// 100% product_pct on sugar, 1 whole unit, free zone -> refused,
	// order count stays at the 1 valid order above.
	storefrontOffer(t, e, "مجاني", "product_pct", "100", ids["sugar"])
	st, loc = storefrontCheckout(t, e, checkoutForm(sugar, "1"))
	if st != http.StatusOK {
		t.Fatalf("100%%-off checkout: want re-rendered form 200, got %d (Location %q)", st, loc)
	}
	if n := storefrontOrderCount(t, e); n != 1 {
		t.Fatalf("100%%-off checkout: order count = %d, want 1 (no new order)", n)
	}
}

// Fix-2 (review-2 R2-L1): the preview must mirror checkout — a
// 100%-off cart on a FREE zone totals 0, which checkout refuses, so
// the preview refuses it too (same generic 400, no price detail).
// The same cart on a PAID zone still previews 200 with grand == fee.
func TestStorefront_Fix2_ZeroTotalPreview(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	sugar := strconv.FormatInt(ids["sugar"], 10)
	storefrontOffer(t, e, "مجاني", "product_pct", "100", ids["sugar"])

	// Free zone (نجع حمادي, fee 0): 100%-off sugar -> grand 0 -> 400.
	code, body := storefrontPreviewRaw(t, e, `{"items":[{"product_id":`+sugar+`,"qty":1}],"zone":"نجع حمادي"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("preview 100%%-off free-zone: want 400, got %d body=%q", code, truncate(body, 300))
	}
	var perr struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &perr); err != nil {
		t.Fatalf("preview 100%%-off free-zone decode: %v body=%q", err, truncate(body, 300))
	}
	if perr.OK || perr.Error != "منتج في السلة غير متاح — أعد إضافة المنتجات" {
		t.Fatalf("preview 100%%-off free-zone error = %q, want the generic not-available message", perr.Error)
	}
	for _, leaked := range []string{`"grand_total"`, `"ok":true`} {
		if strings.Contains(body, leaked) {
			t.Fatalf("preview 100%%-off free-zone body leaks %q: %q", leaked, truncate(body, 300))
		}
	}

	// Paid zone (قنا, fee 1500): same cart -> 200, grand == fee only.
	code, body = storefrontPreviewRaw(t, e, `{"items":[{"product_id":`+sugar+`,"qty":1}],"zone":"قنا"}`)
	if code != http.StatusOK {
		t.Fatalf("preview 100%%-off paid-zone: want 200, got %d body=%q", code, truncate(body, 300))
	}
	var p storefrontPreviewResp
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("preview 100%%-off paid-zone decode: %v body=%q", err, truncate(body, 300))
	}
	if !p.OK || p.GrandTotal == nil || *p.GrandTotal != 1500 {
		t.Fatalf("preview 100%%-off paid-zone grand = %v, want 1500 (full=%+v)", p.GrandTotal, p)
	}
}

// (5) Promo-duration commit smoke check: the promo form still shows
// the 1h/6h/12h/1d/2d/3d presets + the custom days/hours input.
func TestStorefront_PromoDurationForm(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	code, body := e.get(admin, "/promotions/new")
	if code != http.StatusOK {
		t.Fatalf("GET /promotions/new: want 200, got %d", code)
	}
	for _, want := range []string{`value="1h"`, `value="6h"`, `value="12h"`,
		`value="1d"`, `value="2d"`, `value="3d"`,
		"offer-duration-custom", "8760"} {
		if !strings.Contains(body, want) {
			t.Fatalf("promo form missing %q", want)
		}
	}
}
