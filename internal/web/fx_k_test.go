// FX-K (wave-1 close-out, fix round 6) — pinned tests for R5 UI F1 (L):
//
// FX-I (L-C) fixed the returns error/preview legs to keep the from/to
// filter the POST carried, but the SUCCESS legs of both returnSubmit
// and returnAllSubmit still redirected to bare /returns, dropping the
// filter. These tests pin the success redirect: it must carry
// from=…&to=… (plus the notice) when the POST carried a filter, and
// stay bare /returns?notice=… (no empty from=/to= params) when it
// carried none.
package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// fxkReturnForm builds a partial-return POST form for one line.
func fxkReturnForm(invID, pid int64, qty, from, to string) url.Values {
	v := url.Values{
		"invoice_id": {strconv.FormatInt(invID, 10)},
		"reason":     {"سبب تجريبي"}, "method": {"Visa"}, "condition": {"good"},
		"product_id": {strconv.FormatInt(pid, 10)}, "qty": {qty},
	}
	if from != "" {
		v.Set("from", from)
	}
	if to != "" {
		v.Set("to", to)
	}
	return v
}

// fxkReturnAllForm builds a full-return POST form.
func fxkReturnAllForm(invID int64, from, to string) url.Values {
	v := url.Values{
		"invoice_id": {strconv.FormatInt(invID, 10)},
		"reason":     {"سبب تجريبي"}, "method": {"Visa"}, "condition": {"good"},
	}
	if from != "" {
		v.Set("from", from)
	}
	if to != "" {
		v.Set("to", to)
	}
	return v
}

// fxkAssertLocation parses a 303 Location and pins the filter + notice
// it must carry: path /returns, from/to exactly as carried (or absent
// when wantFrom/wantTo are ""), and a non-empty notice mentioning the
// return. Returns the parsed query for further assertions.
func fxkAssertLocation(t *testing.T, loc, wantFrom, wantTo, wantNoticeFrag string) url.Values {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("Location %q does not parse: %v", loc, err)
	}
	if u.Path != "/returns" {
		t.Fatalf("Location path = %q, want /returns (full loc %q)", u.Path, loc)
	}
	q := u.Query()
	if got := q.Get("from"); got != wantFrom {
		t.Fatalf("Location from = %q, want %q (full loc %q)", got, wantFrom, loc)
	}
	if got := q.Get("to"); got != wantTo {
		t.Fatalf("Location to = %q, want %q (full loc %q)", got, wantTo, loc)
	}
	if got := q.Get("notice"); got == "" || !strings.Contains(got, wantNoticeFrag) {
		t.Fatalf("Location notice = %q, want it non-empty containing %q (full loc %q)", got, wantNoticeFrag, loc)
	}
	return q
}

// TestFXK_ReturnSuccessKeepsFilter (R5 UI F1): executing a partial
// return AND a full return from from=2000-01-01&to=2000-01-31 must 303
// to /returns?from=2000-01-01&to=2000-01-31&notice=… — both legs.
// Following the partial leg's Location must land on the filtered list
// (today's return is outside 2000-01, so the list is empty).
func TestFXK_ReturnSuccessKeepsFilter(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	invID, pid1, _ := r2fixPreviewSale(t, e, admin)

	// Partial leg: return 1 of pid1 (sold 3).
	code, loc, _ := e.postFormLoc(admin, "/returns", fxkReturnForm(invID, pid1, "1", "2000-01-01", "2000-01-31"))
	if code != http.StatusSeeOther {
		t.Fatalf("partial return: want 303, got %d loc=%q", code, loc)
	}
	fxkAssertLocation(t, loc, "2000-01-01", "2000-01-31", "تم تنفيذ المرتجع")

	// The redirect lands on the filtered list: the return executed
	// today is outside 2000-01, so the list is empty there.
	code, body := e.get(admin, loc)
	if code != http.StatusOK {
		t.Fatalf("GET %s: want 200, got %d", loc, code)
	}
	if !strings.Contains(body, "لا توجد مرتجعات في الفترة") {
		t.Fatalf("filtered landing page must show an empty filtered list: %q", truncate(body, 500))
	}

	// Full leg: return the rest of the same invoice.
	code, loc, _ = e.postFormLoc(admin, "/returns/all", fxkReturnAllForm(invID, "2000-01-01", "2000-01-31"))
	if code != http.StatusSeeOther {
		t.Fatalf("full return: want 303, got %d loc=%q", code, loc)
	}
	fxkAssertLocation(t, loc, "2000-01-01", "2000-01-31", "تم تنفيذ المرتجع الكامل")
}

// TestFXK_ReturnSuccessEmptyFilter: with no from/to carried, both
// success legs must 303 to bare /returns?notice=… — no empty
// from=/to= params.
func TestFXK_ReturnSuccessEmptyFilter(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	invID, pid1, _ := r2fixPreviewSale(t, e, admin)

	code, loc, _ := e.postFormLoc(admin, "/returns", fxkReturnForm(invID, pid1, "1", "", ""))
	if code != http.StatusSeeOther {
		t.Fatalf("partial return (no filter): want 303, got %d loc=%q", code, loc)
	}
	if strings.Contains(loc, "from=") || strings.Contains(loc, "to=") {
		t.Fatalf("empty-filter Location must carry no from=/to= params: %q", loc)
	}
	fxkAssertLocation(t, loc, "", "", "تم تنفيذ المرتجع")

	code, loc, _ = e.postFormLoc(admin, "/returns/all", fxkReturnAllForm(invID, "", ""))
	if code != http.StatusSeeOther {
		t.Fatalf("full return (no filter): want 303, got %d loc=%q", code, loc)
	}
	if strings.Contains(loc, "from=") || strings.Contains(loc, "to=") {
		t.Fatalf("empty-filter Location must carry no from=/to= params: %q", loc)
	}
	fxkAssertLocation(t, loc, "", "", "تم تنفيذ المرتجع الكامل")
}
