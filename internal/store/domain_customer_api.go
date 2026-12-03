// Package store — G1 (Elprof APK): customer JSON API domain.
//
// Users-vs-Customers linkage (the L0 question, resolved from source):
//
//   - A customer account is a Users row with Role="customer". Its login
//     identity is Users.Phone (normalised 11-digit form); the customer
//     session, the saved cart and the inbox all key off the Users row —
//     the saved cart by Users.UserID (CustomerCarts.UserID), the inbox
//     by Users.UserName (Notifications.UserName). NOTHING in any website
//     customer flow reads Users.CustomerID.
//   - Users.CustomerID is an OPTIONAL link to a Customers debt-row
//     (the staff debts/ledger side: collect_payment, statements). A
//     staff-created customer account normally has NO link (CustomerID
//     NULL/0 — L0's live apk_test account logged in with customerId 0,
//     and its saved cart + inbox still worked). A Customers row is a
//     DEBT record: staff create one only when the customer owes money
//     (CreateCustomer), never at signup.
//   - OnlineOrders has NO UserID column at all: an order belongs to a
//     customer by its CustomerPhone. A signed-in customer's history is
//     therefore the orders whose CustomerPhone equals the account phone
//     — which is exactly how a guest checkout placed with the account
//     phone shows up in the same history, and how the website's own
//     confirmation page (id + phone) already works.
//
// RegisterCustomer below therefore creates EXACTLY what a staff-created
// account has: one Users row (role customer, normalised phone as both
// UserName and Phone, SHA-256 password via auth.HashPassword — the same
// hashing the website login path verifies), IsActive=1,
// MustChangePassword=0, CustomerID NULL. It creates NO Customers row
// and NO parallel accounts table — one shared Users table for app and
// website, per the hard rule. The returned customerId is 0 until staff
// link a Customers row, exactly like a staff-created account — except
// on reactivation of a dormant customer row, where an existing
// CustomerID link is preserved (F2) and returned as-is.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// ErrCustomerPhoneTaken is returned by RegisterCustomer when an ACTIVE
// user already holds the phone (same Arabic text as the staff-side
// phone-clash rule in domain_users.go). Handlers map it to 409.
var ErrCustomerPhoneTaken = errors.New("رقم الهاتف مستخدم بالفعل")

// ListCustomerOrders returns the signed-in customer's orders, newest
// first, keyed by the account phone (see the package doc: OnlineOrders
// carries no UserID). The guest tracking token is NEVER returned here —
// the caller is already authenticated by session, and the token is the
// guest credential; scanOnlineOrder fills it on the struct but the web
// layer serialises through storeTrackView, which omits it.
func (s *Store) ListCustomerOrders(ctx context.Context, phone string) ([]*OnlineOrder, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return nil, errors.New("رقم الهاتف مطلوب")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+onlineOrderCols+`
		FROM OnlineOrders WHERE CustomerPhone=? ORDER BY OrderID DESC`, phone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OnlineOrder
	for rows.Next() {
		var o OnlineOrder
		var itemsJSON, createdAt, updatedAt sql.NullString
		var evidenceRef, evidenceReference, guestToken sql.NullString
		var total, deliveryFee, evidenceAmount int64
		if err := rows.Scan(&o.ID, &o.CustomerName, &o.CustomerPhone, &itemsJSON, &total,
			&o.Status, &o.PaymentStatus, &o.PaymentMethod, &evidenceRef, &evidenceAmount,
			&evidenceReference, &guestToken, &o.Notes,
			&o.DeliveryAddress, &o.DeliveryZone, &deliveryFee,
			&o.CreatedBy, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		o.Total = money.Cents(total)
		o.DeliveryFee = money.Cents(deliveryFee)
		o.EvidenceRef = evidenceRef.String
		o.EvidenceAmount = money.Cents(evidenceAmount)
		o.EvidenceReference = evidenceReference.String
		o.GuestToken = guestToken.String
		o.CreatedAt = createdAt.String
		o.UpdatedAt = updatedAt.String
		if itemsJSON.String != "" {
			if err := json.Unmarshal([]byte(itemsJSON.String), &o.Items); err != nil {
				return nil, fmt.Errorf("طلب أونلاين %d: أصناف غير صالحة", o.ID)
			}
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

// RegisterCustomer creates a public customer signup: one Users row,
// role "customer". The username IS the normalised phone (login is by
// phone everywhere, and Authenticate also accepts the phone as the
// username, so the two agree). Password must be at least 6 chars —
// longer than the staff-side 4-char minimum, because a self-service
// signup has no admin choosing the password. Duplicate phone (among
// ACTIVE users — the same rule staff creation enforces) is
// ErrCustomerPhoneTaken; an inactive CUSTOMER row holding the phone
// does not block signup, exactly like CreateUser: it is reactivated
// in place, keeping its UserID and its linked CustomerID. An inactive
// row whose Role is NOT customer (e.g. a dormant cashier/admin whose
// username happens to be a phone) is NOT reactivated — it answers the
// same ErrCustomerPhoneTaken (409), so the public endpoint can never
// convert a staff identity into a customer account.
func (s *Store) RegisterCustomer(ctx context.Context, fullName, phone, password string) (*auth.User, error) {
	fullName = strings.TrimSpace(fullName)
	normalised, err := auth.NormalizePhone(phone)
	if err != nil {
		return nil, err
	}
	if len(password) < 6 {
		return nil, errors.New("كلمة المرور يجب أن تكون 6 أحرف على الأقل")
	}
	var u *auth.User
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		// An ACTIVE row holding the username blocks signup (409). An
		// INACTIVE CUSTOMER row holding it does not: it is reactivated
		// in place below (same Tx), so the UNIQUE(UserName) constraint
		// can never surface as a driver error on the INSERT path. An
		// inactive row of any other Role is NOT reactivated (F1):
		// it answers the same 409, without leaking that it is staff.
		var existingID int64
		var existingActive int
		var existingRole string
		var existingCustomerID sql.NullInt64
		rowErr := tx.QueryRow(`SELECT UserID, IsActive, Role, CustomerID FROM Users WHERE UserName=?`, normalised).Scan(&existingID, &existingActive, &existingRole, &existingCustomerID)
		if rowErr != nil && rowErr != sql.ErrNoRows {
			return rowErr
		}
		found := rowErr == nil
		if found && existingActive == 1 {
			return ErrCustomerPhoneTaken
		}
		if found && existingActive != 1 && existingRole != auth.RoleCustomer {
			return ErrCustomerPhoneTaken
		}
		if err := checkPhoneClashTx(tx, normalised, existingID); err != nil {
			if err.Error() == "رقم الهاتف مستخدم بالفعل" {
				return ErrCustomerPhoneTaken
			}
			return err
		}
		if found {
			// Reactivate the dormant CUSTOMER row: new password, new
			// display name, phone re-normalised. The row's UserID is
			// kept, so its cart / inbox history (keyed by UserID /
			// UserName) survives the reactivation, and CustomerID is
			// deliberately NOT touched (F2), so a linked Customers
			// debt-row survives too. Only customer rows reach here
			// (inactive staff rows 409 above).
			if _, err := tx.Exec(`UPDATE Users SET Password=?, FullName=?, Role='customer', Phone=?, IsActive=1, MustChangePassword=0 WHERE UserID=?`,
				auth.HashPassword(password), fullName, normalised, existingID); err != nil {
				return err
			}
			u = &auth.User{ID: existingID, UserName: normalised, FullName: fullName,
				Role: auth.RoleCustomer, IsActive: true, Phone: normalised, CustomerID: existingCustomerID.Int64}
			return AuditTx(tx, 0, StorefrontCreatedBy, "customer_register", "users", nil, 0, existingCustomerID.Int64, fullName,
				"تسجيل عميل جديد من المتجر: "+normalised)
		}
		res, err := tx.Exec(`INSERT INTO Users(UserName,Password,FullName,Role,Phone,CustomerID,IsActive,MustChangePassword,CreatedDate)
			VALUES(?,?,?, 'customer',?,NULL,1,0,?)`,
			normalised, auth.HashPassword(password), fullName, normalised, Today())
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		u = &auth.User{ID: id, UserName: normalised, FullName: fullName,
			Role: auth.RoleCustomer, IsActive: true, Phone: normalised, CustomerID: 0}
		return AuditTx(tx, 0, StorefrontCreatedBy, "customer_register", "users", nil, 0, 0, fullName,
			"تسجيل عميل جديد من المتجر: "+normalised)
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

// UpdateCustomerProfile updates a signed-in customer's own display
// name. The phone is deliberately NOT updatable here: it is the login
// identity AND the order-history key, so changing it would orphan the
// customer's past orders (they stay linked to the old phone). A phone
// change goes through staff (who can re-link the account).
func (s *Store) UpdateCustomerProfile(ctx context.Context, u *auth.User, fullName string) error {
	if u == nil {
		return errors.New("يلزم تسجيل الدخول")
	}
	fullName = strings.TrimSpace(fullName)
	if fullName == "" {
		return errors.New("الاسم مطلوب")
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE Users SET FullName=? WHERE UserID=? AND Role='customer'`,
		fullName, u.ID)
	return err
}
