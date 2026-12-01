// Package web — M12 lane probes: lock-attempt sequence (P-30),
// cashier post-login routing (X-17), favicon (L7#17), recorded
// daily close over HTTP (X-13/P-14), pending-count hint (P-28).
package web

import (
	"bytes"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"cashierpos-go/internal/store"
)

// m12Truncate shortens a body for failure messages (the shared
// truncate helper lives in package web_test; this file is package web).
func m12Truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// freshNoFlow returns a no-redirect client with its own cookie jar.
func m12FreshNoFlow(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	return &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// m12LoginPOST posts /login with a fresh client and returns status + Location.
func m12LoginPOST(t *testing.T, e *lockEnv, username, password string) (int, string) {
	t.Helper()
	c := m12FreshNoFlow(t)
	resp, err := c.PostForm(e.base+"/login", url.Values{"username": {username}, "password": {password}})
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

// TestM12_LockFiveAttemptsForcedLogout — P-30 (Python login.py
// LockDialog, MAX_LOCK_ATTEMPTS=5): each wrong unlock password shows
// the remaining attempts; the 5th deletes the session (forced
// logout), writes the security audit row, and sends the user to
// /login. The session no longer admits the caller anywhere.
func TestM12_LockFiveAttemptsForcedLogout(t *testing.T) {
	e := newLockEnv(t)
	if err := e.st.SetSetting("auto_lock_minutes", "1"); err != nil {
		t.Fatal(err)
	}
	// Idle-expire the cashier session so /lock is really the lock screen.
	e.backdate(2 * time.Minute)
	if code, _, body := e.get("/lock"); code != http.StatusOK || !strings.Contains(body, "الشاشة مقفلة") {
		t.Fatalf("GET /lock = %d, want 200 with the lock title", code)
	}
	if n := e.sessionCount(); n != 2 {
		t.Fatalf("sessions before attempts = %d, want 2 (admin+cashier)", n)
	}
	for i, wantLeft := range []int{4, 3, 2, 1} {
		code, _, body := e.postForm(e.cash, "/lock", url.Values{"password": {"wrong-password"}, "next": {"/hub"}})
		if code != http.StatusOK {
			t.Fatalf("wrong attempt %d: want 200, got %d", i+1, code)
		}
		want := "محاولات متبقية: " + strconv.Itoa(wantLeft)
		if !strings.Contains(body, want) {
			t.Fatalf("wrong attempt %d: body lacks %q: %q", i+1, want, m12Truncate(body, 300))
		}
	}
	// 5th wrong password: forced logout.
	code, loc, _ := e.postForm(e.cash, "/lock", url.Values{"password": {"wrong-password"}, "next": {"/hub"}})
	if code != http.StatusSeeOther || loc != "/login" {
		t.Fatalf("5th attempt: want 303 to /login, got %d loc %q", code, loc)
	}
	if n := e.sessionCount(); n != 1 {
		t.Fatalf("sessions after forced logout = %d, want 1 (admin only)", n)
	}
	var n int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='lockout' AND Notes LIKE '%5 محاولات فاشلة%'`).Scan(&n)
	if n != 1 {
		t.Fatalf("lockout audit rows = %d, want 1", n)
	}
	if code, loc, _ := e.get("/hub"); code != http.StatusSeeOther || loc != "/login" {
		t.Fatalf("after forced logout GET /hub = %d loc %q, want 303 to /login", code, loc)
	}
}

// TestM12_CashierLoginRouting — X-17 (Python main.py:721-725,
// _open_cashier): a cashier with no open shift lands on /shifts
// first; with a shift open, on /sales. Admin still lands on /hub.
func TestM12_CashierLoginRouting(t *testing.T) {
	e := newLockEnv(t)
	if st, loc := m12LoginPOST(t, e, "cashier", lockCashierPass); st != http.StatusSeeOther || loc != "/shifts" {
		t.Fatalf("cashier login, no shift: want 303 to /shifts, got %d loc %q", st, loc)
	}
	if st, loc := m12LoginPOST(t, e, "boss", lockAdminPass); st != http.StatusSeeOther || loc != "/hub" {
		t.Fatalf("admin login: want 303 to /hub, got %d loc %q", st, loc)
	}
	// Open a shift as the cashier, then log in again: now /sales.
	if code, _, _ := e.postForm(e.cash, "/shifts/open", url.Values{"opening": {"0"}}); code != http.StatusSeeOther {
		t.Fatalf("cashier open shift: want 303, got %d", code)
	}
	if st, loc := m12LoginPOST(t, e, "cashier", lockCashierPass); st != http.StatusSeeOther || loc != "/sales" {
		t.Fatalf("cashier login, shift open: want 303 to /sales, got %d loc %q", st, loc)
	}
	// Already-logged-in cashier visiting /login goes to /sales too.
	if code, loc, _ := e.get("/login"); code != http.StatusSeeOther || loc != "/sales" {
		t.Fatalf("logged-in cashier GET /login = %d loc %q, want 303 to /sales", code, loc)
	}
}

// TestM12_Favicon — L7#17 (Python app/icon.py, app/assets/
// cashierplus.png): the app icon is served as /static/favicon.png
// and every page head links it.
func TestM12_Favicon(t *testing.T) {
	e := newLockEnv(t)
	resp, err := http.Get(e.base + "/static/favicon.png")
	if err != nil {
		t.Fatalf("GET /static/favicon.png: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /static/favicon.png = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Fatalf("favicon content-type = %q, want image/png", ct)
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read favicon: %v", err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("favicon is not PNG bytes (first bytes %q)", m12Truncate(string(buf.Bytes()), 20))
	}
	// Anonymous login page carries the icon link.
	resp2, err := http.Get(e.base + "/login")
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	defer resp2.Body.Close()
	var b2 bytes.Buffer
	_, _ = b2.ReadFrom(resp2.Body)
	if !strings.Contains(b2.String(), `rel="icon"`) || !strings.Contains(b2.String(), "/static/favicon.png") {
		t.Fatalf("login page lacks the favicon link")
	}
}

// TestM12_DailyCloseOverHTTP — X-13/P-14: the counted-cash close
// posts, persists, and renders the recorded line; a day with no
// shift is refused with the Arabic message.
func TestM12_DailyCloseOverHTTP(t *testing.T) {
	e := newLockEnv(t)
	today := store.Today()
	// Admin opens a shift with opening 100 EGP, then closes the day
	// counting exactly 100.00 — balanced.
	if code, _, _ := e.postForm(e.admin, "/shifts/open", url.Values{"opening": {"100"}}); code != http.StatusSeeOther {
		t.Fatalf("admin open shift: want 303, got %d", code)
	}
	code, loc, _ := e.postForm(e.admin, "/dailyclose/close", url.Values{"date": {today}, "actual": {"100.00"}})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/dailyclose?date="+today) {
		t.Fatalf("close POST: want 303 to /dailyclose?date=%s, got %d loc %q", today, code, loc)
	}
	if code, _, body := e.getAs(e.admin, "/dailyclose?date="+today); code != http.StatusOK ||
		!strings.Contains(body, "بواسطة boss") || !strings.Contains(body, "متوازن") ||
		!strings.Contains(body, "إغلاق اليوم") {
		t.Fatalf("closed day page = %d, want the recorded close line (boss, متوازن), body=%q", code, m12Truncate(body, 500))
	}
	// No-shift day is refused, with the Arabic message, and stores nothing.
	code, _, body := e.postForm(e.admin, "/dailyclose/close", url.Values{"date": {"2000-01-01"}, "actual": {"10.00"}})
	if code != http.StatusOK || !strings.Contains(body, "لا يوجد شيفت") {
		t.Fatalf("no-shift close POST = %d, want 200 with لا يوجد شيفت, body=%q", code, m12Truncate(body, 300))
	}
}

// TestM12_PendingCountHint — P-28 (Python cash.py
// _pending_hint_text): with a count pending, the shifts page shows
// the "يوجد N عدّ بانتظار المراجعة" hint; the none state is the
// pre-existing "لا توجد عدّات بانتظار المراجعة" line.
func TestM12_PendingCountHint(t *testing.T) {
	e := newLockEnv(t)
	// No pending counts yet: the none state shows.
	if code, _, body := e.getAs(e.admin, "/shifts"); code != http.StatusOK ||
		!strings.Contains(body, "لا توجد عدّات بانتظار المراجعة") {
		t.Fatalf("empty shifts page = %d, want the none-state hint, body=%q", code, m12Truncate(body, 300))
	}
	// Cashier opens a shift and records a count; it is now pending.
	if code, _, _ := e.postForm(e.cash, "/shifts/open", url.Values{"opening": {"0"}}); code != http.StatusSeeOther {
		t.Fatalf("cashier open shift: want 303, got %d", code)
	}
	var shiftID int64
	if err := e.st.DB.QueryRow(`SELECT MAX(ShiftID) FROM Shifts WHERE UserName='cashier'`).Scan(&shiftID); err != nil {
		t.Fatalf("shift id: %v", err)
	}
	if code, _, _ := e.postForm(e.cash, "/cashbox/count", url.Values{"shift_id": {strconv.FormatInt(shiftID, 10)}, "amount": {"50.00"}}); code != http.StatusSeeOther {
		t.Fatalf("record count: want 303, got %d", code)
	}
	if code, _, body := e.getAs(e.admin, "/shifts"); code != http.StatusOK ||
		!strings.Contains(body, "يوجد 1 عدّ بانتظار المراجعة") {
		t.Fatalf("shifts page with 1 pending = %d, want the count hint, body=%q", code, m12Truncate(body, 500))
	}
}
