// Package store — fix lane FX-D, re-review round 1 pins.
//
// Each test here is revert-proven: it FAILS on the base tree
// (assemble-s/final-tree) and PASSES with the FX-D fix.
//   - B-H1: seed MinQuantity = 1 unit; qty-1 checkout of iPhone 13.
//   - B-M3: returns on canceled invoices must not subtract.
//   - B-L3: bestseller tie order is deterministic.
package store

import (
	"context"
	"testing"

	"cashierpos-go/internal/money"
)

// fxdInsertInvoice inserts one invoice row and returns its id.
func fxdInsertInvoice(t *testing.T, s *Store, number int64, canceled bool) int64 {
	t.Helper()
	c := 0
	if canceled {
		c = 1
	}
	res, err := s.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,IsCanceled,InvoiceDate) VALUES(?,?,?)`,
		number, c, Today())
	if err != nil {
		t.Fatalf("insert invoice %d: %v", number, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("invoice id: %v", err)
	}
	return id
}

// fxdInsertSale records qty milliunits of product pid sold on invoice inv.
func fxdInsertSale(t *testing.T, s *Store, inv, pid, qty int64) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(?,?,?,?,1000,500,?)`, inv, pid, "FXD", qty, qty*1000); err != nil {
		t.Fatalf("insert sale inv=%d pid=%d qty=%d: %v", inv, pid, qty, err)
	}
}

// fxdInsertReturn records qty milliunits of product pid returned on invoice inv.
func fxdInsertReturn(t *testing.T, s *Store, inv, pid, qty int64) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO Returns(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,TotalRefund,ReturnDate)
		VALUES(?,?, 'FXD',?,1000,?,?)`, inv, pid, qty, qty*1000, Today()); err != nil {
		t.Fatalf("insert return inv=%d pid=%d qty=%d: %v", inv, pid, qty, err)
	}
}

func TestFXD_SeedMinQuantityIsOneUnit(t *testing.T) {
	// B-H1: every seeded retail product must allow a single-unit
	// purchase — MinQuantity 1000 milliunits (1 unit). On the base
	// tree the seed carries 2000–20000 (2–20 units) and this fails.
	s := testStore(t)
	rows, err := s.DB.Query(`SELECT ProductName, MinQuantity FROM Products ORDER BY ProductID`)
	if err != nil {
		t.Fatalf("seed products: %v", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var name string
		var minQty int64
		if err := rows.Scan(&name, &minQty); err != nil {
			t.Fatalf("scan seed product: %v", err)
		}
		n++
		if minQty != int64(money.OneUnit) {
			t.Fatalf("seed product %q MinQuantity = %d, want %d (1 unit)", name, minQty, int64(money.OneUnit))
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("seed products rows: %v", err)
	}
	if n != len(seedCatalogProducts) {
		t.Fatalf("seeded %d products, want %d", n, len(seedCatalogProducts))
	}
}

func TestFXD_SeedIPhone13SingleUnitCheckout(t *testing.T) {
	// B-H1 (storefront level): a guest buys exactly 1 × iPhone 13
	// from the seeded catalog. On the base tree this is refused
	// with "الكمية المطلوبة … أقل من الحد الأدنى (3)"; with the fix
	// it succeeds at the live retail price, 3,200,000c, fee 0
	// (نجع حمادي), no promo live on a fresh DB.
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	var pid int64
	if err := s.DB.QueryRow(`SELECT ProductID FROM Products WHERE Barcode=?`,
		"6220000010002").Scan(&pid); err != nil {
		t.Fatalf("seed iPhone 13 id: %v", err)
	}
	o, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, money.OneUnit))
	if err != nil {
		t.Fatalf("qty-1 checkout of iPhone 13: %v", err)
	}
	if o.Total != 3200000 {
		t.Fatalf("qty-1 iPhone 13 order total = %d, want 3200000 (1 x 3,200,000, fee 0)", o.Total)
	}
}

func TestFXD_BestsellerCanceledInvoiceReturnsNotSubtracted(t *testing.T) {
	// B-M3 (R1-B scenario): product A true net 1 — 5 sold, 4
	// returned on kept invoice 101; a second invoice sold 5, had 3
	// returned, then was canceled (contributes 0). Product B net 2.
	// Ranking must be [B(2), A(1)]. On the base tree the Returns
	// query sums ALL returns (4+3=7) against the kept sold total
	// (5) → net −2 → A vanishes and the ranking is [B] only.
	// Also keeps the S1 pin green: a canceled invoice with 999
	// units sold must not rank.
	ctx := context.Background()
	s := testStore(t)
	a := storefrontProduct(t, s, "FXD-A", "موبايلات", 1000, 2000, 100000, "", false, true)
	b := storefrontProduct(t, s, "FXD-B", "موبايلات", 1000, 2000, 100000, "", false, true)
	c := storefrontProduct(t, s, "FXD-C", "موبايلات", 1000, 2000, 100000, "", false, true)
	inv101 := fxdInsertInvoice(t, s, 101, false)
	fxdInsertSale(t, s, inv101, a, 5000)
	fxdInsertReturn(t, s, inv101, a, 4000)
	inv102 := fxdInsertInvoice(t, s, 102, false)
	fxdInsertSale(t, s, inv102, a, 5000)
	fxdInsertReturn(t, s, inv102, a, 3000)
	// The second invoice is canceled after the partial return —
	// CancelInvoice keeps the Returns rows, so the ranking must
	// ignore both its sales and its returns.
	if _, err := s.DB.Exec(`UPDATE Invoices SET IsCanceled=1 WHERE InvoiceID=?`, inv102); err != nil {
		t.Fatalf("cancel invoice 102: %v", err)
	}
	inv103 := fxdInsertInvoice(t, s, 103, false)
	fxdInsertSale(t, s, inv103, b, 2000)
	inv104 := fxdInsertInvoice(t, s, 104, true)
	fxdInsertSale(t, s, inv104, c, 999000)
	got := s.BestsellerProductIDs(ctx, 8)
	if len(got) != 2 || got[0] != b || got[1] != a {
		t.Fatalf("ranking = %v, want [%d %d] (B net 2 first, A net 1 second)", got, b, a)
	}
}

func TestFXD_BestsellerTieOrderDeterministic(t *testing.T) {
	// B-L3: two products with equal net 3 must rank in the same
	// order on every call. On the base tree (net-only sort over a
	// map-built slice) 50 calls split ~47/3 between the two orders.
	ctx := context.Background()
	s := testStore(t)
	d := storefrontProduct(t, s, "FXD-D", "موبايلات", 1000, 2000, 100000, "", false, true)
	e := storefrontProduct(t, s, "FXD-E", "موبايلات", 1000, 2000, 100000, "", false, true)
	inv := fxdInsertInvoice(t, s, 201, false)
	fxdInsertSale(t, s, inv, d, 3000)
	fxdInsertSale(t, s, inv, e, 3000)
	var first []int64
	for i := 0; i < 50; i++ {
		got := s.BestsellerProductIDs(ctx, 8)
		if len(got) != 2 {
			t.Fatalf("call %d: ranking = %v, want 2 products", i, got)
		}
		if i == 0 {
			first = got
			// Tie-break is ProductID desc: the later insert ranks first.
			if first[0] != e || first[1] != d {
				t.Fatalf("tie order = %v, want [%d %d] (ProductID desc)", first, e, d)
			}
			continue
		}
		if got[0] != first[0] || got[1] != first[1] {
			t.Fatalf("call %d: ranking = %v, want stable %v", i, got, first)
		}
	}
}
