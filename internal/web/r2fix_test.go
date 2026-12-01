// FX-A (wave-1 close-out, fix2) — returns preview repopulation (R2-F2).
//
// returnPreviewSubmit used to re-render returns.html with only
// {Returns, From, To} + Preview: every input came back blank and the
// condition select reset to good, so executing from the preview failed
// with "رقم الفاتورة مطلوب" unless everything was retyped — and a
// hurried re-entry could execute a DAMAGED return as good. The fix
// repopulates the form from the submitted values (invoice, reason,
// method, condition, product/qty lines). These tests pin it: the
// preview render must carry the submitted values, and executing with
// exactly the values parsed back out of that render must succeed —
// with the damaged condition surviving the round-trip.

package web_test

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// r2fixPreviewSale builds a two-line cash sale and returns its invoice
// id and the two product ids.
func r2fixPreviewSale(t *testing.T, e *e2eEnv, admin *http.Client) (invID, pid1, pid2 int64) {
	t.Helper()
	for i, name := range []string{"سكر", "زيت"} {
		res, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,BuyPrice,RetailPrice,Quantity,MinQuantity,IsActive)
			VALUES(?,1000,2000,100000,5,1)`, name)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if i == 0 {
			pid1 = id
		} else {
			pid2 = id
		}
	}
	e.openShift(admin, 10000)
	code, data := e.sell(admin, map[string]any{
		"customer_id": 1, "sale_type": "retail", "payment_method": "Cash",
		"allow_below_cost": true, "paid": 10000,
		"lines": []any{
			map[string]any{"product_id": pid1, "qty": "3", "unit_price": 2000},
			map[string]any{"product_id": pid2, "qty": "2", "unit_price": 2000},
		},
	})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("sale for preview: want 200 ok, got %d %v", code, data)
	}
	inv, _ := data["invoice_id"].(float64)
	return int64(inv), pid1, pid2
}

func r2fixPreviewForm(invID, pid1, pid2 int64) url.Values {
	return url.Values{
		"invoice_id": {strconv.FormatInt(invID, 10)},
		"reason":     {"سبب تجريبي"},
		"method":     {"Visa"},
		"condition":  {"damaged"},
		"product_id": {strconv.FormatInt(pid1, 10), strconv.FormatInt(pid2, 10)},
		"qty":        {"1", "2"},
	}
}

// TestR2Fix_ReturnPreviewRepopulatesForm: the preview render must carry
// the submitted invoice/reason/method/condition/lines as input values
// — in particular a damaged preview must re-render with damaged
// selected, not good.
func TestR2Fix_ReturnPreviewRepopulatesForm(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	invID, pid1, pid2 := r2fixPreviewSale(t, e, admin)
	code, body := e.postForm(admin, "/returns/preview", r2fixPreviewForm(invID, pid1, pid2))
	if code != http.StatusOK {
		t.Fatalf("POST /returns/preview: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "معاينة المرتجع") {
		t.Fatalf("preview render: no preview section in body %q", truncate(body, 300))
	}
	want := []string{
		`<input name="invoice_id" required inputmode="numeric" value="` + strconv.FormatInt(invID, 10) + `">`,
		`<input name="reason" required value="سبب تجريبي">`,
		`<option value="Visa" selected>`,
		`<option value="damaged" selected>`,
		`<input name="product_id" inputmode="numeric" value="` + strconv.FormatInt(pid1, 10) + `">`,
		`<input name="product_id" inputmode="numeric" value="` + strconv.FormatInt(pid2, 10) + `">`,
		`<input name="qty" inputmode="decimal" value="1">`,
		`<input name="qty" inputmode="decimal" value="2">`,
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("preview render: missing %q", w)
		}
	}
	if strings.Contains(body, `<option value="good" selected>`) {
		t.Errorf("preview render: condition reset to good on a damaged preview")
	}
	// The range branch rendered (submitted rows), not the blank-rows
	// fallback: the fallback's placeholder must be absent.
	if strings.Contains(body, `placeholder="مثال: 1"`) {
		t.Errorf("preview render: blank-rows fallback rendered instead of the submitted lines")
	}
}

var (
	r2fixInputValueRe = regexp.MustCompile(`name="([a-z_]+)"[^>]*?value="([^"]*)"`)
	r2fixSelectRe     = regexp.MustCompile(`(?s)<select name="([a-z_]+)">.*?</select>`)
	r2fixSelectedRe   = regexp.MustCompile(`value="([^"]+)" selected`)
)

// r2fixFormValues parses a rendered returns page back into the form
// values a browser would submit from it: every input with a value=
// plus the selected option of every select. It is the test's stand-in
// for the user pressing "تنفيذ المرتجع" on the preview render without
// retyping anything.
func r2fixFormValues(t *testing.T, body string) url.Values {
	t.Helper()
	v := url.Values{}
	for _, m := range r2fixInputValueRe.FindAllStringSubmatch(body, -1) {
		v.Add(m[1], m[2])
	}
	for _, m := range r2fixSelectRe.FindAllStringSubmatch(body, -1) {
		if sel := r2fixSelectedRe.FindStringSubmatch(m[0]); sel != nil {
			v.Set(m[1], sel[1])
		}
	}
	return v
}

// TestR2Fix_ReturnExecuteFromPreview: executing with exactly the values
// parsed back out of the preview render must succeed — and the damaged
// condition must survive (damaged lines do not restock).
func TestR2Fix_ReturnExecuteFromPreview(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	invID, pid1, pid2 := r2fixPreviewSale(t, e, admin)
	code, body := e.postForm(admin, "/returns/preview", r2fixPreviewForm(invID, pid1, pid2))
	if code != http.StatusOK {
		t.Fatalf("POST /returns/preview: want 200, got %d body=%q", code, truncate(body, 300))
	}
	vals := r2fixFormValues(t, body)
	if got := vals.Get("invoice_id"); got != strconv.FormatInt(invID, 10) {
		t.Fatalf("parsed invoice_id = %q, want %d", got, invID)
	}
	if got := vals.Get("reason"); got != "سبب تجريبي" {
		t.Fatalf("parsed reason = %q, want the submitted reason", got)
	}
	if got := vals.Get("method"); got != "Visa" {
		t.Fatalf("parsed method = %q, want Visa", got)
	}
	if got := vals.Get("condition"); got != "damaged" {
		t.Fatalf("parsed condition = %q, want damaged", got)
	}
	if got := vals["product_id"]; len(got) != 2 {
		t.Fatalf("parsed product_id = %v, want 2 lines", got)
	}
	if got := vals["qty"]; len(got) != 2 || got[0] != "1" || got[1] != "2" {
		t.Fatalf("parsed qty = %v, want [1 2]", got)
	}
	code, loc, execBody := e.postFormLoc(admin, "/returns", vals)
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/returns") {
		t.Fatalf("execute from preview: want 303 to /returns, got %d loc=%q body=%q", code, loc, truncate(execBody, 300))
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM Returns WHERE InvoiceID=?`, invID); n != 2 {
		t.Fatalf("Returns rows for invoice = %d, want 2", n)
	}
	var cond string
	if err := e.store.DB.QueryRow(`SELECT Condition FROM Returns WHERE InvoiceID=? LIMIT 1`, invID).Scan(&cond); err != nil {
		t.Fatal(err)
	}
	if cond != "damaged" {
		t.Fatalf("stored return condition = %q, want damaged", cond)
	}
	// Damaged lines never return to sellable stock: both products stay
	// at their post-sale quantities.
	if q := e.queryInt(`SELECT Quantity FROM Products WHERE ProductID=?`, pid1); q != 97000 {
		t.Fatalf("product 1 stock after damaged return = %d, want 97000 (post-sale)", q)
	}
	if q := e.queryInt(`SELECT Quantity FROM Products WHERE ProductID=?`, pid2); q != 98000 {
		t.Fatalf("product 2 stock after damaged return = %d, want 98000 (post-sale)", q)
	}
}

// ---- FX-C shift/sweep tests (merged from FX-C lane; FX-A tests above) ----
// B-M1/B-M2/B-M3 live render: a REAL manual sweep, then GET
// /shifts/stale-history — every close row has a ShiftID link +
// ShiftDate, no row labelled تلقائي for the manually-closed shift,
// exactly one row per closed shift, Details with no raw "شيفت رقم"
// text. B-L1: the shifts page links to the history page.
func TestR2Fix_ManualSweepHistoryLiveRender(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	code, body := e.postForm(admin, "/shifts/close-stale", url.Values{})
	if code != http.StatusOK {
		t.Fatalf("POST /shifts/close-stale: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "تم إغلاق 1 شيفت متأخر") {
		t.Fatalf("manual sweep notice missing: %q", truncate(body, 300))
	}
	if m4ShiftOpen(t, e, stale) {
		t.Fatal("manual sweep must close the stale shift")
	}
	code, body = e.get(admin, "/shifts/stale-history")
	if code != http.StatusOK {
		t.Fatalf("GET /shifts/stale-history: want 200, got %d", code)
	}
	if n := strings.Count(body, fmt.Sprintf("/shifts/%d", stale)); n != 1 {
		t.Fatalf("B: want exactly 1 history row linking shift %d, got %d links: %q", stale, n, truncate(body, 800))
	}
	if !strings.Contains(body, "<td>يدوي</td>") {
		t.Fatalf("B: manual close must render Rule يدوي: %q", truncate(body, 800))
	}
	if strings.Contains(body, "<td>تلقائي — يوم جديد</td>") {
		t.Fatalf("B-M3: manually-closed shift must not render as تلقائي: %q", truncate(body, 800))
	}
	if !strings.Contains(body, m4Yesterday()) {
		t.Fatalf("B-M1: history must show the shift date %s: %q", m4Yesterday(), truncate(body, 800))
	}
	if strings.Contains(body, "شيفت رقم") {
		t.Fatalf("B-M2: Details must not contain raw audit text: %q", truncate(body, 800))
	}
	if !strings.Contains(body, "المتوقع ") {
		t.Fatalf("B-M2: Details must preserve the money summary: %q", truncate(body, 800))
	}
	// B-L1: the shifts page links to the history page.
	code, body = e.get(admin, "/shifts")
	if code != http.StatusOK {
		t.Fatalf("GET /shifts: want 200, got %d", code)
	}
	if !strings.Contains(body, "/shifts/stale-history") {
		t.Fatalf("B-L1: shifts page must link the history page: %q", truncate(body, 500))
	}
}

// B-L2: a failed-only sweep renders only the failure — never
// "تم إغلاق 0 شيفت متأخر".
func TestR2Fix_FailedOnlySweepNotice(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cashID := e.userID["cashier"]
	res, err := e.store.DB.Exec(`INSERT INTO Shifts(UserID,UserName,ShiftDate,OpenTime,Status,OpeningBalance,IsOpen,SessionCount)
		VALUES(?,?,?,?,'Open',?,1,1)`, cashID, "cashier", m4Yesterday(),
		time.Now().Format("2006-01-02 15:04:05"), math.MaxInt64-1000)
	if err != nil {
		t.Fatalf("insert poisoned shift: %v", err)
	}
	id, _ := res.LastInsertId()
	if _, err := e.store.DB.Exec(`INSERT INTO CashBox(UserID,UserName,ShiftID,MovementType,Amount,Reason,MovementDate,AutoKind)
		VALUES(?,?,?,'in',5000,'manual in',?,'')`, cashID, "cashier", id,
		time.Now().Format("2006-01-02 15:04:05")); err != nil {
		t.Fatalf("poison cashbox: %v", err)
	}
	code, body := e.postForm(admin, "/shifts/close-stale", url.Values{})
	if code != http.StatusOK {
		t.Fatalf("POST /shifts/close-stale: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "فشل إغلاق 1 شيفت متأخر — لم يُغلق أي شيفت") {
		t.Fatalf("B-L2: failed-only notice missing: %q", truncate(body, 300))
	}
	if strings.Contains(body, "تم إغلاق 0 شيفت متأخر") {
		t.Fatalf("B-L2: must never render 'تم إغلاق 0 شيفت متأخر': %q", truncate(body, 300))
	}
	if !m4ShiftOpen(t, e, id) {
		t.Fatal("B-L2: poisoned shift must stay open after the failed sweep")
	}
}

// #10 (handler): while a real sweep is running, POST
// /shifts/close-stale renders the busy message — never "لا توجد
// شيفتات متأخرة لإغلاقها". The sweep is staged with 300 stale
// shifts; the test polls the DB until the sweep is observably
// mid-flight (some closed, some still open) before POSTing, so the
// interleaving is staged, not timed.
func TestR2Fix_BusySweepHandler(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cashID := e.userID["cashier"]
	const total = 300
	now := time.Now().Format("2006-01-02 15:04:05")
	for i := 0; i < total; i++ {
		if _, err := e.store.DB.Exec(`INSERT INTO Shifts(UserID,UserName,ShiftDate,OpenTime,Status,OpeningBalance,IsOpen,SessionCount)
			VALUES(?,?,?,?,'Open',10000,1,1)`, cashID, "cashier", m4Yesterday(), now); err != nil {
			t.Fatalf("insert stale %d: %v", i, err)
		}
	}
	done := make(chan struct{})
	go func() {
		_, _ = e.store.CloseAllStaleShifts(context.Background(), false, nil)
		close(done)
	}()
	// Wait until the sweep is observably mid-flight. 300 shifts take
	// seconds to close, so the 5 ms poll catches the window with a
	// wide margin; the poll (not a fixed sleep) is what makes the
	// staging self-calibrating rather than timed.
	midFlight := false
	deadline := time.After(30 * time.Second)
	for !midFlight {
		select {
		case <-done:
			t.Fatal("#10: background sweep finished before the test could POST mid-flight")
		case <-deadline:
			t.Fatal("#10: timed out waiting for the sweep to start")
		default:
		}
		var closed int
		if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM Shifts WHERE IsOpen=0`).Scan(&closed); err != nil {
			t.Fatalf("count closed: %v", err)
		}
		if closed > 0 && closed < total {
			midFlight = true
		} else {
			// 5 ms cadence: a 1 ms poll loop starves the sweep's
			// own writes on the shared-cache DB (table read locks).
			time.Sleep(5 * time.Millisecond)
		}
	}
	code, body := e.postForm(admin, "/shifts/close-stale", url.Values{})
	if code != http.StatusOK {
		t.Fatalf("POST /shifts/close-stale mid-sweep: want 200, got %d", code)
	}
	if !strings.Contains(body, "جارٍ إغلاق الشيفتات المتأخرة") {
		t.Fatalf("#10: busy message missing mid-sweep: %q", truncate(body, 300))
	}
	if strings.Contains(body, "لا توجد شيفتات متأخرة لإغلاقها") {
		t.Fatalf("#10: must never render 'لا توجد شيفتات متأخرة' for a busy sweep: %q", truncate(body, 300))
	}
	<-done
	var open int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM Shifts WHERE IsOpen=1`).Scan(&open); err != nil {
		t.Fatalf("count open: %v", err)
	}
	if open != 0 {
		t.Fatalf("#10: background sweep must close all %d stale shifts, %d still open", total, open)
	}
}
