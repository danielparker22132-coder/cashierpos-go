// M1 re-review fix round 1, lane FB.
//
// F3 — error re-render resets the chosen purchase date: POST
// /purchases/new with purchase_date=2026-06-15 and an over-cap qty must
// re-render the form still showing 2026-06-15; fixing only the qty and
// resubmitting must save the invoice dated 2026-06-15.
// F5 — API non-string purchase_date: POST /api/purchases with
// {"purchase_date": 20260615} must be refused 400 with an Arabic
// message and save nothing.

package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func m1Fix1PurchaseSetup(t *testing.T) (*e2eEnv, *http.Client, int64, int64) {
	t.Helper()
	e := readyEnv(t, false)
	admin := e.adminClient()
	pid := e.createProduct(admin, "F1B-1", "زيت", "20.00", "100")
	code, data := e.postJSON(admin, "/api/vendors", map[string]any{"name": "مورد ف1"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("create vendor: want 200 ok, got %d %v", code, data)
	}
	vid, _ := data["vendor_id"].(float64)
	return e, admin, int64(vid), pid
}

// TestM1Fix1_PurchaseDateCarriedThroughError (F3): the chosen date
// survives the error re-render, and the corrected resubmission keeps it.
func TestM1Fix1_PurchaseDateCarriedThroughError(t *testing.T) {
	e, admin, vid, _ := m1Fix1PurchaseSetup(t)
	// Fresh GET still defaults to today.
	code, html := e.get(admin, "/purchases/new")
	if code != http.StatusOK {
		t.Fatalf("GET /purchases/new: want 200, got %d", code)
	}
	if !strings.Contains(html, `name="purchase_date" value="`) {
		t.Fatal("purchase form has no purchase_date input with a value")
	}
	// F6: the date label says the field is optional.
	if !strings.Contains(html, "تاريخ فاتورة الشراء (اختياري)") {
		t.Fatal("purchase form date label does not say (اختياري)")
	}
	// Over-cap qty + chosen past date → refusal re-render must still
	// show the chosen date, not today.
	form := url.Values{
		"vendor_id":     {fmt.Sprintf("%d", vid)},
		"product":       {"زيت"},
		"qty":           {"100001"},
		"price":         {"10.00"},
		"purchase_date": {"2026-06-15"},
		"paid":          {"0.00"},
		"method":        {"Visa"},
	}
	code, html = e.postForm(admin, "/purchases/new", form)
	if code != http.StatusOK {
		t.Fatalf("over-cap POST: want 200 re-render, got %d", code)
	}
	if !strings.Contains(html, "الكمية تتجاوز الحد الأقصى") {
		t.Fatalf("re-render has no qty-cap refusal; body=%.500s", html)
	}
	if !strings.Contains(html, `name="purchase_date" value="2026-06-15"`) {
		t.Fatalf("re-render lost the chosen date (want value=2026-06-15); body=%.1500s", html)
	}
	// Fix only the qty and resubmit with the same date → invoice dated
	// 2026-06-15.
	form.Set("qty", "1")
	code, loc, _ := e.postFormLoc(admin, "/purchases/new", form)
	if code != http.StatusSeeOther {
		t.Fatalf("corrected POST: want 303, got %d", code)
	}
	idStr := strings.TrimPrefix(loc, "/purchases/")
	if i := strings.Index(idStr, "?"); i >= 0 {
		idStr = idStr[:i]
	}
	var date string
	if err := e.store.DB.QueryRow(`SELECT PurchaseDate FROM PurchaseInvoices WHERE PurchaseID=?`, idStr).
		Scan(&date); err != nil {
		t.Fatalf("saved purchase date: %v (loc=%q)", err, loc)
	}
	if date != "2026-06-15" {
		t.Fatalf("saved purchase date = %q, want 2026-06-15", date)
	}
}

// TestM1Fix1_PurchaseDateInvalidFallsBackToToday (F3): an invalid
// submitted date on the error re-render falls back to today, never to
// a garbage value.
func TestM1Fix1_PurchaseDateInvalidFallsBackToToday(t *testing.T) {
	e, admin, vid, _ := m1Fix1PurchaseSetup(t)
	form := url.Values{
		"vendor_id":     {fmt.Sprintf("%d", vid)},
		"product":       {"زيت"},
		"qty":           {"100001"},
		"price":         {"10.00"},
		"purchase_date": {"2026-02-30"},
		"paid":          {"0.00"},
		"method":        {"Visa"},
	}
	code, html := e.postForm(admin, "/purchases/new", form)
	if code != http.StatusOK {
		t.Fatalf("POST: want 200 re-render, got %d", code)
	}
	if strings.Contains(html, `value="2026-02-30"`) {
		t.Fatal("re-render kept the invalid date 2026-02-30")
	}
	if !strings.Contains(html, `name="purchase_date" value="`) {
		t.Fatal("re-render has no purchase_date value at all")
	}
}

// TestM1Fix1_APINonStringPurchaseDateRefused (F5): a JSON number for
// purchase_date is refused 400 with an Arabic message, nothing saved.
func TestM1Fix1_APINonStringPurchaseDateRefused(t *testing.T) {
	e, admin, vid, pid := m1Fix1PurchaseSetup(t)
	before := e.queryInt(`SELECT COUNT(*) FROM PurchaseInvoices`)
	code, body := e.postJSON(admin, "/api/purchases", map[string]any{
		"vendor_id":     vid,
		"lines":         []map[string]any{{"product_id": pid, "qty": "1", "price": "10.00"}},
		"paid":          "0",
		"method":        "Visa",
		"purchase_date": 20260615,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("numeric purchase_date: want 400, got %d %v", code, body)
	}
	msg, _ := body["error"].(string)
	if msg == "" || !strings.Contains(msg, "تاريخ فاتورة الشراء") {
		t.Fatalf("400 error = %q, want an Arabic purchase-date message", msg)
	}
	if got := e.queryInt(`SELECT COUNT(*) FROM PurchaseInvoices`); got != before {
		t.Fatalf("numeric purchase_date saved %d invoices, want 0 new", got-before)
	}
	// A string date still works (no regression on the valid path).
	code, body = e.postJSON(admin, "/api/purchases", map[string]any{
		"vendor_id":     vid,
		"lines":         []map[string]any{{"product_id": pid, "qty": "1", "price": "10.00"}},
		"paid":          "0",
		"method":        "Visa",
		"purchase_date": "2026-06-15",
	})
	if code != http.StatusOK || body["ok"] != true {
		t.Fatalf("string purchase_date: want 200 ok, got %d %v", code, body)
	}
	pid2, _ := body["purchase_id"].(float64)
	var date string
	if err := e.store.DB.QueryRow(`SELECT PurchaseDate FROM PurchaseInvoices WHERE PurchaseID=?`,
		int64(pid2)).Scan(&date); err != nil {
		t.Fatal(err)
	}
	if date != "2026-06-15" {
		t.Fatalf("string-date purchase stored %q, want 2026-06-15", date)
	}
}
