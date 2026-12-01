// M3-1 — Vendor add-balance (Python add_vendor_balance fix track,
// ported — NOT live Python, where it is still unmerged).
//
// A pure book balance: NO shift, NO CashBox row, NO drawer effect, NO
// purchase-invoice allocation. Vendors.CurrentBalance += amount (exact
// integer cents) + one row in the NEW VendorBalanceAdjustments table,
// so the vendor ledger still ends exactly at CurrentBalance (M3-2).
// The audit row ("إضافة رصيد مورد", category "موردين", before/after)
// is written INSIDE the same transaction as the balance write — a
// failing audit rolls the balance back. Guards (all BEFORE any write,
// B1): Admin/Manager only (add_vendor_balance, §15 row 92; Manager =
// Admin via EffectiveRole), amount > 0, at most 10,000,000 EGP, at
// most 2 decimal places (the sub-piastre check lives in the parse
// layer, money.ParseMoneyExact — "100.250" is accepted as exactly
// 100.25, "10.005" is refused before it can reach this integer-cents
// service); reason required, non-blank; vendor must exist and be
// active. Like every other money mutation this runs under
// TxImmediate (M1-2).

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

// MaxVendorBalanceAdd is the per-add cap: 10,000,000 EGP in cents
// (Python ADMIN_EXPENSE_MAX_AMOUNT precedent, FIX ROUND 1 A-D6 —
// a typo must not create a huge fake vendor debt).
const MaxVendorBalanceAdd = money.Cents(1000000000)

// VendorBalanceAdjustment is one row of VendorBalanceAdjustments.
type VendorBalanceAdjustment struct {
	ID            int64
	VendorID      int64
	Amount        money.Cents
	Reason        string
	CreatedBy     int64
	CreatedByName string
	CreatedAt     string
}

// AddVendorBalanceResult is the outcome of one add_vendor_balance call.
type AddVendorBalanceResult struct {
	AdjustmentID  int64
	VendorID      int64
	VendorName    string
	Amount        money.Cents
	Reason        string
	BalanceBefore money.Cents
	BalanceAfter  money.Cents
}

// AddVendorBalance adds a pure book balance to a vendor. It moves no
// cash: no shift is required, no CashBox row is written, and no
// purchase invoice is touched.
func (s *Store) AddVendorBalance(ctx context.Context, user *auth.User, vendorID int64, amount money.Cents, reason string) (*AddVendorBalanceResult, error) {
	if err := rbac.Require(user.Role, rbac.PermAddVendorBalance); err != nil {
		return nil, err
	}
	if amount <= 0 {
		return nil, errors.New("مبلغ الرصيد يجب أن يكون أكبر من صفر")
	}
	if amount > MaxVendorBalanceAdd {
		return nil, errors.New("مبلغ الرصيد يتجاوز الحد الأقصى المسموح (10000000)")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("سبب إضافة الرصيد مطلوب")
	}
	var res *AddVendorBalanceResult
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		var vendorName string
		var before int64
		var active int
		if err := tx.QueryRow(`SELECT VendorName,CurrentBalance,IsActive FROM Vendors WHERE VendorID=?`, vendorID).
			Scan(&vendorName, &before, &active); err == sql.ErrNoRows {
			return errors.New("المورد غير موجود")
		} else if err != nil {
			return err
		}
		if active != 1 {
			return errors.New("المورد غير موجود")
		}
		after, err := money.AddChecked(money.Cents(before), amount)
		if err != nil {
			return err
		}
		// B1 gate: the new balance is named explicitly — it can only
		// grow here (amount > 0), so the gate never bites, but every
		// new money mutation calls one.
		if err := money.RequireNonNegative(after, "رصيد المورد"); err != nil {
			return err
		}
		ins, err := tx.Exec(`INSERT INTO VendorBalanceAdjustments(VendorID,Amount,Reason,CreatedBy,CreatedByName,CreatedAt)
			VALUES(?,?,?,?,?,?)`, vendorID, int64(amount), reason, user.ID, user.UserName, Now())
		if err != nil {
			return err
		}
		adjID, err := ins.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, int64(after), vendorID); err != nil {
			return err
		}
		// Go's AuditLog has no TotalBefore/TotalAfter columns, so
		// both ride in Notes (PayVendor precedent: "الرصيد قبل …
		// — بعد …"). The row is written in this same transaction —
		// a failing audit rolls the balance back.
		if err := AuditTx(tx, user.ID, user.UserName, "إضافة رصيد مورد", "موردين", nil, 0, 0, "",
			fmt.Sprintf("إضافة رصيد للمورد %s: %s — %s — الرصيد قبل %s — بعد %s",
				vendorName, money.FormatEGP(amount), reason,
				money.FormatEGP(money.Cents(before)), money.FormatEGP(after))); err != nil {
			return err
		}
		res = &AddVendorBalanceResult{
			AdjustmentID:  adjID,
			VendorID:      vendorID,
			VendorName:    vendorName,
			Amount:        amount,
			Reason:        reason,
			BalanceBefore: money.Cents(before),
			BalanceAfter:  after,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ListVendorBalanceAdjustments returns the adjustment rows for a
// vendor, newest first (the audit trail behind the ledger's
// "إضافة رصيد" moves).
func (s *Store) ListVendorBalanceAdjustments(ctx context.Context, user *auth.User, vendorID int64) ([]*VendorBalanceAdjustment, error) {
	if err := requireUser(user, ""); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT AdjustmentID,VendorID,Amount,Reason,CreatedBy,CreatedByName,CreatedAt
		FROM VendorBalanceAdjustments WHERE VendorID=? ORDER BY AdjustmentID DESC`, vendorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*VendorBalanceAdjustment
	for rows.Next() {
		var a VendorBalanceAdjustment
		var amt int64
		if err := rows.Scan(&a.ID, &a.VendorID, &amt, &a.Reason, &a.CreatedBy, &a.CreatedByName, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.Amount = money.Cents(amt)
		out = append(out, &a)
	}
	return out, rows.Err()
}
