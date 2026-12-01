// FX-H2 (fix round 5): the M2-5 by-reason analytics query must surface a
// SUM overflow as clean Arabic money.ErrOverflow, never the raw SQLite
// driver string. Coordinator-executed lane (spawn path blocked by DB pool
// timeouts); the fix is the same one-line sumScanErr shape as FX-H's
// retRows fix, and R5 re-reviews it.
package store

import (
	"context"
	"testing"

	"cashierpos-go/internal/money"
)

// fxh2PlantReturns inserts n Returns rows directly (same shape as
// fix22PoisonReturns) with the given quantity / refund / buy price /
// reason, all dated today on the given invoice.
func fxh2PlantReturns(t *testing.T, s *Store, invID, pid, shiftID, userID int64, n int, qty, refund, buy int64, reason string) {
	fxh2PlantReturnsNamed(t, s, invID, pid, shiftID, userID, n, qty, refund, buy, reason, "شاي-1")
}

// fxh2PlantReturnsNamed is fxh2PlantReturns with an explicit
// ProductName (FX-L: the re-planted by-reason test splits the poison
// across two products, so each row needs its own product's name).
func fxh2PlantReturnsNamed(t *testing.T, s *Store, invID, pid, shiftID, userID int64, n int, qty, refund, buy int64, reason, name string) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := s.DB.Exec(`INSERT INTO Returns(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,
			TotalRefund,Reason,UserID,UserName,ReturnDate,ReturnPaymentMethod,ShiftID,IsProcessed)
			VALUES(?,?,?, ?,100,?, ?,? ,?,'admin',?,'Visa',?,1)`,
			invID, pid, name, qty, buy, refund, reason, userID, Now(), shiftID); err != nil {
			t.Fatalf("insert planted return: %v", err)
		}
	}
}

// TestFXH2_ByReasonSumOverflowClean: two 6e18-quantity rows in one
// reason group overflow the by-reason SUM(Quantity) — split across
// TWO products, so the first (plain-scan) query's per-product Qty
// stays at 6e18 each (fits) and the by-reason query is actually
// reached. FX-L correction of the old comment: the old plant put
// both rows on ONE product, so the first query's ByProduct Qty
// accumulated 6e18+6e18 = 1.2e19 and AddQtyChecked
// (domain_returns.go:1326) refused FIRST — the by-reason query never
// ran, and the test pinned nothing about the by-reason SUM wrap it
// is named for (it duplicated
// TestFXJ_AnalyticsByProductQtyOverflowClean). Refunds stay tiny
// (AddChecked passes) and BuyPrice is 0 so lostProfitOf's
// MulQty(0, 6e18) stays 0. Only the by-reason SUM overflows — it
// must surface as money.ErrOverflow.
func TestFXH2_ByReasonSumOverflowClean(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	u := b2TestUser(t, s, "sup1", "supervisor")
	shiftID, err := s.OpenShift(ctx, u, money.Cents(10000), false)
	if err != nil {
		t.Fatalf("open shift: %v", err)
	}
	pid := testProductB2(t, s, "شاي-1", 1, 100, 100000)
	pid2 := testProductB2(t, s, "شاي-2", 1, 100, 100000)
	invID := testSaleInvoiceLines(t, s, u.ID, u.UserName, shiftID, 1, []int64{pid})
	fxh2PlantReturnsNamed(t, s, invID, pid, shiftID, admin.ID, 1, 6000000000000000000, 100, 0, "poison", "شاي-1")
	fxh2PlantReturnsNamed(t, s, invID, pid2, shiftID, admin.ID, 1, 6000000000000000000, 100, 0, "poison", "شاي-2")
	_, err = s.GetReturnsAnalytics(ctx, admin, Today(), Today())
	fxhAssertCleanOverflow(t, err, "GetReturnsAnalytics by-reason SUM")
}

// TestFXH2_ByReasonNormalPath: the by-reason breakdown still works on
// sane rows after the wrap.
func TestFXH2_ByReasonNormalPath(t *testing.T) {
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
	fxh2PlantReturns(t, s, invID, pid, shiftID, admin.ID, 1, 1000, 100, 1, "test-reason")
	rep, err := s.GetReturnsAnalytics(ctx, admin, Today(), Today())
	if err != nil {
		t.Fatalf("analytics on sane rows: %v", err)
	}
	if len(rep.ByReason) != 1 || rep.ByReason[0].Qty != 1000 || rep.ByReason[0].TotalValue != 100 {
		t.Fatalf("by-reason wrong: %+v", rep.ByReason)
	}
}
