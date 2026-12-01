// Package store — M6-3: customer saved cart (Python
// app/notifications.py:939-1051, app/db.py:518 CustomerCarts).
//
// Python rules, mirrored here:
//   - The cart belongs to an active User-role account only
//     (_cart_user_row: "سلة التسوق متاحة لحسابات المستخدمين فقط"); staff
//     accounts have no cart.
//   - A caller session may only touch its OWN cart (_check_cart_session:
//     role User, same user_id — "لا يمكنك تعديل سلة مستخدم آخر").
//   - add merges with the existing line; qty > 0, max 3 decimals,
//     max 100000, and a line never exceeds available stock
//     ("الكمية المطلوبة أكبر من المخزون المتاح"); qty <= 0 on set
//     removes the line. The product must exist and be active
//     ("المنتج غير موجود"); demo products (IsDemo=1) are refused
//     the same way, and ListCart never returns a demo line.
//   - Quantity is stored as TEXT (Python stores a Decimal string), read
//     back through money.ParseQty (milliunits, max 3 decimals).
//   - Line totals are integer cents via money.MulQty (half away from zero).
//
// Cart writes use TxImmediate (M1 pattern) so two concurrent adds cannot
// both pass the stock check against the same stale base.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// CartLine is one saved-cart line with current product data (price follows
// the CURRENT product row on every read, like Python's _cart_line).
type CartLine struct {
	CartID      int64
	UserID      int64
	ProductID   int64
	ProductName string
	RetailPrice money.Cents
	Quantity    money.Qty
	LineTotal   money.Cents
}

// ErrCartNotCustomer is Python _cart_user_row's refusal for non-User accounts.
var ErrCartNotCustomer = errors.New("سلة التسوق متاحة لحسابات المستخدمين فقط")

// ErrCartOtherUser is Python _check_cart_session's refusal for another user's cart.
var ErrCartOtherUser = errors.New("لا يمكنك تعديل سلة مستخدم آخر")

// requireCustomerCartUser checks the cart owner (active, role customer)
// and that the caller IS that customer.
func requireCustomerCartUser(tx *sql.Tx, caller *auth.User, userID int64) error {
	if caller == nil || caller.Role != auth.RoleCustomer || caller.ID != userID {
		return ErrCartOtherUser
	}
	var role string
	var active int
	if err := tx.QueryRow(`SELECT Role,IsActive FROM Users WHERE UserID=?`, userID).Scan(&role, &active); err == sql.ErrNoRows {
		return errors.New("المستخدم غير موجود")
	} else if err != nil {
		return err
	}
	if active != 1 || role != auth.RoleCustomer {
		return ErrCartNotCustomer
	}
	return nil
}

func cartProductTx(tx *sql.Tx, productID int64) (retail money.Cents, stock money.Qty, err error) {
	var price, qty int64
	var active, isDemo int
	if err := tx.QueryRow(`SELECT RetailPrice,Quantity,IsActive,IsDemo FROM Products WHERE ProductID=?`,
		productID).Scan(&price, &qty, &active, &isDemo); err == sql.ErrNoRows {
		return 0, 0, errors.New("المنتج غير موجود")
	} else if err != nil {
		return 0, 0, err
	}
	// M8: demo rows are test data — never addable to a saved cart, even
	// by a crafted direct product ID. Same generic refusal as an
	// inactive/unknown product, so nothing about the row leaks.
	if active != 1 || isDemo == 1 {
		return 0, 0, errors.New("المنتج غير موجود")
	}
	return money.Cents(price), money.Qty(qty), nil
}

func cartLineTx(tx *sql.Tx, userID, productID int64) (*CartLine, error) {
	var ln CartLine
	var qtyText string
	err := tx.QueryRow(`SELECT c.CartID,c.UserID,c.ProductID,c.Quantity,
			p.ProductName,p.RetailPrice
		FROM CustomerCarts c JOIN Products p ON p.ProductID=c.ProductID
		WHERE c.UserID=? AND c.ProductID=?`, userID, productID).
		Scan(&ln.CartID, &ln.UserID, &ln.ProductID, &qtyText, &ln.ProductName, &ln.RetailPrice)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q, err := money.ParseQty(qtyText)
	if err != nil {
		return nil, fmt.Errorf("كمية السلة المحفوظة غير صحيحة: %w", err)
	}
	ln.Quantity = q
	total, err := money.MulQty(ln.RetailPrice, q)
	if err != nil {
		return nil, err
	}
	ln.LineTotal = total
	return &ln, nil
}

func cartUpsertTx(tx *sql.Tx, userID, productID int64, qty money.Qty) error {
	_, err := tx.Exec(`INSERT INTO CustomerCarts(UserID,ProductID,Quantity,CreatedDate)
		VALUES(?,?,?,?)
		ON CONFLICT(UserID,ProductID) DO UPDATE SET Quantity=excluded.Quantity`,
		userID, productID, money.FormatQty(qty), Now())
	return err
}

// AddToCart adds qty of a product to the customer's saved cart, merging
// with the existing line (Python add_to_cart). The merged line never
// exceeds available stock.
func (s *Store) AddToCart(ctx context.Context, caller *auth.User, userID, productID int64, qty money.Qty) (*CartLine, error) {
	if qty <= 0 {
		return nil, errors.New("الكمية غير صحيحة")
	}
	if qty > money.MaxQty {
		return nil, errors.New("الكمية تتجاوز الحد الأقصى المسموح (100000)")
	}
	var out *CartLine
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		if err := requireCustomerCartUser(tx, caller, userID); err != nil {
			return err
		}
		_, stock, err := cartProductTx(tx, productID)
		if err != nil {
			return err
		}
		var existing money.Qty
		var qtyText string
		if err := tx.QueryRow(`SELECT Quantity FROM CustomerCarts WHERE UserID=? AND ProductID=?`,
			userID, productID).Scan(&qtyText); err == nil {
			// A stored quantity that fails ParseQty is corrupt state —
			// refuse loudly and write nothing, never silently reset
			// it to zero (same rule as cartLineTx / ListCart).
			q, perr := money.ParseQty(qtyText)
			if perr != nil {
				return fmt.Errorf("كمية السلة المحفوظة غير صحيحة: %w", perr)
			}
			existing = q
		} else if err != sql.ErrNoRows {
			return err
		}
		total, err := money.AddQtyChecked(existing, qty)
		if err != nil {
			return err
		}
		if total > stock {
			return errors.New("الكمية المطلوبة أكبر من المخزون المتاح")
		}
		if err := cartUpsertTx(tx, userID, productID, total); err != nil {
			return err
		}
		out, err = cartLineTx(tx, userID, productID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SetCartQty sets a cart line's qty (Python set_cart_qty). qty <= 0
// removes the line and returns nil. A set line never exceeds stock.
func (s *Store) SetCartQty(ctx context.Context, caller *auth.User, userID, productID int64, qty money.Qty) (*CartLine, error) {
	var out *CartLine
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		if err := requireCustomerCartUser(tx, caller, userID); err != nil {
			return err
		}
		if qty <= 0 {
			_, err := tx.Exec(`DELETE FROM CustomerCarts WHERE UserID=? AND ProductID=?`, userID, productID)
			return err
		}
		if qty > money.MaxQty {
			return errors.New("الكمية تتجاوز الحد الأقصى المسموح (100000)")
		}
		_, stock, err := cartProductTx(tx, productID)
		if err != nil {
			return err
		}
		if qty > stock {
			return errors.New("الكمية المطلوبة أكبر من المخزون المتاح")
		}
		if err := cartUpsertTx(tx, userID, productID, qty); err != nil {
			return err
		}
		out, err = cartLineTx(tx, userID, productID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RemoveFromCart removes a product from the cart (Python remove_from_cart).
// It reports whether a line was removed.
func (s *Store) RemoveFromCart(ctx context.Context, caller *auth.User, userID, productID int64) (bool, error) {
	var removed bool
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		if err := requireCustomerCartUser(tx, caller, userID); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM CustomerCarts WHERE UserID=? AND ProductID=?`, userID, productID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		removed = n > 0
		return nil
	})
	return removed, err
}

// ListCart returns the customer's cart lines, oldest first (Python list_cart).
func (s *Store) ListCart(ctx context.Context, caller *auth.User, userID int64) ([]CartLine, error) {
	if caller == nil || caller.Role != auth.RoleCustomer || caller.ID != userID {
		return nil, ErrCartOtherUser
	}
	rows, err := s.DB.Query(`SELECT c.CartID,c.UserID,c.ProductID,c.Quantity,
			p.ProductName,p.RetailPrice
		FROM CustomerCarts c JOIN Products p ON p.ProductID=c.ProductID
		WHERE c.UserID=? AND p.IsDemo=0 ORDER BY c.CartID`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CartLine
	for rows.Next() {
		var ln CartLine
		var qtyText string
		if err := rows.Scan(&ln.CartID, &ln.UserID, &ln.ProductID, &qtyText, &ln.ProductName, &ln.RetailPrice); err != nil {
			return nil, err
		}
		q, err := money.ParseQty(qtyText)
		if err != nil {
			return nil, fmt.Errorf("كمية السلة المحفوظة غير صحيحة: %w", err)
		}
		ln.Quantity = q
		total, err := money.MulQty(ln.RetailPrice, q)
		if err != nil {
			return nil, err
		}
		ln.LineTotal = total
		out = append(out, ln)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The cart belongs to a customer account only — enforce the owner rule
	// on reads too (Python _cart_user_row).
	var role string
	var active int
	if err := s.DB.QueryRow(`SELECT Role,IsActive FROM Users WHERE UserID=?`, userID).Scan(&role, &active); err == sql.ErrNoRows {
		return nil, errors.New("المستخدم غير موجود")
	} else if err != nil {
		return nil, err
	}
	if active != 1 || role != auth.RoleCustomer {
		return nil, ErrCartNotCustomer
	}
	return out, nil
}

// ClearCart empties the customer's cart (Python clear_cart) and returns
// the number of lines removed.
func (s *Store) ClearCart(ctx context.Context, caller *auth.User, userID int64) (int, error) {
	var removed int
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		if err := requireCustomerCartUser(tx, caller, userID); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM CustomerCarts WHERE UserID=?`, userID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		removed = int(n)
		return nil
	})
	return removed, err
}

// CartTotal sums line totals (checked addition — a wrapped total is refused).
func CartTotal(lines []CartLine) (money.Cents, error) {
	var total money.Cents
	for _, ln := range lines {
		var err error
		total, err = money.AddChecked(total, ln.LineTotal)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}
