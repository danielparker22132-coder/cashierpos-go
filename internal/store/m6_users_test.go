// Package store — M6-2: Users.Phone + Users.CustomerID rules
// (Python app/services.py create_user/update_user, app/auth.py:338).
package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
)

func m6Str(s string) *string { return &s }
func m6Int(n int64) *int64  { return &n }

func TestM6UsersPhoneCustomerID(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()

	// A Customers row to link to.
	res, err := s.DB.Exec(`INSERT INTO Customers(CustomerName,Phone,IsActive,CreatedDate) VALUES('عميل 1','01000000001',1,?)`, Today())
	if err != nil {
		t.Fatal(err)
	}
	custID, _ := res.LastInsertId()

	// Create with a +20 phone: stored normalised, customer linked.
	id, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust1", Password: "pass1234",
		FullName: "عميل واحد", Role: auth.RoleCustomer, IsActive: true,
		Phone: m6Str("+201012345678"), CustomerID: m6Int(custID)})
	if err != nil {
		t.Fatalf("CreateUser customer: %v", err)
	}
	got, err := s.GetUser(ctx, admin, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Phone != "01012345678" {
		t.Fatalf("phone stored %q, want 01012345678", got.Phone)
	}
	if !got.HasCustomerID || got.CustomerID != custID {
		t.Fatalf("customer link = %d/%v, want %d", got.CustomerID, got.HasCustomerID, custID)
	}

	// Duplicate phone among ACTIVE users is refused (Python: "رقم الهاتف مستخدم بالفعل").
	if _, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust2", Password: "pass1234",
		Role: auth.RoleCustomer, IsActive: true, Phone: m6Str("01012345678")}); err == nil {
		t.Fatal("duplicate active phone should be refused")
	} else if !strings.Contains(err.Error(), "رقم الهاتف مستخدم بالفعل") {
		t.Fatalf("duplicate phone err = %v", err)
	}
	// Malformed phone is refused with Python's message.
	if _, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust3", Password: "pass1234",
		Role: auth.RoleCustomer, IsActive: true, Phone: m6Str("01912345678")}); err == nil {
		t.Fatal("malformed phone should be refused")
	} else if err != auth.ErrInvalidPhone {
		t.Fatalf("malformed phone err = %v, want ErrInvalidPhone", err)
	}
	// Customer must exist.
	if _, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust4", Password: "pass1234",
		Role: auth.RoleCustomer, IsActive: true, CustomerID: m6Int(99999)}); err == nil {
		t.Fatal("unknown customer should be refused")
	} else if !strings.Contains(err.Error(), "العميل غير موجود") {
		t.Fatalf("unknown customer err = %v", err)
	}

	// An INACTIVE user may hold a phone no ACTIVE user holds (Python's
	// clash query filters IsActive=1 on the HOLDERS, not on the target:
	// creating/updating to a phone an active user holds is refused even
	// for an inactive target).
	inactiveID, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust5", Password: "pass1234",
		Role: auth.RoleCustomer, IsActive: false, Phone: m6Str("01234567890")})
	if err != nil {
		t.Fatalf("inactive user with unheld phone should be allowed: %v", err)
	}
	// A second inactive user may share that phone (still no active holder).
	if _, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust6", Password: "pass1234",
		Role: auth.RoleCustomer, IsActive: false, Phone: m6Str("01234567890")}); err != nil {
		t.Fatalf("two inactive users sharing a phone should be allowed: %v", err)
	}
	// Updating the inactive user to a phone an ACTIVE user holds is refused.
	if err := s.UpdateUser(ctx, admin, inactiveID, UserInput{FullName: "x", Role: auth.RoleCustomer,
		IsActive: false, Phone: m6Str("01012345678")}); err == nil {
		t.Fatal("update to an active user's phone should be refused even for an inactive target")
	}
	// ...but keeping its own phone passes (the clash query excludes self).
	if err := s.UpdateUser(ctx, admin, inactiveID, UserInput{FullName: "x", Role: auth.RoleCustomer,
		IsActive: false, Phone: m6Str("01234567890")}); err != nil {
		t.Fatalf("update keeping own phone should pass: %v", err)
	}

	// Update: change phone (normalised on write), unlink customer.
	if err := s.UpdateUser(ctx, admin, id, UserInput{FullName: "عميل واحد", Role: auth.RoleCustomer,
		IsActive: true, Phone: m6Str("00201123456789"), CustomerID: m6Int(0)}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	got, _ = s.GetUser(ctx, admin, id)
	if got.Phone != "01123456789" {
		t.Fatalf("updated phone %q, want 01123456789", got.Phone)
	}
	if got.HasCustomerID {
		t.Fatalf("customer should be unlinked, got %d", got.CustomerID)
	}
	// Update to a phone held by another ACTIVE user is refused.
	if _, err := s.CreateUser(ctx, admin, UserInput{UserName: "cust7", Password: "pass1234",
		Role: auth.RoleCustomer, IsActive: true, Phone: m6Str("01512345678")}); err != nil {
		t.Fatalf("create cust7: %v", err)
	}
	if err := s.UpdateUser(ctx, admin, id, UserInput{FullName: "x", Role: auth.RoleCustomer,
		IsActive: true, Phone: m6Str("01512345678")}); err == nil {
		t.Fatal("update to another active user's phone should be refused")
	}
	// Update with nil pointers leaves phone/customer untouched.
	if err := s.UpdateUser(ctx, admin, id, UserInput{FullName: "عميل واحد ب", Role: auth.RoleCustomer,
		IsActive: true}); err != nil {
		t.Fatalf("UpdateUser nil pointers: %v", err)
	}
	got, _ = s.GetUser(ctx, admin, id)
	if got.Phone != "01123456789" || got.FullName != "عميل واحد ب" {
		t.Fatalf("nil-pointer update changed phone: %+v", got)
	}

	// Phone login: username OR normalised phone, generic failure otherwise.
	u, err := auth.Authenticate(s.DB, "01123456789", "pass1234")
	if err != nil || u == nil || u.UserName != "cust1" {
		t.Fatalf("phone login: u=%v err=%v", u, err)
	}
	u, err = auth.Authenticate(s.DB, "+201123456789", "pass1234")
	if err != nil || u == nil || u.UserName != "cust1" {
		t.Fatalf("phone login (+20): u=%v err=%v", u, err)
	}
	u, err = auth.Authenticate(s.DB, "cust1", "pass1234")
	if err != nil || u == nil {
		t.Fatalf("username login: %v", err)
	}
	if _, err := auth.Authenticate(s.DB, "01123456789", "wrong"); err != auth.ErrBadCredentials {
		t.Fatalf("wrong password err = %v, want ErrBadCredentials", err)
	}
	if _, err := auth.Authenticate(s.DB, "01599999999", "pass1234"); err != auth.ErrBadCredentials {
		t.Fatalf("unknown phone err = %v, want ErrBadCredentials", err)
	}
	// A username that exists with a wrong password never falls through
	// to the phone lookup (Python: username tried first, row decides).
	if _, err := auth.Authenticate(s.DB, "cust1", "01123456789"); err != auth.ErrBadCredentials {
		t.Fatalf("username+phone-as-password err = %v", err)
	}
	// The customer role holds NO staff permission (not in rbac).
	if got, _ := s.GetUser(ctx, admin, id); got.Role != auth.RoleCustomer {
		t.Fatalf("role = %q", got.Role)
	}
}
