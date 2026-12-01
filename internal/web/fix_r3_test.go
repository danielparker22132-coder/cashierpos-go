// Package web — R3 fix-round pins (wave-3 re-review round 3).
//
// Each test here fails if its fix is reverted (mutation-checked by the
// lane — see review-m3/fix-r3/REPORT.md). The fixes live in
// handlers_shifts.go (MONEY-M1 empty counted cash, SERVER-L3 failed
// close keeps the form). The readyEnv-based pins live in
// fix_r3_e2e_test.go (package web_test).
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// R3 MONEY-M1: POST /dailyclose/close with an empty counted-cash
// field is refused with Python's message (close_day via to_decimal,
// D-07) and records NOTHING — no close, no audit row. Mutation: drop
// the empty check in dailyCloseSubmit and the POST 303-redirects with
// a success notice recording Actual 0 / عجز.
func TestR3_EmptyActualCloseRefused(t *testing.T) {
	e := newLockEnv(t)
	today := store.Today()
	if code, _, _ := e.postForm(e.admin, "/shifts/open", url.Values{"opening": {"100"}}); code != http.StatusSeeOther {
		t.Fatalf("admin open shift: want 303, got %d", code)
	}
	code, _, body := e.postForm(e.admin, "/dailyclose/close", url.Values{"date": {today}, "actual": {""}})
	if code != http.StatusOK || !strings.Contains(body, "النقدية الفعلية: مبلغ غير صحيح") {
		t.Fatalf("empty-actual close POST = %d, want 200 with النقدية الفعلية: مبلغ غير صحيح, body=%q", code, m12Truncate(body, 300))
	}
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM AppSettings WHERE Key='last_daily_close'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("last_daily_close rows = %d err %v, want 0 (nothing recorded)", n, err)
	}
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إغلاق اليوم'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("close audit rows = %d err %v, want 0", n, err)
	}
	if code, _, body := e.getAs(e.admin, "/dailyclose?date="+today); code != http.StatusOK || strings.Contains(body, "بواسطة boss") {
		t.Fatalf("day page after refused close = %d, want no recorded-close line, body=%q", code, m12Truncate(body, 500))
	}
}

// R3 SERVER-L3: a failed daily-close POST re-renders WITH the report
// and the recorded close, so the counted-cash form stays on screen.
// Mutation: render the old bare Data (no Report/LastClose) and the
// form + recorded line vanish from the error page.
func TestR3_FailedCloseKeepsForm(t *testing.T) {
	e := newLockEnv(t)
	today := store.Today()
	if code, _, _ := e.postForm(e.admin, "/shifts/open", url.Values{"opening": {"100"}}); code != http.StatusSeeOther {
		t.Fatalf("admin open shift: want 303, got %d", code)
	}
	// Record a close first, so LastClose exists for the error render.
	if code, _, _ := e.postForm(e.admin, "/dailyclose/close", url.Values{"date": {today}, "actual": {"100.00"}}); code != http.StatusSeeOther {
		t.Fatalf("record close: want 303, got %d", code)
	}
	// Bad amount on a day with an open shift: error shown AND the form
	// (name="actual") AND the recorded-close line (بواسطة boss) stay.
	code, _, body := e.postForm(e.admin, "/dailyclose/close", url.Values{"date": {today}, "actual": {"xx"}})
	if code != http.StatusOK || !strings.Contains(body, "مبلغ غير صحيح") {
		t.Fatalf("bad-amount close POST = %d, want 200 with مبلغ غير صحيح, body=%q", code, m12Truncate(body, 300))
	}
	if !strings.Contains(body, `name="actual"`) {
		t.Fatalf("failed close should still render the counted-cash form; body=%q", m12Truncate(body, 800))
	}
	if !strings.Contains(body, "بواسطة boss") {
		t.Fatalf("failed close should still render the recorded-close line; body=%q", m12Truncate(body, 800))
	}
	// No-shift day: the refusal shows AND the no-shift message renders
	// (which needs Report present with empty Shifts).
	code, _, body = e.postForm(e.admin, "/dailyclose/close", url.Values{"date": {"2000-01-01"}, "actual": {"10.00"}})
	if code != http.StatusOK || !strings.Contains(body, "لا يوجد شيفت") {
		t.Fatalf("no-shift close POST = %d, want 200 with لا يوجد شيفت, body=%q", code, m12Truncate(body, 300))
	}
	if !strings.Contains(body, "لا يوجد شيفت في هذا اليوم — لا يمكن إغلاق اليوم") {
		t.Fatalf("no-shift refusal should render the no-shift state (Report present); body=%q", m12Truncate(body, 800))
	}
}

