// Package web_test — FX-E (wave-1 close-out, fix2) pinned tests.
//
// #1 vendor pay/add-balance parse errors re-render the vendor DETAIL
// page (same Data as the service-error leg), never the vendors list.
// #2 every returns error leg repopulates the submitted form values
// (raw values on parse errors, so the invalid value itself is shown).
// #3 purchase-form error re-renders repopulate everything submitted.
// #4 the touched templates render no HH:MM:SS timestamps (the
// program-wide no-seconds law, via the ledgerTime template func).
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestFXE_VendorPayParseErrorRendersDetail: a bad amount on the pay
// form (POST /vendors/{id}/pay) re-renders vendors_detail.html —
// the add-balance form stays visible and the vendors-list <h1> is
// absent — exactly like the add-balance parse error in #1.
func TestFXE_VendorPayParseErrorRendersDetail(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	vid := m3CreateVendor(t, e, admin, "مورد سداد خطأ")
	code, body := e.postForm(admin, fmt.Sprintf("/vendors/%d/pay", vid),
		url.Values{"amount": {"abc"}, "method": {"Cash"}, "notes": {""}})
	if code != http.StatusOK {
		t.Fatalf("POST pay bad amount: want 200 (error page), got %d", code)
	}
	if !strings.Contains(body, "إضافة رصيد") {
		t.Fatalf("pay parse error: detail page must keep the add-balance form: %q", truncate(body, 300))
	}
	if !strings.Contains(body, fmt.Sprintf("<h1>المورد: %s</h1>", "مورد سداد خطأ")) {
		t.Fatalf("pay parse error: detail <h1> missing: %q", truncate(body, 300))
	}
	if strings.Contains(body, "<h1>الموردون</h1>") {
		t.Fatalf("pay parse error: landed on the vendors list instead of the detail page")
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 0 {
		t.Fatalf("pay parse error moved the balance to %d", got)
	}
}

// TestFXE_ReturnErrorRepopulatesForm: all five returns error legs
// keep the submitted values — bad invoice id, bad qty, PreviewReturn
// error on a missing invoice, execute on a missing invoice, and
// full-return on a missing invoice. Reason, product/qty lines and
// the damaged condition must survive every leg.
func TestFXE_ReturnErrorRepopulatesForm(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	invID, pid1, pid2 := r2fixPreviewSale(t, e, admin)

	kept := func(t *testing.T, body, leg string) {
		t.Helper()
		for _, w := range []string{
			`<input name="reason" required value="سبب تجريبي">`,
			`<option value="Visa" selected>`,
			`<option value="damaged" selected>`,
			`<input name="product_id" inputmode="numeric" value="` + strconv.FormatInt(pid1, 10) + `">`,
			`<input name="qty" inputmode="decimal" value="1">`,
		} {
			if !strings.Contains(body, w) {
				t.Errorf("%s: error render lost %q", leg, w)
			}
		}
		if strings.Contains(body, `<option value="good" selected>`) {
			t.Errorf("%s: condition reset to good on a damaged error render", leg)
		}
	}

	// Leg A — execute, bad invoice id: the typed id itself is shown.
	code, body := e.postForm(admin, "/returns", url.Values{
		"invoice_id": {"abc"}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {strconv.FormatInt(pid1, 10)}, "qty": {"1"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg A bad invoice id: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "رقم الفاتورة مطلوب") {
		t.Fatalf("leg A: error text missing: %q", truncate(body, 300))
	}
	if !strings.Contains(body, `value="abc"`) {
		t.Errorf("leg A: typed invoice id 'abc' not shown in the re-render")
	}
	kept(t, body, "leg A")

	// Leg B — execute, bad qty: the invalid qty itself is shown.
	code, body = e.postForm(admin, "/returns", url.Values{
		"invoice_id": {strconv.FormatInt(invID, 10)}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {strconv.FormatInt(pid1, 10)}, "qty": {"xx"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg B bad qty: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, `value="xx"`) {
		t.Errorf("leg B: typed qty 'xx' not shown in the re-render")
	}
	// Reason/product/condition kept; the qty assertion differs (xx, not 1).
	for _, w := range []string{
		`<input name="reason" required value="سبب تجريبي">`,
		`<option value="Visa" selected>`,
		`<option value="damaged" selected>`,
		`<input name="product_id" inputmode="numeric" value="` + strconv.FormatInt(pid1, 10) + `">`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("leg B: error render lost %q", w)
		}
	}

	// Leg C — preview, missing invoice: PreviewReturn errors, form kept.
	code, body = e.postForm(admin, "/returns/preview", url.Values{
		"invoice_id": {"99999"}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {strconv.FormatInt(pid1, 10), strconv.FormatInt(pid2, 10)}, "qty": {"1", "2"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg C preview missing invoice: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if strings.Contains(body, "معاينة المرتجع") {
		t.Fatalf("leg C: preview section rendered for a missing invoice")
	}
	kept(t, body, "leg C")
	if !strings.Contains(body, `value="99999"`) {
		t.Errorf("leg C: invoice id 99999 not shown in the re-render")
	}

	// Leg D — execute, missing invoice: service error, form kept.
	code, body = e.postForm(admin, "/returns", url.Values{
		"invoice_id": {"99999"}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {strconv.FormatInt(pid1, 10)}, "qty": {"1"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg D execute missing invoice: want 200, got %d body=%q", code, truncate(body, 300))
	}
	kept(t, body, "leg D")
	if n := e.queryInt(`SELECT COUNT(*) FROM Returns WHERE InvoiceID=?`, 99999); n != 0 {
		t.Fatalf("leg D: missing-invoice execute wrote %d return rows", n)
	}

	// Leg E — full return, missing invoice: reason/condition kept.
	code, body = e.postForm(admin, "/returns/all", url.Values{
		"invoice_id": {"99999"}, "reason": {"سبب كامل"}, "method": {"Visa"}, "condition": {"damaged"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg E full-return missing invoice: want 200, got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<input name="reason" required value="سبب كامل">`,
		`<option value="Visa" selected>`,
		`<option value="damaged" selected>`,
		`value="99999"`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("leg E: error render lost %q", w)
		}
	}
	if strings.Contains(body, `<option value="good" selected>`) {
		t.Errorf("leg E: condition reset to good on a damaged full-return error")
	}
}

// TestFXE_PurchaseFormErrorRepopulates: probe U4's exact case — POST
// /purchases/new with vendor + purchase_date + due_date + a product
// line + notes + paid=abc errors, and the re-render keeps the due
// date, the purchase date, the product line, the notes, the paid
// value as typed, the method, and the vendor selected.
func TestFXE_PurchaseFormErrorRepopulates(t *testing.T) {
	e, admin, _, _ := fix25BEnv(t)
	vid := fix25BVendor(t, e, admin, "مورد إكس-إي")
	e.createProduct(admin, "PF-E1", "سكر", "15.00", "100")

	code, body := e.postForm(admin, "/purchases/new", url.Values{
		"vendor_id": {fmt.Sprint(vid)}, "purchase_date": {"2026-11-15"}, "due_date": {"2026-12-20"},
		"product": {"سكر"}, "qty": {"2"}, "price": {"10.00"},
		"paid": {"abc"}, "method": {"Visa"}, "notes": {"ملاحظة تجريبية"},
	})
	if code != http.StatusOK {
		t.Fatalf("POST /purchases/new paid=abc: want 200 (error page), got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<option value="` + fmt.Sprint(vid) + `" selected>`,
		`value="2026-12-20"`,
		`value="2026-11-15"`,
		`value="سكر"`,
		`value="2"`,
		`value="10.00"`,
		// No closing ">" — the paid input also carries the M7
		// title= tooltip after the value; the repopulated value
		// itself is what this asserts.
		`<input name="paid" inputmode="decimal" value="abc"`,
		`<option value="Visa" selected>`,
		`value="ملاحظة تجريبية"`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("purchase error render lost %q", w)
		}
	}
	if n := purchaseFormCount(t, e); n != 0 {
		t.Fatalf("purchases created = %d, want 0 (paid=abc must save nothing)", n)
	}
}

// TestFXE_NoSecondsOnTouchedPages: live-render the four pages #4
// touched — returns, shifts, reports/canceled, reports/customer —
// and assert zero HH:MM:SS timestamps on each, with the
// "hh:mm | yyyy-MM-dd" shape present where a Now() stamp renders.
func TestFXE_NoSecondsOnTouchedPages(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cashier := e.cashierClient()
	manager := e.managerClient()

	// --- returns: a real return row (ReturnDate is a Now() stamp).
	invID, pid1, pid2 := r2fixPreviewSale(t, e, admin)
	code, loc, _ := e.postFormLoc(admin, "/returns", r2fixPreviewForm(invID, pid1, pid2))
	_ = loc
	if code != http.StatusSeeOther {
		t.Fatalf("execute return for seconds test: want 303, got %d", code)
	}
	code, body := e.get(admin, "/returns")
	if code != http.StatusOK {
		t.Fatalf("GET /returns: want 200, got %d", code)
	}
	if m := fxbSecondsRe.FindString(body); m != "" {
		t.Fatalf("returns page still renders seconds %q", m)
	}
	if !fxbLedgerTimeRe.MatchString(body) {
		t.Fatalf("returns page shows no \"hh:mm | yyyy-MM-dd\" date at all")
	}

	// --- shifts: the cashier's own open shift gets a cash-in
	// movement, a cash count reviewed by the manager, and an expense
	// — all three Now() stamps — then GET /shifts as the cashier.
	// (A cashier may only review a fellow cashier's count — FIX-3
	// L1 — so the manager reviews here, not the cashier.)
	shiftID := e.openShift(cashier, 10000)
	code, loc, _ = e.postFormLoc(cashier, "/cashbox/in", url.Values{
		"amount": {"500"}, "reason": {"إيداع تجريبي"}, "shift_id": {strconv.FormatInt(shiftID, 10)}})
	if code != http.StatusSeeOther {
		t.Fatalf("POST /cashbox/in: want 303, got %d loc=%q", code, loc)
	}
	code, loc, _ = e.postFormLoc(cashier, "/cashbox/count", url.Values{
		"amount": {"10500"}, "shift_id": {strconv.FormatInt(shiftID, 10)}, "notes": {"عد تجريبي"}})
	if code != http.StatusSeeOther {
		t.Fatalf("POST /cashbox/count: want 303, got %d loc=%q", code, loc)
	}
	countID := e.queryInt(`SELECT MAX(CountID) FROM CashCounts WHERE ShiftID=?`, shiftID)
	code, loc, _ = e.postFormLoc(manager, fmt.Sprintf("/cashbox/count/%d/review", countID),
		url.Values{"approve": {"1"}, "note": {"مراجعة تجريبية"}})
	if code != http.StatusSeeOther {
		t.Fatalf("POST cash-count review: want 303, got %d loc=%q", code, loc)
	}
	code, loc, _ = e.postFormLoc(cashier, "/expenses", url.Values{
		"description": {"مصروف تجريبي"}, "amount": {"100"}, "category": {"أخرى"}})
	if code != http.StatusSeeOther {
		t.Fatalf("POST /expenses: want 303, got %d loc=%q", code, loc)
	}
	code, body = e.get(cashier, "/shifts")
	if code != http.StatusOK {
		t.Fatalf("GET /shifts: want 200, got %d", code)
	}
	if m := fxbSecondsRe.FindString(body); m != "" {
		t.Fatalf("shifts page still renders seconds %q", m)
	}
	if !fxbLedgerTimeRe.MatchString(body) {
		t.Fatalf("shifts page shows no \"hh:mm | yyyy-MM-dd\" date at all")
	}
	// The reviewed row keeps its reviewer next to the stamp.
	if !regexp.MustCompile(`manager \d{2}:\d{2} \| \d{4}-\d{2}-\d{2}`).MatchString(body) {
		t.Fatalf("shifts page must show the manager reviewer with a no-seconds stamp: %q", truncate(body, 400))
	}

	// --- reports/canceled: cancel a fresh invoice, then render.
	prod := e.createProduct(admin, "PF-E2", "أرز", "20.00", "100")
	inv2, _ := e.cashSale(admin, prod, "1", 2000)
	code, data := e.postJSON(manager, fmt.Sprintf("/api/sales/%d/cancel", inv2), map[string]any{"reason": "إلغاء تجريبي"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("cancel invoice: want 200 ok, got %d %v", code, data)
	}
	code, body = e.get(admin, "/reports/canceled")
	if code != http.StatusOK {
		t.Fatalf("GET /reports/canceled: want 200, got %d", code)
	}
	if m := fxbSecondsRe.FindString(body); m != "" {
		t.Fatalf("canceled report still renders seconds %q", m)
	}
	if !fxbLedgerTimeRe.MatchString(body) {
		t.Fatalf("canceled report shows no \"hh:mm | yyyy-MM-dd\" date at all")
	}

	// --- reports/customer: customer 1 has the invoices above.
	code, body = e.get(admin, "/reports/customer?customer_id=1")
	if code != http.StatusOK {
		t.Fatalf("GET /reports/customer: want 200, got %d", code)
	}
	if m := fxbSecondsRe.FindString(body); m != "" {
		t.Fatalf("customer report still renders seconds %q", m)
	}
	if !fxbLedgerTimeRe.MatchString(body) {
		t.Fatalf("customer report shows no \"hh:mm | yyyy-MM-dd\" date at all")
	}
}
