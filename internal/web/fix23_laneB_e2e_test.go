// Package web_test — FIX-23 lane B (R23-C-F1 + R23-C-F2) HTTP tests.
//
// End-to-end over the real server: a poisoned shift / poisoned invoices
// must surface the Arabic overflow message on /dashboard and
// /shifts/monitor (200 error page), never a silent 0.00 expected
// drawer (F1) and never the generic 500 `خطأ في عرض الصفحة` (F2).
package web_test

import (
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

const fix23E2EPoison = int64(5000000000000000000)

// fix23E2EAdminID returns the seeded admin's user id.
func fix23E2EAdminID(e *e2eEnv) int64 {
	var id int64
	if err := e.store.DB.QueryRow(`SELECT UserID FROM Users WHERE UserName='admin'`).Scan(&id); err != nil {
		e.t.Fatalf("admin id: %v", err)
	}
	return id
}

// TestFix23_DashboardInvoiceOverflowRendersMessage is the F2 live
// shape: two invoices with NetAmount=5e18 each overflow the
// dashboard's SUM(NetAmount); GET /dashboard must answer 200 with
// the Arabic overflow message, not 500.
func TestFix23_DashboardInvoiceOverflowRendersMessage(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	adminID := fix23E2EAdminID(e)
	for i := int64(1); i <= 2; i++ {
		if _, err := e.store.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,CustomerID,SaleType,TotalAmount,Discount,
			PromoDiscount,NetAmount,PaidAmount,RemainingAmount,PaymentMethod,UserID,UserName,ShiftID,InvoiceDate,IsCanceled)
			VALUES(?,1,'retail',5000000000000000000,0,0,5000000000000000000,0,0,'Cash',?,'admin',0, ?,0)`,
			i, adminID, store.Now()); err != nil {
			t.Fatalf("insert poison invoice: %v", err)
		}
	}
	code, body := e.get(admin, "/dashboard")
	if code != 200 {
		t.Fatalf("GET /dashboard: status = %d, want 200 (body head %q)", code, truncate(body, 200))
	}
	if !strings.Contains(body, "تجاوز الحد") {
		t.Fatalf("GET /dashboard: body does not carry the Arabic overflow message (head %q)", truncate(body, 300))
	}
	if strings.Contains(body, "خطأ في عرض الصفحة") {
		t.Fatalf("GET /dashboard: body contains the generic 500 page-error text")
	}
}

// TestFix23_MonitorCashBoxOverflowRendersMessage is the F1+F2 live
// shape: 2 CashBox 'in' rows of 5e18 on the open shift overflow the
// drawer SUM; GET /shifts/monitor must answer 200 with the Arabic
// overflow message and must NOT show a silent 0.00 expected drawer.
func TestFix23_MonitorCashBoxOverflowRendersMessage(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	adminID := fix23E2EAdminID(e)
	res, err := e.store.DB.Exec(`INSERT INTO Shifts(UserID,UserName,ShiftDate,OpenTime,Status,OpeningBalance,IsOpen,SessionCount)
		VALUES(?, 'admin', ?, ?, 'Open', 10000, 1, 1)`, adminID, store.Today(), store.Now())
	if err != nil {
		t.Fatalf("insert shift: %v", err)
	}
	shiftID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("shift id: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := e.store.DB.Exec(`INSERT INTO CashBox(UserID,UserName,ShiftID,MovementType,Amount,Reason,MovementDate)
			VALUES(?, 'admin', ?, 'in', ?, 'poison-in', ?)`,
			adminID, shiftID, fix23E2EPoison, store.Now()); err != nil {
			t.Fatalf("insert poison CashBox row: %v", err)
		}
	}
	code, body := e.get(admin, "/shifts/monitor")
	if code != 200 {
		t.Fatalf("GET /shifts/monitor: status = %d, want 200 (body head %q)", code, truncate(body, 200))
	}
	if !strings.Contains(body, "تجاوز الحد") {
		t.Fatalf("GET /shifts/monitor: body does not carry the Arabic overflow message (head %q)", truncate(body, 300))
	}
	if strings.Contains(body, "خطأ في عرض الصفحة") {
		t.Fatalf("GET /shifts/monitor: body contains the generic 500 page-error text")
	}
	// The poisoned shift row must not render as a silent 0.00 drawer.
	if strings.Contains(body, "0.00 ج.م</td>") {
		t.Fatalf("GET /shifts/monitor: body still shows a 0.00 expected drawer (head %q)", truncate(body, 300))
	}
}

// TestRound4_DashboardAuditTableFullWidth: review-3 I1 fixed the
// open-shifts datetime wrapping but left the same risk on the audit
// table — its datetime wrapped mid-value onto 3 lines in the narrow
// card (coordinator-verified live, 2026-11-28: 3 text rects, 196px
// row). The audit section is now dash-wide and its date cells carry
// class num (nowrap), so the datetime stays on one line. Also pins
// the open-shifts section still dash-wide (round-4 item 6).
func TestRound4_DashboardAuditTableFullWidth(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	adminID := fix23E2EAdminID(e)
	if _, err := e.store.DB.Exec(`INSERT INTO AuditLog(UserID,UserName,ActionType,Notes,LogDate)
		VALUES(?, 'admin', 'إنشاء فاتورة', 'إنشاء فاتورة 1 — الصافي 30.00 ج.م', ?)`,
		adminID, store.Now()); err != nil {
		t.Fatalf("insert audit row: %v", err)
	}
	code, body := e.get(admin, "/dashboard")
	if code != 200 {
		t.Fatalf("GET /dashboard: status = %d, want 200 (body head %q)", code, truncate(body, 200))
	}
	auditIdx := strings.Index(body, "أحدث سجل التدقيق")
	if auditIdx < 0 {
		t.Fatalf("GET /dashboard: audit heading missing (head %q)", truncate(body, 300))
	}
	sectionIdx := strings.LastIndex(body[:auditIdx], "<section")
	if sectionIdx < 0 || !strings.Contains(body[sectionIdx:auditIdx], `class="dash-wide"`) {
		t.Fatalf("audit section is not dash-wide")
	}
	if !strings.Contains(body, `<th class="num">التاريخ</th>`) {
		t.Fatalf("audit date header lacks class num")
	}
	if !strings.Contains(body[auditIdx:], `<td class="num">`) {
		t.Fatalf("audit date cell lacks class num")
	}
	shiftsIdx := strings.Index(body, "الشيفتات المفتوحة")
	if shiftsIdx < 0 {
		t.Fatalf("GET /dashboard: open-shifts heading missing")
	}
	secIdx := strings.LastIndex(body[:shiftsIdx], "<section")
	if secIdx < 0 || !strings.Contains(body[secIdx:shiftsIdx], `class="dash-wide"`) {
		t.Fatalf("open-shifts section lost dash-wide")
	}
}
