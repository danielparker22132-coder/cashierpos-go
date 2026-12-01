// FX-J lane (review-m1 fix2, fix round 6) — pinned tests.
//
// L1-money: vendorLedgerMoves' running sum wraps mid-ledger on absurd
// stored rows (purchase 5e18 + same-second purchase 5e18 + payment
// 5e18 shows BalanceAfter = -8446744073709551616 on the second move;
// the final stays modular-correct, so only the mid-ledger display is
// wrong). The running loop must refuse with clean money.ErrOverflow.
//
// L1-seams: GetReturnsAnalytics' first query does unchecked Go-side
// accumulation — p.Qty / p.DamagedQty plain +=, and lostProfitOf's
// plain `refund - cost`. Both must refuse with clean ErrOverflow.
// This CORRECTS the FX-H2 note that the first query "needs nothing":
// that note was wrong in this detail — the by-reason SUMs were
// wrapped, but the first query's Go-side Qty accumulation wraps too
// (two 5e18 rows in DIFFERENT reasons keep the by-reason SUMs correct
// and still wrap ByProduct Qty).

package store

import (
	"context"
	"math"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// fxjPlantHugePurchase inserts a PurchaseInvoices row directly with
// the given total. CreatePurchase cannot build a 5e18¢ purchase —
// MulQty(total, 1000) refuses the raw product first — so the absurd
// stored row is planted, exactly like the FX-H legacy payment plant.
func fxjPlantHugePurchase(t *testing.T, s *Store, vid int64, invNo, createdAt string, total int64) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO PurchaseInvoices(VendorID,InvoiceNumber,PurchaseDate,CreatedAt,TotalAmount,PaidAtPurchase,IsCanceled)
		VALUES(?, ?, '2026-12-01', ?, ?, 0, 0)`, vid, invNo, createdAt, total); err != nil {
		t.Fatalf("plant huge purchase %s: %v", invNo, err)
	}
}

// fxjPlantHugePayment inserts a VendorPayments row directly with the
// given amount. BalanceBefore is planted at 5e18: the true
// payment-time balance (1e19¢) is unrepresentable in int64, and
// credit == BalanceBefore means the FX-H cap gate leaves the move
// alone — the plant exercises the running sum, not the cap.
func fxjPlantHugePayment(t *testing.T, s *Store, vid int64, amount int64, payDate string) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO VendorPayments(VendorID,Amount,PaymentDate,BalanceBefore,PaymentMethod)
		VALUES(?, ?, ?, 5000000000000000000, 'Visa')`, vid, amount, payDate); err != nil {
		t.Fatalf("plant huge payment: %v", err)
	}
}

// TestFXJ_LedgerRunningSumOverflowClean (L1-money reproduction):
// two 5e18¢ purchases + one 5e18¢ payment, all in the same second.
// Purchases sort before the payment (rank 0 < 3), so the running sum
// hits 1e19¢ on the second move — pre-fix it wraps to
// BalanceAfter = -8446744073709551616. The ledger must refuse with
// clean Arabic money.ErrOverflow and render nothing (no wrapped
// negative balance anywhere).
func TestFXJ_LedgerRunningSumOverflowClean(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد فيض"})
	fxjPlantHugePurchase(t, s, vid, "INV-FXJ-1", "2026-12-01 10:00:00", 5000000000000000000)
	fxjPlantHugePurchase(t, s, vid, "INV-FXJ-2", "2026-12-01 10:00:00", 5000000000000000000)
	fxjPlantHugePayment(t, s, vid, 5000000000000000000, "2026-12-01 10:00:00")
	led, err := s.VendorLedger(ctx, admin, vid)
	fxhAssertCleanOverflow(t, err, "VendorLedger running sum")
	if led != nil {
		t.Fatalf("VendorLedger on overflow = %+v, want nil (nothing rendered)", led)
	}
}

// TestFXJ_LedgerNormalRunningBalances: a sane ledger still renders
// with exact running balances on every move (purchase 5000 @09:00,
// purchase 10000 @10:00, payment 5001 @10:00 → 5000, 15000, 9999).
func TestFXJ_LedgerNormalRunningBalances(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد سليم"})
	prod := testProduct(t, s, "سكر", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 09:00:00", money.Cents(5000))
	fxhBuy(t, s, admin, vid, prod, "2026-12-01 10:00:00", money.Cents(10000))
	fxhPay(t, s, admin, vid, money.Cents(5001), "2026-12-01 10:00:00")
	led := fxhLedger(t, s, admin, vid, money.Cents(9999))
	if len(led.Moves) != 3 {
		t.Fatalf("moves = %d, want 3", len(led.Moves))
	}
	want := []struct {
		kind string
		bal  money.Cents
	}{
		{"purchase", 5000},
		{"purchase", 15000},
		{"payment", 9999},
	}
	for i, w := range want {
		if led.Moves[i].Kind != w.kind || led.Moves[i].BalanceAfter != w.bal {
			t.Fatalf("move %d = kind %q BalanceAfter %v, want kind %q BalanceAfter %v",
				i, led.Moves[i].Kind, led.Moves[i].BalanceAfter, w.kind, w.bal)
		}
	}
}

// fxjAnalyticsEnv builds the returns-analytics fixture (supervisor +
// open shift + product + one sale invoice) and returns the store,
// admin, invoice id, product id and shift id.
func fxjAnalyticsEnv(t *testing.T) (*Store, *auth.User, int64, int64, int64) {
	t.Helper()
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	u := b2TestUser(t, s, "sup1", "supervisor")
	shiftID, err := s.OpenShift(ctx, u, money.Cents(10000), false)
	if err != nil {
		t.Fatalf("open shift: %v", err)
	}
	pid := testProductB2(t, s, "شاي-1", 1, 100, 100000)
	invID := testSaleInvoiceLines(t, s, u.ID, u.UserName, shiftID, 1, []int64{pid})
	return s, admin, invID, pid, shiftID
}

// TestFXJ_AnalyticsByProductQtyOverflowClean (L1-seams reproduction
// (a)): two 5e18-quantity rows with DIFFERENT reasons, so the
// FX-H2-wrapped by-reason SUMs stay correct (5e18 each) while the
// first query's Go-side ByProduct Qty wraps to -8446744073709551616.
// The analytics must refuse with clean money.ErrOverflow.
func TestFXJ_AnalyticsByProductQtyOverflowClean(t *testing.T) {
	s, admin, invID, pid, sh := fxjAnalyticsEnv(t)
	ctx := context.Background()
	fxh2PlantReturns(t, s, invID, pid, sh, admin.ID, 1, 5000000000000000000, 100, 0, "reason-a")
	fxh2PlantReturns(t, s, invID, pid, sh, admin.ID, 1, 5000000000000000000, 100, 0, "reason-b")
	_, err := s.GetReturnsAnalytics(ctx, admin, Today(), Today())
	fxhAssertCleanOverflow(t, err, "GetReturnsAnalytics ByProduct Qty")
}

// TestFXJ_AnalyticsLostProfitOverflowClean (L1-seams reproduction
// (b)): one MaxInt64-quantity row with BuyPrice = -1 and
// TotalRefund = MaxInt64. cost = MulQty(-1, MaxInt64) =
// -9223372036854776, so refund - cost overflows — pre-fix it wraps
// to LostProfit = -9214148664817921033. lostProfitOf must refuse
// with clean money.ErrOverflow.
func TestFXJ_AnalyticsLostProfitOverflowClean(t *testing.T) {
	s, admin, invID, pid, sh := fxjAnalyticsEnv(t)
	ctx := context.Background()
	fxh2PlantReturns(t, s, invID, pid, sh, admin.ID, 1, math.MaxInt64, math.MaxInt64, -1, "neg-buy")
	_, err := s.GetReturnsAnalytics(ctx, admin, Today(), Today())
	fxhAssertCleanOverflow(t, err, "GetReturnsAnalytics lostProfitOf")
}

// TestFXJ_AnalyticsNegativeLostProfitSane: a legitimate negative
// lost profit (refund < cost) still returns normally — SubChecked
// refuses only on true int64 overflow, NOT on a negative result.
// One row: qty 1000, buy 100¢ (cost 100¢), refund 50¢ → lost -50¢.
func TestFXJ_AnalyticsNegativeLostProfitSane(t *testing.T) {
	s, admin, invID, pid, sh := fxjAnalyticsEnv(t)
	ctx := context.Background()
	fxh2PlantReturns(t, s, invID, pid, sh, admin.ID, 1, 1000, 50, 100, "neg-profit")
	rep, err := s.GetReturnsAnalytics(ctx, admin, Today(), Today())
	if err != nil {
		t.Fatalf("analytics on negative-lost-profit row: %v", err)
	}
	if rep.LostProfit != money.Cents(-50) {
		t.Fatalf("LostProfit = %v, want -50 (legitimate negative, not an overflow)", rep.LostProfit)
	}
	if len(rep.ByProduct) != 1 || rep.ByProduct[0].LostProfit != money.Cents(-50) {
		t.Fatalf("ByProduct lost profit wrong: %+v", rep.ByProduct)
	}
}

// TestFXJ_AnalyticsNormalPath: sane rows still aggregate correctly —
// two rows, qty 1000 each, refund 100 each, buy 1 (cost 1¢ each,
// lost 99¢ each) under one reason.
func TestFXJ_AnalyticsNormalPath(t *testing.T) {
	s, admin, invID, pid, sh := fxjAnalyticsEnv(t)
	ctx := context.Background()
	fxh2PlantReturns(t, s, invID, pid, sh, admin.ID, 2, 1000, 100, 1, "normal-reason")
	rep, err := s.GetReturnsAnalytics(ctx, admin, Today(), Today())
	if err != nil {
		t.Fatalf("analytics on sane rows: %v", err)
	}
	if rep.Count != 2 || rep.TotalValue != money.Cents(200) || rep.LostProfit != money.Cents(198) {
		t.Fatalf("totals wrong: Count=%d TotalValue=%v LostProfit=%v, want 2/200/198",
			rep.Count, rep.TotalValue, rep.LostProfit)
	}
	if len(rep.ByProduct) != 1 || rep.ByProduct[0].Qty != money.Qty(2000) ||
		rep.ByProduct[0].TotalValue != money.Cents(200) || rep.ByProduct[0].LostProfit != money.Cents(198) {
		t.Fatalf("ByProduct wrong: %+v", rep.ByProduct)
	}
	if len(rep.ByReason) != 1 || rep.ByReason[0].Reason != "normal-reason" ||
		rep.ByReason[0].Qty != money.Qty(2000) || rep.ByReason[0].TotalValue != money.Cents(200) {
		t.Fatalf("ByReason wrong: %+v", rep.ByReason)
	}
}
