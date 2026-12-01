// FX-F (wave-1 close-out, fix2) — R3 closing re-review UI findings.
//
// F1 (M): a mistyped/zero product_id or a zero qty on the partial-return
// form was silently dropped by parseReturnLines, so the service-error
// leg re-rendered 3 blank rows and the user had to retype everything.
// The fix names the bad row (parse error) and falls back to the raw
// form values whenever the parsed list is empty, so the typed values
// survive every error leg. A row with BOTH fields blank stays an
// ignored empty row.
// F4 (L): vendor pay / add-balance error renders reset the typed
// amount, method, reason and notes. The fix passes the submitted
// values through renderVendorDetailErr and binds them in the
// template, on both parse-error and service-error legs of both forms.
// The pay form's BalanceEGP pay-in-full prefill stands when nothing
// was typed for pay, and each form's values never leak into the other.
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestFXF_ReturnBadLinesSurvive: every mistyped line stays visible on
// its error leg — product_id=abc, product_id=0, qty=0 — on both the
// execute and the preview legs; a bad row does not wipe a good row;
// all-blank rows are still ignored; the valid flow is unchanged.
func TestFXF_ReturnBadLinesSurvive(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	invID, pid1, _ := r2fixPreviewSale(t, e, admin)
	inv := strconv.FormatInt(invID, 10)
	p1 := strconv.FormatInt(pid1, 10)

	noReturns := func(t *testing.T, leg string) {
		t.Helper()
		if n := e.queryInt(`SELECT COUNT(*) FROM Returns WHERE InvoiceID=?`, invID); n != 0 {
			t.Fatalf("%s: error leg wrote %d return rows", leg, n)
		}
	}

	// Leg 1 — execute, product_id=abc: the typed value survives and
	// the message names the bad product id.
	code, body := e.postForm(admin, "/returns", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {"abc"}, "qty": {"1"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg 1 product_id=abc: want 200 (error page), got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<input name="product_id" inputmode="numeric" value="abc">`,
		`رقم المنتج غير صحيح`,
		`<input name="reason" required value="سبب تجريبي">`,
		`<option value="Visa" selected>`,
		`<option value="damaged" selected>`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("leg 1 product_id=abc: error render lost %q", w)
		}
	}
	noReturns(t, "leg 1")

	// Leg 2 — preview, product_id=abc: same survival on the preview leg.
	code, body = e.postForm(admin, "/returns/preview", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {"abc"}, "qty": {"1"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg 2 preview product_id=abc: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, `<input name="product_id" inputmode="numeric" value="abc">`) {
		t.Errorf("leg 2 preview: typed product_id 'abc' not shown in the re-render")
	}
	if !strings.Contains(body, `رقم المنتج غير صحيح`) {
		t.Errorf("leg 2 preview: error must name the bad product id: %q", truncate(body, 300))
	}
	noReturns(t, "leg 2")

	// Leg 3 — execute, product_id=0: the typed zero survives.
	code, body = e.postForm(admin, "/returns", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {"0"}, "qty": {"1"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg 3 product_id=0: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, `<input name="product_id" inputmode="numeric" value="0">`) {
		t.Errorf("leg 3 product_id=0: typed zero not shown in the re-render")
	}
	if !strings.Contains(body, `رقم المنتج غير صحيح`) {
		t.Errorf("leg 3 product_id=0: error must name the bad product id: %q", truncate(body, 300))
	}
	noReturns(t, "leg 3")

	// Leg 4 — execute, qty=0: the typed zero qty survives.
	code, body = e.postForm(admin, "/returns", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {p1}, "qty": {"0"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg 4 qty=0: want 200, got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<input name="product_id" inputmode="numeric" value="` + p1 + `">`,
		`<input name="qty" inputmode="decimal" value="0">`,
		`أكبر من صفر`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("leg 4 qty=0: error render lost %q", w)
		}
	}
	noReturns(t, "leg 4")

	// Leg 5 — execute, one good row + one bad row: the bad row must
	// not wipe the good row from the re-render.
	code, body = e.postForm(admin, "/returns", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {p1, "abc"}, "qty": {"1", "1"},
	})
	if code != http.StatusOK {
		t.Fatalf("leg 5 mixed rows: want 200, got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<input name="product_id" inputmode="numeric" value="` + p1 + `">`,
		`<input name="product_id" inputmode="numeric" value="abc">`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("leg 5 mixed rows: error render lost %q", w)
		}
	}
	noReturns(t, "leg 5")

	// Leg 6 — execute, all three rows blank: still ignored (the
	// service's own empty-list error, not a parse error), and the
	// render stays 3 blank rows with no crash.
	code, body = e.postForm(admin, "/returns", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Visa"},
		"condition": {"damaged"}, "product_id": {"", "", ""}, "qty": {"", "", ""},
	})
	if code != http.StatusOK {
		t.Fatalf("leg 6 all-blank: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "لا توجد كمية متاحة للمرتجع") {
		t.Fatalf("leg 6 all-blank: want the empty-list service error, got %q", truncate(body, 300))
	}
	noReturns(t, "leg 6")

	// Leg 7 — valid flow unchanged: a good single line executes.
	code, loc, _ := e.postFormLoc(admin, "/returns", url.Values{
		"invoice_id": {inv}, "reason": {"سبب تجريبي"}, "method": {"Cash"},
		"condition": {"good"}, "product_id": {p1}, "qty": {"1"},
	})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/returns") {
		t.Fatalf("leg 7 valid execute: want 303 to /returns, got %d loc=%q", code, loc)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM Returns WHERE InvoiceID=?`, invID); n != 1 {
		t.Fatalf("leg 7 valid execute: return rows = %d, want 1", n)
	}
}

// TestFXF_VendorPayErrorKeepsTypedValues: pay parse errors and
// service errors (over-balance) keep the typed amount, method and
// notes; the pay-in-full prefill (BalanceEGP) stands on a fresh
// render; a pay error never prefills the add-balance form.
func TestFXF_VendorPayErrorKeepsTypedValues(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	vid := m3CreateVendor(t, e, admin, "مورد إف-إكس-إف سداد")
	payPath := fmt.Sprintf("/vendors/%d/pay", vid)
	detailPath := fmt.Sprintf("/vendors/%d", vid)
	// Seed a 100.00 balance so the pay form renders.
	code, data := e.postJSON(admin, fmt.Sprintf("/api/vendors/%d/add-balance", vid),
		map[string]any{"amount": "100", "reason": "رصيد افتتاحي"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("seed balance: want 200 ok, got %d %v", code, data)
	}

	// Fresh render: the pay amount is prefilled with the full balance.
	code, body := e.get(admin, detailPath)
	if code != http.StatusOK {
		t.Fatalf("GET detail: want 200, got %d", code)
	}
	if !strings.Contains(body, `<input name="amount" inputmode="decimal" required value="100.00">`) {
		t.Fatalf("fresh render: pay amount must prefill the 100.00 balance: %q", truncate(body, 400))
	}

	// Parse error: amount=abc keeps amount, method and notes; the
	// add-balance amount input stays empty (no cross-form leak).
	code, body = e.postForm(admin, payPath, url.Values{
		"amount": {"abc"}, "method": {"Visa"}, "notes": {"ملاحظة سداد"},
	})
	if code != http.StatusOK {
		t.Fatalf("pay parse error: want 200 (error page), got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<input name="amount" inputmode="decimal" required value="abc">`,
		`<option value="Visa" selected>`,
		`<input name="notes" value="ملاحظة سداد">`,
		`<input name="amount" inputmode="decimal" required value="">`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("pay parse error: error render lost %q", w)
		}
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 10000 {
		t.Fatalf("pay parse error moved the balance to %d", got)
	}

	// Service error: 500.00 exceeds the 100.00 balance — the typed
	// values survive the service leg too.
	code, body = e.postForm(admin, payPath, url.Values{
		"amount": {"500"}, "method": {"Vodafone Cash"}, "notes": {"ملاحظة زائدة"},
	})
	if code != http.StatusOK {
		t.Fatalf("pay service error: want 200 (error page), got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`لا يمكن سداد مبلغ أكبر من مديونية المورد`,
		`<input name="amount" inputmode="decimal" required value="500">`,
		`<option value="Vodafone Cash" selected>`,
		`<input name="notes" value="ملاحظة زائدة">`,
		`<input name="amount" inputmode="decimal" required value="">`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("pay service error: error render lost %q", w)
		}
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 10000 {
		t.Fatalf("pay service error moved the balance to %d", got)
	}
}

// TestFXF_VendorAddBalanceErrorKeepsTypedValues: add-balance parse
// errors (sub-piastre) and service errors (over-cap) keep the typed
// amount and reason; the pay form keeps its BalanceEGP prefill on an
// add-balance error (no cross-form leak).
func TestFXF_VendorAddBalanceErrorKeepsTypedValues(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	vid := m3CreateVendor(t, e, admin, "مورد إف-إكس-إف رصيد")
	addPath := fmt.Sprintf("/vendors/%d/add-balance", vid)
	// Seed a 100.00 balance so the pay form renders alongside.
	code, data := e.postJSON(admin, fmt.Sprintf("/api/vendors/%d/add-balance", vid),
		map[string]any{"amount": "100", "reason": "رصيد افتتاحي"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("seed balance: want 200 ok, got %d %v", code, data)
	}

	// Parse error: 10.005 is sub-piastre — amount and reason survive.
	code, body := e.postForm(admin, addPath, url.Values{
		"amount": {"10.005"}, "reason": {"رصيد افتتاحي"},
	})
	if code != http.StatusOK {
		t.Fatalf("add-balance parse error: want 200 (error page), got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`<input name="amount" inputmode="decimal" required value="10.005">`,
		`<input name="reason" required value="رصيد افتتاحي">`,
		// The pay form was not submitted: its prefill stands.
		`<input name="amount" inputmode="decimal" required value="100.00">`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("add-balance parse error: error render lost %q", w)
		}
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 10000 {
		t.Fatalf("add-balance parse error moved the balance to %d", got)
	}

	// Service error: 10000001 exceeds the 10,000,000 cap — the typed
	// amount and reason survive the service leg too.
	code, body = e.postForm(admin, addPath, url.Values{
		"amount": {"10000001"}, "reason": {"سبب كبير"},
	})
	if code != http.StatusOK {
		t.Fatalf("add-balance service error: want 200 (error page), got %d body=%q", code, truncate(body, 300))
	}
	for _, w := range []string{
		`الحد الأقصى`,
		`<input name="amount" inputmode="decimal" required value="10000001">`,
		`<input name="reason" required value="سبب كبير">`,
		`<input name="amount" inputmode="decimal" required value="100.00">`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("add-balance service error: error render lost %q", w)
		}
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 10000 {
		t.Fatalf("add-balance service error moved the balance to %d", got)
	}
	if got := e.queryInt(`SELECT COUNT(*) FROM VendorBalanceAdjustments WHERE VendorID=? AND Amount>10000`, vid); got != 0 {
		t.Fatalf("add-balance service error wrote %d adjustments", got)
	}
}
