// Package store — FX-B close-out lane (review-m1 fix2): pinned tests
// for #5 (CreatePurchase balance overflow) and #8 (ledger 1-piastre
// overpay, mid-ledger). #3 is display-only; it is pinned by the web
// tests (internal/web/fx_b_test.go + fx_b_ledger_render_test.go).
package store

import (
	"context"
	"math"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// TestFXB_CreatePurchaseOverflowRefused pins #5: a vendor whose stored
// balance is MaxInt64−100 must refuse a 1000¢ purchase with a clean
// Arabic refusal — and the vendor must NOT be bricked: the balance
// stays readable as int64 afterwards and no invoice is stored.
func TestFXB_CreatePurchaseOverflowRefused(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد فيض"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(5000))
	if _, err := s.DB.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, math.MaxInt64-100, vid); err != nil {
		t.Fatalf("plant near-max balance: %v", err)
	}
	_, _, err = s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines: []PurchaseLineInput{
			{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)},
		},
		Paid:          0,
		PaymentMethod: "Visa",
		DueDate:       "2026-12-01",
	})
	if err == nil {
		t.Fatal("overflow purchase should be refused, got nil error")
	}
	if !strings.Contains(err.Error(), "المبلغ كبير جداً") {
		t.Fatalf("overflow error = %q, want clean Arabic refusal (no raw driver string)", err.Error())
	}
	for _, leak := range []string{"sqlite", "driver", "REAL", "overflow", "converting"} {
		if strings.Contains(strings.ToLower(err.Error()), leak) {
			t.Fatalf("overflow error leaks raw string %q in %q", leak, err.Error())
		}
	}
	// Vendor NOT bricked: balance still readable as int64, unchanged.
	var balance int64
	if err := s.DB.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid).Scan(&balance); err != nil {
		t.Fatalf("balance no longer readable as int64 after refused overflow: %v", err)
	}
	if balance != math.MaxInt64-100 {
		t.Fatalf("balance = %d, want %d (unchanged)", balance, math.MaxInt64-100)
	}
	v, err := s.GetVendor(ctx, admin, vid)
	if err != nil {
		t.Fatalf("GetVendor after refused overflow: %v", err)
	}
	if v.CurrentBalance != money.Cents(math.MaxInt64-100) {
		t.Fatalf("GetVendor balance = %v, want %d", v.CurrentBalance, math.MaxInt64-100)
	}
	var invCount int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM PurchaseInvoices WHERE VendorID=?`, vid).Scan(&invCount); err != nil {
		t.Fatal(err)
	}
	if invCount != 0 {
		t.Fatalf("refused purchase stored %d invoice(s)", invCount)
	}
}

// TestFXB_CreatePurchaseNegativeBalanceRefused pins the #5 coordinator
// decision: a stored balance that is ALREADY negative is corrupt state
// — the purchase is refused loudly instead of silently clamping the
// corrupt balance into a purchase. The balance is left untouched.
func TestFXB_CreatePurchaseNegativeBalanceRefused(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد سالب"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(5000))
	if _, err := s.DB.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, -5, vid); err != nil {
		t.Fatalf("plant negative balance: %v", err)
	}
	_, _, err = s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines: []PurchaseLineInput{
			{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)},
		},
		Paid:          0,
		PaymentMethod: "Visa",
		DueDate:       "2026-12-01",
	})
	if err == nil {
		t.Fatal("purchase on corrupt negative balance should be refused, got nil error")
	}
	if !strings.Contains(err.Error(), "سالب") {
		t.Fatalf("negative-balance error = %q, want an Arabic refusal naming the negative balance", err.Error())
	}
	var balance int64
	if err := s.DB.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if balance != -5 {
		t.Fatalf("balance = %d, want -5 (untouched, not silently clamped)", balance)
	}
	var invCount int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM PurchaseInvoices WHERE VendorID=?`, vid).Scan(&invCount); err != nil {
		t.Fatal(err)
	}
	if invCount != 0 {
		t.Fatalf("refused purchase stored %d invoice(s)", invCount)
	}
}

// TestFXB_LedgerFinalEqualsBalanceAfterOverpayThenPurchase pins #8
// end-to-end: purchase 500¢, overpay 501¢ (the 1¢ D7 tolerance),
// then a second 500¢ purchase. The ledger final must equal
// CurrentBalance (500¢) — before the fix it ended 1¢ below (499¢).
// The stored payment row keeps its 501¢ amount; only the displayed
// credit is capped.
func TestFXB_LedgerFinalEqualsBalanceAfterOverpayThenPurchase(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد زيادة قرش"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(5000))
	buy := func(createdAt string) int64 {
		t.Helper()
		pid, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
			VendorID: vid,
			Lines: []PurchaseLineInput{
				{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(500)},
			},
			Paid:          0,
			PaymentMethod: "Visa",
			DueDate:       "2026-12-01",
		})
		if err != nil {
			t.Fatalf("create purchase: %v", err)
		}
		// Pin CreatedAt: the ledger sorts on it, and the defect's
		// sequence is purchase → overpay → purchase. Without
		// distinct stamps all three moves can share one second, and
		// the debit-first tie-break would order both purchases
		// before the payment (a different sequence than the one
		// being pinned).
		if _, err := s.DB.Exec(`UPDATE PurchaseInvoices SET CreatedAt=? WHERE PurchaseID=?`, createdAt, pid); err != nil {
			t.Fatalf("plant purchase CreatedAt: %v", err)
		}
		return pid
	}
	buy("2026-12-01 09:00:00") // balance 500
	after, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(501), "Visa", "")
	if err != nil {
		t.Fatalf("overpay by 1 cent (tolerance): %v", err)
	}
	if after != 0 {
		t.Fatalf("balance after 501¢ overpay = %v, want 0 (clamped)", after)
	}
	if _, err := s.DB.Exec(`UPDATE VendorPayments SET PaymentDate=? WHERE VendorID=?`, "2026-12-01 10:00:00", vid); err != nil {
		t.Fatalf("plant payment date: %v", err)
	}
	buy("2026-12-01 11:00:00") // balance 500 again
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.Vendor.CurrentBalance != money.Cents(500) {
		t.Fatalf("CurrentBalance = %v, want 500", led.Vendor.CurrentBalance)
	}
	if led.FinalBalance != money.Cents(500) {
		t.Fatalf("ledger final = %v, want 500 (== CurrentBalance); was 499 before the fix", led.FinalBalance)
	}
	// The payment move's DISPLAYED credit is the capped 500¢.
	var payMove *VendorLedgerMove
	for _, m := range led.Moves {
		if m.Kind == "payment" {
			payMove = m
		}
	}
	if payMove == nil {
		t.Fatal("no payment move in ledger")
	}
	if payMove.Credit != money.Cents(500) {
		t.Fatalf("displayed payment credit = %v, want 500 (capped from 501)", payMove.Credit)
	}
	// The stored row is untouched: still 501¢.
	var storedAmt int64
	if err := s.DB.QueryRow(`SELECT Amount FROM VendorPayments WHERE VendorID=?`, vid).Scan(&storedAmt); err != nil {
		t.Fatal(err)
	}
	if storedAmt != 501 {
		t.Fatalf("stored VendorPayments amount = %d, want 501 (display cap must not rewrite storage)", storedAmt)
	}
}

// TestFXB_LedgerOverpayBeyondOneCentNotMasked pins the #8 guardrail:
// a payment exceeding the running balance by MORE than 1 cent is left
// exactly as-is — the display never masks a real error. The state
// (a 505¢ payment against a 500¢ balance) cannot be produced through
// PayVendor, which refuses it, so the row is planted directly; the
// ledger must show the full 505¢ credit and the final-only floor.
func TestFXB_LedgerOverpayBeyondOneCentNotMasked(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد زيادة كبيرة"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(5000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines: []PurchaseLineInput{
			{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(500)},
		},
		Paid:          0,
		PaymentMethod: "Visa",
		DueDate:       "2026-12-01",
	}); err != nil {
		t.Fatalf("create purchase: %v", err)
	}
	if _, err := s.DB.Exec(`INSERT INTO VendorPayments(VendorID,PurchaseID,Amount,PaymentMethod,PaymentDate,UserID,UserName,ShiftID,BalanceBefore,BalanceAfter,Notes)
		VALUES(?,NULL,?,'Visa',?,1,'admin1',NULL,500,500,'')`, vid, 505, Now()); err != nil {
		t.Fatalf("plant overlarge payment: %v", err)
	}
	moves, err := vendorLedgerMoves(s.DB, vid)
	if err != nil {
		t.Fatal(err)
	}
	var payMove *VendorLedgerMove
	for _, m := range moves {
		if m.Kind == "payment" {
			payMove = m
		}
	}
	if payMove == nil {
		t.Fatal("no payment move in ledger")
	}
	if payMove.Credit != money.Cents(505) {
		t.Fatalf("overlarge payment credit = %v, want 505 (never capped, never masked)", payMove.Credit)
	}
	if got := vendorLedgerFinalBalance(moves); got != 0 {
		t.Fatalf("ledger final = %v, want 0 (final-only floor on the unmasked −5¢)", got)
	}
}

// TestFXB2_LedgerSameSecondOverpayThenPurchase pins the FX-B residual
// (FX-B2): purchase 400¢, overpay 401¢ (the 1¢ D7 tolerance, stored
// balance clamps to 0), then a later 100¢ purchase stamped with the
// IDENTICAL timestamp as the payment (same second). The debit-first
// tie-break sorts the 100¢ purchase debit BEFORE the payment, so the
// running balance at the payment reads 500 and the FX-B #8 cap
// (401 > 500? no) never bites: pre-fix the ledger final reads 99¢
// while CurrentBalance is 100¢. The fix caps the payment against the
// balance as if it came before the same-second debits (400¢), so the
// displayed credit is 400¢ and the final equals CurrentBalance.
func TestFXB2_LedgerSameSecondOverpayThenPurchase(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد نفس الثانية"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(5000))
	buy := func(createdAt string, price money.Cents) {
		t.Helper()
		pid, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
			VendorID: vid,
			Lines: []PurchaseLineInput{
				{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: price},
			},
			Paid:          0,
			PaymentMethod: "Visa",
			DueDate:       "2026-12-01",
		})
		if err != nil {
			t.Fatalf("create purchase: %v", err)
		}
		if _, err := s.DB.Exec(`UPDATE PurchaseInvoices SET CreatedAt=? WHERE PurchaseID=?`, createdAt, pid); err != nil {
			t.Fatalf("plant purchase CreatedAt: %v", err)
		}
	}
	buy("2026-12-01 09:00:00", money.Cents(400)) // balance 400
	after, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(401), "Visa", "")
	if err != nil {
		t.Fatalf("overpay by 1 cent (tolerance): %v", err)
	}
	if after != 0 {
		t.Fatalf("balance after 401¢ overpay = %v, want 0 (clamped)", after)
	}
	// Plant the payment AND the later purchase in the same second.
	if _, err := s.DB.Exec(`UPDATE VendorPayments SET PaymentDate=? WHERE VendorID=?`, "2026-12-01 10:00:00", vid); err != nil {
		t.Fatalf("plant payment date: %v", err)
	}
	buy("2026-12-01 10:00:00", money.Cents(100)) // balance 100 again
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.Vendor.CurrentBalance != money.Cents(100) {
		t.Fatalf("CurrentBalance = %v, want 100", led.Vendor.CurrentBalance)
	}
	if led.FinalBalance != money.Cents(100) {
		t.Fatalf("ledger final = %v, want 100 (== CurrentBalance); was 99 before the fix", led.FinalBalance)
	}
	var payMove *VendorLedgerMove
	for _, m := range led.Moves {
		if m.Kind == "payment" {
			payMove = m
		}
	}
	if payMove == nil {
		t.Fatal("no payment move in ledger")
	}
	if payMove.Credit != money.Cents(400) {
		t.Fatalf("displayed payment credit = %v, want 400 (capped from 401)", payMove.Credit)
	}
	var storedAmt int64
	if err := s.DB.QueryRow(`SELECT Amount FROM VendorPayments WHERE VendorID=?`, vid).Scan(&storedAmt); err != nil {
		t.Fatal(err)
	}
	if storedAmt != 401 {
		t.Fatalf("stored VendorPayments amount = %d, want 401 (display cap must not rewrite storage)", storedAmt)
	}
}

// TestFXB2_LedgerSameSecondPurchaseWithAtPurchaseCreditNotCapped
// pins the cap-basis definition: the basis is the running balance at
// the START of the same-second group (running minus the NET of
// earlier same-second moves), not running minus their Debit alone.
// A same-second purchase carries a PaidAtPurchase credit, so
// subtracting its Debit alone would shrink the basis by that credit
// and falsely cap a legitimate partial payment: purchase 400¢, then
// a 100¢ purchase paid 50¢ at purchase plus a 351¢ payment in the
// same second — stored balance 400+50−351 = 99¢, and the 351¢
// payment (≤ the 400¢ group-start balance) must stay exactly 351¢.
func TestFXB2_LedgerSameSecondPurchaseWithAtPurchaseCreditNotCapped(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد دفع جزئي"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(5000))
	pid, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines: []PurchaseLineInput{
			{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(400)},
		},
		Paid:          0,
		PaymentMethod: "Visa",
		DueDate:       "2026-12-01",
	})
	if err != nil {
		t.Fatalf("create purchase: %v", err)
	}
	if _, err := s.DB.Exec(`UPDATE PurchaseInvoices SET CreatedAt=? WHERE PurchaseID=?`, "2026-12-01 09:00:00", pid); err != nil {
		t.Fatalf("plant purchase CreatedAt: %v", err)
	}
	pid2, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines: []PurchaseLineInput{
			{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(100)},
		},
		Paid:          money.Cents(50),
		PaymentMethod: "Visa",
		DueDate:       "2026-12-01",
	})
	if err != nil {
		t.Fatalf("create second purchase: %v", err)
	}
	if _, err := s.DB.Exec(`UPDATE PurchaseInvoices SET CreatedAt=? WHERE PurchaseID=?`, "2026-12-01 10:00:00", pid2); err != nil {
		t.Fatalf("plant second purchase CreatedAt: %v", err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(351), "Visa", ""); err != nil {
		t.Fatalf("partial payment 351: %v", err)
	}
	if _, err := s.DB.Exec(`UPDATE VendorPayments SET PaymentDate=? WHERE VendorID=?`, "2026-12-01 10:00:00", vid); err != nil {
		t.Fatalf("plant payment date: %v", err)
	}
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatal(err)
	}
	if led.Vendor.CurrentBalance != money.Cents(99) {
		t.Fatalf("CurrentBalance = %v, want 99", led.Vendor.CurrentBalance)
	}
	if led.FinalBalance != money.Cents(99) {
		t.Fatalf("ledger final = %v, want 99 (== CurrentBalance)", led.FinalBalance)
	}
	var payMove *VendorLedgerMove
	for _, m := range led.Moves {
		if m.Kind == "payment" {
			payMove = m
		}
	}
	if payMove == nil {
		t.Fatal("no payment move in ledger")
	}
	if payMove.Credit != money.Cents(351) {
		t.Fatalf("displayed payment credit = %v, want 351 (legitimate partial payment, never capped)", payMove.Credit)
	}
}
