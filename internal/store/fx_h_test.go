// FX-H lane (review-m1 fix2, fix round 5) — pinned tests.
//
// FIX 1 (M-A): FX-B2 branch-2 cap falsely caps a legitimate payment.
// FIX 2 (L-A): two bare SUM(Quantity) scans surface the raw driver string.

package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// fxhBuy creates a purchase of exactly total cents (qty 1 x price
// total) and pins its CreatedAt, so the ledger sorts on it.
// Qty is milliunits (1 unit = 1000), so one whole unit is
// Qty(1000) — Qty(1) would total price/1000 and round a small
// purchase to zero.
func fxhBuy(t *testing.T, s *Store, admin *auth.User, vid, prod int64, createdAt string, total money.Cents) int64 {
	t.Helper()
	ctx := context.Background()
	pid, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines: []PurchaseLineInput{
			{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: total},
		},
		Paid:          0,
		PaymentMethod: "Visa",
		DueDate:       "2026-12-01",
	})
	if err != nil {
		t.Fatalf("create purchase %v: %v", total, err)
	}
	if _, err := s.DB.Exec(`UPDATE PurchaseInvoices SET CreatedAt=? WHERE PurchaseID=?`, createdAt, pid); err != nil {
		t.Fatalf("plant purchase CreatedAt: %v", err)
	}
	return pid
}

// fxhPay makes a general vendor payment and pins its PaymentDate.
// Amounts are distinct within each test, so the plant targets one row.
func fxhPay(t *testing.T, s *Store, admin *auth.User, vid int64, amount money.Cents, payDate string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.PayVendor(ctx, admin, vid, 0, amount, "Visa", ""); err != nil {
		t.Fatalf("pay vendor %v: %v", amount, err)
	}
	if _, err := s.DB.Exec(`UPDATE VendorPayments SET PaymentDate=? WHERE VendorID=? AND Amount=?`, payDate, vid, int64(amount)); err != nil {
		t.Fatalf("plant payment date: %v", err)
	}
}

// fxhPaymentMove returns the payment move stamped with the given date
// (tests with one payment per date use this to pick it out).
func fxhPaymentMove(t *testing.T, moves []*VendorLedgerMove, date string) *VendorLedgerMove {
	t.Helper()
	for _, m := range moves {
		if m.Kind == "payment" && m.Date == date {
			return m
		}
	}
	t.Fatalf("no payment move dated %q in %+v", date, moves)
	return nil
}

// fxhLedger loads the ledger and asserts stored == final == want.
func fxhLedger(t *testing.T, s *Store, admin *auth.User, vid int64, want money.Cents) *VendorLedger {
	t.Helper()
	led, err := s.VendorLedger(context.Background(), admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.Vendor.CurrentBalance != want {
		t.Fatalf("CurrentBalance = %v, want %v", led.Vendor.CurrentBalance, want)
	}
	if led.FinalBalance != want {
		t.Fatalf("ledger final = %v, want %v (== CurrentBalance)", led.FinalBalance, want)
	}
	return led
}

// TestFXH_MirrorLegitimatePaymentNotCapped (FIX 1, seams mirror):
// purchase 5000 @09:00, purchase 10000 @10:00, PayVendor 5001 @10:00.
// Balance at payment time is 15000, so the 5001 payment is legitimate
// (after = 9999) — branch 2 used to cap its displayed credit to the
// 5000 group-start, ending the ledger at 10000 instead of 9999.
func TestFXH_MirrorLegitimatePaymentNotCapped(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد المرآة"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 09:00:00", money.Cents(5000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 10:00:00", money.Cents(10000))
	fxhPay(t, s, admin, vid, money.Cents(5001), "2026-12-01 10:00:00")
	var before int64
	if err := s.DB.QueryRow(`SELECT BalanceBefore FROM VendorPayments WHERE VendorID=?`, vid).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != 15000 {
		t.Fatalf("stored BalanceBefore = %d, want 15000 (payment-time balance)", before)
	}
	led := fxhLedger(t, s, admin, vid, money.Cents(9999))
	pay := fxhPaymentMove(t, led.Moves, "2026-12-01 10:00:00")
	if pay.Credit != money.Cents(5001) {
		t.Fatalf("displayed payment credit = %v, want 5001 (legitimate payment, never capped)", pay.Credit)
	}
	var storedAmt int64
	if err := s.DB.QueryRow(`SELECT Amount FROM VendorPayments WHERE VendorID=?`, vid).Scan(&storedAmt); err != nil {
		t.Fatal(err)
	}
	if storedAmt != 5001 {
		t.Fatalf("stored VendorPayments amount = %d, want 5001", storedAmt)
	}
}

// TestFXH_RoundLegitimatePaymentNotCapped (FIX 1, money round):
// 4999 + same-second 100 + PayVendor 5000 → stored 99, final 99,
// credit 5000 uncapped (pre-fix: capped to 4999, final 100).
func TestFXH_RoundLegitimatePaymentNotCapped(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الجولة"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 09:00:00", money.Cents(4999))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 10:00:00", money.Cents(100))
	fxhPay(t, s, admin, vid, money.Cents(5000), "2026-12-01 10:00:00")
	led := fxhLedger(t, s, admin, vid, money.Cents(99))
	pay := fxhPaymentMove(t, led.Moves, "2026-12-01 10:00:00")
	if pay.Credit != money.Cents(5000) {
		t.Fatalf("displayed payment credit = %v, want 5000 (legitimate payment, never capped)", pay.Credit)
	}
}

// TestFXH_MinimalLegitimatePaymentNotCapped (FIX 1, money minimal):
// 100/100/101 → stored 99, final 99, credit 101 uncapped.
func TestFXH_MinimalLegitimatePaymentNotCapped(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد الحد الأدنى"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 09:00:00", money.Cents(100))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 10:00:00", money.Cents(100))
	fxhPay(t, s, admin, vid, money.Cents(101), "2026-12-01 10:00:00")
	led := fxhLedger(t, s, admin, vid, money.Cents(99))
	pay := fxhPaymentMove(t, led.Moves, "2026-12-01 10:00:00")
	if pay.Credit != money.Cents(101) {
		t.Fatalf("displayed payment credit = %v, want 101 (legitimate payment, never capped)", pay.Credit)
	}
}

// TestFXH_LegacyBalanceBeforeZeroNotCapped pins the safe degradation
// for legacy rows whose BalanceBefore is the DEFAULT 0 (no
// payment-time balance was ever recorded, so the data cannot prove a
// 1-piastre overpay): purchase 400 @09:00, a PLANTED 401 payment
// @10:00 with BalanceBefore omitted (= 0), purchase 100 @10:00,
// stored balance set to 100 (the FX-B2 target's stored value).
// The payment is NOT capped (credit stays 401) and the ledger final
// stays 99 — the pre-FX-B2 1-cent miss, never a wrong-direction
// final. A legacy row must never be wrongly capped; where the data
// does not support a cap, no cap is applied.
func TestFXH_LegacyBalanceBeforeZeroNotCapped(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد قديم"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 09:00:00", money.Cents(400))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 10:00:00", money.Cents(100))
	if _, err := s.DB.Exec(`INSERT INTO VendorPayments(VendorID,PurchaseID,Amount,PaymentMethod,PaymentDate,UserID,UserName,ShiftID,Notes)
		VALUES(?,NULL,401,'Visa','2026-12-01 10:00:00',1,'admin1',NULL,'')`, vid); err != nil {
		t.Fatalf("plant legacy payment: %v", err)
	}
	var bb int64
	if err := s.DB.QueryRow(`SELECT BalanceBefore FROM VendorPayments WHERE VendorID=?`, vid).Scan(&bb); err != nil {
		t.Fatal(err)
	}
	if bb != 0 {
		t.Fatalf("planted BalanceBefore = %d, want 0 (legacy default)", bb)
	}
	if _, err := s.DB.Exec(`UPDATE Vendors SET CurrentBalance=100 WHERE VendorID=?`, vid); err != nil {
		t.Fatal(err)
	}
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.Vendor.CurrentBalance != money.Cents(100) {
		t.Fatalf("CurrentBalance = %v, want 100", led.Vendor.CurrentBalance)
	}
	pay := fxhPaymentMove(t, led.Moves, "2026-12-01 10:00:00")
	if pay.Credit != money.Cents(401) {
		t.Fatalf("legacy payment credit = %v, want 401 (never capped without a proving BalanceBefore)", pay.Credit)
	}
	if led.FinalBalance != money.Cents(99) {
		t.Fatalf("ledger final = %v, want 99 (documented 1-cent miss on unprovable legacy rows)", led.FinalBalance)
	}
}

// TestFXH_GenuineZeroBalanceOnePiastreCapped pins the one
// BalanceBefore == 0 shape that MUST still cap: a genuine 1-piastre
// overpay on a zero balance, with the later purchase in the same
// second. Purchase 500 @09:00, pay 500 (balance 0), pay 1 @10:00
// (PayVendor records BalanceBefore 0 — a real 1-cent overpay),
// purchase 100 @10:00. Stored 100; the 1-cent payment's displayed
// credit caps to 0 and the final is exactly 100.
func TestFXH_GenuineZeroBalanceOnePiastreCapped(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد صفر"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 09:00:00", money.Cents(500))
	fxhPay(t, s, admin, vid, money.Cents(500), "2026-12-01 09:30:00")
	fxhPay(t, s, admin, vid, money.Cents(1), "2026-12-01 10:00:00")
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 10:00:00", money.Cents(100))
	var bb int64
	if err := s.DB.QueryRow(`SELECT BalanceBefore FROM VendorPayments WHERE VendorID=? AND Amount=1`, vid).Scan(&bb); err != nil {
		t.Fatal(err)
	}
	if bb != 0 {
		t.Fatalf("1-cent payment BalanceBefore = %d, want 0 (genuine zero-balance overpay)", bb)
	}
	led := fxhLedger(t, s, admin, vid, money.Cents(100))
	pay := fxhPaymentMove(t, led.Moves, "2026-12-01 10:00:00")
	if pay.Credit != money.Cents(0) {
		t.Fatalf("displayed 1-cent payment credit = %v, want 0 (capped to BalanceBefore)", pay.Credit)
	}
}

// fxhPlantAbsurdReturns plants two 6e18-quantity Returns rows for one
// invoice+product, so any SUM(Quantity) over them overflows int64
// (6e18 + 6e18 = 1.2e19 > MaxInt64). TotalRefund stays 0 so the
// already-refunded SUM is unaffected.
func fxhPlantAbsurdReturns(t *testing.T, s *Store, invID, prod int64) {
	t.Helper()
	for i := 0; i < 2; i++ {
		if _, err := s.DB.Exec(`INSERT INTO Returns(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalRefund,ReturnDate)
			VALUES(?,?,'صنف',6000000000000000000,0,0,0,?)`, invID, prod, Today()); err != nil {
			t.Fatalf("plant absurd return %d: %v", i, err)
		}
	}
}

// fxhOverflowSale builds a sale invoice (supervisor + open shift) for
// the FIX 2 tests and returns the store, user and invoice id.
func fxhOverflowSale(t *testing.T) (*Store, *auth.User, int64, int64) {
	t.Helper()
	s, u, shiftID, pid := m2Env(t)
	invID := testSaleInvoice(t, s, u, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	return s, u, invID, pid
}

// fxhAssertCleanOverflow fails unless err is exactly the clean Arabic
// ErrOverflow, with no raw driver string anywhere in it.
func fxhAssertCleanOverflow(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: got nil error, want clean Arabic ErrOverflow", what)
	}
	if err != money.ErrOverflow {
		t.Fatalf("%s: err = %q, want exactly money.ErrOverflow (%q)", what, err.Error(), money.ErrOverflow.Error())
	}
	if !strings.Contains(err.Error(), "المبلغ كبير جداً") {
		t.Fatalf("%s: err = %q, want the clean Arabic overflow text", what, err.Error())
	}
	for _, leak := range []string{"integer overflow", "SQL logic error", "sqlite", "driver"} {
		if strings.Contains(strings.ToLower(err.Error()), leak) {
			t.Fatalf("%s: err leaks raw string %q in %q", what, leak, err.Error())
		}
	}
}

// TestFXH_PreviewReturnOverflowClean (FIX 2.1): planted absurd Returns
// rows make alreadyReturnedQtyTx's SUM(Quantity) overflow; PreviewReturn
// must return the clean Arabic ErrOverflow, never the raw driver string.
func TestFXH_PreviewReturnOverflowClean(t *testing.T) {
	s, u, invID, pid := fxhOverflowSale(t)
	ctx := context.Background()
	fxhPlantAbsurdReturns(t, s, invID, pid)
	_, err := s.PreviewReturn(ctx, u, invID, []ReturnLineInput{{ProductID: pid, Qty: 1}}, "Cash")
	fxhAssertCleanOverflow(t, err, "PreviewReturn")
}

// TestFXH_CancelInvoiceOverflowClean (FIX 2.2): the same planted rows
// make CancelInvoice's retRows SUM(Quantity) scan overflow; it must
// return the clean Arabic ErrOverflow, never the raw driver string.
func TestFXH_CancelInvoiceOverflowClean(t *testing.T) {
	s, _, invID, pid := fxhOverflowSale(t)
	ctx := context.Background()
	fxhPlantAbsurdReturns(t, s, invID, pid)
	// m2Env's user is a supervisor, which lacks PermCancelInvoice;
	// the cancel itself must run as admin (the sale stays
	// supervisor-created, as in the PreviewReturn test).
	admin := testUser(t, s, "admin1", "admin")
	_, err := s.CancelInvoice(ctx, admin, invID, "اختبار فيض")
	fxhAssertCleanOverflow(t, err, "CancelInvoice")
}
