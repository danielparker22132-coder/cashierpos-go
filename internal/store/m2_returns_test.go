package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

// M2 (Python→Go parity, returns SMART) tests. Every test pins a
// behaviour ported from the Python returns fix tree
// (~/workspace/pyqt-returns-fix/tree): the cashier permission, the
// customer-wide FIFO debt offset with its Payments trace row, damaged
// returns never restocked, the read-only preview, by-reason analytics,
// damaged-stock record/dispose, restock at the ORIGINAL buy price,
// the loud no-shift refusal, and the profit-view breakdown.

// m2Env builds a supervisor with an open shift (opening 100000)
// and one product: سكر, buy 1000, retail 2000, 10 units on hand.
func m2Env(t *testing.T) (*Store, *auth.User, int64, int64) {
	t.Helper()
	s := testStore(t)
	ctx := context.Background()
	u := b2TestUser(t, s, "m2sup", "supervisor")
	shiftID, err := s.OpenShift(ctx, u, money.Cents(100000), false)
	if err != nil {
		t.Fatalf("open shift: %v", err)
	}
	pid := testProductB2(t, s, "سكر", 1000, 2000, 10000)
	return s, u, shiftID, pid
}

type m2PayRow struct {
	InvoiceID int64
	Amount    money.Cents
	Notes     string
	Method    string
}

func m2Payments(t *testing.T, s *Store, invoiceID int64) []m2PayRow {
	t.Helper()
	rows, err := s.DB.Query(`SELECT InvoiceID,Amount,COALESCE(Notes,''),PaymentMethod
		FROM Payments WHERE InvoiceID=? ORDER BY PaymentID`, invoiceID)
	if err != nil {
		t.Fatalf("payments query: %v", err)
	}
	defer rows.Close()
	var out []m2PayRow
	for rows.Next() {
		var r m2PayRow
		var amt int64
		if err := rows.Scan(&r.InvoiceID, &amt, &r.Notes, &r.Method); err != nil {
			t.Fatalf("payments scan: %v", err)
		}
		r.Amount = money.Cents(amt)
		out = append(out, r)
	}
	return out
}

func m2Remaining(t *testing.T, s *Store, invID int64) money.Cents {
	t.Helper()
	var rem int64
	if err := s.DB.QueryRow(`SELECT RemainingAmount FROM Invoices WHERE InvoiceID=?`, invID).Scan(&rem); err != nil {
		t.Fatalf("remaining: %v", err)
	}
	return money.Cents(rem)
}

func m2Balance(t *testing.T, s *Store, custID int64) money.Cents {
	t.Helper()
	var bal int64
	if err := s.DB.QueryRow(`SELECT Balance FROM Customers WHERE CustomerID=?`, custID).Scan(&bal); err != nil {
		t.Fatalf("balance: %v", err)
	}
	return money.Cents(bal)
}

func m2CashBoxOutSum(t *testing.T, s *Store, shiftID int64) money.Cents {
	t.Helper()
	var sum int64
	if err := s.DB.QueryRow(`SELECT COALESCE(SUM(Amount),0) FROM CashBox
		WHERE ShiftID=? AND MovementType='out'`, shiftID).Scan(&sum); err != nil {
		t.Fatalf("cashbox sum: %v", err)
	}
	return money.Cents(sum)
}

// TestM2_CashierCanReturn (M2-1, jony ruling 2026-11-30): the
// cashier HOLDS do_return and can execute a return with an open
// shift; a role without it (warehouse) still cannot.
func TestM2_CashierCanReturn(t *testing.T) {
	if !rbac.Can("cashier", "do_return") {
		t.Fatal("cashier must hold do_return since M2-1")
	}
	if rbac.Can("warehouse", "do_return") {
		t.Fatal("warehouse must not hold do_return")
	}
	s := testStore(t)
	ctx := context.Background()
	cashier := b2TestUser(t, s, "m2cash", "cashier")
	shiftID, err := s.OpenShift(ctx, cashier, money.Cents(100000), false)
	if err != nil {
		t.Fatalf("open shift: %v", err)
	}
	pid := testProductB2(t, s, "سكر", 1000, 2000, 10000)
	if _, err := s.DB.Exec(`UPDATE Products SET Quantity=8000 WHERE ProductID=?`, pid); err != nil {
		t.Fatal(err)
	}
	invID := testSaleInvoice(t, s, cashier, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	res, err := s.ProcessReturn(ctx, cashier, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("cashier return: %v", err)
	}
	if res.TotalRefund != 2000 {
		t.Fatalf("refund = %d, want 2000", res.TotalRefund)
	}
	wh := b2TestUser(t, s, "m2wh", "warehouse")
	if _, err := s.ProcessReturn(ctx, wh, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash"); err == nil {
		t.Fatal("warehouse must not execute a return without do_return")
	}
}

// TestM2_DebtOffsetFIFO (M2-2): a refund clears the customer's TOTAL
// open remaining oldest-first across invoices; a fully debt-absorbed
// return pays out NOTHING — no negative Payments row, no CashBox out
// — and writes exactly one trace row per allocation.
func TestM2_DebtOffsetFIFO(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	cust := testCustomer(t, s, "عميل مديون")
	// A1 (oldest, owes 1000), A2 (newer, owes 1000), B (returned,
	// paid in full, owes 0). Dates pinned so FIFO is by date, not
	// by insertion order.
	a1 := testSaleInvoice(t, s, u, shiftID, 1, pid, 1000, 2000, 1000, 1000, 1000, "Cash", cust)
	a2 := testSaleInvoice(t, s, u, shiftID, 2, pid, 1000, 2000, 1000, 1000, 1000, "Cash", cust)
	b := testSaleInvoice(t, s, u, shiftID, 3, pid, 1000, 2000, 1000, 2000, 0, "Cash", cust)
	for inv, day := range map[int64]string{a1: "2026-01-01 10:00:00", a2: "2026-01-02 10:00:00", b: "2026-01-03 10:00:00"} {
		if _, err := s.DB.Exec(`UPDATE Invoices SET InvoiceDate=? WHERE InvoiceID=?`, day, inv); err != nil {
			t.Fatal(err)
		}
	}
	// Return B's unit (refund 2000): B owes nothing, so the refund
	// clears A1 (1000, oldest) then A2 (1000). Nothing is paid out.
	res, err := s.ProcessReturn(ctx, u, b,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if res.TotalRefund != 2000 || res.DebtReduction != 2000 || res.CashRefund != 0 || res.CashRefund+res.NonCashRefund != 0 {
		t.Fatalf("refund wrong: total=%d debt=%d cash=%d noncash=%d",
			res.TotalRefund, res.DebtReduction, res.CashRefund, res.NonCashRefund)
	}
	if len(res.DebtAllocations) != 2 {
		t.Fatalf("expected 2 allocations, got %+v", res.DebtAllocations)
	}
	if res.DebtAllocations[0].InvoiceID != a1 || res.DebtAllocations[0].Amount != 1000 {
		t.Fatalf("first allocation must be oldest invoice A1 for 1000, got %+v", res.DebtAllocations[0])
	}
	if res.DebtAllocations[1].InvoiceID != a2 || res.DebtAllocations[1].Amount != 1000 {
		t.Fatalf("second allocation must be A2 for 1000, got %+v", res.DebtAllocations[1])
	}
	if m2Remaining(t, s, a1) != 0 || m2Remaining(t, s, a2) != 0 {
		t.Fatal("both debts must be cleared")
	}
	if m2Balance(t, s, cust) != 0 {
		t.Fatalf("customer balance must sync to 0, got %d", m2Balance(t, s, cust))
	}
	// Trace rows: exactly one per allocation, positive, exact notes.
	for _, alloc := range res.DebtAllocations {
		rows := m2Payments(t, s, alloc.InvoiceID)
		var traces []m2PayRow
		for _, r := range rows {
			if r.Notes == ReturnDebtOffsetNotes {
				traces = append(traces, r)
			}
			if r.Amount < 0 {
				t.Fatalf("no negative Payments row may exist on invoice %d (got %+v)", alloc.InvoiceID, r)
			}
		}
		if len(traces) != 1 || traces[0].Amount != alloc.Amount {
			t.Fatalf("invoice %d: expected exactly one trace row of %d, got %+v",
				alloc.InvoiceID, alloc.Amount, traces)
		}
	}
	// Fully absorbed: no negative row on the returned invoice either,
	// and no CashBox OUT at all (Python MM2 pin: noncash_total stays 0
	// maps in Go to "no CashBox out + negative row == paidOut only").
	// (The shift's opening balance is a CashBox 'in' row, so the
	// assertion is on 'out' rows only, not the row count.)
	for _, r := range m2Payments(t, s, b) {
		if r.Amount < 0 {
			t.Fatalf("fully absorbed return must not write a negative row, got %+v", r)
		}
	}
	if m2CashBoxOutSum(t, s, shiftID) != 0 {
		t.Fatalf("fully absorbed return must not write a CashBox out, got %d", m2CashBoxOutSum(t, s, shiftID))
	}
}

// TestM2_DebtOffsetPartialCashLeftover (M2-2): when the debt covers
// only part of the refund, cash-out is ONLY the leftover.
func TestM2_DebtOffsetPartialCashLeftover(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	cust := testCustomer(t, s, "عميل مديون جزئياً")
	a := testSaleInvoice(t, s, u, shiftID, 1, pid, 1000, 2000, 1000, 1000, 1000, "Cash", cust)
	b := testSaleInvoice(t, s, u, shiftID, 2, pid, 1000, 2000, 1000, 2000, 0, "Cash", cust)
	res, err := s.ProcessReturn(ctx, u, b,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if res.TotalRefund != 2000 || res.DebtReduction != 1000 || res.CashRefund != 1000 {
		t.Fatalf("refund wrong: total=%d debt=%d cash=%d",
			res.TotalRefund, res.DebtReduction, res.CashRefund)
	}
	if m2Remaining(t, s, a) != 0 {
		t.Fatal("invoice A debt must be cleared")
	}
	// Trace row (+1000) on A, negative row (−1000) on B, CashBox out 1000.
	var trace int
	for _, r := range m2Payments(t, s, a) {
		if r.Notes == ReturnDebtOffsetNotes {
			trace++
			if r.Amount != 1000 {
				t.Fatalf("trace amount = %d, want 1000", r.Amount)
			}
		}
	}
	if trace != 1 {
		t.Fatalf("expected exactly 1 trace row on A, got %d", trace)
	}
	var neg int
	for _, r := range m2Payments(t, s, b) {
		if r.Amount < 0 {
			neg++
			if r.Amount != -1000 || r.Notes != "مرتجع" {
				t.Fatalf("negative row wrong: %+v", r)
			}
		}
	}
	if neg != 1 {
		t.Fatalf("expected exactly 1 negative row on B, got %d", neg)
	}
	if m2CashBoxOutSum(t, s, shiftID) != 1000 {
		t.Fatalf("CashBox out = %d, want 1000", m2CashBoxOutSum(t, s, shiftID))
	}
}

// TestM2_DebtOffsetSkipsCashCustomerAndCanceled (M2-2): the cash
// customer (id 1) is never offset, and a canceled invoice is never
// an offset target — the full refund is paid out instead.
func TestM2_DebtOffsetSkipsCashCustomerAndCanceled(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	// Cash customer: A owes 1000 but must NOT be offset.
	a := testSaleInvoice(t, s, u, shiftID, 1, pid, 1000, 2000, 1000, 1000, 1000, "Cash", 1)
	b := testSaleInvoice(t, s, u, shiftID, 2, pid, 1000, 2000, 1000, 2000, 0, "Cash", 1)
	res, err := s.ProcessReturn(ctx, u, b,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if res.DebtReduction != 0 || len(res.DebtAllocations) != 0 || res.CashRefund != 2000 {
		t.Fatalf("cash customer must never be offset: debt=%d allocs=%+v cash=%d",
			res.DebtReduction, res.DebtAllocations, res.CashRefund)
	}
	if m2Remaining(t, s, a) != 1000 {
		t.Fatal("cash-customer invoice A remaining must be untouched")
	}
	// Canceled invoice: C owes 1000 but is canceled — skipped.
	cust := testCustomer(t, s, "عميل بفاتورة ملغاة")
	c := testSaleInvoice(t, s, u, shiftID, 3, pid, 1000, 2000, 1000, 1000, 1000, "Cash", cust)
	d := testSaleInvoice(t, s, u, shiftID, 4, pid, 1000, 2000, 1000, 2000, 0, "Cash", cust)
	if _, err := s.DB.Exec(`UPDATE Invoices SET IsCanceled=1 WHERE InvoiceID=?`, c); err != nil {
		t.Fatal(err)
	}
	res, err = s.ProcessReturn(ctx, u, d,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if res.DebtReduction != 0 || len(res.DebtAllocations) != 0 || res.CashRefund != 2000 {
		t.Fatalf("canceled invoice must never be an offset target: debt=%d allocs=%+v cash=%d",
			res.DebtReduction, res.DebtAllocations, res.CashRefund)
	}
	if m2Remaining(t, s, c) != 1000 {
		t.Fatal("canceled invoice C remaining must be untouched")
	}
}

// TestM2_TraceExcludedFromCancelPreview (M2-2, Python M1 mirror):
// B paid 3000 / remaining 2000, A owes 5000; returning B's unit
// (refund 5000) allocates B first (2000) then A (3000). The trace
// rows must be invisible to CancelCashRefundPreview on BOTH sides:
// preview(A)==0 (A paid nothing) and preview(B)==3000 (B's paid
// cash, the absorbed refund is not a cash refund already given).
func TestM2_TraceExcludedFromCancelPreview(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	cust := testCustomer(t, s, "عميل المعاينة")
	a := testSaleInvoice(t, s, u, shiftID, 1, pid, 1000, 5000, 3000, 0, 5000, "Cash", cust)
	b := testSaleInvoice(t, s, u, shiftID, 2, pid, 1000, 5000, 3000, 3000, 2000, "Cash", cust)
	if _, err := s.DB.Exec(`UPDATE Invoices SET InvoiceDate='2026-01-01 10:00:00' WHERE InvoiceID=?`, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE Invoices SET InvoiceDate='2026-01-02 10:00:00' WHERE InvoiceID=?`, b); err != nil {
		t.Fatal(err)
	}
	res, err := s.ProcessReturn(ctx, u, b,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if res.TotalRefund != 5000 || res.DebtReduction != 5000 || res.CashRefund != 0 {
		t.Fatalf("refund wrong: total=%d debt=%d cash=%d",
			res.TotalRefund, res.DebtReduction, res.CashRefund)
	}
	if len(res.DebtAllocations) != 2 ||
		res.DebtAllocations[0].InvoiceID != b || res.DebtAllocations[0].Amount != 2000 ||
		res.DebtAllocations[1].InvoiceID != a || res.DebtAllocations[1].Amount != 3000 {
		t.Fatalf("allocations must be returned-first [B:2000, A:3000], got %+v", res.DebtAllocations)
	}
	if got, err := s.CancelCashRefundPreview(ctx, a); err != nil || got != 0 {
		t.Fatalf("preview(A) = %d, err=%v — want 0 (trace row must not count as collected cash)", got, err)
	}
	if got, err := s.CancelCashRefundPreview(ctx, b); err != nil || got != 3000 {
		t.Fatalf("preview(B) = %d, err=%v — want 3000 (absorbed refund is not cash refunded)", got, err)
	}
}

// TestM2_TraceDoesNotKillShiftFallback (M2-2): an invoice whose
// ONLY Payments row is a debt-offset trace row still counts its
// PaidAmount in the shift summary (the fallback must not die).
func TestM2_TraceDoesNotKillShiftFallback(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	cust := testCustomer(t, s, "عميل الاحتياطي")
	// Invoice with PaidAmount 3000 but NO Payments rows at all
	// (no at-sale row): insert directly, then add only a trace row.
	inv := testSaleInvoice(t, s, u, shiftID, 1, pid, 1000, 5000, 3000, 3000, 2000, "Cash", cust)
	if _, err := s.DB.Exec(`DELETE FROM Payments WHERE InvoiceID=?`, inv); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO Payments(InvoiceID,CustomerID,Amount,PaymentDate,PaymentMethod,Notes,UserID)
		VALUES(?,?,?,?,?,?,?)`, inv, cust, 1000, Now(), "Cash", ReturnDebtOffsetNotes, u.ID); err != nil {
		t.Fatal(err)
	}
	sum, err := s.ShiftSummary(ctx, shiftID)
	if err != nil {
		t.Fatalf("shift summary: %v", err)
	}
	if sum.CashSales != 3000 {
		t.Fatalf("CashSales = %d, want 3000 — the trace row must not kill the PaidAmount fallback", sum.CashSales)
	}
}

// TestM2_DamagedNotRestocked (M2-3): a damaged return is refunded
// in full but NEVER returns to sellable stock; it is recorded
// separately (return_damaged movement + GetDamagedStock), and the
// audit names it تالف. A good return on the same invoice restocks.
func TestM2_DamagedNotRestocked(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	if _, err := s.DB.Exec(`UPDATE Products SET Quantity=8000 WHERE ProductID=?`, pid); err != nil {
		t.Fatal(err)
	}
	invID := testSaleInvoice(t, s, u, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	res, err := s.ProcessReturnWithCondition(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash", "damaged")
	if err != nil {
		t.Fatalf("damaged return: %v", err)
	}
	if res.TotalRefund != 2000 || res.CashRefund != 2000 {
		t.Fatalf("damaged return must still refund in full: total=%d cash=%d", res.TotalRefund, res.CashRefund)
	}
	if res.Condition != "damaged" {
		t.Fatalf("condition = %q, want damaged", res.Condition)
	}
	if q := productQty(t, s, pid); q != 8000 {
		t.Fatalf("sellable stock must stay 8000 after a damaged return, got %d", q)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM StockMovements WHERE ProductID=? AND MovementType='return_damaged'`, pid).Scan(&n)
	if n != 1 {
		t.Fatalf("expected 1 return_damaged movement, got %d", n)
	}
	rows, err := s.GetDamagedStock(ctx, u, 0)
	if err != nil {
		t.Fatalf("damaged stock: %v", err)
	}
	if len(rows) != 1 || rows[0].Qty != 1000 || rows[0].Value != 1000 {
		t.Fatalf("damaged stock wrong: %+v — want 1 row qty 1000 value 1000", rows)
	}
	var notes string
	_ = s.DB.QueryRow(`SELECT Notes FROM AuditLog WHERE ActionType='مرتجع' AND InvoiceID=? ORDER BY LogID DESC LIMIT 1`, invID).Scan(&notes)
	if !strings.Contains(notes, "تالف") {
		t.Fatalf("audit must name the damaged condition, got %q", notes)
	}
	var cond string
	_ = s.DB.QueryRow(`SELECT Condition FROM Returns WHERE InvoiceID=?`, invID).Scan(&cond)
	if cond != "damaged" {
		t.Fatalf("stored Condition = %q, want damaged", cond)
	}
	// The remaining unit returned in good condition restocks.
	res, err = s.ProcessReturnWithCondition(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash", "good")
	if err != nil {
		t.Fatalf("good return: %v", err)
	}
	if q := productQty(t, s, pid); q != 9000 {
		t.Fatalf("good return must restock: stock = %d, want 9000", q)
	}
	rows, err = s.GetDamagedStock(ctx, u, 0)
	if err != nil {
		t.Fatalf("damaged stock: %v", err)
	}
	if len(rows) != 1 || rows[0].Qty != 1000 {
		t.Fatalf("damaged stock must be unchanged by the good return: %+v", rows)
	}
}

// m2BxgyEnv replicates the TestReturnBxgyVoidsFree sale: 4 paid
// units sold (stock 4000 after sale) with 2 earned free units, offer
// "buy 2 get 1 free". Returns the invoice id.
func m2BxgyEnv(t *testing.T, s *Store, u *auth.User, shiftID, pid int64) int64 {
	t.Helper()
	if _, err := s.DB.Exec(`UPDATE Products SET Quantity=4000 WHERE ProductID=?`, pid); err != nil {
		t.Fatal(err)
	}
	invID := testSaleInvoice(t, s, u, shiftID, 1, pid, 4000, 2000, 1000, 8000, 0, "Cash", 1)
	if _, err := s.DB.Exec(`UPDATE InvoiceDetails SET FreeQty=2000 WHERE InvoiceID=?`, invID); err != nil {
		t.Fatal(err)
	}
	bxgy := b1CreateOffer(t, s, OfferInput{Name: "اشتر 2 واحصل على 1", Type: OfferBuyXGetY,
		BuyX: 2, FreeY: 1, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	if _, err := s.DB.Exec(`INSERT INTO InvoiceOffers(InvoiceID,OfferID,OfferName,SavedAmount,ProductID,BuyQty,FreeQty)
		VALUES(?,?, 'اشتر 2 واحصل على 1', 0, ?, 2000, 1000)`, invID, bxgy.ID, pid); err != nil {
		t.Fatal(err)
	}
	return invID
}

// TestM2_DamagedBxgyVoidedFreeFollowsCondition (M2-3): a damaged
// BXGY return voids the free units as damaged too — nothing is
// restocked, paid + voided-free both land in damaged stock.
func TestM2_DamagedBxgyVoidedFreeFollowsCondition(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	invID := m2BxgyEnv(t, s, u, shiftID, pid)
	// Return 2 paid units: kept 4→2, earned free 2→1, so 1 free unit
	// is voided — all damaged.
	res, err := s.ProcessReturnWithCondition(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 2000}}, "تالف", "Cash", "damaged")
	if err != nil {
		t.Fatalf("damaged bxgy return: %v", err)
	}
	if res.TotalRefund != 4000 {
		t.Fatalf("refund = %d, want 4000 (paid units only)", res.TotalRefund)
	}
	if len(res.VoidedFree) != 1 || res.VoidedFree[0].Qty != 1000 {
		t.Fatalf("expected 1 voided-free line of 1000, got %+v", res.VoidedFree)
	}
	if q := productQty(t, s, pid); q != 4000 {
		t.Fatalf("sellable stock must stay 4000, got %d", q)
	}
	var damagedQty money.Qty
	for _, d := range res.DamagedLines {
		damagedQty += d.Qty
	}
	if damagedQty != 3000 {
		t.Fatalf("damaged lines total = %d, want 3000 (2000 paid + 1000 voided free)", damagedQty)
	}
	var voidedDamaged bool
	for _, d := range res.DamagedLines {
		if d.VoidedFree {
			voidedDamaged = true
		}
	}
	if !voidedDamaged {
		t.Fatalf("a voided-free line must be recorded as damaged: %+v", res.DamagedLines)
	}
	rows, err := s.GetDamagedStock(ctx, u, 0)
	if err != nil {
		t.Fatalf("damaged stock: %v", err)
	}
	if len(rows) != 1 || rows[0].Qty != 3000 || rows[0].Value != 3000 {
		t.Fatalf("damaged stock wrong: %+v — want qty 3000 value 3000", rows)
	}
}

// TestM2_PreviewMatchesExecution (M2-4): the preview is computed by
// the SAME code as execution — refund, debt, cash and profit impact
// must match exactly, plain and promo. The preview writes nothing.
func TestM2_PreviewMatchesExecution(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	invID := testSaleInvoice(t, s, u, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	lines := []ReturnLineInput{{ProductID: pid, Qty: 1000}}
	prev, err := s.PreviewReturn(ctx, u, invID, lines, "Cash")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if prev.TotalRefund != 2000 || prev.CashRefund != 2000 || prev.DebtReduction != 0 {
		t.Fatalf("preview wrong: %+v", prev)
	}
	// Profit impact = refund − qty×buy = 2000 − 1000 = 1000.
	if prev.ProfitImpact != 1000 {
		t.Fatalf("preview profit impact = %d, want 1000", prev.ProfitImpact)
	}
	if !prev.ShiftOpen {
		t.Fatal("preview must report the open shift")
	}
	// The preview wrote nothing: no Returns rows, stock untouched.
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM Returns WHERE InvoiceID=?`, invID).Scan(&n)
	if n != 0 {
		t.Fatalf("preview must write nothing, found %d Returns rows", n)
	}
	if q := productQty(t, s, pid); q != 10000 {
		t.Fatalf("preview must not touch stock, got %d", q)
	}
	res, err := s.ProcessReturn(ctx, u, invID, lines, "تالف", "Cash")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.TotalRefund != prev.TotalRefund || res.CashRefund != prev.CashRefund ||
		res.DebtReduction != prev.DebtReduction || res.ProfitImpact != prev.ProfitImpact {
		t.Fatalf("execution drifted from preview: preview=%+v executed=%+v", prev, res)
	}
}

// TestM2_PreviewPromoExact (M2-4 + B5): the 289-piastre pin through
// the preview — 50% tea promo, invoice discount 500, net 1300:
// returning 1 tea previews a refund of exactly 289 and a profit
// impact of 289 − 1×500 = −211.
func TestM2_PreviewPromoExact(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := b2TestUser(t, s, "m2sup18", "supervisor")
	shiftID, err := s.OpenShift(ctx, u, money.Cents(100000), false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	tea := testProductB2(t, s, "شاي", 500, 800, 10000)
	sugar := testProductB2(t, s, "سكر", 1000, 1500, 10000)
	teaLine := fix18Detail{productID: tea, qty: 2000, unitPrice: 800, buyPrice: 500,
		itemDisc: 0, promoDisc: 800, totalPrice: mustMulQty(800, 2000)}
	sugarLine := fix18Detail{productID: sugar, qty: 1000, unitPrice: 1500, buyPrice: 1000,
		itemDisc: 500, promoDisc: 0, totalPrice: 1000}
	invID := fix18SaleInvoice(t, s, u, shiftID, 1,
		[]fix18Detail{teaLine, sugarLine}, 1000, 800, 1300, 1300, 0, "Cash", 1)
	prev, err := s.PreviewReturn(ctx, u, invID,
		[]ReturnLineInput{{ProductID: tea, Qty: 1000}}, "Cash")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if prev.TotalRefund != 289 {
		t.Fatalf("preview refund = %d, want exactly 289", prev.TotalRefund)
	}
	if prev.ProfitImpact != -211 {
		t.Fatalf("preview profit impact = %d, want -211 (289 − 500 buy)", prev.ProfitImpact)
	}
	res, err := s.ProcessReturn(ctx, u, invID,
		[]ReturnLineInput{{ProductID: tea, Qty: 1000}}, "تالف", "Cash")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.TotalRefund != 289 || res.ProfitImpact != -211 {
		t.Fatalf("execution drifted from preview: refund=%d impact=%d", res.TotalRefund, res.ProfitImpact)
	}
}

// TestM2_AnalyticsByReason (M2-5): returns analytics group by
// reason (count-desc) and carry the damaged quantity per product.
func TestM2_AnalyticsByReason(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m2admin", "admin")
	inv1 := testSaleInvoice(t, s, u, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	inv2 := testSaleInvoice(t, s, u, shiftID, 2, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	inv3 := testSaleInvoice(t, s, u, shiftID, 3, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	if _, err := s.ProcessReturnWithCondition(ctx, u, inv1,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash", "damaged"); err != nil {
		t.Fatalf("return 1: %v", err)
	}
	if _, err := s.ProcessReturn(ctx, u, inv2,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "خطأ في الصنف", "Cash"); err != nil {
		t.Fatalf("return 2: %v", err)
	}
	if _, err := s.ProcessReturn(ctx, u, inv3,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "خطأ في الصنف", "Cash"); err != nil {
		t.Fatalf("return 3: %v", err)
	}
	rep, err := s.GetReturnsAnalytics(ctx, admin, "", "")
	if err != nil {
		t.Fatalf("analytics: %v", err)
	}
	if len(rep.ByReason) != 2 {
		t.Fatalf("expected 2 reasons, got %+v", rep.ByReason)
	}
	// Count-desc: "خطأ في الصنف" (2) first, "تالف" (1) second.
	if rep.ByReason[0].Reason != "خطأ في الصنف" || rep.ByReason[0].Count != 2 || rep.ByReason[0].TotalValue != 4000 {
		t.Fatalf("first reason wrong: %+v", rep.ByReason[0])
	}
	if rep.ByReason[1].Reason != "تالف" || rep.ByReason[1].Count != 1 || rep.ByReason[1].Qty != 1000 {
		t.Fatalf("second reason wrong: %+v", rep.ByReason[1])
	}
	if len(rep.ByProduct) != 1 || rep.ByProduct[0].DamagedQty != 1000 {
		t.Fatalf("by-product damaged qty wrong: %+v", rep.ByProduct)
	}
}

// TestM2_DamagedStockDispose (M2-6): damaged stock is listed at the
// recorded buy prices and can be written off; over-quantity and
// missing-reason disposals are refused; sellable stock never moves.
func TestM2_DamagedStockDispose(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	if _, err := s.DB.Exec(`UPDATE Products SET Quantity=8000 WHERE ProductID=?`, pid); err != nil {
		t.Fatal(err)
	}
	invID := testSaleInvoice(t, s, u, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	if _, err := s.ProcessReturnWithCondition(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 2000}}, "تالف", "Cash", "damaged"); err != nil {
		t.Fatalf("damaged return: %v", err)
	}
	rows, err := s.GetDamagedStock(ctx, u, pid)
	if err != nil {
		t.Fatalf("damaged stock: %v", err)
	}
	if len(rows) != 1 || rows[0].Qty != 2000 || rows[0].Value != 2000 {
		t.Fatalf("damaged stock wrong: %+v — want qty 2000 value 2000", rows)
	}
	// Dispose needs adjust_stock, which the supervisor does NOT
	// hold — the admin does.
	admin := b2TestUser(t, s, "m2admin6", "admin")
	if _, err := s.DisposeDamagedStock(ctx, admin, pid, 5000, "إتلاف"); err == nil {
		t.Fatal("disposing more than on hand must be refused")
	}
	if _, err := s.DisposeDamagedStock(ctx, admin, pid, 1000, ""); err == nil {
		t.Fatal("disposing without a reason must be refused")
	}
	res, err := s.DisposeDamagedStock(ctx, admin, pid, 1000, "إتلاف — كسر")
	if err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if res.UnitValue != 1000 || res.Value != 1000 || res.RemainingQty != 1000 || res.RemainingValue != 1000 {
		t.Fatalf("dispose result wrong: %+v", res)
	}
	if q := productQty(t, s, pid); q != 8000 {
		t.Fatalf("dispose must never touch sellable stock, got %d", q)
	}
	rows, err = s.GetDamagedStock(ctx, u, 0)
	if err != nil {
		t.Fatalf("damaged stock: %v", err)
	}
	if len(rows) != 1 || rows[0].Qty != 1000 {
		t.Fatalf("damaged stock after dispose wrong: %+v", rows)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM StockMovements WHERE ProductID=? AND MovementType='damaged_disposal'`, pid).Scan(&n)
	if n != 1 {
		t.Fatalf("expected 1 damaged_disposal movement, got %d", n)
	}
}

// TestM2_VoidedFreeRestockAtOriginalBuy (M2-7): when the current
// BuyPrice changed after the sale, the voided-free restock (and the
// paid restock) still use the line's ORIGINAL buy price.
func TestM2_VoidedFreeRestockAtOriginalBuy(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	invID := m2BxgyEnv(t, s, u, shiftID, pid)
	// The buy price changed after the sale: 1000 → 9900.
	if _, err := s.DB.Exec(`UPDATE Products SET BuyPrice=9900 WHERE ProductID=?`, pid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProcessReturn(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 2000}}, "تالف", "Cash"); err != nil {
		t.Fatalf("return: %v", err)
	}
	var voidedBuy int64
	if err := s.DB.QueryRow(`SELECT BuyPrice FROM StockMovements WHERE ProductID=?
		AND Notes LIKE 'وحدات مجانية مستردة%'`, pid).Scan(&voidedBuy); err != nil {
		t.Fatalf("voided-free movement: %v", err)
	}
	if voidedBuy != 1000 {
		t.Fatalf("voided-free movement BuyPrice = %d, want original 1000 (not current 9900)", voidedBuy)
	}
	var restockBuy int64
	if err := s.DB.QueryRow(`SELECT BuyPrice FROM StockMovements WHERE ProductID=?
		AND MovementType='return'`, pid).Scan(&restockBuy); err != nil {
		t.Fatalf("restock movement: %v", err)
	}
	if restockBuy != 1000 {
		t.Fatalf("restock movement BuyPrice = %d, want original 1000", restockBuy)
	}
}

// TestM2_NoShiftPaidOutRefusedLoudly (M2-8): a paid-out refund with
// no shift open is refused LOUDLY (clear Arabic message naming the
// shift), for ANY payment method — while a fully debt-absorbed
// return with no shift is allowed, and the preview still works.
func TestM2_NoShiftPaidOutRefusedLoudly(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := b2TestUser(t, s, "m2noshift", "supervisor")
	pid := testProductB2(t, s, "سكر", 1000, 2000, 10000)
	// No shift is opened for this user.
	invID := testSaleInvoice(t, s, u, 0, 1, pid, 1000, 2000, 1000, 2000, 0, "Visa", 1)
	_, err := s.ProcessReturn(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Visa")
	if err == nil {
		t.Fatal("Visa paid-out refund with no shift open must be refused")
	}
	if !strings.Contains(err.Error(), "شيفت") {
		t.Fatalf("refusal must name the shift loudly, got %q", err.Error())
	}
	// The preview still works with no shift — and says so.
	prev, err := s.PreviewReturn(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "Visa")
	if err != nil {
		t.Fatalf("preview with no shift: %v", err)
	}
	if prev.ShiftOpen {
		t.Fatal("preview must report ShiftOpen=false with no shift")
	}
	if prev.TotalRefund != 2000 || prev.PaidOut != 2000 {
		t.Fatalf("preview wrong: %+v", prev)
	}
	// Debt-absorbed Visa return with no shift: allowed (nothing paid out).
	cust := testCustomer(t, s, "عميل بدون شيفت")
	a := testSaleInvoice(t, s, u, 0, 2, pid, 1000, 2000, 1000, 0, 2000, "Cash", cust)
	b := testSaleInvoice(t, s, u, 0, 3, pid, 1000, 2000, 1000, 2000, 0, "Visa", cust)
	res, err := s.ProcessReturn(ctx, u, b,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Visa")
	if err != nil {
		t.Fatalf("debt-absorbed return with no shift must be allowed: %v", err)
	}
	if res.DebtReduction != 2000 || res.CashRefund != 0 || res.NonCashRefund != 0 {
		t.Fatalf("debt-absorbed return wrong: debt=%d cash=%d noncash=%d",
			res.DebtReduction, res.CashRefund, res.NonCashRefund)
	}
	if m2Remaining(t, s, a) != 0 {
		t.Fatal("invoice A debt must be cleared")
	}
}

// TestM2_ProfitReportBreakdown (M2-9): gross → returns (count +
// refunded + profit reversed) → NET; a period with no returns
// reports count 0 and net == gross.
func TestM2_ProfitReportBreakdown(t *testing.T) {
	s, u, shiftID, pid := m2Env(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "m2admin9", "admin")
	today := Today()
	invID := testSaleInvoice(t, s, u, shiftID, 1, pid, 1000, 2000, 1000, 2000, 0, "Cash", 1)
	if _, err := s.ProcessReturn(ctx, u, invID,
		[]ReturnLineInput{{ProductID: pid, Qty: 1000}}, "تالف", "Cash"); err != nil {
		t.Fatalf("return: %v", err)
	}
	rep, err := s.ProfitReportFor(ctx, admin, today, today, "")
	if err != nil {
		t.Fatalf("profit report: %v", err)
	}
	// Sale: 2000 sales, 1000 cost → gross profit 1000. Return:
	// refunded 2000, profit reversed 2000 − 1000 = 1000 → net 0.
	if rep.GrossProfit != 1000 {
		t.Fatalf("gross profit = %d, want 1000", rep.GrossProfit)
	}
	if rep.ReturnsCount != 1 || rep.ReturnsRefunded != 2000 || rep.ReturnsProfitReversed != 1000 {
		t.Fatalf("returns breakdown wrong: count=%d refunded=%d reversed=%d",
			rep.ReturnsCount, rep.ReturnsRefunded, rep.ReturnsProfitReversed)
	}
	if rep.TotalProfit != 0 {
		t.Fatalf("net profit = %d, want 0 (gross 1000 − reversed 1000)", rep.TotalProfit)
	}
	// A period with no returns at all: count 0, net == gross.
	empty, err := s.ProfitReportFor(ctx, admin, "2020-01-01", "2020-01-01", "")
	if err != nil {
		t.Fatalf("empty profit report: %v", err)
	}
	if empty.ReturnsCount != 0 || empty.ReturnsRefunded != 0 || empty.ReturnsProfitReversed != 0 {
		t.Fatalf("empty period must report zero returns: %+v", empty)
	}
	if empty.TotalProfit != empty.GrossProfit {
		t.Fatalf("empty period: net %d must equal gross %d", empty.TotalProfit, empty.GrossProfit)
	}
}
