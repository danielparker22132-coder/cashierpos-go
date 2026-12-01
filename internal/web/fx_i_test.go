// FX-I (wave-1 close-out, fix round 5) — pinned tests for three defects:
//
// M-B: the vendor pay-form purchase_id dropdown reset on an error
// re-render, silently retargeting the payment (general = oldest-first
// allocation) and dropping the per-invoice remaining cap.
// L-B: reports/canceled + reports/customer rendered a fabricated
// 00:00 for every invoice (substr(...,1,10) on full Now() stamps).
// L-C: returns error/preview renders wiped the from/to date filter,
// and the POST forms carried no filter at all.
//
// All three tests are live HTTP renders against readyEnv; they pin
// the exact user-visible behaviour, not internals.
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// fxiQueryString reads one string column (e.g. a stored datetime).
func fxiQueryString(t *testing.T, e *e2eEnv, query string, args ...any) string {
	t.Helper()
	var s string
	if err := e.store.DB.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return s
}

// fxiPayForm returns the vendor pay-form block of a vendor detail
// render (the page also carries an add-balance form with its own
// amount input, so assertions must not match the first amount input
// on the page blindly).
func fxiPayForm(t *testing.T, body string, vid int64) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<form method="post" action="/vendors/` + strconv.FormatInt(vid, 10) + `/pay".*?</form>`).FindString(body)
	if m == "" {
		t.Fatalf("vendor detail render has no pay form: %q", truncate(body, 400))
	}
	return m
}

// fxiSelectedPurchaseID extracts the selected purchase_id option value
// ("": the general option) from a pay-form block.
func fxiSelectedPurchaseID(t *testing.T, payForm string) string {
	t.Helper()
	sel := regexp.MustCompile(`(?s)<select name="purchase_id">.*?</select>`).FindString(payForm)
	if sel == "" {
		t.Fatal("pay form has no purchase_id select")
	}
	if m := regexp.MustCompile(`<option value="(\d+)" selected>`).FindStringSubmatch(sel); m != nil {
		return m[1]
	}
	if strings.Contains(sel, `<option value="" selected>`) {
		return ""
	}
	t.Fatalf("no selected purchase option in %q", truncate(sel, 400))
	return ""
}

// fxiPayAmountValue extracts the pay-form amount input value.
func fxiPayAmountValue(t *testing.T, payForm string) string {
	t.Helper()
	m := regexp.MustCompile(`name="amount"[^>]*value="([^"]*)"`).FindStringSubmatch(payForm)
	if m == nil {
		t.Fatalf("pay form has no amount value: %q", truncate(payForm, 400))
	}
	return m[1]
}

// fxiMakePurchase creates one unpaid purchase invoice for a vendor and
// returns its PurchaseID. qty units at price EGP each.
func fxiMakePurchase(t *testing.T, e *e2eEnv, admin *http.Client, vid, prodID int64, qty, price string) int64 {
	t.Helper()
	code, data := e.postJSON(admin, "/api/purchases", map[string]any{
		"vendor_id": vid,
		"lines":     []map[string]any{{"product_id": prodID, "qty": qty, "price": price}},
		"paid": "0", "method": "Visa",
	})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("create purchase: want 200 ok, got %d %v", code, data)
	}
	id, _ := data["purchase_id"].(float64)
	return int64(id)
}

// TestFXI_VendorPayKeepsEarmarkedInvoice (M-B): vendor with invoice A
// (remaining 200.00) + B (remaining 100.00), balance 300.00.
// POST pay 150.00/Visa/purchase_id=B is refused by the earmarked cap;
// the error render keeps the amount AND has B selected; resubmitting
// the render's own values is still refused with B selected (the guard
// survives the round-trip); a parse-error leg keeps B selected too;
// a 50.00 earmarked payment to B succeeds (B 100→50, A stays 200);
// a fresh GET defaults to the general option.
func TestFXI_VendorPayKeepsEarmarkedInvoice(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	code, data := e.postJSON(admin, "/api/vendors", map[string]any{"name": "مورد FX-I"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("create vendor: want 200 ok, got %d %v", code, data)
	}
	vid, _ := data["vendor_id"].(float64)
	prodID := e.createProduct(admin, "FXI-1", "سكر", "15.00", "100")
	invA := fxiMakePurchase(t, e, admin, int64(vid), prodID, "20", "10.00")
	invB := fxiMakePurchase(t, e, admin, int64(vid), prodID, "10", "10.00")
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, int64(vid)); got != 30000 {
		t.Fatalf("vendor balance = %d, want 30000", got)
	}
	remaining := func(id int64) int64 {
		return e.queryInt(`SELECT RemainingAmount FROM PurchaseInvoices WHERE PurchaseID=?`, id)
	}
	if remaining(invA) != 20000 || remaining(invB) != 10000 {
		t.Fatalf("remaining A=%d B=%d, want 20000/10000", remaining(invA), remaining(invB))
	}
	payPath := fmt.Sprintf("/vendors/%d/pay", int64(vid))
	detailPath := fmt.Sprintf("/vendors/%d", int64(vid))

	// Fresh GET defaults to the general option: no invoice selected.
	code, body := e.get(admin, detailPath)
	if code != http.StatusOK {
		t.Fatalf("GET %s: want 200, got %d", detailPath, code)
	}
	payForm := fxiPayForm(t, body, int64(vid))
	if got := fxiSelectedPurchaseID(t, payForm); got != "" {
		t.Fatalf("fresh GET: selected purchase_id = %q, want general (empty)", got)
	}

	// 150.00 earmarked to B (remaining 100.00) is refused by the cap.
	pay := func(amount, purchaseID string) (int, string) {
		return e.postForm(admin, payPath, url.Values{
			"amount": {amount}, "method": {"Visa"}, "notes": {""},
			"purchase_id": {purchaseID},
		})
	}
	code, body = pay("150.00", strconv.FormatInt(invB, 10))
	if code != http.StatusOK {
		t.Fatalf("over-cap pay: want 200 error render, got %d", code)
	}
	if !strings.Contains(body, "يتجاوز المتبقي على فاتورة الشراء") {
		t.Fatalf("over-cap pay lacks the cap message: %q", truncate(body, 300))
	}
	payForm = fxiPayForm(t, body, int64(vid))
	if got := fxiPayAmountValue(t, payForm); got != "150.00" {
		t.Fatalf("error render amount = %q, want 150.00", got)
	}
	if got := fxiSelectedPurchaseID(t, payForm); got != strconv.FormatInt(invB, 10) {
		t.Fatalf("error render selected purchase_id = %q, want B=%d", got, invB)
	}
	if !strings.Contains(payForm, `<option value="Visa" selected>`) {
		t.Fatal("error render must keep the Visa method selected")
	}
	if remaining(invA) != 20000 || remaining(invB) != 10000 {
		t.Fatalf("refused pay moved money: A=%d B=%d", remaining(invA), remaining(invB))
	}

	// Round-trip: resubmit exactly the values the error render shows.
	// The earmarked cap must still refuse, with B still selected.
	code, body = pay(fxiPayAmountValue(t, payForm), fxiSelectedPurchaseID(t, payForm))
	if code != http.StatusOK || !strings.Contains(body, "يتجاوز المتبقي على فاتورة الشراء") {
		t.Fatalf("round-trip resubmission: want 200 + cap refusal, got %d %q", code, truncate(body, 200))
	}
	payForm = fxiPayForm(t, body, int64(vid))
	if got := fxiSelectedPurchaseID(t, payForm); got != strconv.FormatInt(invB, 10) {
		t.Fatalf("round-trip render selected purchase_id = %q, want B=%d", got, invB)
	}

	// Parse-error leg (amount=abc, purchase_id=B) keeps B selected.
	code, body = e.postForm(admin, payPath, url.Values{
		"amount": {"abc"}, "method": {"Visa"}, "purchase_id": {strconv.FormatInt(invB, 10)},
	})
	if code != http.StatusOK {
		t.Fatalf("parse-error pay: want 200 error render, got %d", code)
	}
	payForm = fxiPayForm(t, body, int64(vid))
	if got := fxiSelectedPurchaseID(t, payForm); got != strconv.FormatInt(invB, 10) {
		t.Fatalf("parse-error render selected purchase_id = %q, want B=%d", got, invB)
	}

	// Control: 50.00 earmarked to B succeeds; B 100→50, A stays 200.
	code, loc, _ := e.postFormLoc(admin, payPath, url.Values{
		"amount": {"50.00"}, "method": {"Visa"}, "purchase_id": {strconv.FormatInt(invB, 10)},
	})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, detailPath) {
		t.Fatalf("earmarked 50 pay: want 303 to %s, got %d loc=%q", detailPath, code, loc)
	}
	if remaining(invB) != 5000 || remaining(invA) != 20000 {
		t.Fatalf("after earmarked pay: A=%d B=%d, want 20000/5000", remaining(invA), remaining(invB))
	}
}

// TestFXI_ReportsShowRealTime (L-B): a sale + cancel at a real
// non-midnight time renders the REAL time on both /reports/canceled
// and /reports/customer — never a fabricated 00:00. A second,
// deterministic leg pins 12:51 via a directly inserted canceled
// invoice, so the assertion does not depend on the clock.
func TestFXI_ReportsShowRealTime(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	manager := e.managerClient()
	today := store.Today()

	// Real sale (customer 1) + cancel, both stamped with Now().
	invID, _, _ := r2fixPreviewSale(t, e, admin)
	code, data := e.postJSON(manager, fmt.Sprintf("/api/sales/%d/cancel", invID), map[string]any{"reason": "إلغاء FX-I"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("cancel invoice: want 200 ok, got %d %v", code, data)
	}
	canceledAt := fxiQueryString(t, e, `SELECT CanceledAt FROM Invoices WHERE InvoiceID=?`, invID)
	if len(canceledAt) < 16 {
		t.Fatalf("CanceledAt = %q, want a full datetime", canceledAt)
	}
	wantReal := canceledAt[11:16] + " | " + canceledAt[:10]

	// Deterministic 12:51 canceled invoice for customer 1.
	_, err := e.store.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,CustomerID,TotalAmount,NetAmount,PaidAmount,RemainingAmount,PaymentMethod,InvoiceDate,IsCanceled,CanceledAt,CanceledBy,CancelReason)
		VALUES(9001,1,10000,10000,0,10000,'Cash',?,1,?,'admin','إلغاء FX-I')`, today+" 12:51:00", today+" 12:51:00")
	if err != nil {
		t.Fatal(err)
	}
	want1251 := "12:51 | " + today

	rangeQ := "?from=" + today + "&to=" + today
	code, body := e.get(admin, "/reports/canceled"+rangeQ)
	if code != http.StatusOK {
		t.Fatalf("GET /reports/canceled: want 200, got %d", code)
	}
	if !strings.Contains(body, wantReal) {
		t.Fatalf("canceled report must show the real cancel time %q: %q", wantReal, truncate(body, 500))
	}
	if !strings.Contains(body, want1251) {
		t.Fatalf("canceled report must show 12:51: %q", truncate(body, 500))
	}
	if canceledAt[11:13] != "00" && strings.Contains(body, "00:00 | "+today) {
		t.Fatalf("canceled report still fabricates 00:00 for today: %q", truncate(body, 500))
	}

	code, body = e.get(admin, "/reports/customer?customer_id=1"+strings.Replace(rangeQ, "?", "&", 1))
	if code != http.StatusOK {
		t.Fatalf("GET /reports/customer: want 200, got %d", code)
	}
	if !strings.Contains(body, wantReal) {
		t.Fatalf("customer report must show the real sale time %q: %q", wantReal, truncate(body, 500))
	}
	if !strings.Contains(body, want1251) {
		t.Fatalf("customer report must show 12:51: %q", truncate(body, 500))
	}
	if canceledAt[11:13] != "00" && strings.Contains(body, "00:00 | "+today) {
		t.Fatalf("customer report still fabricates 00:00 for today: %q", truncate(body, 500))
	}
}

// TestFXI_ReturnsFilterSurvivesErrorAndPreview (L-C): with a real
// return dated today in the DB, a failing POST and a preview-success
// POST must render the carried from/to values AND keep the returns
// list filtered to that range — a narrow range excludes today's
// return, the wide range includes it.
func TestFXI_ReturnsFilterSurvivesErrorAndPreview(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	invID, pid1, pid2 := r2fixPreviewSale(t, e, admin)
	// Seed one real return dated today.
	code, loc, _ := e.postFormLoc(admin, "/returns", r2fixPreviewForm(invID, pid1, pid2))
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/returns") {
		t.Fatalf("seed return: want 303 to /returns, got %d loc=%q", code, loc)
	}
	invNum := e.queryInt(`SELECT InvoiceNumber FROM Invoices WHERE InvoiceID=?`, invID)

	// The GET render carries the filter into both POST forms as
	// hidden inputs (the partial form AND the /returns/all form —
	// the preview button submits via formaction, so an action query
	// would not survive it).
	code, body := e.get(admin, "/returns?from=2026-01-01&to=2026-12-31")
	if code != http.StatusOK {
		t.Fatalf("GET /returns: want 200, got %d", code)
	}
	for _, h := range []string{
		`<input type="hidden" name="from" value="2026-01-01">`,
		`<input type="hidden" name="to" value="2026-12-31">`,
	} {
		if n := strings.Count(body, h); n != 2 {
			t.Fatalf("returns page must carry hidden %q in BOTH post forms, found %d", h, n)
		}
	}

	// Wide range, failing POST (product_id=abc): filter values kept,
	// today's return stays listed.
	failForm := func(from, to string) url.Values {
		return url.Values{
			"invoice_id": {strconv.FormatInt(invID, 10)},
			"reason":     {"سبب تجريبي"}, "method": {"Visa"}, "condition": {"good"},
			"product_id": {"abc"}, "qty": {"1"},
			"from": {from}, "to": {to},
		}
	}
	code, body = e.postForm(admin, "/returns", failForm("2026-01-01", "2026-12-31"))
	if code != http.StatusOK {
		t.Fatalf("failing POST: want 200 error render, got %d", code)
	}
	if !strings.Contains(body, "رقم المنتج غير صحيح") {
		t.Fatalf("failing POST lacks the parse error: %q", truncate(body, 300))
	}
	for _, want := range []string{
		`<input type="date" name="from" value="2026-01-01">`,
		`<input type="date" name="to" value="2026-12-31">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("error render lost the filter input %q", want)
		}
	}
	if strings.Contains(body, "لا توجد مرتجعات في الفترة") {
		t.Fatal("wide-range error render must still list today's return")
	}
	if !strings.Contains(body, strconv.FormatInt(invNum, 10)) {
		t.Fatalf("wide-range error render must list today's return (invoice %d)", invNum)
	}

	// Narrow range, failing POST: filter values kept AND the list is
	// filtered — today's return is excluded. (Pre-fix the render
	// defaulted to today, so the return would still show.)
	code, body = e.postForm(admin, "/returns", failForm("2000-01-01", "2000-01-31"))
	if code != http.StatusOK {
		t.Fatalf("narrow failing POST: want 200, got %d", code)
	}
	for _, want := range []string{
		`<input type="date" name="from" value="2000-01-01">`,
		`<input type="date" name="to" value="2000-01-31">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("narrow error render lost the filter input %q", want)
		}
	}
	if !strings.Contains(body, "لا توجد مرتجعات في الفترة") {
		t.Fatalf("narrow-range error render must show an empty filtered list: %q", truncate(body, 500))
	}

	// Preview-success render keeps the narrow filter too (pid1 still
	// has 2 units available: sold 3, returned 1).
	previewForm := url.Values{
		"invoice_id": {strconv.FormatInt(invID, 10)},
		"reason":     {"سبب تجريبي"}, "method": {"Visa"}, "condition": {"good"},
		"product_id": {strconv.FormatInt(pid1, 10)}, "qty": {"1"},
		"from": {"2000-01-01"}, "to": {"2000-01-31"},
	}
	code, body = e.postForm(admin, "/returns/preview", previewForm)
	if code != http.StatusOK {
		t.Fatalf("preview POST: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "معاينة المرتجع") {
		t.Fatalf("preview render lacks the preview block: %q", truncate(body, 300))
	}
	for _, want := range []string{
		`<input type="date" name="from" value="2000-01-01">`,
		`<input type="date" name="to" value="2000-01-31">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("preview render lost the filter input %q", want)
		}
	}
	if !strings.Contains(body, "لا توجد مرتجعات في الفترة") {
		t.Fatalf("preview render must keep the list filtered to the range: %q", truncate(body, 500))
	}
}
