// Package web_test — E2E live-round fix lane FA (E-L6, E-L7, E-L8, E-L2).
//
// E-L6: the hero must never show the "loading product image" text when no
// image exists — it renders the static store name instead.
// E-L7: a product whose stock is below its minimum order quantity renders
// unavailable with a clear reason and a disabled Add button, instead of
// the contradictory "limited stock" line + "minimum 5" + enabled Add.
// E-L8: the quick-view price rendering (store.js) shows the struck-through
// original + promo badge for an offer, like the home card; the catalog
// JSON the quick-view reads carries original + is_offer for the offer.
// E-L2: the staff orders banner reads "تنبيه عمليات فوري".
package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestFixE2EFA_Storefront(t *testing.T) {
	e := newEnv(t, false)
	// Lane S2 seeds 3 active admin slides on a fresh DB; the E-L6
	// hero-fallback assertion only renders with none active.
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("clear slides: %v", err)
	}
	guest := newClient(t, true)
	seed := []struct {
		name, barcode string
		retail, qty, min int64
	}{
		{"اختبار زيت FA", "9000003", 6000, 3000, 5000},   // stock 3, min 5 — E-L7 shape
		{"اختبار سكر FA", "9000001", 1500, 100000, 1000}, // stock 100, min 1 — orderable
		{"اختبار شاي FA", "9000004", 800, 0, 1000},       // stock 0 — out of stock
	}
	for _, p := range seed {
		if _, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Barcode,Category,BuyPrice,RetailPrice,WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,IsActive,IsWeighted)
			VALUES(?,?, 'اختبار مواد غذائية',?,?,?,?,?,?, 'قطعة',1,0)`,
			p.name, p.barcode, p.retail, p.retail, p.retail, p.retail, p.qty, p.min); err != nil {
			t.Fatalf("seed %s: %v", p.name, err)
		}
	}
	oilID := e.queryInt(`SELECT ProductID FROM Products WHERE Barcode='9000003'`)
	sugarID := e.queryInt(`SELECT ProductID FROM Products WHERE Barcode='9000001'`)
	// P2 seeds real photos into every fresh DB; E-L6 pins the
	// no-image hero fallback, so clear the seed photos first (the FA
	// fixtures carry no ImageURL — see clearSeedPhotos).
	clearSeedPhotos(t, e)

	// 10% offer on the sugar, so the catalog carries original + is_offer.
	e.changeAdminPassword()
	admin := e.adminClient()
	code, loc, body := e.postFormLoc(admin, "/promotions/new", url.Values{
		"name": {"خصم 10 بالمئة سكر FA"}, "type": {"product_pct"}, "percent": {"10"},
		"is_active": {"1"}, "target_type": {"product"},
		"target_id": {strconv.FormatInt(sugarID, 10)},
		"target_name": {""}, "target_qty": {"1"},
	})
	if code != http.StatusSeeOther || loc != "/promotions" {
		t.Fatalf("create product_pct offer: want 303 to /promotions, got %d loc=%q body=%.300q", code, loc, body)
	}

	code, home := e.get(guest, "/")
	if code != http.StatusOK {
		t.Fatalf("GET /: status = %d, want 200 (body %.300q)", code, home)
	}
	// E-L6: no loading message anywhere; the hero shows the static name.
	if strings.Contains(home, "جاري تحميل صورة المنتج") {
		t.Fatalf("home still shows the hero loading text (E-L6)")
	}
	if !strings.Contains(home, `<div class="store-hero-img" id="hero-image"><span class="store-hero-name">Elprof Store</span></div>`) {
		t.Fatalf("hero fallback is not the static store name (E-L6): %.500q", home)
	}
	// E-L7: the oil card is unavailable with the reason, Add disabled,
	// and never claims "limited stock (3 available)".
	if !strings.Contains(home, "غير متاح للطلب حالياً") {
		t.Fatalf("home has no unavailable stock line for the stock<min product (E-L7)")
	}
	if !strings.Contains(home, "الكمية المتوفرة أقل من الحد الأدنى للطلب") {
		t.Fatalf("home has no stock<min reason line (E-L7)")
	}
	if strings.Contains(home, "كمية محدودة (3 متوفرة)") {
		t.Fatalf("home still shows the contradictory limited-stock line for stock 3 / min 5 (E-L7)")
	}
	if !strings.Contains(home, `data-add-to-cart="`+strconv.FormatInt(oilID, 10)+`" disabled`) {
		t.Fatalf("oil Add button is not disabled (E-L7)")
	}
	if strings.Contains(home, `data-add-to-cart="`+strconv.FormatInt(sugarID, 10)+`" disabled`) {
		t.Fatalf("sugar Add button must stay enabled (E-L7)")
	}
	// The orderable sugar card keeps its normal in-stock line.
	if !strings.Contains(home, "متوفر الآن (100 متوفرة)") {
		t.Fatalf("sugar card lost its in-stock line (E-L7 regression)")
	}
	// E-L8 (data side): the catalog JSON carries the offer for sugar…
	if !strings.Contains(home, `"is_offer":true`) {
		t.Fatalf("catalog JSON has no is_offer product (E-L8 data)")
	}
	// …and the sugar card itself renders the struck-through original.
	if !strings.Contains(home, "store-old-price") {
		t.Fatalf("home card shows no struck-through original price for the offer (E-L8)")
	}

	// E-L8 (render side): the served quick-view code shows the original
	// price + promo badge when isOffer, and the E-L7 unavailable state.
	code, js := e.get(guest, "/static/store.js")
	if code != http.StatusOK {
		t.Fatalf("GET /static/store.js: status = %d, want 200", code)
	}
	for _, want := range []string{
		"store-old-price", // quick-view struck-through original (E-L8)
		"عرض خاص",         // quick-view promo badge (E-L8)
		"غير متاح للطلب حالياً", // quick-view unavailable state (E-L7)
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("store.js lacks %q", want)
		}
	}

	// E-L2: the staff orders banner says "تنبيه عمليات فوري".
	code, hub := e.get(admin, "/hub")
	if code != http.StatusOK {
		t.Fatalf("GET /hub: status = %d, want 200 (body %.300q)", code, hub)
	}
	if !strings.Contains(hub, "تنبيه عمليات فوري —") {
		t.Fatalf("orders banner lacks 'فوري' (E-L2)")
	}
	if strings.Contains(hub, "تنبيه عمليات —") {
		t.Fatalf("orders banner still has the old wording without 'فوري' (E-L2)")
	}
}
