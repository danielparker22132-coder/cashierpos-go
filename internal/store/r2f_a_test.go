// R2F-A — wave-2 re-review round 1, fix lane A (store layer).
// Pins for L-1 (nil-user guards), L-2 (corrupt cart qty refused),
// M-1 (demo products refused from the saved cart + excluded from ListCart).
package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// L-1: SeedDemo / ClearDemo / ProfitReportFor must return the clean
// "يلزم تسجيل الدخول" error on a nil user — never panic — exactly like
// the sibling M5 functions (AddAdminExpense et al.).
func TestR2FA_NilUserGuards(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	if _, err := s.SeedDemo(ctx, nil); err == nil {
		t.Fatal("SeedDemo(nil) must error, not panic/succeed")
	} else if !strings.Contains(err.Error(), "يلزم تسجيل الدخول") {
		t.Fatalf("SeedDemo(nil) err = %v, want يلزم تسجيل الدخول", err)
	}
	if _, err := s.ClearDemo(ctx, nil, DemoClearConfirmation); err == nil {
		t.Fatal("ClearDemo(nil) must error, not panic/succeed")
	} else if !strings.Contains(err.Error(), "يلزم تسجيل الدخول") {
		t.Fatalf("ClearDemo(nil) err = %v, want يلزم تسجيل الدخول", err)
	}
	if _, err := s.ProfitReportFor(ctx, nil, Today(), Today(), ""); err == nil {
		t.Fatal("ProfitReportFor(nil) must error, not panic/succeed")
	} else if !strings.Contains(err.Error(), "يلزم تسجيل الدخول") {
		t.Fatalf("ProfitReportFor(nil) err = %v, want يلزم تسجيل الدخول", err)
	}
	// The refused calls wrote nothing (demo rows only — the seeded
	// phone catalog is already present from Open).
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products WHERE IsDemo=1`); n != 0 {
		t.Fatalf("nil-user SeedDemo wrote %d demo products, want 0", n)
	}
}

// L-2: a saved-cart row whose Quantity fails ParseQty is corrupt state —
// AddToCart must refuse loudly and leave the row byte-identical.
func TestR2FA_AddToCartCorruptQtyRefused(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	tea := m6Product(t, s, "شاي", 800, 10000) // 10 units in stock
	uid, caller := m6Customer(t, s, "custCorrupt", "01033333333")
	if _, err := s.DB.Exec(`INSERT INTO CustomerCarts(UserID,ProductID,Quantity,CreatedDate)
		VALUES(?,?,?,?)`, uid, tea, "not-a-qty", Today()); err != nil {
		t.Fatalf("seed corrupt cart row: %v", err)
	}
	if _, err := s.AddToCart(ctx, caller, uid, tea, money.OneUnit); err == nil {
		t.Fatal("AddToCart over a corrupt qty must refuse")
	} else if !strings.Contains(err.Error(), "كمية السلة المحفوظة غير صحيحة") {
		t.Fatalf("AddToCart corrupt err = %v, want كمية السلة المحفوظة غير صحيحة", err)
	}
	// Row untouched: still the corrupt value, not overwritten with 1 unit.
	var qtyText string
	if err := s.DB.QueryRow(`SELECT Quantity FROM CustomerCarts WHERE UserID=? AND ProductID=?`,
		uid, tea).Scan(&qtyText); err != nil {
		t.Fatalf("re-read corrupt row: %v", err)
	}
	if qtyText != "not-a-qty" {
		t.Fatalf("corrupt row overwritten: Quantity=%q, want \"not-a-qty\"", qtyText)
	}
}

// M-1: a demo product must be refused from the saved cart by direct ID
// (generic "المنتج غير موجود" — nothing about the row leaks), and
// ListCart must never return a demo line even if one was seeded directly.
// Catalog exclusion + public-checkout refusal still hold (pinned here
// too, so a regression in either gate fails this lane's test).
func TestR2FA_DemoProductRefusedFromCart(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := testUser(t, s, "r2faadmin", "admin")
	if _, err := s.SeedDemo(ctx, admin); err != nil {
		t.Fatalf("seed demo: %v", err)
	}
	var demoID int64
	if err := s.DB.QueryRow(`SELECT ProductID FROM Products WHERE Barcode='6220000000016'`).Scan(&demoID); err != nil {
		t.Fatalf("demo id: %v", err)
	}
	uid, caller := m6Customer(t, s, "custDemo", "01044444444")
	tea := m6Product(t, s, "شاي", 800, 10000)

	// Add by direct demo ID is refused, generically.
	if _, err := s.AddToCart(ctx, caller, uid, demoID, money.OneUnit); err == nil {
		t.Fatal("AddToCart of a demo product must be refused")
	} else if !strings.Contains(err.Error(), "المنتج غير موجود") {
		t.Fatalf("demo add err = %v, want generic المنتج غير موجود", err)
	}
	// Set by direct demo ID is refused too (same cartProductTx gate).
	if _, err := s.SetCartQty(ctx, caller, uid, demoID, money.OneUnit); err == nil {
		t.Fatal("SetCartQty of a demo product must be refused")
	} else if !strings.Contains(err.Error(), "المنتج غير موجود") {
		t.Fatalf("demo set err = %v, want generic المنتج غير موجود", err)
	}
	// No demo row was written by the refused calls.
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM CustomerCarts WHERE UserID=? AND ProductID=?`,
		uid, demoID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("demo cart rows = %d, err %v, want 0", n, err)
	}

	// A real line still works, and ListCart never returns a demo line
	// even when one was seeded directly into the table.
	if _, err := s.AddToCart(ctx, caller, uid, tea, money.OneUnit); err != nil {
		t.Fatalf("AddToCart real product: %v", err)
	}
	if _, err := s.DB.Exec(`INSERT INTO CustomerCarts(UserID,ProductID,Quantity,CreatedDate)
		VALUES(?,?,?,?)`, uid, demoID, "1000", Today()); err != nil {
		t.Fatalf("seed demo cart row directly: %v", err)
	}
	lines, err := s.ListCart(ctx, caller, uid)
	if err != nil {
		t.Fatalf("ListCart: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("ListCart = %d lines, want 1 (real line only)", len(lines))
	}
	if lines[0].ProductID != tea || lines[0].ProductName != "شاي" {
		t.Fatalf("ListCart line = %+v, want the real شاي line", lines[0])
	}
	// The seeded demo row is still in the table (ListCart filters, it
	// does not delete); only its rendering is excluded.
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM CustomerCarts WHERE UserID=? AND ProductID=?`,
		uid, demoID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("seeded demo row missing after ListCart: n=%d err=%v", n, err)
	}

	// Do-not-break gates: catalog excludes demo rows, public checkout
	// refuses a demo product by direct ID.
	cat, err := s.ListStoreProducts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range cat {
		if p.Barcode == "6220000000016" {
			t.Fatal("demo product leaked into public catalog")
		}
	}
	storefrontZones(t, s)
	if _, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(demoID, 1000)); err == nil {
		t.Fatal("public checkout of a demo product must be refused")
	} else if !strings.Contains(err.Error(), "المنتج غير موجود") {
		t.Fatalf("demo checkout err = %v, want المنتج غير موجود", err)
	}
}
