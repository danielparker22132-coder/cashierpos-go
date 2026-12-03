// Package store — G1 (Elprof APK): customer saved delivery addresses.
//
// No addresses table existed before G1 — checkout took a free-text
// address per order. Addresses are owned by the Users row (UserID),
// never by a Customers debt-row (see domain_customer_api.go: a
// customer account normally has no linked Customers row). All
// operations are owner-scoped: a caller can only ever see, add or
// delete their own rows. A zone, when given, must be an active delivery
// zone (same rule as checkout); a phone, when given, is normalised
// with auth.NormalizePhone. Exactly one address per customer may be
// the default; marking one default clears the others in the same Tx.
package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"cashierpos-go/internal/auth"
)

// CustomerAddress is one saved delivery address.
type CustomerAddress struct {
	ID        int64
	UserID    int64
	Label     string
	Address   string
	Zone      string
	Phone     string
	IsDefault bool
	CreatedAt string
}

// CustomerAddressInput is the create payload (all fields optional
// except Address).
type CustomerAddressInput struct {
	Label     string
	Address   string
	Zone      string
	Phone     string
	IsDefault bool
}

// ListCustomerAddresses returns the customer's saved addresses:
// default first, then oldest first.
func (s *Store) ListCustomerAddresses(ctx context.Context, userID int64) ([]CustomerAddress, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT AddressID,UserID,Label,Address,Zone,Phone,IsDefault,CreatedAt
		FROM CustomerAddresses WHERE UserID=? ORDER BY IsDefault DESC, AddressID ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CustomerAddress
	for rows.Next() {
		var a CustomerAddress
		var isDefault int
		var label, zone, phone, createdAt sql.NullString
		if err := rows.Scan(&a.ID, &a.UserID, &label, &a.Address, &zone, &phone, &isDefault, &createdAt); err != nil {
			return nil, err
		}
		a.Label = label.String
		a.Zone = zone.String
		a.Phone = phone.String
		a.IsDefault = isDefault == 1
		a.CreatedAt = createdAt.String
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateCustomerAddress inserts a saved address for the customer.
func (s *Store) CreateCustomerAddress(ctx context.Context, userID int64, in CustomerAddressInput) (*CustomerAddress, error) {
	in.Address = strings.TrimSpace(in.Address)
	if in.Address == "" {
		return nil, errors.New("العنوان مطلوب")
	}
	in.Label = strings.TrimSpace(in.Label)
	in.Zone = strings.TrimSpace(in.Zone)
	if in.Zone != "" {
		known := false
		for _, z := range s.ActiveDeliveryZones() {
			if strings.EqualFold(strings.TrimSpace(z.Name), in.Zone) {
				in.Zone = z.Name
				known = true
				break
			}
		}
		if !known {
			return nil, errors.New("منطقة التوصيل غير متاحة")
		}
	}
	phone := ""
	if strings.TrimSpace(in.Phone) != "" {
		p, err := auth.NormalizePhone(in.Phone)
		if err != nil {
			return nil, err
		}
		phone = p
	}
	var a *CustomerAddress
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		now := Now()
		if in.IsDefault {
			if _, err := tx.Exec(`UPDATE CustomerAddresses SET IsDefault=0 WHERE UserID=?`, userID); err != nil {
				return err
			}
		}
		isDefault := 0
		if in.IsDefault {
			isDefault = 1
		}
		res, err := tx.Exec(`INSERT INTO CustomerAddresses(UserID,Label,Address,Zone,Phone,IsDefault,CreatedAt)
			VALUES(?,?,?,?,?,?,?)`, userID, in.Label, in.Address, in.Zone, phone, isDefault, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		a = &CustomerAddress{ID: id, UserID: userID, Label: in.Label, Address: in.Address,
			Zone: in.Zone, Phone: phone, IsDefault: in.IsDefault, CreatedAt: now}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// DeleteCustomerAddress deletes one saved address. Owner-scoped: an id
// that belongs to another customer (or does not exist) reports the same
// generic not-found error, so addresses cannot be enumerated.
func (s *Store) DeleteCustomerAddress(ctx context.Context, userID, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM CustomerAddresses WHERE AddressID=? AND UserID=?`, id, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("العنوان غير موجود")
	}
	return nil
}
