// FX-L lane (review-m1 fix2, fix round 7) — pinned tests.
//
// L-B [store, m1_payables.go]: `recorded` wraps and renders a PHANTOM
// derived-credit row. vendorLedgerMoves' collection loop did a plain
// `recorded += amt` and a plain `(p.amount - p.remaining) - recorded`.
// Plant: payable Amount=1e18 / Remaining=9e18 (corrupt: Remaining >
// Amount cannot arise via the app) + two genuine 5e18 PayablePayments
// rows (SourceVendorPaymentID NULL) + one 5e18 purchase at the same
// timestamp so the FX-J checked running loop stays in range. True
// recorded = 1e19 (unrepresentable) wraps to -8446744073709551616;
// true derived < 0 (no row should exist) but the wrapped derived is
// +446744073709551616, rendered as a real ledger row "سداد مستحق يدوي
// (قبل الترحيل)" with wrong mid-ledger balances, VendorLedger
// returning nil error. The FX-J running-loop check cannot catch it
// by construction (every partial sum stays in range). The fix is
// checked accumulation for `recorded` and a checked `derived`
// computation covering BOTH subtractions, refusing with
// money.ErrOverflow like the running loop.

package store

import (
	"context"
	"testing"

	"cashierpos-go/internal/money"
)

// fxlPlantCorruptPayable inserts a vendor Payables row directly with
// the given amount / remaining. Remaining > Amount is corrupt data
// that cannot arise via the app (settle refuses overpay); it is
// planted, exactly like the FX-J huge-purchase plant.
func fxlPlantCorruptPayable(t *testing.T, s *Store, vid int64, amount, remaining int64, createdAt string) int64 {
	t.Helper()
	res, err := s.DB.Exec(`INSERT INTO Payables(Kind,PartyID,Amount,Remaining,Status,CreatedAt)
		VALUES('vendor', ?, ?, ?, 'open', ?)`, vid, amount, remaining, createdAt)
	if err != nil {
		t.Fatalf("plant corrupt payable: %v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("payable last insert id: %v", err)
	}
	return id
}

// fxlPlantGenuineSettle inserts a genuine PayablePayments row
// (SourceVendorPaymentID NULL) directly with the given amount.
func fxlPlantGenuineSettle(t *testing.T, s *Store, payableID, amount int64, paidAt string) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO PayablePayments(PayableID,Amount,PaymentMethod,PaidAt,SourceVendorPaymentID)
		VALUES(?, ?, 'Cash', ?, NULL)`, payableID, amount, paidAt); err != nil {
		t.Fatalf("plant genuine settle: %v", err)
	}
}

// TestFXL_LedgerRecordedSumOverflowClean (L-B reproduction): payable
// Amount=1e18 / Remaining=9e18 + two genuine 5e18 settles + one 5e18
// purchase, all at 2026-12-01 10:00:00. Pre-fix VendorLedger returned
// nil error and rendered a phantom derived-credit row of
// +446744073709551616 ("سداد مستحق يدوي (قبل الترحيل)"). The ledger
// must refuse with clean money.ErrOverflow and render nothing.
func TestFXL_LedgerRecordedSumOverflowClean(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد فيض مستحق"})
	fxjPlantHugePurchase(t, s, vid, "INV-FXL-1", "2026-12-01 10:00:00", 5000000000000000000)
	pid := fxlPlantCorruptPayable(t, s, vid, 1000000000000000000, 9000000000000000000, "2026-12-01 10:00:00")
	fxlPlantGenuineSettle(t, s, pid, 5000000000000000000, "2026-12-01 10:00:00")
	fxlPlantGenuineSettle(t, s, pid, 5000000000000000000, "2026-12-01 10:00:00")
	led, err := s.VendorLedger(ctx, admin, vid)
	fxhAssertCleanOverflow(t, err, "VendorLedger recorded sum")
	if led != nil {
		t.Fatalf("VendorLedger on overflow = %+v, want nil (nothing rendered)", led)
	}
}

// TestFXL_LedgerDerivedCreditSane: a legitimate derived credit still
// renders — a pre-fix settlement that wrote no PayablePayments row
// (Amount 10000, Remaining 4000, one genuine settle of 1000 recorded
// → derived = (10000-4000)-1000 = 5000). The checked computation must
// refuse only on true int64 overflow, NOT on a sane derived credit.
func TestFXL_LedgerDerivedCreditSane(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد مستحق سليم"})
	pid := fxlPlantCorruptPayable(t, s, vid, 10000, 4000, "2026-12-01 10:00:00")
	fxlPlantGenuineSettle(t, s, pid, 1000, "2026-12-01 10:00:00")
	led, err := s.VendorLedger(ctx, admin, vid)
	if err != nil {
		t.Fatalf("VendorLedger on sane derived credit: %v", err)
	}
	var derived *VendorLedgerMove
	for _, m := range led.Moves {
		if m.Notes == "سداد مستحق يدوي (قبل الترحيل)" {
			derived = m
		}
	}
	if derived == nil {
		t.Fatalf("no derived-credit row rendered, moves = %+v", led.Moves)
	}
	if derived.Credit != money.Cents(5000) {
		t.Fatalf("derived credit = %v, want 5000", derived.Credit)
	}
	if led.FinalBalance != money.Cents(4000) {
		t.Fatalf("FinalBalance = %v, want 4000", led.FinalBalance)
	}
}

// TestFXL_LedgerDerivedBaseOverflowClean (R7 seam P1): pins the FIRST
// SubChecked in vendorLedgerMoves' derived computation
// (m1_payables.go:546, base = Amount − Remaining). Plant: payable
// Amount=9e18 / Remaining=−9e18, NO settles. recorded = 0 (the
// AddChecked loop never trips), base = 9e18 − (−9e18) = 1.8e19 —
// unrepresentable — so VendorLedger must refuse with clean
// money.ErrOverflow and render nothing. Pre-fix (plain subtraction)
// base wrapped to −446744073709551616 and no error was returned.
func TestFXL_LedgerDerivedBaseOverflowClean(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد فيض أساس"})
	fxlPlantCorruptPayable(t, s, vid, 9000000000000000000, -9000000000000000000, "2026-12-01 10:00:00")
	led, err := s.VendorLedger(ctx, admin, vid)
	fxhAssertCleanOverflow(t, err, "VendorLedger derived base")
	if led != nil {
		t.Fatalf("VendorLedger on derived-base overflow = %+v, want nil (nothing rendered)", led)
	}
}

// TestFXL_LedgerDerivedStepOverflowClean (R7 seam P2): pins the SECOND
// SubChecked in vendorLedgerMoves' derived computation
// (m1_payables.go:550, derived = base − recorded). Plant: payable
// Amount=1e17 / Remaining=−9e18 + ONE genuine settle of −9e17.
// recorded = −9e17 fits (the AddChecked loop never trips),
// base = 1e17 − (−9e18) = 9.1e18 fits (the base SubChecked never
// trips), derived = 9.1e18 − (−9e17) = 1e19 — unrepresentable — so
// VendorLedger must refuse with clean money.ErrOverflow and render
// nothing. Pre-fix (plain subtraction) derived wrapped to
// −8446744073709551616 and no error was returned.
//
// NOTE — plant values differ from the first-draft spec (Amount 1e18 /
// Remaining 0 / settle −9e18): that plant does NOT isolate this site.
// With Remaining 0, derived = Amount − recorded equals the running
// ledger total, so on the reverted tree the FX-J checked running loop
// refuses first (running = 1e18 + 9e18) and the test stays green even
// with the derived SubChecked deleted — verified live in the scratch
// copy. The values here separate the two: the running total
// (Amount − recorded = 1e18) fits, while only derived overflows, so
// the revert-proof below fails exactly on this site.
func TestFXL_LedgerDerivedStepOverflowClean(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد فيض مشتق"})
	pid := fxlPlantCorruptPayable(t, s, vid, 100000000000000000, -9000000000000000000, "2026-12-01 10:00:00")
	fxlPlantGenuineSettle(t, s, pid, -900000000000000000, "2026-12-01 10:00:00")
	led, err := s.VendorLedger(ctx, admin, vid)
	fxhAssertCleanOverflow(t, err, "VendorLedger derived step")
	if led != nil {
		t.Fatalf("VendorLedger on derived-step overflow = %+v, want nil (nothing rendered)", led)
	}
}
