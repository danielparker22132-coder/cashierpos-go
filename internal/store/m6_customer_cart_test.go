// Package store — M6-3: customer saved cart (Python
// app/notifications.py:939-1051).
package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

func m6Customer(t *testing.T, s *Store, name, phone string) (int64, *auth.User) {
	t.Helper()
	ctx := context.Background()
	id, err := s.CreateUser(ctx, testAdmin(), UserInput{UserName: name, Password: "pass1234",
		FullName: name, Role: auth.RoleCustomer, IsActive: true, Phone: &phone})
	if err != nil {
		t.Fatalf("create customer %s: %v", name, err)
	}
	return id, &auth.User{ID: id, UserName: name, Role: auth.RoleCustomer, IsActive: true}
}

func m6Product(t *testing.T, s *Store, name string, retail, qtyMilli int64) int64 {
	t.Helper()
	res, err := s.DB.Exec(`INSERT INTO Products(ProductName,Category,BuyPrice,RetailPrice,
		Quantity,MinQuantity,Unit,IsActive,CreatedDate) VALUES(?,?,?,?,?,5,'قطعة',1,?)`,
		name, "مواد غذائية", retail/2, retail, qtyMilli, Today())
	if err != nil {
		t.Fatalf("seed product %s: %v", name, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestM6CustomerCart(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	tea := m6Product(t, s, "شاي", 800, 10000) // 10 units in stock
	uid, caller := m6Customer(t, s, "custA", "01011111111")
	_, other := m6Customer(t, s, "custB", "01022222222")
	staff := &auth.User{ID: 1, UserName: "admin", Role: "admin", IsActive: true}

	// Add merges: 2 + 3 = 5 units, price follows the current product row.
	if _, err := s.AddToCart(ctx, caller, uid, tea, 2*money.OneUnit); err != nil {
		t.Fatalf("AddToCart: %v", err)
	}
	ln, err := s.AddToCart(ctx, caller, uid, tea, 3*money.OneUnit)
	if err != nil {
		t.Fatalf("AddToCart merge: %v", err)
	}
	if ln.Quantity != 5*money.OneUnit || ln.LineTotal != 5*800 {
		t.Fatalf("merged line = qty %v total %v, want 5000 / 4000", ln.Quantity, ln.LineTotal)
	}
	// Stock cap: 5 on hand + 6 more > 10 in stock.
	if _, err := s.AddToCart(ctx, caller, uid, tea, 6*money.OneUnit); err == nil {
		t.Fatal("over-stock add should be refused")
	} else if !strings.Contains(err.Error(), "أكبر من المخزون") {
		t.Fatalf("over-stock err = %v", err)
	}
	// Set qty, then qty<=0 removes the line.
	ln, err = s.SetCartQty(ctx, caller, uid, tea, 1500)
	if err != nil || ln == nil || ln.Quantity != 1500 {
		t.Fatalf("SetCartQty 1.5: ln=%v err=%v", ln, err)
	}
	if ln.LineTotal != 1200 { // 800 * 1.5
		t.Fatalf("1.5-unit line total = %v, want 1200", ln.LineTotal)
	}
	ln, err = s.SetCartQty(ctx, caller, uid, tea, 0)
	if err != nil || ln != nil {
		t.Fatalf("SetCartQty 0 should remove: ln=%v err=%v", ln, err)
	}
	lines, err := s.ListCart(ctx, caller, uid)
	if err != nil || len(lines) != 0 {
		t.Fatalf("cart after remove = %d lines, err %v", len(lines), err)
	}
	// Persistence: re-add, list, clear.
	if _, err := s.AddToCart(ctx, caller, uid, tea, money.OneUnit); err != nil {
		t.Fatal(err)
	}
	lines, err = s.ListCart(ctx, caller, uid)
	if err != nil || len(lines) != 1 || lines[0].ProductName != "شاي" {
		t.Fatalf("ListCart = %+v, err %v", lines, err)
	}
	if total, err := CartTotal(lines); err != nil || total != 800 {
		t.Fatalf("CartTotal = %v, err %v", total, err)
	}
	if n, err := s.ClearCart(ctx, caller, uid); err != nil || n != 1 {
		t.Fatalf("ClearCart = %d, err %v", n, err)
	}

	// Isolation: another customer cannot touch this cart (Python
	// _check_cart_session: "لا يمكنك تعديل سلة مستخدم آخر").
	if _, err := s.AddToCart(ctx, other, uid, tea, money.OneUnit); err != ErrCartOtherUser {
		t.Fatalf("other-customer add err = %v, want ErrCartOtherUser", err)
	}
	if _, err := s.ListCart(ctx, other, uid); err != ErrCartOtherUser {
		t.Fatalf("other-customer list err = %v, want ErrCartOtherUser", err)
	}
	// Staff accounts have no cart (Python _cart_user_row).
	if _, err := s.AddToCart(ctx, staff, 1, tea, money.OneUnit); err != ErrCartOtherUser {
		t.Fatalf("staff add err = %v, want ErrCartOtherUser", err)
	}
	// Inactive product cannot be added.
	res, _ := s.DB.Exec(`UPDATE Products SET IsActive=0 WHERE ProductID=?`, tea)
	_ = res
	if _, err := s.AddToCart(ctx, caller, uid, tea, money.OneUnit); err == nil {
		t.Fatal("inactive product add should be refused")
	} else if !strings.Contains(err.Error(), "المنتج غير موجود") {
		t.Fatalf("inactive product err = %v", err)
	}
	// Unknown product.
	if _, err := s.AddToCart(ctx, caller, uid, 99999, money.OneUnit); err == nil {
		t.Fatal("unknown product add should be refused")
	}
}
