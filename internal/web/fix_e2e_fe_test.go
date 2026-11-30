// Package web_test — E2E live-round re-review fix lane FE (R1-L1, R1-L2).
//
// R1-L1: the detail page was JS-only — the server render still showed the
// E-L7 contradiction (\"limited stock (3 available)\" + min 5 + enabled Add)
// for a stock<min product. The detail template now mirrors the home
// $unavail branch: unavailable text + reason, Add disabled, stepper
// value/min/max clamped to stock.
// R1-L2: the quick-view \"-\" handler floored at the closure minQty (5)
// while the stepper was clamped to stock (3), so one click took qty 3
// to 5. It now floors at the live qvQty.min, like the detail stepper.
package web_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestFixE2EFE_DetailStockBelowMin(t *testing.T) {
	e := newEnv(t, false)
	guest := newClient(t, true)
	seed := []struct {
		name, barcode string
		retail, qty, min int64
	}{
		{"اختبار زيت FE", "9200003", 6000, 3000, 5000},   // stock 3, min 5 — R1-L1 shape
		{"اختبار سكر FE", "9200001", 1500, 100000, 1000}, // stock 100, min 1 — orderable
		{"اختبار شاي FE", "9200004", 800, 0, 1000},       // stock 0 — out of stock
	}
	for _, p := range seed {
		if _, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Barcode,Category,BuyPrice,RetailPrice,WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,IsActive,IsWeighted)
			VALUES(?,?, 'اختبار مواد غذائية',?,?,?,?,?,?, 'قطعة',1,0)`,
			p.name, p.barcode, p.retail, p.retail, p.retail, p.retail, p.qty, p.min); err != nil {
			t.Fatalf("seed %s: %v", p.name, err)
		}
	}
	oilID := e.queryInt(`SELECT ProductID FROM Products WHERE Barcode='9200003'`)
	sugarID := e.queryInt(`SELECT ProductID FROM Products WHERE Barcode='9200001'`)
	teaID := e.queryInt(`SELECT ProductID FROM Products WHERE Barcode='9200004'`)

	// R1-L1: the oil detail page renders unavailable, never \"limited\".
	code, oil := e.get(guest, "/store/product/"+strconv.FormatInt(oilID, 10))
	if code != http.StatusOK {
		t.Fatalf("GET /store/product/%d: status = %d, want 200 (body %.300q)", oilID, code, oil)
	}
	if !strings.Contains(oil, "غير متاح للطلب حالياً") {
		t.Fatalf("oil detail has no unavailable stock line (R1-L1): %.500q", oil)
	}
	if !strings.Contains(oil, "الكمية المتوفرة أقل من الحد الأدنى للطلب") {
		t.Fatalf("oil detail has no stock<min reason line (R1-L1)")
	}
	if strings.Contains(oil, "كمية محدودة") {
		t.Fatalf("oil detail still shows the contradictory limited-stock line (R1-L1)")
	}
	if !strings.Contains(oil, `data-add-to-cart="`+strconv.FormatInt(oilID, 10)+`" data-add-to-cart-qty="detail-qty" disabled`) {
		t.Fatalf("oil detail Add button is not disabled (R1-L1)")
	}
	// Stepper value AND min clamped to stock (3); max clamped too so
	// \"+\" cannot walk the qty above stock while Add stays disabled.
	if !strings.Contains(oil, `<input id="detail-qty" class="qty-input" type="number" min="3" max="3" step="1" value="3"`) {
		t.Fatalf("oil detail stepper is not clamped to stock 3 (R1-L1): %.500q", oil)
	}

	// The orderable sugar detail is untouched: in stock, Add enabled,
	// stepper min/value 1, max 1000.
	code, sugar := e.get(guest, "/store/product/"+strconv.FormatInt(sugarID, 10))
	if code != http.StatusOK {
		t.Fatalf("GET /store/product/%d: status = %d, want 200", sugarID, code)
	}
	if !strings.Contains(sugar, "متوفر الآن (100 متوفرة)") {
		t.Fatalf("sugar detail lost its in-stock line (R1-L1 regression)")
	}
	if strings.Contains(sugar, `data-add-to-cart="`+strconv.FormatInt(sugarID, 10)+`" data-add-to-cart-qty="detail-qty" disabled`) {
		t.Fatalf("sugar detail Add button must stay enabled (R1-L1 regression)")
	}
	if !strings.Contains(sugar, `<input id="detail-qty" class="qty-input" type="number" min="1" max="1000" step="1" value="1"`) {
		t.Fatalf("sugar detail stepper changed (R1-L1 regression): %.500q", sugar)
	}

	// The 0-stock tea detail is untouched: out of stock, Add disabled.
	code, tea := e.get(guest, "/store/product/"+strconv.FormatInt(teaID, 10))
	if code != http.StatusOK {
		t.Fatalf("GET /store/product/%d: status = %d, want 200", teaID, code)
	}
	if !strings.Contains(tea, "نفذت الكمية") {
		t.Fatalf("tea detail lost its out-of-stock line (R1-L1 regression)")
	}
	if !strings.Contains(tea, `data-add-to-cart="`+strconv.FormatInt(teaID, 10)+`" data-add-to-cart-qty="detail-qty" disabled`) {
		t.Fatalf("tea detail Add button is not disabled (R1-L1 regression)")
	}

	// R1-L2: the served quick-view dec handler floors at the live
	// qvQty.min (code marker only — never a comment marker).
	code, js := e.get(guest, "/static/store.js")
	if code != http.StatusOK {
		t.Fatalf("GET /static/store.js: status = %d, want 200", code)
	}
	if !strings.Contains(js, "Math.max(parseInt(qvQty.min, 10)") {
		t.Fatalf("store.js quick-view dec handler does not floor at qvQty.min (R1-L2)")
	}
	if strings.Contains(js, "Math.max(minQty, v - 1)") {
		t.Fatalf("store.js still floors the quick-view dec handler at the closure minQty (R1-L2)")
	}
}
