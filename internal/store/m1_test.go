// M1 lane tests — money-correctness core (Python → Go parity Phase 2).
//
// M1-1 purchase-invoice date = chosen date; M1-2 BEGIN IMMEDIATE on
// money mutations; M1-3 payables ↔ vendor-balance one truth; M1-4
// settle-payable cash leg inside one tx; M1-5 qty max 100000 cap.

package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"cashierpos-go/internal/money"
)

func m1VendorBalance(t *testing.T, s *Store, vendorID int64) money.Cents {
	t.Helper()
	var bal int64
	if err := s.DB.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vendorID).Scan(&bal); err != nil {
		t.Fatalf("vendor balance: %v", err)
	}
	return money.Cents(bal)
}

func m1ProductQty(t *testing.T, s *Store, productID int64) money.Qty {
	t.Helper()
	var q int64
	if err := s.DB.QueryRow(`SELECT Quantity FROM Products WHERE ProductID=?`, productID).Scan(&q); err != nil {
		t.Fatalf("product qty: %v", err)
	}
	return money.Qty(q)
}

// ---------------------------------------------------------- M1-1 purchase date

func TestM1_PurchaseDateChosenStoredExactly(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التاريخ"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	pid, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid, PurchaseDate: "2026-06-15",
		Lines: []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid: 0, PaymentMethod: "Visa",
	})
	if err != nil {
		t.Fatalf("create purchase with chosen date: %v", err)
	}
	d, err := s.GetPurchase(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if d.Purchase.Date != "2026-06-15" {
		t.Fatalf("purchase date = %q, want 2026-06-15", d.Purchase.Date)
	}
}

func TestM1_PurchaseDateBadRefusedNothingSaved(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التاريخ"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	for _, bad := range []string{"2026-02-30", "15/06/2026", "2026-13-01", "2026-6-15", "غداً"} {
		_, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
			VendorID: vid, PurchaseDate: bad,
			Lines: []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
			Paid: 0, PaymentMethod: "Visa",
		})
		if err == nil {
			t.Fatalf("purchase date %q: expected refusal, got nil", bad)
		}
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM PurchaseInvoices`).Scan(&n)
	if n != 0 {
		t.Fatalf("bad dates saved %d purchase invoices, want 0", n)
	}
	if m1ProductQty(t, s, prod) != money.Qty(10000) {
		t.Fatal("bad date moved stock")
	}
}

func TestM1_PurchaseDateEmptyDefaultsToToday(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التاريخ"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	pid, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.GetPurchase(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if d.Purchase.Date != Today() {
		t.Fatalf("purchase date = %q, want today %q", d.Purchase.Date, Today())
	}
}

// ---------------------------------------------------------- M1-2 BEGIN IMMEDIATE

// Two concurrent purchases against two Store handles on the SAME file
// (two writers, the Python race probe shape: stock 100 + 1 + 1 = 102,
// vendor balance 0 + 10 + 10 = 20 EGP). With a deferred transaction
// the overlapping writers do NOT complete cleanly (the loser fails
// loudly with SQLITE_BUSY on the lock upgrade — database/sql holds the
// SHARED lock for the whole deferred tx, so unlike Python's
// lock-free SELECTs it cannot silently write back a stale base; the
// negative-control probe confirmed the loud failure). BEGIN IMMEDIATE
// makes the loser block at BEGIN and re-read the winner's committed
// state, so both succeed with exact totals. Three rounds, fresh
// product each round, to make overlap near-certain.
func TestM1_TwoWriterPurchasesNoLostUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m1.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	ctx := context.Background()
	admin := testUser(t, s1, "m1admin", "admin")
	vid, _ := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد السباق"})
	for round := 0; round < 3; round++ {
		// Stock 100 units; each purchase buys 1 unit at 10.00 EGP, unpaid.
		prod := testProduct(t, s1, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(100000))
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		invNos := make([]string, 2)
		for i, st := range []*Store{s1, s2} {
			wg.Add(1)
			go func(i int, st *Store) {
				defer wg.Done()
				<-start
				_, invNos[i], errs[i] = st.CreatePurchase(ctx, admin, PurchaseInput{
					VendorID: vid,
					Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
					Paid:     0, PaymentMethod: "Visa",
				})
			}(i, st)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d writer %d: %v", round, i, err)
			}
		}
		if invNos[0] == invNos[1] {
			t.Fatalf("round %d: duplicate purchase numbers: %q", round, invNos[0])
		}
		if got := m1ProductQty(t, s1, prod); got != money.Qty(102000) {
			t.Fatalf("round %d: stock = %v milli, want 102000 (100 + 1 + 1 units)", round, got)
		}
	}
	if got := m1VendorBalance(t, s1, vid); got != money.Cents(6000) {
		t.Fatalf("vendor balance = %v, want 6000 (3 rounds x 10.00 + 10.00 EGP)", got)
	}
}

// ---------------------------------------------------------- M1-3 one truth

func TestM1_PayableVendorBalanceOneTruth(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد المستحقات"})
	if got := m1VendorBalance(t, s, vid); got != 0 {
		t.Fatalf("opening balance = %v, want 0", got)
	}
	// Add 50 EGP → balance +50.
	id, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(5000), Description: "مستحق يدوي"})
	if err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s, vid); got != money.Cents(5000) {
		t.Fatalf("balance after add 50 = %v, want 5000", got)
	}
	// Settle partial 20 → balance −20; settle the rest → 0.
	if _, err := s.SettlePayable(ctx, admin, id, money.Cents(2000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s, vid); got != money.Cents(3000) {
		t.Fatalf("balance after partial settle 20 = %v, want 3000", got)
	}
	if _, err := s.SettlePayable(ctx, admin, id, money.Cents(3000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s, vid); got != 0 {
		t.Fatalf("balance after full settle = %v, want 0", got)
	}
	p, _ := s.GetPayable(ctx, admin, id)
	if p.Status != "paid" || p.Remaining != 0 {
		t.Fatalf("payable = %+v, want paid/0", p)
	}
	// Two PayablePayments rows (one per settle).
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM PayablePayments WHERE PayableID=?`, id).Scan(&n)
	if n != 2 {
		t.Fatalf("PayablePayments rows = %d, want 2", n)
	}
	// Courier payable: no vendor balance touched, at add or settle.
	cid, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "courier", PartyName: "مندوب",
		Amount: money.Cents(5000), Description: "توصيل"})
	if err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s, vid); got != 0 {
		t.Fatalf("courier add moved vendor balance to %v", got)
	}
	if _, err := s.SettlePayable(ctx, admin, cid, money.Cents(5000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s, vid); got != 0 {
		t.Fatalf("courier settle moved vendor balance to %v", got)
	}
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM PayablePayments WHERE PayableID=?`, cid).Scan(&n)
	if n != 0 {
		t.Fatalf("courier settle wrote %d PayablePayments rows, want 0", n)
	}
}

func TestM1_PayableCancelReversesBalance(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الإلغاء"})
	// Partial then cancel: balance 1000 − 400 settle = 600; cancel
	// reverses the remaining 600 → 0.
	id, _ := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(1000), Description: "إلغاء جزئي"})
	if _, err := s.SettlePayable(ctx, admin, id, money.Cents(400), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s, vid); got != money.Cents(600) {
		t.Fatalf("balance before cancel = %v, want 600", got)
	}
	if err := s.CancelPayable(ctx, admin, id, "ألغي الطلب"); err != nil {
		t.Fatalf("cancel partial payable: %v", err)
	}
	if got := m1VendorBalance(t, s, vid); got != 0 {
		t.Fatalf("balance after cancel = %v, want 0 (remaining reversed)", got)
	}
	p, _ := s.GetPayable(ctx, admin, id)
	if p.Status != "cancelled" || p.Remaining != money.Cents(600) {
		t.Fatalf("cancelled payable = %+v, want cancelled/remaining kept 600", p)
	}
	// Cancel at zero remaining: balance unchanged.
	if _, err := s.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',?,? ,1000,0,'','open','صفر متبقٍ',?,?)`, vid, "مورد الإلغاء", admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	var zeroID int64
	_ = s.DB.QueryRow(`SELECT PayableID FROM Payables WHERE Description='صفر متبقٍ'`).Scan(&zeroID)
	if err := s.CancelPayable(ctx, admin, zeroID, "إلغاء صفر"); err != nil {
		t.Fatalf("cancel at zero remaining: %v", err)
	}
	if got := m1VendorBalance(t, s, vid); got != 0 {
		t.Fatalf("cancel-at-zero moved balance to %v, want 0", got)
	}
}

// Legacy repair: a payable created before the fix (balance never
// raised) is repaired once on open, never twice, and a later settle
// stays exact.
func TestM1_PayableLegacyRepair(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m1.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := testUser(t, s1, "m1admin", "admin")
	vid, _ := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد قديم"})
	// Forge pre-fix state: open 50 EGP payable, balance still 0.
	if _, err := s1.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',?,? ,5000,5000,'','open','قديم',?,?)`, vid, "مورد قديم", admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	var pid int64
	_ = s1.DB.QueryRow(`SELECT PayableID FROM Payables WHERE Description='قديم'`).Scan(&pid)
	if got := m1VendorBalance(t, s1, vid); got != 0 {
		t.Fatalf("pre-repair balance = %v, want 0", got)
	}
	s1.Close()
	// Reopen: repair adds the 50 once.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s2, vid); got != money.Cents(5000) {
		t.Fatalf("balance after repair = %v, want 5000", got)
	}
	s2.Close()
	// Reopen again: still 50, never double-added.
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	if got := m1VendorBalance(t, s3, vid); got != money.Cents(5000) {
		t.Fatalf("balance after second open = %v, want 5000 (idempotent)", got)
	}
	// Settle 20 now: 50 − 20 = 30, no double-subtract.
	if _, err := s3.SettlePayable(ctx, admin, pid, money.Cents(2000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	if got := m1VendorBalance(t, s3, vid); got != money.Cents(3000) {
		t.Fatalf("balance after repair-then-settle = %v, want 3000", got)
	}
}

// General vendor payment spills leftover onto open vendor payables
// oldest-first; bound payments never spill.
func TestM1_PayVendorSpilloverOldestFirst(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التخصيص"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	// Purchase invoice: total 10 EGP, unpaid → balance 1000.
	invID, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Two open payables: #1 = 20 EGP (older), #2 = 30 EGP → balance 6000.
	p1, _ := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(2000), Description: "أول"})
	p2, _ := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(3000), Description: "ثانٍ"})
	if got := m1VendorBalance(t, s, vid); got != money.Cents(6000) {
		t.Fatalf("balance before payment = %v, want 6000", got)
	}
	// General payment 40 EGP: 10 to the invoice, 20 to payable #1
	// (paid), 10 to payable #2 (partial, 20 left).
	after, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(4000), "Visa", "دفعة عامة")
	if err != nil {
		t.Fatal(err)
	}
	if after != money.Cents(2000) {
		t.Fatalf("balance after = %v, want 2000", after)
	}
	var rem int64
	_ = s.DB.QueryRow(`SELECT RemainingAmount FROM PurchaseInvoices WHERE PurchaseID=?`, invID).Scan(&rem)
	if rem != 0 {
		t.Fatalf("invoice remaining = %d, want 0", rem)
	}
	pp1, _ := s.GetPayable(ctx, admin, p1)
	if pp1.Status != "paid" || pp1.Remaining != 0 {
		t.Fatalf("payable #1 = %+v, want paid/0", pp1)
	}
	pp2, _ := s.GetPayable(ctx, admin, p2)
	if pp2.Status != "partial" || pp2.Remaining != money.Cents(2000) {
		t.Fatalf("payable #2 = %+v, want partial/2000", pp2)
	}
	// Two spillover PayablePayments rows, both naming the payment.
	var n int
	var payID int64
	_ = s.DB.QueryRow(`SELECT VendorPaymentID FROM VendorPayments WHERE VendorID=? ORDER BY VendorPaymentID DESC LIMIT 1`, vid).Scan(&payID)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM PayablePayments WHERE SourceVendorPaymentID=?`, payID).Scan(&n)
	if n != 2 {
		t.Fatalf("spillover rows = %d, want 2", n)
	}
	// A bound payment is fully absorbed by its invoice: no spillover.
	inv2, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, inv2, money.Cents(1000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	pp2b, _ := s.GetPayable(ctx, admin, p2)
	if pp2b.Remaining != money.Cents(2000) {
		t.Fatalf("bound payment spilled onto payable #2: remaining %v", pp2b.Remaining)
	}
}

// The vendor ledger's running balance ends EXACTLY at CurrentBalance
// across purchases, payments, payable adds/settles and spillover.
func TestM1_VendorLedgerEndsExactlyAtBalance(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الدفتر"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(100000))
	// Purchase 100 EGP, paid 30 at purchase → balance 7000.
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(10000), PurchasePrice: money.Cents(1000)}},
		Paid:     money.Cents(3000), PaymentMethod: "Visa",
	}); err != nil {
		t.Fatal(err)
	}
	// Payable +50 → 12000; settle 20 → 10000.
	pid, _ := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(5000), Description: "مستحق"})
	if _, err := s.SettlePayable(ctx, admin, pid, money.Cents(2000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	// General payment 40: the invoice absorbs it all (7000 → 3000
	// remaining); balance 10000 − 4000 = 6000.
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(4000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	bal := m1VendorBalance(t, s, vid)
	if bal != money.Cents(6000) {
		t.Fatalf("balance = %v, want 6000", bal)
	}
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.FinalBalance != bal {
		t.Fatalf("ledger final = %v, want CurrentBalance %v", led.FinalBalance, bal)
	}
	if len(led.Moves) == 0 {
		t.Fatal("ledger has no moves")
	}
}

// ---------------------------------------------------------- M1-4 settle ordering

func TestM1_SettlePayableCashLegAtomic(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد السداد"})
	id, _ := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(5000), Description: "سداد نقدي"})
	// Drawer holds only 10 EGP: a 20 EGP cash settle is refused and
	// NOTHING moves — no CashBox row, payable untouched, balance kept.
	testOpenShift(t, s, admin, money.Cents(1000))
	if _, err := s.SettlePayable(ctx, admin, id, money.Cents(2000), "Cash", ""); err == nil {
		t.Fatal("cash settle over the drawer: expected refusal")
	}
	p, _ := s.GetPayable(ctx, admin, id)
	if p.Remaining != money.Cents(5000) || p.Status != "open" {
		t.Fatalf("refused settle moved the payable: %+v", p)
	}
	var cb int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM CashBox`).Scan(&cb)
	if cb != 0 {
		t.Fatalf("refused settle wrote %d CashBox rows, want 0", cb)
	}
	if got := m1VendorBalance(t, s, vid); got != money.Cents(5000) {
		t.Fatalf("refused settle moved the balance to %v", got)
	}
	// With a covered drawer the same settle commits everything at
	// once: payable −20, CashBox 'out' 20, balance −20.
	testOpenShift(t, s, admin, money.Cents(10000))
	if _, err := s.SettlePayable(ctx, admin, id, money.Cents(2000), "Cash", ""); err != nil {
		t.Fatalf("covered cash settle: %v", err)
	}
	p, _ = s.GetPayable(ctx, admin, id)
	if p.Remaining != money.Cents(3000) || p.Status != "partial" {
		t.Fatalf("settled payable = %+v, want partial/3000", p)
	}
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM CashBox WHERE MovementType='out' AND Amount=2000`).Scan(&cb)
	if cb != 1 {
		t.Fatalf("CashBox 'out' 2000 rows = %d, want 1", cb)
	}
	if got := m1VendorBalance(t, s, vid); got != money.Cents(3000) {
		t.Fatalf("balance after cash settle = %v, want 3000", got)
	}
}

// ---------------------------------------------------------- M1-5 qty cap

func TestM1_QtyCapPurchase(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الكمية"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	// 100001 units on one purchase line: refused, nothing saved.
	_, _, err = s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(100001000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	})
	mustErr(t, err, "purchase qty 100001")
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM PurchaseInvoices`).Scan(&n)
	if n != 0 {
		t.Fatalf("over-cap purchase saved %d invoices, want 0", n)
	}
	// Exactly 100000 units: allowed.
	_, _, err = s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(100000000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	})
	if err != nil {
		t.Fatalf("purchase qty 100000: %v", err)
	}
}

func TestM1_QtyCapSaleMergedLines(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	cashier := testUser(t, s, "m1cash", "cashier")
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(200000000))
	testOpenShift(t, s, cashier, money.Cents(100000))
	// Two additions of 60000 units each are each under the cap, but
	// they merge into one 120000-unit line — refused.
	_, err = s.CreateInvoice(ctx, cashier, CreateInvoiceInput{
		CustomerID: 1, SaleType: "retail", PaymentMethod: "Visa",
		Lines: []SaleLineInput{
			{ProductID: prod, Qty: money.Qty(60000000)},
			{ProductID: prod, Qty: money.Qty(60000000)},
		},
	})
	mustErr(t, err, "merged sale qty 120000")
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM Invoices`).Scan(&n)
	if n != 0 {
		t.Fatalf("over-cap sale saved %d invoices, want 0", n)
	}
	// A single 100000-unit line is allowed.
	_, err = s.CreateInvoice(ctx, cashier, CreateInvoiceInput{
		CustomerID: 1, SaleType: "retail", PaymentMethod: "Visa",
		Lines:      []SaleLineInput{{ProductID: prod, Qty: money.Qty(100000000)}},
	})
	if err != nil {
		t.Fatalf("sale qty 100000: %v", err)
	}
}

// ---------------------------------------------------------- FA fix round 1 (F9 pins)

// (a) Backfill exactness on realistic pre-lane rows: PaidAtPurchase
// == PaidAmount − bound VendorPayments, floored at 0. Pre-lane, a
// general payment never touched PaidAmount, so the formula is exact
// for bound-partial, bound-full, no-payments, corrupt-overpay and
// zero-PaidAmount rows alike. Forged rows are inserted directly,
// the marker is cleared and PaidAtPurchase zeroed, then the reopen
// runs the one-shot backfill; a second open must not change values.
func TestM1_BackfillPaidAtPurchaseExact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m1.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := testUser(t, s1, "m1admin", "admin")
	vid, _ := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد الترحيل"})
	// PurchaseID, Total, PaidAmount, Remaining, bound payments, want.
	rows := []struct {
		id      int64
		total   int64
		paid    int64
		rem     int64
		bound   []int64
		want    int64
		comment string
	}{
		{1, 10000, 5000, 5000, []int64{2000}, 3000, "bound-partial"},
		{2, 10000, 10000, 0, []int64{6000, 4000}, 0, "bound-full"},
		{3, 2000, 2000, 0, nil, 2000, "no payments"},
		{4, 5000, 1000, 4000, []int64{6000}, 0, "corrupt overpay floored"},
		{5, 3000, 0, 3000, nil, 0, "zero PaidAmount"},
	}
	for _, r := range rows {
		if _, err := s1.DB.Exec(`INSERT INTO PurchaseInvoices(PurchaseID,InvoiceNumber,VendorID,PurchaseDate,
			TotalAmount,PaidAmount,RemainingAmount,PaidAtPurchase,PaymentMethod,UserName)
			VALUES(?,?,?,?,?,?,?,?, 'Visa',?)`, r.id, "PI-00000"+string(rune('0'+r.id)), vid, "2026-06-15",
			r.total, r.paid, r.rem, 0, admin.UserName); err != nil {
			t.Fatalf("insert pre-lane purchase %d: %v", r.id, err)
		}
		for i, amt := range r.bound {
			if _, err := s1.DB.Exec(`INSERT INTO VendorPayments(VendorID,PurchaseID,Amount,PaymentMethod,PaymentDate,UserName)
				VALUES(?,?,?, 'Visa','2026-06-15',?)`, vid, r.id, amt, admin.UserName); err != nil {
				t.Fatalf("insert bound payment %d/%d: %v", r.id, i, err)
			}
		}
	}
	// Simulate pre-lane state: no backfill marker, zeroed column.
	if _, err := s1.DB.Exec(`DELETE FROM AppSettings WHERE Key='paid_at_purchase_backfilled'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.DB.Exec(`UPDATE PurchaseInvoices SET PaidAtPurchase=0`); err != nil {
		t.Fatal(err)
	}
	s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		var pap int64
		if err := s2.DB.QueryRow(`SELECT PaidAtPurchase FROM PurchaseInvoices WHERE PurchaseID=?`, r.id).Scan(&pap); err != nil {
			t.Fatalf("backfill %s (id %d): %v", r.comment, r.id, err)
		}
		if pap != r.want {
			t.Fatalf("backfill %s (id %d): PaidAtPurchase = %d, want %d", r.comment, r.id, pap, r.want)
		}
	}
	if got := s2.GetSetting("paid_at_purchase_backfilled"); got != "1" {
		t.Fatalf("backfill marker = %q, want \"1\"", got)
	}
	s2.Close()
	// Second open: one-shot, values unchanged.
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	for _, r := range rows {
		var pap int64
		_ = s3.DB.QueryRow(`SELECT PaidAtPurchase FROM PurchaseInvoices WHERE PurchaseID=?`, r.id).Scan(&pap)
		if pap != r.want {
			t.Fatalf("second open %s (id %d): PaidAtPurchase = %d, want %d (not idempotent)", r.comment, r.id, pap, r.want)
		}
	}
}

// (b) Spillover + ledger: the F1 probe scenario. Invoice 1000 +
// payables 2000/3000, general payment 4000 → stored balance 2000 and
// the ledger must end EXACTLY there, with no phantom "قبل الترحيل"
// credits for the spillover. Assertions are order-independent
// (final balance + note content), except the running-balance check,
// which pins the M3 tie-break: same-timestamp debits (payable_add)
// sort before credits (payment), so the running total never dips
// below zero here.
func TestM1_LedgerSpilloverEndsExactlyAtBalance(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الترحيل"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(2000), Description: "أول"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(3000), Description: "ثانٍ"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(4000), "Visa", "دفعة عامة"); err != nil {
		t.Fatal(err)
	}
	bal := m1VendorBalance(t, s, vid)
	if bal != money.Cents(2000) {
		t.Fatalf("stored balance = %v, want 2000", bal)
	}
	moves, err := vendorLedgerMoves(s.DB, vid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range moves {
		if m.Notes == "سداد مستحق يدوي (قبل الترحيل)" {
			t.Fatalf("phantom pre-migration credit for post-fix spillover: %+v", m)
		}
		if m.BalanceAfter < 0 {
			t.Fatalf("mid-ledger negative running balance: %+v", m)
		}
	}
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.FinalBalance != bal {
		t.Fatalf("ledger final = %v, want CurrentBalance %v", led.FinalBalance, bal)
	}
}

// (b2) Spillover then cancel of the partially-spilled payable:
// payment 2000 (1000 invoice + 1000 spill), cancel reverses the
// remaining 1000 → balance 0, ledger final 0, no mid-ledger negative
// (pre-fix the floor hid a −1000 raw sum here).
func TestM1_LedgerSpilloverThenCancelEndsExactly(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الإلغاء"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatal(err)
	}
	pid, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid,
		Amount: money.Cents(2000), Description: "ملغى"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(2000), "Visa", "دفعة عامة"); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelPayable(ctx, admin, pid, "ألغي الطلب"); err != nil {
		t.Fatal(err)
	}
	bal := m1VendorBalance(t, s, vid)
	if bal != 0 {
		t.Fatalf("stored balance after spillover+cancel = %v, want 0", bal)
	}
	moves, err := vendorLedgerMoves(s.DB, vid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range moves {
		if m.Notes == "سداد مستحق يدوي (قبل الترحيل)" {
			t.Fatalf("phantom pre-migration credit for post-fix spillover: %+v", m)
		}
		if m.BalanceAfter < 0 {
			t.Fatalf("mid-ledger negative running balance: %+v", m)
		}
	}
	if got := vendorLedgerFinalBalance(moves); got != bal {
		t.Fatalf("ledger final = %v, want CurrentBalance %v", got, bal)
	}
}

// (c) Pre-FK open: a hand-built database whose PurchaseInvoices has
// NO Vendors FK (and no PaidAtPurchase column — the pre-FIX-2 shape).
// True PaidAtPurchase = 3000 (PaidAmount 5000 − bound payment 2000).
// Opening with the new code must backfill it, then the FK rebuild
// must KEEP the column and its value, add the FK, and CreatePurchase
// must work afterwards. A second open must keep the value (the
// marker is already set, so no re-backfill can rescue a lost value).
func m1BuildPreFKDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl := `
CREATE TABLE Vendors (
	VendorID INTEGER PRIMARY KEY AUTOINCREMENT,
	VendorName TEXT NOT NULL,
	Phone TEXT DEFAULT '',
	Address TEXT DEFAULT '',
	Notes TEXT DEFAULT '',
	CreditLimit INTEGER NOT NULL DEFAULT 0,
	CurrentBalance INTEGER NOT NULL DEFAULT 0,
	IsActive INTEGER DEFAULT 1,
	CreatedDate TEXT
);
CREATE TABLE PurchaseInvoices (
	PurchaseID INTEGER PRIMARY KEY AUTOINCREMENT,
	InvoiceNumber TEXT,
	VendorID INTEGER,
	PurchaseDate TEXT,
	TotalAmount INTEGER NOT NULL DEFAULT 0,
	PaidAmount INTEGER NOT NULL DEFAULT 0,
	RemainingAmount INTEGER NOT NULL DEFAULT 0,
	DueDate TEXT,
	PaymentMethod TEXT DEFAULT 'Cash',
	UserID INTEGER,
	UserName TEXT DEFAULT '',
	ShiftID INTEGER,
	Notes TEXT DEFAULT '',
	IsCanceled INTEGER DEFAULT 0
);
CREATE TABLE VendorPayments (
	VendorPaymentID INTEGER PRIMARY KEY AUTOINCREMENT,
	VendorID INTEGER NOT NULL,
	PurchaseID INTEGER,
	Amount INTEGER NOT NULL,
	PaymentMethod TEXT DEFAULT 'Cash',
	PaymentDate TEXT,
	UserID INTEGER,
	UserName TEXT DEFAULT '',
	ShiftID INTEGER,
	BalanceBefore INTEGER DEFAULT 0,
	BalanceAfter INTEGER DEFAULT 0,
	Notes TEXT DEFAULT '',
	FOREIGN KEY(VendorID) REFERENCES Vendors(VendorID),
	FOREIGN KEY(PurchaseID) REFERENCES PurchaseInvoices(PurchaseID)
);
CREATE TABLE AppSettings (Key TEXT PRIMARY KEY, Value TEXT);
`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("build pre-FK DDL: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO Vendors(VendorID,VendorName,CurrentBalance,CreatedDate)
		VALUES(1,'مورد قديم',7000,'2026-06-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO PurchaseInvoices(PurchaseID,InvoiceNumber,VendorID,PurchaseDate,
		TotalAmount,PaidAmount,RemainingAmount,PaymentMethod,UserName)
		VALUES(1,'PI-000001',1,'2026-06-15',10000,5000,5000,'Visa','m1admin')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO VendorPayments(VendorPaymentID,VendorID,PurchaseID,Amount,
		PaymentMethod,PaymentDate,UserName,BalanceBefore,BalanceAfter)
		VALUES(1,1,1,2000,'Visa','2026-06-15','m1admin',10000,8000)`); err != nil {
		t.Fatal(err)
	}
}

func TestM1_PreFKOpenKeepsPaidAtPurchase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefk.db")
	m1BuildPreFKDB(t, path)
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open pre-FK DB: %v", err)
	}
	var pap int64
	if err := s.DB.QueryRow(`SELECT PaidAtPurchase FROM PurchaseInvoices WHERE PurchaseID=1`).Scan(&pap); err != nil {
		t.Fatalf("PaidAtPurchase unreadable after open: %v", err)
	}
	if pap != 3000 {
		t.Fatalf("PaidAtPurchase = %d, want 3000 (backfill survived the FK rebuild)", pap)
	}
	var fk int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list('PurchaseInvoices') WHERE "table"='Vendors' AND "from"='VendorID'`).Scan(&fk)
	if fk != 1 {
		t.Fatalf("FK not added by rebuild (count=%d)", fk)
	}
	// CreatePurchase must work on the rebuilt table.
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: 1,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatalf("CreatePurchase after rebuild: %v", err)
	}
	s.Close()
	// Second open: the value survives (no re-backfill can rescue it).
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	_ = s2.DB.QueryRow(`SELECT PaidAtPurchase FROM PurchaseInvoices WHERE PurchaseID=1`).Scan(&pap)
	if pap != 3000 {
		t.Fatalf("second open: PaidAtPurchase = %d, want 3000", pap)
	}
}

// (d) Dangling repair marker: one repairable pre-fix payable (real
// vendor, remaining 3000) and one dangling (PartyID 9999, no vendor
// row). After open the marker must be EXACTLY
// {"repaired":[<id>],"dangling":1} — dangling counted, never marked,
// balance raised only by the repairable one — and a second open must
// leave marker and balance unchanged.
func TestM1_RepairMarkerDanglingExact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m1.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := testUser(t, s1, "m1admin", "admin")
	vid, _ := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد قديم"})
	// Forge pre-fix rows directly (unmarked, balance never raised).
	if _, err := s1.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',?,? ,3000,3000,'','open','قابل للإصلاح',?,?)`, vid, "مورد قديم", admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',9999,'مورد مفقود',7000,7000,'','open','معلّق',?,?)`, admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	var repairableID int64
	_ = s1.DB.QueryRow(`SELECT PayableID FROM Payables WHERE Description='قابل للإصلاح'`).Scan(&repairableID)
	if got := m1VendorBalance(t, s1, vid); got != 0 {
		t.Fatalf("pre-repair balance = %v, want 0", got)
	}
	s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	wantMarker := `{"repaired":[` + itoa64(repairableID) + `],"dangling":1}`
	if got := s2.GetSetting(repairMarkerKey); got != wantMarker {
		t.Fatalf("repair marker = %q, want %q", got, wantMarker)
	}
	if got := m1VendorBalance(t, s2, vid); got != money.Cents(3000) {
		t.Fatalf("balance after repair = %v, want 3000 (dangling added nothing)", got)
	}
	s2.Close()
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	if got := s3.GetSetting(repairMarkerKey); got != wantMarker {
		t.Fatalf("second open: repair marker = %q, want %q (dangling re-counted, never marked)", got, wantMarker)
	}
	if got := m1VendorBalance(t, s3, vid); got != money.Cents(3000) {
		t.Fatalf("second open: balance = %v, want 3000 (repair idempotent)", got)
	}
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
