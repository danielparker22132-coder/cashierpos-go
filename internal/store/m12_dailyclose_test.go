// Package store — M12 lane probes: recorded daily close (X-13/P-14).
//
// Python twins: app/ui/close.py close_day / _drawer_expected /
// _write_last_daily_close / _read_last_daily_close.
package store

import (
	"context"
	"strings"
	"testing"
)

func TestM12_RecordDailyClose(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m12admin", "admin")
	shiftID := testOpenShift(t, s, admin, 10000)
	pid := testProductB2(t, s, "سكر", 1000, 2000, 10000)
	// One cash sale: 2 units x 2000 = 4000, fully paid in cash.
	_ = testSaleInvoice(t, s, admin, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	day := Today()

	// Balanced close: opening 10000 + cash 4000 = expected 14000.
	rec, err := s.RecordDailyClose(ctx, admin, day, 14000)
	if err != nil {
		t.Fatalf("balanced close: %v", err)
	}
	if rec.Expected != 14000 || rec.Difference != 0 || rec.Status != "متوازن" {
		t.Fatalf("balanced close: got %+v, want expected 14000 diff 0 متوازن", rec)
	}
	if rec.Username != "m12admin" || rec.Date != day {
		t.Fatalf("record identity: got %+v", rec)
	}
	// Read-back: same day returns it, another day returns nil.
	got, err := s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 14000 {
		t.Fatalf("read-back: got %+v err %v, want actual 14000", got, err)
	}
	if got, err := s.LastDailyClose(ctx, admin, "2000-01-01"); err != nil || got != nil {
		t.Fatalf("other day: got %+v err %v, want nil", got, err)
	}
	// Audit row written with the figures in the details.
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إغلاق اليوم' AND ActionCategory='تقارير'`).Scan(&n)
	if n != 1 {
		t.Fatalf("audit rows for close = %d, want 1", n)
	}

	// Short close: actual 13500 -> diff -500, عجز; overwrites the record.
	rec, err = s.RecordDailyClose(ctx, admin, day, 13500)
	if err != nil {
		t.Fatalf("short close: %v", err)
	}
	if rec.Difference != -500 || rec.Status != "عجز" {
		t.Fatalf("short close: got %+v, want diff -500 عجز", rec)
	}
	got, _ = s.LastDailyClose(ctx, admin, day)
	if got == nil || got.Actual != 13500 || got.Difference != -500 {
		t.Fatalf("short read-back: got %+v", got)
	}

	// Over close: actual 14500 -> diff +500, زيادة.
	rec, err = s.RecordDailyClose(ctx, admin, day, 14500)
	if err != nil {
		t.Fatalf("over close: %v", err)
	}
	if rec.Difference != 500 || rec.Status != "زيادة" {
		t.Fatalf("over close: got %+v, want diff 500 زيادة", rec)
	}
}

func TestM12_RecordDailyCloseNoShiftRefused(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m12admin2", "admin")
	// No shift exists on 2000-01-01: the close must be refused and
	// leave no record behind (Python close_day: "لا يوجد شيفت").
	if _, err := s.RecordDailyClose(ctx, admin, "2000-01-01", 1000); err == nil {
		t.Fatal("close with no shift should be refused")
	} else if !strings.Contains(err.Error(), "لا يوجد شيفت") {
		t.Fatalf("refusal must name the missing shift, got %q", err.Error())
	}
	if got, _ := s.LastDailyClose(ctx, admin, "2000-01-01"); got != nil {
		t.Fatalf("refused close left a record: %+v", got)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إغلاق اليوم'`).Scan(&n)
	if n != 0 {
		t.Fatalf("refused close wrote %d audit rows, want 0", n)
	}
}

func TestM12_RecordDailyCloseCashierDenied(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m12admin3", "admin")
	shiftID := testOpenShift(t, s, admin, 10000)
	_ = shiftID
	cash := b2TestUser(t, s, "m12cash", "cashier")
	if _, err := s.RecordDailyClose(ctx, cash, Today(), 10000); err == nil {
		t.Fatal("cashier close should be denied (access_daily_close)")
	}
}
