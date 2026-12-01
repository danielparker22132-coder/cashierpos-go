// M3 lane tests — vendor add-balance (Python → Go parity Phase 2).
//
// Mirrors Python tests/test_vendor_balance.py (fix tree
// ~/workspace/pyqt-vendor-balance/, review Round 6 closed ZERO):
// happy path, adjustment row-count/content, ledger reconciliation,
// due behaviour, audit row, cap, bad amounts, denied roles, no
// cash / no shift, pay-down of the added balance, inactive/missing
// vendor, audit atomicity. The Python UI tests (dialog, button
// visibility) are covered at the web layer instead
// (internal/web/m3_vendor_balance_test.go).

package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

func m3Balance(t *testing.T, s *Store, vendorID int64) money.Cents {
	t.Helper()
	var bal int64
	if err := s.DB.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vendorID).Scan(&bal); err != nil {
		t.Fatalf("vendor balance: %v", err)
	}
	return money.Cents(bal)
}

func m3AdjustmentCount(t *testing.T, s *Store, vendorID int64) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM VendorBalanceAdjustments WHERE VendorID=?`, vendorID).Scan(&n); err != nil {
		t.Fatalf("adjustment count: %v", err)
	}
	return n
}

func m3AuditRows(t *testing.T, s *Store, action string) []map[string]string {
	t.Helper()
	rows, err := s.DB.Query(`SELECT ActionType,ActionCategory,Notes FROM AuditLog WHERE ActionType=? ORDER BY LogID DESC`, action)
	if err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	defer rows.Close()
	var out []map[string]string
	for rows.Next() {
		var typ, cat, notes string
		if err := rows.Scan(&typ, &cat, &notes); err != nil {
			t.Fatalf("audit scan: %v", err)
		}
		out = append(out, map[string]string{"type": typ, "category": cat, "notes": notes})
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	return out
}

func m3Count(t *testing.T, s *Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

func m3Setup(t *testing.T) (*Store, context.Context, *auth.User, *auth.User, *auth.User, *auth.User) {
	t.Helper()
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := testUser(t, s, "m3admin", "admin")
	manager := testUser(t, s, "m3mgr", "manager")
	cashier := testUser(t, s, "m3cash", "cashier")
	supervisor := testUser(t, s, "m3sup", "supervisor")
	return s, ctx, admin, manager, cashier, supervisor
}

func TestM3_AdminAddsBalance(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, err := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد اختبار"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(25050), "رصيد افتتاحي")
	if err != nil {
		t.Fatalf("add balance: %v", err)
	}
	if res.BalanceBefore != 0 || res.BalanceAfter != money.Cents(25050) || res.Amount != money.Cents(25050) {
		t.Fatalf("result = %+v, want before 0 after 25050 amount 25050", res)
	}
	if res.VendorName != "مورد اختبار" || res.Reason != "رصيد افتتاحي" {
		t.Fatalf("result = %+v", res)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(25050) {
		t.Fatalf("balance = %v, want 25050", got)
	}
	// Adjustment row recorded, with content.
	if n := m3AdjustmentCount(t, s, vid); n != 1 {
		t.Fatalf("adjustments = %d, want 1", n)
	}
	var amt int64
	var reason, byName string
	if err := s.DB.QueryRow(`SELECT Amount,Reason,CreatedByName FROM VendorBalanceAdjustments WHERE VendorID=?`, vid).
		Scan(&amt, &reason, &byName); err != nil {
		t.Fatal(err)
	}
	if money.Cents(amt) != money.Cents(25050) || reason != "رصيد افتتاحي" || byName != "m3admin" {
		t.Fatalf("adjustment row = %d %q %q", amt, reason, byName)
	}
	// Ledger shows the move and its running total ends at the new balance.
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Moves) != 1 {
		t.Fatalf("ledger moves = %d, want 1", len(led.Moves))
	}
	m := led.Moves[0]
	if m.Kind != "adjustment" || m.Debit != money.Cents(25050) || m.Credit != 0 || m.BalanceAfter != money.Cents(25050) || m.Notes != "رصيد افتتاحي" {
		t.Fatalf("ledger move = %+v", m)
	}
	if led.FinalBalance != money.Cents(25050) {
		t.Fatalf("ledger final = %v, want 25050", led.FinalBalance)
	}
	// Audit row exists with reason + before/after.
	rows := m3AuditRows(t, s, "إضافة رصيد مورد")
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	if rows[0]["category"] != "موردين" {
		t.Fatalf("audit category = %q, want موردين", rows[0]["category"])
	}
	for _, want := range []string{"رصيد افتتاحي", "مورد اختبار"} {
		if !strings.Contains(rows[0]["notes"], want) {
			t.Fatalf("audit notes %q missing %q", rows[0]["notes"], want)
		}
	}
	// A second add accumulates and the ledger still reconciles.
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(4950), "تسوية"); err != nil {
		t.Fatal(err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(30000) {
		t.Fatalf("balance = %v, want 30000", got)
	}
	led, err = s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.FinalBalance != money.Cents(30000) {
		t.Fatalf("ledger final = %v, want 30000", led.FinalBalance)
	}
}

func TestM3_ManagerCanAddLikeAdminAndMatrix(t *testing.T) {
	s, ctx, admin, manager, cashier, supervisor := m3Setup(t)
	defer s.Close()
	// Permission matrix for the new action: Admin/Manager only.
	if !rbac.Can("admin", rbac.PermAddVendorBalance) || !rbac.Can("manager", rbac.PermAddVendorBalance) {
		t.Fatal("admin/manager must hold add_vendor_balance")
	}
	for _, role := range []string{"supervisor", "cashier", "warehouse"} {
		if rbac.Can(role, rbac.PermAddVendorBalance) {
			t.Fatalf("role %s must NOT hold add_vendor_balance", role)
		}
	}
	// The per-role summary carries the new permission with the right label.
	found := false
	for _, p := range RolePermissionsSummary("admin") {
		if p.Perm == rbac.PermAddVendorBalance {
			found = true
			if !p.Allowed || p.Label != "إضافة رصيد مورد" {
				t.Fatalf("summary entry = %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("add_vendor_balance missing from RolePermissionsSummary")
	}
	for _, p := range RolePermissionsSummary("cashier") {
		if p.Perm == rbac.PermAddVendorBalance && p.Allowed {
			t.Fatal("cashier summary must NOT allow add_vendor_balance")
		}
	}
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد المدير"})
	if _, err := s.AddVendorBalance(ctx, manager, vid, money.Cents(1000), "رصيد افتتاحي"); err != nil {
		t.Fatalf("manager add: %v", err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(1000) {
		t.Fatalf("balance = %v, want 1000", got)
	}
	_ = cashier
	_ = supervisor
}

func TestM3_AmountCapTenMillion(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الحد"})
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(1000000000), "رصيد افتتاحي"); err != nil {
		t.Fatalf("10,000,000 EGP must be accepted: %v", err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(1000000000) {
		t.Fatalf("balance = %v, want 1000000000", got)
	}
	_, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(1000000001), "رصيد افتتاحي")
	if err == nil {
		t.Fatal("10,000,001 EGP must be refused")
	}
	if !strings.Contains(err.Error(), "الحد الأقصى") {
		t.Fatalf("cap error = %q, want الحد الأقصى", err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(1000000000) {
		t.Fatalf("refused add moved the balance to %v", got)
	}
	if n := m3AdjustmentCount(t, s, vid); n != 1 {
		t.Fatalf("adjustments = %d, want 1", n)
	}
}

func TestM3_BadAmountsRefused(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد المبالغ"})
	for _, bad := range []money.Cents{0, -5, -100} {
		if _, err := s.AddVendorBalance(ctx, admin, vid, bad, "رصيد افتتاحي"); err == nil {
			t.Fatalf("amount %v must be refused", bad)
		}
		if got := m3Balance(t, s, vid); got != 0 {
			t.Fatalf("refused add moved the balance to %v", got)
		}
		if n := m3AdjustmentCount(t, s, vid); n != 0 {
			t.Fatalf("refused add wrote %d adjustments", n)
		}
		if len(m3AuditRows(t, s, "إضافة رصيد مورد")) != 0 {
			t.Fatal("refused add wrote an audit row")
		}
	}
}

func TestM3_ReasonMissingOrBlankRefused(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد السبب"})
	for _, bad := range []string{"", "   "} {
		if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), bad); err == nil {
			t.Fatalf("reason %q must be refused", bad)
		}
		if got := m3Balance(t, s, vid); got != 0 {
			t.Fatalf("refused add moved the balance to %v", got)
		}
		if n := m3AdjustmentCount(t, s, vid); n != 0 {
			t.Fatalf("refused add wrote %d adjustments", n)
		}
		if len(m3AuditRows(t, s, "إضافة رصيد مورد")) != 0 {
			t.Fatal("refused add wrote an audit row")
		}
	}
	// Reason is trimmed before storage.
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "  رصيد افتتاحي  "); err != nil {
		t.Fatal(err)
	}
	var reason string
	_ = s.DB.QueryRow(`SELECT Reason FROM VendorBalanceAdjustments WHERE VendorID=?`, vid).Scan(&reason)
	if reason != "رصيد افتتاحي" {
		t.Fatalf("reason stored %q, want trimmed", reason)
	}
}

func TestM3_DeniedRolesRefusedAtServiceLayer(t *testing.T) {
	s, ctx, admin, _, cashier, supervisor := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الأدوار"})
	warehouse := testUser(t, s, "m3wh", "warehouse")
	if _, err := s.AddVendorBalance(ctx, cashier, vid, money.Cents(10000), "رصيد افتتاحي"); err == nil {
		t.Fatal("cashier add must be refused")
	} else if !strings.Contains(err.Error(), "غير مسموح") {
		t.Fatalf("cashier error = %q, want غير مسموح", err)
	}
	if _, err := s.AddVendorBalance(ctx, supervisor, vid, money.Cents(10000), "رصيد افتتاحي"); err == nil {
		t.Fatal("supervisor add must be refused")
	}
	if _, err := s.AddVendorBalance(ctx, warehouse, vid, money.Cents(10000), "رصيد افتتاحي"); err == nil {
		t.Fatal("warehouse add must be refused")
	}
	if got := m3Balance(t, s, vid); got != 0 {
		t.Fatalf("refused add moved the balance to %v", got)
	}
	if n := m3AdjustmentCount(t, s, vid); n != 0 {
		t.Fatalf("refused add wrote %d adjustments", n)
	}
	if len(m3AuditRows(t, s, "إضافة رصيد مورد")) != 0 {
		t.Fatal("refused add wrote an audit row")
	}
}

func TestM3_NoCashboxRowAndNoShiftRequired(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد بلا شيفت"})
	if n := m3Count(t, s, `SELECT COUNT(*) FROM Shifts`); n != 0 {
		t.Fatalf("shifts = %d, want 0", n)
	}
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(7500), "رصيد افتتاحي"); err != nil {
		t.Fatal(err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(7500) {
		t.Fatalf("balance = %v, want 7500", got)
	}
	if n := m3Count(t, s, `SELECT COUNT(*) FROM CashBox`); n != 0 {
		t.Fatalf("CashBox rows = %d, want 0", n)
	}
	if n := m3Count(t, s, `SELECT COUNT(*) FROM Shifts`); n != 0 {
		t.Fatalf("shifts = %d, want 0", n)
	}
	if n := m3Count(t, s, `SELECT COUNT(*) FROM PurchaseInvoices`); n != 0 {
		t.Fatalf("purchase invoices = %d, want 0", n)
	}
}

func TestM3_PayDownAddedBalanceViaVendorPayment(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد السداد"})
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(30000), "رصيد افتتاحي"); err != nil {
		t.Fatal(err)
	}
	// record_vendor_payment needs an open shift (all methods).
	testOpenShift(t, s, admin, money.Cents(100000))
	after, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(12000), "Cash", "")
	if err != nil {
		t.Fatalf("pay vendor: %v", err)
	}
	if after != money.Cents(18000) {
		t.Fatalf("balance after pay = %v, want 18000", after)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(18000) {
		t.Fatalf("balance = %v, want 18000", got)
	}
	// The ledger still reconciles to CurrentBalance: the add (debit
	// 300) minus the payment (credit 120).
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if len(led.Moves) != 2 {
		t.Fatalf("ledger moves = %d, want 2", len(led.Moves))
	}
	if led.FinalBalance != money.Cents(18000) {
		t.Fatalf("ledger final = %v, want 18000", led.FinalBalance)
	}
	kinds := map[string]bool{}
	for _, m := range led.Moves {
		kinds[m.Kind] = true
	}
	if !kinds["adjustment"] || !kinds["payment"] {
		t.Fatalf("ledger kinds = %v, want adjustment + payment", kinds)
	}
	// No invoice was ever involved: the payment was a general
	// pay-down of the added balance, not an invoice allocation.
	if n := m3Count(t, s, `SELECT COUNT(*) FROM PurchaseInvoices`); n != 0 {
		t.Fatalf("purchase invoices = %d, want 0", n)
	}
}

func TestM3_LedgerReconcilesWithPurchaseAddAndPayment(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	prod := testProduct(t, s, "سكر", money.Cents(1800), money.Cents(2500), money.Qty(100000))
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد مختلط"})
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(10000), PurchasePrice: money.Cents(5000)}},
		Paid:     0, PaymentMethod: "Visa", DueDate: "2026-12-06",
	}); err != nil {
		t.Fatalf("purchase: %v", err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(50000) {
		t.Fatalf("balance = %v, want 50000", got)
	}
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "رصيد افتتاحي"); err != nil {
		t.Fatal(err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(60000) {
		t.Fatalf("balance = %v, want 60000", got)
	}
	testOpenShift(t, s, admin, money.Cents(100000))
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(20000), "Cash", ""); err != nil {
		t.Fatalf("pay: %v", err)
	}
	if got := m3Balance(t, s, vid); got != money.Cents(40000) {
		t.Fatalf("balance = %v, want 40000", got)
	}
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.FinalBalance != money.Cents(40000) {
		t.Fatalf("ledger final = %v, want 40000", led.FinalBalance)
	}
	// Chronological kinds: purchase, adjustment, payment.
	var kinds []string
	for _, m := range led.Moves {
		kinds = append(kinds, m.Kind)
	}
	if len(kinds) != 3 || kinds[0] != "purchase" || kinds[1] != "adjustment" || kinds[2] != "payment" {
		t.Fatalf("ledger kinds = %v, want [purchase adjustment payment]", kinds)
	}
}

func TestM3_LedgerEndsAtZeroAfterOnePiastreOverpay(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التسامح"})
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "رصيد افتتاحي"); err != nil {
		t.Fatal(err)
	}
	testOpenShift(t, s, admin, money.Cents(100000))
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(10001), "Cash", ""); err != nil {
		t.Fatalf("overpay by 1 piastre: %v", err)
	}
	if got := m3Balance(t, s, vid); got != 0 {
		t.Fatalf("balance = %v, want 0 (clamped)", got)
	}
	// Go floors the ledger's final value at 0 (M1-3 D7 handling), so
	// the ledger ends EXACTLY at CurrentBalance here — unlike Python,
	// which leaves the raw -0.01 in the ledger and only bounds the
	// difference by 0.01.
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.FinalBalance != 0 {
		t.Fatalf("ledger final = %v, want 0", led.FinalBalance)
	}
	if led.FinalBalance != m3Balance(t, s, vid) {
		t.Fatal("ledger final must equal CurrentBalance")
	}
}

func TestM3_InactiveOrMissingVendorRefused(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد معطل"})
	if err := s.UpdateVendor(ctx, admin, vid, VendorInput{Name: "مورد معطل", IsActive: false}); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	_, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "رصيد افتتاحي")
	if err == nil {
		t.Fatal("inactive vendor must be refused")
	}
	if !strings.Contains(err.Error(), "المورد غير موجود") {
		t.Fatalf("inactive error = %q, want المورد غير موجود", err)
	}
	if n := m3AdjustmentCount(t, s, vid); n != 0 {
		t.Fatalf("refused add wrote %d adjustments", n)
	}
	if _, err := s.AddVendorBalance(ctx, admin, 99999, money.Cents(10000), "رصيد افتتاحي"); err == nil {
		t.Fatal("missing vendor must be refused")
	}
}

func TestM3_FailedAuditRollsBalanceBack(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التدقيق"})
	// Break the audit write itself: with no AuditLog table the
	// in-transaction audit insert fails and the whole transaction —
	// adjustment row + balance update — must roll back.
	if _, err := s.DB.Exec(`DROP TABLE AuditLog`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "رصيد افتتاحي"); err == nil {
		t.Fatal("add with a broken audit must fail")
	}
	if got := m3Balance(t, s, vid); got != 0 {
		t.Fatalf("failed add left balance %v, want 0", got)
	}
	if n := m3AdjustmentCount(t, s, vid); n != 0 {
		t.Fatalf("failed add left %d adjustments", n)
	}
}

func TestM3_DeleteBlockedWithAdjustments(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الحذف"})
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "رصيد افتتاحي"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteVendor(ctx, admin, vid); err == nil {
		t.Fatal("delete with adjustment history must be refused")
	}
	if _, err := s.GetVendor(ctx, admin, vid); err != nil {
		t.Fatalf("vendor must still exist: %v", err)
	}
}

func TestM3_ListAdjustmentsNewestFirst(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد القائمة"})
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(10000), "أول"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(20000), "ثانٍ"); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListVendorBalanceAdjustments(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("adjustments = %d, want 2", len(list))
	}
	if list[0].Reason != "ثانٍ" || list[0].Amount != money.Cents(20000) {
		t.Fatalf("newest = %+v, want ثانٍ/20000", list[0])
	}
	if list[1].Reason != "أول" || list[1].Amount != money.Cents(10000) {
		t.Fatalf("oldest = %+v, want أول/10000", list[1])
	}
	if list[0].CreatedByName != "m3admin" || list[0].CreatedAt == "" {
		t.Fatalf("newest metadata = %+v", list[0])
	}
}

func TestM3_LedgerRankOrdersMixedMoves(t *testing.T) {
	// The rank map orders all six move kinds with debits before
	// credits on same-timestamp ties. Python has no rank map
	// (app/services.py get_vendor_ledger sorts by (move_date, 0 if
	// move_type == "فاتورة شراء" else 1) only); ranks 1/2/4/5
	// (adjustment, payable_add, payable_settle, payable_cancel) are
	// a Go extension refining the same debit-before-credit order.
	kinds := []string{"purchase", "adjustment", "payable_add", "payment", "payable_settle", "payable_cancel"}
	prev := -1
	for _, k := range kinds {
		r := vendorLedgerRank(k)
		if r <= prev {
			t.Fatalf("rank(%s) = %d, want strictly increasing after %d", k, r, prev)
		}
		prev = r
	}
	// An unknown kind sorts last, never silently first.
	if r := vendorLedgerRank("نوع غير معروف"); r != 99 {
		t.Fatalf("rank(unknown) = %d, want 99", r)
	}
}
