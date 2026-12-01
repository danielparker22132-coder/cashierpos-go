// Package web_test — M4 lane tests: global stale-shift sweep family over
// HTTP. Ports live Python app/ui/hub.py:989 (sweep on hub load),
// app/ui/close.py:742 (sweep before daily close), app/ui/shifts.py:483
// (orphan banner) and the Settings manual sweep + toggle.
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func m4Yesterday() string {
	return cairoNow().AddDate(0, 0, -1).Format("2006-01-02")
}

func m4Backdate(t *testing.T, e *e2eEnv, shiftID int64, date string) {
	t.Helper()
	if _, err := e.store.DB.Exec(`UPDATE Shifts SET ShiftDate=? WHERE ShiftID=?`, date, shiftID); err != nil {
		t.Fatalf("backdate shift %d: %v", shiftID, err)
	}
}

func m4ShiftOpen(t *testing.T, e *e2eEnv, shiftID int64) bool {
	t.Helper()
	var isOpen int
	if err := e.store.DB.QueryRow(`SELECT IsOpen FROM Shifts WHERE ShiftID=?`, shiftID).Scan(&isOpen); err != nil {
		t.Fatalf("shift %d state: %v", shiftID, err)
	}
	return isOpen == 1
}

func m4SetToggle(t *testing.T, e *e2eEnv, c *http.Client, on bool) {
	t.Helper()
	v := url.Values{"auto_lock_minutes": {"15"}, "dark_mode": {"0"}}
	if on {
		v.Set("auto_close_stale_shifts", "1")
	}
	code, body := e.postForm(c, "/settings/general", v)
	if code != http.StatusOK {
		t.Fatalf("POST /settings/general: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if got := e.store.GetSetting("auto_close_stale_shifts"); (got == "1") != on {
		t.Fatalf("toggle setting = %q, want on=%v", got, on)
	}
}

// Hub load (any login) closes EVERYONE's stale shifts.
func TestM4_HubLoadSweepsAllUsersStaleShifts(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	// A stale shift of a user who never logs in again is still closed
	// when ANOTHER user loads the hub.
	code, _ := e.get(admin, "/hub")
	if code != http.StatusOK {
		t.Fatalf("GET /hub as admin: want 200, got %d", code)
	}
	if m4ShiftOpen(t, e, stale) {
		t.Fatal("hub load must close the cashier's stale shift (global sweep)")
	}
}

// Shift monitor listing no longer shows a stale shift as open.
func TestM4_ShiftMonitorSweepsBeforeListing(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	code, body := e.get(admin, "/shifts/monitor")
	if code != http.StatusOK {
		t.Fatalf("GET /shifts/monitor: want 200, got %d", code)
	}
	if m4ShiftOpen(t, e, stale) {
		t.Fatal("monitor load must close the stale shift (global sweep)")
	}
	// The monitor renders open shifts by user+date (no shift id), so
	// the visible proof is the empty open-shifts table.
	if !strings.Contains(body, "لا توجد شيفتات مفتوحة") {
		t.Fatalf("monitor must show no open shifts after the sweep: %q", truncate(body, 500))
	}
}

// Daily close sweeps before reading the day.
func TestM4_DailyCloseSweepsBeforeReading(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	code, _ := e.get(admin, "/dailyclose")
	if code != http.StatusOK {
		t.Fatalf("GET /dailyclose: want 200, got %d", code)
	}
	if m4ShiftOpen(t, e, stale) {
		t.Fatal("daily close load must close the stale shift (global sweep)")
	}
}

// Toggle OFF: hub load closes nothing; manual sweep still works;
// cashier may not trigger the manual sweep.
func TestM4_ToggleOffAndManualSweep(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	m4SetToggle(t, e, admin, false)

	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	code, _ := e.get(admin, "/hub")
	if code != http.StatusOK {
		t.Fatalf("GET /hub: want 200, got %d", code)
	}
	if !m4ShiftOpen(t, e, stale) {
		t.Fatal("toggle OFF: hub load must NOT close the stale shift")
	}
	// Cashier may not run the manual sweep.
	code, _ = e.postForm(cash, "/shifts/close-stale", url.Values{})
	if code != http.StatusForbidden {
		t.Fatalf("cashier POST /shifts/close-stale: want 403, got %d", code)
	}
	if !m4ShiftOpen(t, e, stale) {
		t.Fatal("denied manual sweep must not close anything")
	}
	// Admin manual sweep works with the toggle OFF.
	code, body := e.postForm(admin, "/shifts/close-stale", url.Values{})
	if code != http.StatusOK {
		t.Fatalf("admin POST /shifts/close-stale: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "تم إغلاق 1 شيفت متأخر") {
		t.Fatalf("manual sweep notice missing: %q", truncate(body, 300))
	}
	if m4ShiftOpen(t, e, stale) {
		t.Fatal("manual sweep must close the stale shift even with the toggle OFF")
	}
}

// History page shows the auto-closed shift (which, when, by what rule).
func TestM4_AutoCloseHistoryPage(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	if code, _ := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub: want 200, got %d", code)
	}
	code, body := e.get(admin, "/shifts/stale-history")
	if code != http.StatusOK {
		t.Fatalf("GET /shifts/stale-history: want 200, got %d", code)
	}
	if !strings.Contains(body, fmt.Sprintf("/shifts/%d", stale)) {
		t.Fatalf("history must link the auto-closed shift %d: %q", stale, truncate(body, 500))
	}
	if !strings.Contains(body, "تلقائي — يوم جديد") {
		t.Fatalf("history must name the auto-close rule: %q", truncate(body, 500))
	}
	if !strings.Contains(body, m4Yesterday()) {
		t.Fatalf("history must show the shift date %s: %q", m4Yesterday(), truncate(body, 500))
	}
	// Cashier may not read the history.
	code, _ = e.get(cash, "/shifts/stale-history")
	if code != http.StatusForbidden {
		t.Fatalf("cashier GET /shifts/stale-history: want 403, got %d", code)
	}
}

// Orphan banner (toggle OFF) + close by explicit id from the banner.
func TestM4_OrphanBannerAndExplicitClose(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	m4SetToggle(t, e, admin, false)

	stale := e.openShift(cash, 10000)
	m4Backdate(t, e, stale, m4Yesterday())
	code, body := e.get(cash, "/shifts")
	if code != http.StatusOK {
		t.Fatalf("GET /shifts: want 200, got %d", code)
	}
	if !strings.Contains(body, "يوجد شيفت مفتوح من يوم سابق") {
		t.Fatalf("orphan banner missing on /shifts: %q", truncate(body, 500))
	}
	if !strings.Contains(body, fmt.Sprintf("value=\"%d\"", stale)) {
		t.Fatalf("orphan banner must carry the explicit shift id %d: %q", stale, truncate(body, 500))
	}
	// Close from the banner by explicit id (manual close path).
	code, loc, _ := e.postFormLoc(cash, "/shifts/close", url.Values{"shift_id": {fmt.Sprintf("%d", stale)}})
	if code != http.StatusSeeOther {
		t.Fatalf("POST /shifts/close (orphan): want 303, got %d loc %q", code, loc)
	}
	if m4ShiftOpen(t, e, stale) {
		t.Fatal("orphan close from the banner must close the shift by explicit id")
	}
	// Banner gone after the close.
	_, body = e.get(cash, "/shifts")
	if strings.Contains(body, "يوجد شيفت مفتوح من يوم سابق") {
		t.Fatalf("orphan banner must disappear after the close: %q", truncate(body, 500))
	}
	_ = time.Now
}
