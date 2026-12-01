// Package store — M5-1: admin overhead expenses (Python→Go parity).
//
// Python: app/services.py add_admin_expense / list_admin_expenses /
// delete_admin_expense / admin_expenses_total; app/ui/admin_expenses.py
// FrmAdminExpenses; app/db.py AdminExpenses DDL.
//
// An admin expense is a RECORD, not a cash movement (Python db.py
// comment, services.py:7500): it lives in the separate AdminExpenses
// table (NOT the cash Expenses table), needs NO open shift, is NOT
// drawer-gated, never reduces the expected drawer balance, and
// deleting one never affects any balance. It feeds only the profit
// before/after-expenses toggle (M5-2) and this screen. Any date is
// allowed — Python only validates the YYYY-MM-DD format
// (_validate_admin_expense_date), never the range vs today.
//
// Permissions (Python auth.py:63, §15 row 31): record_expense —
// Admin/Manager/Supervisor/Cashier. Warehouse has no
// record_expense in either tree and is refused. View scoping mirrors
// Go ListExpenses: Manager/Admin (view_all_cashbox) see all rows;
// everyone else sees only their own. Delete needs the create perm
// AND (own row OR Manager/Admin) — Python Fix-17 ruling
// (_can_delete_admin_expense).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

// ---------------------------------------------------------------- admin expenses (M5-1)

// AdminExpenseCategories is Python's ADMIN_EXPENSE_CATEGORIES
// (services.py:7508). "أخرى" takes a free-text custom category,
// stored as the Category.
var AdminExpenseCategories = []string{"إيجار", "كهرباء", "مياه", "صيانة", "نقل", "أخرى"}

// maxAdminExpenseCents is Python's ADMIN_EXPENSE_MAX_AMOUNT
// (10,000,000 EGP) in cents.
const maxAdminExpenseCents = money.Cents(10000000 * 100)

// AdminExpense is one row of AdminExpenses.
type AdminExpense struct {
	ID          int64
	ExpenseDate string
	Category    string
	Description string
	Amount      money.Cents
	UserID      int64
	UserName    string
	CreatedAt   string
}

// validateAdminExpenseDate is Python's _validate_admin_expense_date:
// strict YYYY-MM-DD (rejects impossible dates like 2026-02-30);
// any calendar date is accepted, past or future.
func validateAdminExpenseDate(day string) (string, error) {
	day = strings.TrimSpace(day)
	if len(day) > 10 {
		day = day[:10]
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return "", errors.New("تاريخ المصروف غير صحيح")
	}
	return day, nil
}

// validAdminExpenseCategory mirrors Python add_admin_expense: "أخرى"
// requires a non-empty custom category (stored as the Category);
// any other value must be one of the preset categories.
func validAdminExpenseCategory(category, customCategory string) (string, error) {
	category = strings.TrimSpace(category)
	if category == "أخرى" {
		custom := strings.TrimSpace(customCategory)
		if custom == "" {
			return "", errors.New("حدد فئة المصروف")
		}
		return custom, nil
	}
	for _, c := range AdminExpenseCategories {
		if category == c {
			return category, nil
		}
	}
	return "", errors.New("اختر فئة المصروف")
}

// AddAdminExpense records an admin overhead expense (M5-1, Python
// add_admin_expense). No shift, no drawer gate, no balance is ever
// affected — the money gate here is the explicit non-negative /
// positive-amount check plus the 10,000,000 EGP cap, and the insert
// runs in TxImmediate with its audit row in the same transaction, so
// a failing audit rolls the insert back (Python R1-M1).
func (s *Store) AddAdminExpense(ctx context.Context, user *auth.User, expenseDate, category, customCategory, description string, amount money.Cents) (int64, error) {
	if user == nil {
		return 0, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermRegisterExpense); err != nil {
		return 0, err
	}
	// M5 gate (explicit, per the lane brief): an admin expense never
	// drives any balance negative — there is no drawer leg at all,
	// so the gate is the amount itself: positive, non-negative, capped.
	if err := money.RequireNonNegative(amount, "مبلغ المصروف"); err != nil {
		return 0, err
	}
	if amount <= 0 {
		return 0, errors.New("مبلغ غير صحيح")
	}
	if amount > maxAdminExpenseCents {
		return 0, errors.New("مبلغ المصروف يتجاوز الحد الأقصى المسموح (10000000)")
	}
	category, err := validAdminExpenseCategory(category, customCategory)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(description) == "" {
		return 0, errors.New("وصف المصروف مطلوب")
	}
	day, err := validateAdminExpenseDate(expenseDate)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.TxImmediate(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO AdminExpenses(ExpenseDate,Category,Description,Amount,UserID,CreatedAt)
			VALUES(?,?,?,?,?,?)`, day, category, strings.TrimSpace(description), int64(amount), user.ID, Now())
		if err != nil {
			return err
		}
		nid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		id = nid
		detail := fmt.Sprintf("مصروف إداري: %s — %s — %s — %s",
			category, strings.TrimSpace(description), money.FormatEGP(amount), day)
		return AuditTx(tx, user.ID, user.UserName, "تسجيل مصروف", "مصروفات", nil, 0, 0, "", detail)
	})
	return id, err
}

// adminExpenseRow reads one AdminExpenses row (joined user name) by id.
func adminExpenseRow(q *sql.DB, expenseID int64) (*AdminExpense, error) {
	var e AdminExpense
	var amt int64
	err := q.QueryRow(`SELECT e.ExpenseID,e.ExpenseDate,e.Category,e.Description,e.Amount,
		e.UserID,COALESCE(u.UserName,''),e.CreatedAt FROM AdminExpenses e
		LEFT JOIN Users u ON u.UserID=e.UserID WHERE e.ExpenseID=?`, expenseID).
		Scan(&e.ID, &e.ExpenseDate, &e.Category, &e.Description, &amt, &e.UserID, &e.UserName, &e.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.Amount = money.Cents(amt)
	return &e, nil
}

// canSeeAdminExpense mirrors Python get_admin_expense /
// _can_delete_admin_expense: the caller needs record_expense AND
// (the row is their own OR they hold view_all_cashbox).
func canSeeAdminExpense(user *auth.User, ownerID int64) bool {
	if user.ID == ownerID {
		return true
	}
	return rbac.Can(user.Role, rbac.PermViewAllCashBox)
}

// GetAdminExpense returns one admin expense by id — gated (Python
// R1-M2): a missing row returns nil; a row owned by someone else
// raises for a caller without view_all_cashbox.
func (s *Store) GetAdminExpense(ctx context.Context, user *auth.User, expenseID int64) (*AdminExpense, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermRegisterExpense); err != nil {
		return nil, err
	}
	e, err := adminExpenseRow(s.DB, expenseID)
	if err != nil || e == nil {
		return e, err
	}
	if !canSeeAdminExpense(user, e.UserID) {
		return nil, errors.New("غير مسموح — لا يمكن عرض مصروف مستخدم آخر")
	}
	return e, nil
}

// DeleteAdminExpense deletes an admin expense (M5-1, Python
// delete_admin_expense, Fix-17 ruling): needs the create permission
// AND (own expense OR Manager/Admin). The audit entry stays — it is
// written INSIDE the same transaction as the delete, so a failing
// audit rolls the delete back. No shift exists for these records, so
// there is no closed-shift rule — and no balance is ever affected.
func (s *Store) DeleteAdminExpense(ctx context.Context, user *auth.User, expenseID int64) error {
	if user == nil {
		return errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermRegisterExpense); err != nil {
		return err
	}
	return s.TxImmediate(ctx, func(tx *sql.Tx) error {
		var e AdminExpense
		var amt int64
		err := tx.QueryRow(`SELECT ExpenseID,ExpenseDate,Category,Description,Amount,UserID
			FROM AdminExpenses WHERE ExpenseID=?`, expenseID).
			Scan(&e.ID, &e.ExpenseDate, &e.Category, &e.Description, &amt, &e.UserID)
		if err == sql.ErrNoRows {
			return errors.New("المصروف غير موجود")
		}
		if err != nil {
			return err
		}
		e.Amount = money.Cents(amt)
		if !canSeeAdminExpense(user, e.UserID) {
			return errors.New("غير مسموح — لا يمكن حذف مصروف مستخدم آخر")
		}
		if _, err := tx.Exec(`DELETE FROM AdminExpenses WHERE ExpenseID=?`, expenseID); err != nil {
			return err
		}
		detail := fmt.Sprintf("حذف مصروف إداري: %s — %s — %s — %s",
			e.Category, e.Description, money.FormatEGP(e.Amount), e.ExpenseDate)
		return AuditTx(tx, user.ID, user.UserName, "حذف مصروف", "مصروفات", nil, 0, 0, "", detail)
	})
}

// ListAdminExpenses lists admin expenses in a date range (inclusive),
// newest first. Manager/Admin (view_all_cashbox) see all rows;
// everyone else sees only their own (Python list_admin_expenses).
func (s *Store) ListAdminExpenses(ctx context.Context, user *auth.User, from, to string) ([]*AdminExpense, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermRegisterExpense); err != nil {
		return nil, err
	}
	if strings.TrimSpace(from) == "" {
		from = Today()
	}
	if strings.TrimSpace(to) == "" {
		to = Today()
	}
	if err := validateRange(from, to); err != nil {
		return nil, err
	}
	canViewAll := rbac.Can(user.Role, rbac.PermViewAllCashBox)
	var rows *sql.Rows
	var err error
	if canViewAll {
		rows, err = s.DB.Query(`SELECT e.ExpenseID,e.ExpenseDate,e.Category,e.Description,e.Amount,
			e.UserID,COALESCE(u.UserName,''),e.CreatedAt FROM AdminExpenses e
			LEFT JOIN Users u ON u.UserID=e.UserID
			WHERE substr(e.ExpenseDate,1,10) BETWEEN ? AND ?
			ORDER BY e.ExpenseDate DESC, e.ExpenseID DESC`, from, to)
	} else {
		rows, err = s.DB.Query(`SELECT e.ExpenseID,e.ExpenseDate,e.Category,e.Description,e.Amount,
			e.UserID,COALESCE(u.UserName,''),e.CreatedAt FROM AdminExpenses e
			LEFT JOIN Users u ON u.UserID=e.UserID
			WHERE substr(e.ExpenseDate,1,10) BETWEEN ? AND ? AND e.UserID=?
			ORDER BY e.ExpenseDate DESC, e.ExpenseID DESC`, from, to, user.ID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AdminExpense
	for rows.Next() {
		var e AdminExpense
		var amt int64
		if err := rows.Scan(&e.ID, &e.ExpenseDate, &e.Category, &e.Description, &amt, &e.UserID, &e.UserName, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Amount = money.Cents(amt)
		out = append(out, &e)
	}
	return out, rows.Err()
}

// AdminExpensesTotal is the grand total of admin expenses in a date
// range (inclusive) — the toggle's admin leg (Python
// admin_expenses_total, R2-L1: user-scoped like list; the only caller
// is the Admin/Manager-only profit analysis, so in practice this is
// the full total). A failed SUM surfaces, never a silent zero.
func (s *Store) AdminExpensesTotal(ctx context.Context, user *auth.User, from, to string) (money.Cents, error) {
	if user == nil {
		return 0, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermRegisterExpense); err != nil {
		return 0, err
	}
	if err := validateRange(from, to); err != nil {
		return 0, err
	}
	var total sql.NullInt64
	var err error
	if rbac.Can(user.Role, rbac.PermViewAllCashBox) {
		err = s.DB.QueryRow(`SELECT COALESCE(SUM(Amount),0) FROM AdminExpenses
			WHERE substr(ExpenseDate,1,10) BETWEEN ? AND ?`, from, to).Scan(&total)
	} else {
		err = s.DB.QueryRow(`SELECT COALESCE(SUM(Amount),0) FROM AdminExpenses
			WHERE substr(ExpenseDate,1,10) BETWEEN ? AND ? AND UserID=?`, from, to, user.ID).Scan(&total)
	}
	if err := sumScanErr(err); err != nil {
		return 0, err
	}
	return money.Cents(total.Int64), nil
}

// cashExpensesTotal is the cash Expenses total in a range — the
// toggle's cash leg (Python FrmProfitAnalysis.load_report sums ALL
// cash Expenses in the range, unscoped). A failed SUM surfaces,
// never a silent zero.
func cashExpensesTotal(q profitQuerier, from, to string) (money.Cents, error) {
	var total sql.NullInt64
	if err := sumScanErr(q.QueryRow(`SELECT COALESCE(SUM(Amount),0) FROM Expenses
		WHERE substr(ExpenseDate,1,10) BETWEEN ? AND ?`, from, to).Scan(&total)); err != nil {
		return 0, err
	}
	return money.Cents(total.Int64), nil
}
