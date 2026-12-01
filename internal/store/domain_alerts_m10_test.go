package store

import (
	"context"
	"testing"

	"cashierpos-go/internal/auth"
)

// M10-5: the dedicated alerts screen's store layer (Python
// app/ui/alerts.py AlertsDialog + services.mark_alerts_read).

func m10SeedAuditAlert(t *testing.T, s *Store, msg string, isRead, isResolved int) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO AuditAlerts(UserName,AlertType,AlertMessage,AlertValue,Threshold,IsRead,IsResolved,AlertDate)
		VALUES('admin','cancel_amount',?,?,0,?,?,?)`, msg, 1000, isRead, isResolved, "2026-12-01 10:00:00"); err != nil {
		t.Fatalf("seed audit alert: %v", err)
	}
}

func TestM10_UnresolvedAuditAlertsAndMarkAllRead(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	cashier := &auth.User{ID: 2, UserName: "cash1", Role: "cashier"}
	mustCreateUser(t, s, "cash1", "cashier")

	m10SeedAuditAlert(t, s, "تنبيه غير محلول غير مقروء", 0, 0)
	m10SeedAuditAlert(t, s, "تنبيه غير محلول مقروء", 1, 0)
	m10SeedAuditAlert(t, s, "تنبيه محلول غير مقروء", 0, 1)

	// Cashier cannot read the alerts screen data (view_audit).
	if _, err := s.UnresolvedAuditAlerts(ctx, cashier, 100); err == nil {
		t.Fatal("cashier should not list unresolved audit alerts")
	}
	if _, err := s.MarkAllAuditAlertsRead(ctx, cashier); err == nil {
		t.Fatal("cashier should not mark audit alerts read")
	}
	// Only unresolved alerts list (2 of 3), newest first.
	got, err := s.UnresolvedAuditAlerts(ctx, admin, 100)
	if err != nil {
		t.Fatalf("UnresolvedAuditAlerts: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("unresolved alerts = %d, want 2", len(got))
	}
	for _, a := range got {
		if a.IsResolved {
			t.Fatalf("resolved alert %d listed as unresolved", a.ID)
		}
	}
	// Mark-all-read is GLOBAL (Python mark_alerts_read: UPDATE ... WHERE
	// IsRead=0, no user scoping) — it marks the resolved-but-unread row
	// too. Returns the number marked.
	n, err := s.MarkAllAuditAlertsRead(ctx, admin)
	if err != nil {
		t.Fatalf("MarkAllAuditAlertsRead: %v", err)
	}
	if n != 2 {
		t.Fatalf("marked = %d, want 2 (both unread rows)", n)
	}
	if c, err := s.UnreadAuditAlertsCount(ctx, admin); err != nil || c != 0 {
		t.Fatalf("unread audit count after mark-all-read = %d err=%v, want 0", c, err)
	}
	// Second call marks nothing.
	if n, err := s.MarkAllAuditAlertsRead(ctx, admin); err != nil || n != 0 {
		t.Fatalf("second mark-all-read: n=%d err=%v, want 0", n, err)
	}
}
