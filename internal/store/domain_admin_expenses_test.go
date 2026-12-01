package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// M5-1: admin expenses — add/list/delete/totals, any-date, permissions,
// audit rows. Python: services.py add/list/delete_admin_expense,
// admin_expenses_total; auth.py:63 record_expense = Admin/Manager/
// Supervisor/Cashier (warehouse is refused in both trees).

func TestM5AddListAdminExpense(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	// Past + future dates are accepted — Python only validates the
	// YYYY-MM-DD format, never the range vs today.
	id1, err := s.AddAdminExpense(ctx, admin, "2020-03-05", "إيجار", "", "إيجار مارس", money.Cents(150050))
	if err != nil {
		t.Fatalf("add past: %v", err)
	}
	id2, err := s.AddAdminExpense(ctx, admin, "2030-01-01", "أخرى", "تغليف", "أكياس", money.Cents(250))
	if err != nil {
		t.Fatalf("add future custom category: %v", err)
	}
	if id1 == id2 {
		t.Fatal("expected distinct ids")
	}
	// "أخرى" without a custom category is refused (Python R1-L3).
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "أخرى", "", "بلا فئة", money.Cents(100)); err == nil {
		t.Fatal("expected custom category to be required for أخرى")
	}
	// Unknown preset category refused; empty description refused.
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "سفر", "", "x", money.Cents(100)); err == nil {
		t.Fatal("expected unknown category to be refused")
	}
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "إيجار", "", "  ", money.Cents(100)); err == nil {
		t.Fatal("expected empty description to be refused")
	}
	// Amount rules: zero / negative / over the 10,000,000 EGP cap.
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "إيجار", "", "x", money.Cents(0)); err == nil {
		t.Fatal("expected zero amount to be refused")
	}
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "إيجار", "", "x", money.Cents(-5)); err == nil {
		t.Fatal("expected negative amount to be refused")
	}
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "إيجار", "", "x", money.Cents(10000000*100+1)); err == nil {
		t.Fatal("expected over-cap amount to be refused")
	}
	// Cap itself is allowed (exact boundary).
	if _, err := s.AddAdminExpense(ctx, admin, "2026-12-01", "إيجار", "", "حد أقصى", money.Cents(10000000*100)); err != nil {
		t.Fatalf("cap amount must be allowed: %v", err)
	}
	// Impossible / malformed dates refused.
	for _, bad := range []string{"2026-02-30", "2026-13-01", "", "not-a-date"} {
		if _, err := s.AddAdminExpense(ctx, admin, bad, "إيجار", "", "x", money.Cents(100)); err == nil {
			t.Fatalf("expected bad date %q to be refused", bad)
		}
	}
	// List: newest first, exact cents, custom category stored as Category.
	list, err := s.ListAdminExpenses(ctx, admin, "2020-01-01", "2030-12-31")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("want 3 rows, got %d", len(list))
	}
	if list[0].ExpenseDate != "2030-01-01" || list[0].Category != "تغليف" || list[0].Amount != 250 {
		t.Fatalf("newest row wrong: %+v", list[0])
	}
	if list[1].ExpenseDate != "2026-12-01" || list[1].Amount != money.Cents(10000000*100) {
		t.Fatalf("middle row wrong: %+v", list[1])
	}
	// Date-range filter is inclusive on both ends.
	day, err := s.ListAdminExpenses(ctx, admin, "2020-03-05", "2020-03-05")
	if err != nil || len(day) != 1 || day[0].Amount != 150050 {
		t.Fatalf("single-day list wrong: %v %+v", err, day)
	}
	// Reversed range refused.
	if _, err := s.ListAdminExpenses(ctx, admin, "2026-12-02", "2026-12-01"); err == nil {
		t.Fatal("expected reversed range to be refused")
	}
	// Get: own row round-trips.
	got, err := s.GetAdminExpense(ctx, admin, id1)
	if err != nil || got == nil || got.Description != "إيجار مارس" || got.Amount != 150050 {
		t.Fatalf("get wrong: %v %+v", err, got)
	}
	if _, err := s.GetAdminExpense(ctx, admin, 999999); err != nil {
		t.Fatalf("missing row must return nil, nil: %v", err)
	}
}

func TestM5AdminExpenseTotalsExact(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	cashier := b2TestUser(t, s, "cash1", "cashier")
	// Piaster-exact: 10.005-style sub-piaster amounts cannot be
	// expressed in cents at all; totals must sum exactly.
	if _, err := s.AddAdminExpense(ctx, admin, "2026-11-10", "كهرباء", "", "فاتورة", money.Cents(10005)); err != nil {
		t.Fatalf("add1: %v", err)
	}
	if _, err := s.AddAdminExpense(ctx, admin, "2026-11-11", "مياه", "", "فاتورة", money.Cents(2995)); err != nil {
		t.Fatalf("add2: %v", err)
	}
	if _, err := s.AddAdminExpense(ctx, cashier, "2026-11-11", "نقل", "", "توصيل", money.Cents(700)); err != nil {
		t.Fatalf("add3: %v", err)
	}
	// Admin sees the full total: 100.05 + 29.95 + 7.00 = 137.00.
	total, err := s.AdminExpensesTotal(ctx, admin, "2026-11-01", "2026-11-30")
	if err != nil || total != 13700 {
		t.Fatalf("admin total wrong: %v %v (want 13700)", err, total)
	}
	// Cashier sees only their own total: 7.00.
	own, err := s.AdminExpensesTotal(ctx, cashier, "2026-11-01", "2026-11-30")
	if err != nil || own != 700 {
		t.Fatalf("cashier total wrong: %v %v (want 700)", err, own)
	}
	// Out-of-range rows do not count.
	out, err := s.AdminExpensesTotal(ctx, admin, "2026-12-01", "2026-12-31")
	if err != nil || out != 0 {
		t.Fatalf("out-of-range total wrong: %v %v (want 0)", err, out)
	}
}

func TestM5AdminExpensePermissions(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	cashier := b2TestUser(t, s, "cash1", "cashier")
	cashier2 := b2TestUser(t, s, "cash2", "cashier")
	wh := b2TestUser(t, s, "wh1", "warehouse")
	// Warehouse has no record_expense in either tree: add/list/total
	// are all refused. (The brief's "cashier denied" parenthetical is
	// wrong per Python auth.py:63 — Cashier IS in record_expense;
	// warehouse is the denied role.)
	if _, err := s.AddAdminExpense(ctx, wh, "2026-12-01", "إيجار", "", "x", money.Cents(100)); err == nil {
		t.Fatal("warehouse must be refused add")
	}
	if _, err := s.ListAdminExpenses(ctx, wh, "2026-01-01", "2026-12-31"); err == nil {
		t.Fatal("warehouse must be refused list")
	}
	if _, err := s.AdminExpensesTotal(ctx, wh, "2026-01-01", "2026-12-31"); err == nil {
		t.Fatal("warehouse must be refused total")
	}
	// Cashier CAN add (Python record_expense includes Cashier).
	id, err := s.AddAdminExpense(ctx, cashier, "2026-12-01", "صيانة", "", "تصليح", money.Cents(5000))
	if err != nil {
		t.Fatalf("cashier add: %v", err)
	}
	// Cashier list sees only their own rows.
	list, err := s.ListAdminExpenses(ctx, cashier, "2026-01-01", "2026-12-31")
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("cashier list wrong: %v %+v", err, list)
	}
	// Another cashier cannot see it (Get raises) and cannot delete it.
	if _, err := s.GetAdminExpense(ctx, cashier2, id); err == nil {
		t.Fatal("other cashier must not read another user's expense")
	}
	if err := s.DeleteAdminExpense(ctx, cashier2, id); err == nil {
		t.Fatal("other cashier must not delete another user's expense")
	}
	// Admin sees it and CAN delete another user's row (view_all_cashbox).
	alist, err := s.ListAdminExpenses(ctx, admin, "2026-01-01", "2026-12-31")
	if err != nil || len(alist) != 1 {
		t.Fatalf("admin list wrong: %v %+v", err, alist)
	}
	if err := s.DeleteAdminExpense(ctx, admin, id); err != nil {
		t.Fatalf("admin delete of another user's row: %v", err)
	}
	// Deleting a missing row is refused.
	if err := s.DeleteAdminExpense(ctx, admin, id); err == nil {
		t.Fatal("expected delete of missing row to be refused")
	}
	if err := s.DeleteAdminExpense(ctx, wh, id); err == nil {
		t.Fatal("warehouse must be refused delete")
	}
}

func TestM5AdminExpenseDeleteOnlyOwnRowAndAudit(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	id1, _ := s.AddAdminExpense(ctx, admin, "2026-12-01", "إيجار", "", "أول", money.Cents(1000))
	id2, _ := s.AddAdminExpense(ctx, admin, "2026-12-02", "كهرباء", "", "ثان", money.Cents(2000))
	if err := s.DeleteAdminExpense(ctx, admin, id1); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// Only its own row is gone; the sibling survives untouched.
	list, _ := s.ListAdminExpenses(ctx, admin, "2026-01-01", "2026-12-31")
	if len(list) != 1 || list[0].ID != id2 || list[0].Amount != 2000 {
		t.Fatalf("after delete, list wrong: %+v", list)
	}
	// No shift, no drawer: deleting never touched any balance — the
	// only side effect is the audit rows (add x2 + delete x1).
	var adds, dels int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='تسجيل مصروف' AND ActionCategory='مصروفات'`).Scan(&adds)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='حذف مصروف' AND ActionCategory='مصروفات'`).Scan(&dels)
	if adds != 2 || dels != 1 {
		t.Fatalf("audit rows wrong: adds=%d dels=%d (want 2/1)", adds, dels)
	}
	var note string
	_ = s.DB.QueryRow(`SELECT Notes FROM AuditLog WHERE ActionType='حذف مصروف'`).Scan(&note)
	if !strings.Contains(note, "إيجار") || !strings.Contains(note, "10.00") {
		t.Fatalf("delete audit note wrong: %q", note)
	}
}

// M5-2: profit toggle arithmetic — before = net profit, after =
// net − expenses (cash Expenses + admin AdminExpenses), exact cents.
// Python: reports.py load_report — expenses are cash + admin in the
// SAME date range, period-level only.
func TestM5ProfitToggleArithmetic(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "adm1", "admin")
	seedReportData(t, s)
	// Seed day 2026-11-25 already carries a 2000c cash expense.
	if _, err := s.AddAdminExpense(ctx, admin, "2026-11-25", "إيجار", "", "إيجار", money.Cents(3500)); err != nil {
		t.Fatalf("add admin expense: %v", err)
	}
	rep, err := s.ProfitReportFor(ctx, admin, "2026-11-25", "2026-11-25", "")
	if err != nil {
		t.Fatalf("profit: %v", err)
	}
	// Legs are pinned exactly: cash 2000 + admin 3500 = 5500.
	if rep.CashExpenses != 2000 {
		t.Fatalf("cash leg wrong: %v (want 2000)", rep.CashExpenses)
	}
	if rep.AdminExpenses != 3500 {
		t.Fatalf("admin leg wrong: %v (want 3500)", rep.AdminExpenses)
	}
	if rep.ExpensesTotal != 5500 {
		t.Fatalf("expenses total wrong: %v (want 5500)", rep.ExpensesTotal)
	}
	// after = before − expenses, exactly.
	if rep.ProfitAfterExpenses != rep.TotalProfit-5500 {
		t.Fatalf("after wrong: %v (want TotalProfit-5500 = %v)", rep.ProfitAfterExpenses, rep.TotalProfit-5500)
	}
	// The sale-type filter does NOT scope expenses (Python R1-M3:
	// period-level only) — same legs under a filter.
	repF, err := s.ProfitReportFor(ctx, admin, "2026-11-25", "2026-11-25", "retail")
	if err != nil {
		t.Fatalf("profit filtered: %v", err)
	}
	if repF.ExpensesTotal != 5500 || repF.ProfitAfterExpenses != repF.TotalProfit-5500 {
		t.Fatalf("filtered legs wrong: total=%v after=%v before=%v", repF.ExpensesTotal, repF.ProfitAfterExpenses, repF.TotalProfit)
	}
	// Empty period: no sales, admin-only expense → after = −expense.
	if _, err := s.AddAdminExpense(ctx, admin, "2026-11-20", "مياه", "", "فاتورة", money.Cents(2500)); err != nil {
		t.Fatalf("add: %v", err)
	}
	empty, err := s.ProfitReportFor(ctx, admin, "2026-11-20", "2026-11-20", "")
	if err != nil {
		t.Fatalf("profit empty: %v", err)
	}
	if empty.TotalProfit != 0 || empty.CashExpenses != 0 || empty.AdminExpenses != 2500 {
		t.Fatalf("empty period wrong: %+v", empty)
	}
	if empty.ProfitAfterExpenses != -2500 {
		t.Fatalf("empty after wrong: %v (want -2500)", empty.ProfitAfterExpenses)
	}
}
