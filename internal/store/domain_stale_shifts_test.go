// Package store — M4 lane tests: global stale-shift sweep family.
//
// Ports live Python app/services.py close_all_stale_shifts,
// close_all_stale_shifts_report, auto_close_stale_shifts_enabled and
// app/ui/shifts.py _refresh_orphan. Covers: global (all-users) sweep,
// admin toggle (default ON, respected by both sweep paths), manual
// sweep with the toggle OFF, auto-close history from audit rows, the
// orphan lookup, and the defect-avoidance rules (never auto-open,
// close on expected only, audit flagged, no CashBox 'close' row).
package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"cashierpos-go/internal/money"
)

func m4BackdateShift(t *testing.T, s *Store, id int64, date string) {
	t.Helper()
	if _, err := s.DB.Exec(`UPDATE Shifts SET ShiftDate=? WHERE ShiftID=?`, date, id); err != nil {
		t.Fatalf("backdate shift %d: %v", id, err)
	}
}

func m4ShiftIsOpen(t *testing.T, s *Store, id int64) bool {
	t.Helper()
	sh, err := s.GetShift(context.Background(), id)
	if err != nil {
		t.Fatalf("get shift %d: %v", id, err)
	}
	return sh.IsOpen
}

func m4CashBoxCloseRows(t *testing.T, s *Store, id int64) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM CashBox WHERE ShiftID=? AND MovementType='close'`, id).Scan(&n); err != nil {
		t.Fatalf("cashbox count: %v", err)
	}
	return n
}

func m4AuditFlagged(t *testing.T, s *Store, id int64) bool {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إغلاق شيفت' AND Notes LIKE '%إغلاق تلقائي — يوم جديد — شيفت رقم ' || ? || ' %'`, id).Scan(&n); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	return n > 0
}

func TestM4_GlobalSweepClosesAllUsersStaleShifts(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m4admin", "admin")
	u1 := b2TestUser(t, s, "m4cash1", "cashier")
	u2 := b2TestUser(t, s, "m4cash2", "cashier")
	u3 := b2TestUser(t, s, "m4cash3", "cashier")
	// Two stale shifts (backdated AFTER opening, and neither user is
	// consulted again before the sweep — any consult would fire the
	// per-user rollover first) + one open shift today (u3).
	stale1, err := s.OpenShift(ctx, u1, money.Cents(5000), false)
	if err != nil {
		t.Fatalf("open u1: %v", err)
	}
	stale2, err := s.OpenShift(ctx, u2, money.Cents(7000), false)
	if err != nil {
		t.Fatalf("open u2: %v", err)
	}
	m4BackdateShift(t, s, stale1, yesterday())
	m4BackdateShift(t, s, stale2, yesterday())
	today3, err := s.OpenShift(ctx, u3, money.Cents(6000), false)
	if err != nil {
		t.Fatalf("open u3 today: %v", err)
	}

	rep, err := s.CloseAllStaleShifts(ctx, false, nil)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(rep.Closed) != 2 || len(rep.Failed) != 0 {
		t.Fatalf("report = %+v, want 2 closed 0 failed", rep)
	}
	if m4ShiftIsOpen(t, s, stale1) || m4ShiftIsOpen(t, s, stale2) {
		t.Fatal("stale shifts must be closed by the global sweep")
	}
	if !m4ShiftIsOpen(t, s, today3) {
		t.Fatal("today's open shift must be untouched by the sweep")
	}
	// Semantics per closed shift: actual = expected, متوازن, audit
	// flagged, NO CashBox 'close' row, never auto-opened.
	for _, id := range []int64{stale1, stale2} {
		sh, _ := s.GetShift(ctx, id)
		if sh.ActualBalance != sh.ExpectedBalance || sh.Difference != 0 {
			t.Fatalf("shift %d: auto-close must use expected as actual: %+v", id, sh)
		}
		if !strings.Contains(sh.Notes, "إغلاق تلقائي") {
			t.Fatalf("shift %d: auto-close note missing flag: %q", id, sh.Notes)
		}
		if m4CashBoxCloseRows(t, s, id) != 0 {
			t.Fatalf("shift %d: auto-close must post NO CashBox 'close' row", id)
		}
		if !m4AuditFlagged(t, s, id) {
			t.Fatalf("shift %d: no flagged audit row", id)
		}
	}
	// Never auto-opened: neither user gained a new shift.
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM Shifts WHERE UserID=?`, u2.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("u2 must still have exactly 1 shift (no auto-open), got %d", n)
	}
	// Idempotent: a second sweep closes nothing.
	rep2, err := s.CloseAllStaleShifts(ctx, false, nil)
	if err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if len(rep2.Closed) != 0 || len(rep2.Failed) != 0 {
		t.Fatalf("second sweep must be a no-op, got %+v", rep2)
	}
	_ = admin
}

func TestM4_GlobalSweepSkipsFutureAndNullDate(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := b2TestUser(t, s, "m4cash", "cashier")
	future, err := s.OpenShift(ctx, u, money.Cents(5000), false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Future-dated shift: untouched.
	m4BackdateShift(t, s, future, "2999-01-01")
	rep, err := s.CloseAllStaleShifts(ctx, false, nil)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(rep.Closed) != 0 {
		t.Fatalf("future shift must not be swept, got %+v", rep)
	}
	if !m4ShiftIsOpen(t, s, future) {
		t.Fatal("future shift must stay open")
	}
	// NULL ShiftDate: stale (Python ROUND-1 NULL-date rule).
	if _, err := s.DB.Exec(`UPDATE Shifts SET ShiftDate=NULL WHERE ShiftID=?`, future); err != nil {
		t.Fatalf("null date: %v", err)
	}
	rep, err = s.CloseAllStaleShifts(ctx, false, nil)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(rep.Closed) != 1 || rep.Closed[0] != future {
		t.Fatalf("NULL-date shift must be swept, got %+v", rep)
	}
	if m4ShiftIsOpen(t, s, future) {
		t.Fatal("NULL-date shift must be closed")
	}
}

func TestM4_ToggleOffBlocksBothSweeps(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m4admin", "admin")
	u := b2TestUser(t, s, "m4cash", "cashier")
	if !s.AutoCloseStaleShiftsEnabled() {
		t.Fatal("toggle must default ON")
	}
	if err := s.SetAutoCloseStaleShifts(ctx, admin, false); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	if s.AutoCloseStaleShiftsEnabled() {
		t.Fatal("toggle must read OFF after save")
	}
	stale, err := s.OpenShift(ctx, u, money.Cents(5000), false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m4BackdateShift(t, s, stale, yesterday())
	// Global sweep: closes nothing while OFF.
	rep, err := s.CloseAllStaleShifts(ctx, false, nil)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(rep.Closed) != 0 {
		t.Fatalf("toggle OFF must block the global sweep, got %+v", rep)
	}
	// Per-user rollover: also closes nothing while OFF.
	closed, err := s.AutoCloseStaleShifts(ctx, u.ID)
	if err != nil {
		t.Fatalf("per-user: %v", err)
	}
	if len(closed) != 0 {
		t.Fatalf("toggle OFF must block the per-user rollover, got %v", closed)
	}
	if !m4ShiftIsOpen(t, s, stale) {
		t.Fatal("stale shift must stay open while the toggle is OFF")
	}
	// Toggle back ON: the per-user rollover closes it again.
	if err := s.SetAutoCloseStaleShifts(ctx, admin, true); err != nil {
		t.Fatalf("toggle on: %v", err)
	}
	closed, err = s.AutoCloseStaleShifts(ctx, u.ID)
	if err != nil {
		t.Fatalf("per-user: %v", err)
	}
	if len(closed) != 1 || closed[0] != stale {
		t.Fatalf("toggle ON must resume auto-close, got %v", closed)
	}
}

func TestM4_ToggleOffSpellings(t *testing.T) {
	s := testStore(t)
	for _, off := range []string{"0", "false", "off", "no", "disabled", " FALSE ", "Off"} {
		if err := s.SetSetting(AutoCloseStaleShiftsKey, off); err != nil {
			t.Fatalf("set %q: %v", off, err)
		}
		if s.AutoCloseStaleShiftsEnabled() {
			t.Fatalf("value %q must read as OFF", off)
		}
	}
	for _, on := range []string{"1", "true", "yes", "anything-else", ""} {
		if err := s.SetSetting(AutoCloseStaleShiftsKey, on); err != nil {
			t.Fatalf("set %q: %v", on, err)
		}
		if !s.AutoCloseStaleShiftsEnabled() {
			t.Fatalf("value %q must read as ON", on)
		}
	}
}

func TestM4_ToggleRequiresAdmin(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	cash := b2TestUser(t, s, "m4cash", "cashier")
	if err := s.SetAutoCloseStaleShifts(ctx, cash, false); err == nil {
		t.Fatal("cashier must not save the auto-close toggle")
	}
}

func TestM4_ManualSweepWorksWithToggleOff(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m4admin", "admin")
	u1 := b2TestUser(t, s, "m4cash1", "cashier")
	u2 := b2TestUser(t, s, "m4cash2", "cashier")
	if err := s.SetAutoCloseStaleShifts(ctx, admin, false); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	stale1, _ := s.OpenShift(ctx, u1, money.Cents(5000), false)
	stale2, _ := s.OpenShift(ctx, u2, money.Cents(6000), false)
	m4BackdateShift(t, s, stale1, yesterday())
	m4BackdateShift(t, s, stale2, yesterday())
	// Manual sweep bypasses the toggle.
	rep, err := s.CloseAllStaleShifts(ctx, true, admin)
	if err != nil {
		t.Fatalf("manual sweep: %v", err)
	}
	if len(rep.Closed) != 2 || len(rep.Failed) != 0 {
		t.Fatalf("manual report = %+v, want 2 closed 0 failed", rep)
	}
	if m4ShiftIsOpen(t, s, stale1) || m4ShiftIsOpen(t, s, stale2) {
		t.Fatal("manual sweep must close both stale shifts")
	}
	// Summary audit row for the manual trigger itself.
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إغلاق شيفتات متأخرة يدويًا' AND UserName=?`, admin.UserName).Scan(&n); err != nil {
		t.Fatalf("manual audit count: %v", err)
	}
	if n != 1 {
		t.Fatalf("want 1 manual-sweep summary audit row, got %d", n)
	}
	// Manual sweep by a cashier is denied (access_settings).
	cash := b2TestUser(t, s, "m4cash3", "cashier")
	if _, err := s.CloseAllStaleShifts(ctx, true, cash); err == nil {
		t.Fatal("manual sweep by a cashier must be denied")
	}
	if _, err := s.CloseAllStaleShifts(ctx, true, nil); err == nil {
		t.Fatal("manual sweep with no actor must be denied")
	}
}

func TestM4_OrphanLookup(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m4admin", "admin")
	u := b2TestUser(t, s, "m4cash", "cashier")
	// No orphan on a fresh user.
	orphan, err := s.OrphanShiftForUser(ctx, u.ID)
	if err != nil || orphan != nil {
		t.Fatalf("fresh user: orphan=%v err=%v", orphan, err)
	}
	// Toggle OFF so the rollover cannot hide the orphan.
	if err := s.SetAutoCloseStaleShifts(ctx, admin, false); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	stale, _ := s.OpenShift(ctx, u, money.Cents(5000), false)
	m4BackdateShift(t, s, stale, yesterday())
	orphan, err = s.OrphanShiftForUser(ctx, u.ID)
	if err != nil {
		t.Fatalf("orphan lookup: %v", err)
	}
	if orphan == nil || orphan.ID != stale {
		t.Fatalf("want orphan shift %d, got %+v", stale, orphan)
	}
	// Toggle back ON: the next consult auto-closes it, orphan gone.
	if err := s.SetAutoCloseStaleShifts(ctx, admin, true); err != nil {
		t.Fatalf("toggle on: %v", err)
	}
	if _, err := s.AutoCloseStaleShifts(ctx, u.ID); err != nil {
		t.Fatalf("rollover: %v", err)
	}
	orphan, err = s.OrphanShiftForUser(ctx, u.ID)
	if err != nil || orphan != nil {
		t.Fatalf("after auto-close: orphan=%v err=%v", orphan, err)
	}
}

func TestM4_AutoCloseHistory(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m4admin", "admin")
	u := b2TestUser(t, s, "m4cash", "cashier")
	stale, _ := s.OpenShift(ctx, u, money.Cents(5000), false)
	m4BackdateShift(t, s, stale, yesterday())
	if _, err := s.CloseAllStaleShifts(ctx, false, nil); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	entries, err := s.ListAutoCloseHistory(ctx, admin, 100)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 history entry, got %+v", entries)
	}
	e := entries[0]
	if e.ShiftID != stale || e.UserName != u.UserName || e.ShiftDate != yesterday() {
		t.Fatalf("history entry wrong: %+v (want shift %d, user %s, date %s)", e, stale, u.UserName, yesterday())
	}
	if e.Rule != "تلقائي — يوم جديد" {
		t.Fatalf("rule = %q, want the auto-close rule", e.Rule)
	}
	// B9: ClosedAt is "hh:mm | yyyy-MM-dd" — no seconds.
	if _, err := time.Parse("15:04 | 2006-01-02", e.ClosedAt); err != nil {
		t.Fatalf("ClosedAt = %q, want hh:mm | yyyy-MM-dd (no seconds): %v", e.ClosedAt, err)
	}
	// Manual sweep adds ONE "يدوي" per-shift row on top (R2 B-M1/B-M3:
	// one close = one history row; the manual summary audit row is
	// NOT a close row and is not listed here).
	stale2, _ := s.OpenShift(ctx, u, money.Cents(6000), false)
	m4BackdateShift(t, s, stale2, yesterday())
	if err := s.SetAutoCloseStaleShifts(ctx, admin, false); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	if _, err := s.CloseAllStaleShifts(ctx, true, admin); err != nil {
		t.Fatalf("manual sweep: %v", err)
	}
	entries, err = s.ListAutoCloseHistory(ctx, admin, 100)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("want 2 history entries (1 auto + 1 manual per-shift), got %d: %+v", len(entries), entries)
	}
	if entries[0].Rule != "يدوي" || entries[0].ShiftID != stale2 || entries[0].ShiftDate != yesterday() {
		t.Fatalf("newest entry must be the manual per-shift row, got %+v", entries[0])
	}
	if entries[1].Rule != "تلقائي — يوم جديد" || entries[1].ShiftID != stale {
		t.Fatalf("older entry must stay the auto row, got %+v", entries[1])
	}
	// A cashier may not read the history (view_audit).
	cash := b2TestUser(t, s, "m4cash2", "cashier")
	if _, err := s.ListAutoCloseHistory(ctx, cash, 100); err == nil {
		t.Fatal("cashier must not read the auto-close history")
	}
}
