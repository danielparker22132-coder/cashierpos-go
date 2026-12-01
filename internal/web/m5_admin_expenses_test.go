// Package web_test — M5 end-to-end tests: admin expenses screen +
// profit toggle round-trip through the HTTP handlers.
//
// Python: app/ui/admin_expenses.py FrmAdminExpenses;
// app/ui/reports.py:691-704 toggle (default after-expenses).
package web_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestM5AdminExpensesPageAndCRUD(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	wh := e.warehouseClient()

	// Page renders for admin; warehouse (no record_expense) gets 403.
	code, body := e.get(admin, "/admin-expenses")
	if code != 200 || !strings.Contains(body, "المصروفات الإدارية") {
		t.Fatalf("admin page: code=%d body=%q", code, truncate(body, 300))
	}
	code, _ = e.get(wh, "/admin-expenses")
	if code != 403 {
		t.Fatalf("warehouse page: want 403, got %d", code)
	}

	// Create: any date, preset category, exact cents. postForm does not
	// follow redirects: success is 303 to /admin-expenses.
	code, loc, _ := e.postFormLoc(admin, "/admin-expenses", url.Values{
		"expense_date": {"2026-11-25"}, "category": {"إيجار"},
		"custom_category": {""}, "description": {"إيجار نوفمبر"}, "amount": {"10.50"},
	})
	if code != 303 || !strings.HasPrefix(loc, "/admin-expenses") {
		t.Fatalf("create post: want 303 to /admin-expenses, got %d loc %q", code, loc)
	}
	code, body = e.get(admin, "/admin-expenses?from=2026-11-01&to=2026-11-30")
	if code != 200 || !strings.Contains(body, "إيجار نوفمبر") || !strings.Contains(body, "10.50 ج.م") {
		t.Fatalf("after create: code=%d body=%q", code, truncate(body, 500))
	}
	// Totals line: count + grand total.
	if !strings.Contains(body, "عدد المصروفات: 1") || !strings.Contains(body, "الإجمالي: 10.50 ج.م") {
		t.Fatalf("totals line wrong: %q", truncate(body, 500))
	}
	// Sub-piaster amount is refused (Python R1-L5).
	code, body = e.postForm(admin, "/admin-expenses", url.Values{
		"expense_date": {"2026-11-25"}, "category": {"كهرباء"},
		"description": {"فاتورة"}, "amount": {"10.005"},
	})
	if code != 200 || !strings.Contains(body, "خانتين عشريتين") {
		t.Fatalf("sub-piaster post: want refusal, code=%d body=%q", code, truncate(body, 300))
	}
	// Delete removes only its row.
	var id int64
	if err := e.store.DB.QueryRow(`SELECT ExpenseID FROM AdminExpenses WHERE Description='إيجار نوفمبر'`).Scan(&id); err != nil {
		t.Fatalf("find id: %v", err)
	}
	code, loc, _ = e.postFormLoc(admin, "/admin-expenses/"+strconv.FormatInt(id, 10)+"/delete", url.Values{})
	if code != 303 || !strings.HasPrefix(loc, "/admin-expenses") {
		t.Fatalf("delete post: want 303 to /admin-expenses, got %d loc %q", code, loc)
	}
	code, body = e.get(admin, "/admin-expenses?from=2026-11-01&to=2026-11-30")
	if code != 200 || strings.Contains(body, "إيجار نوفمبر") {
		t.Fatalf("after delete: code=%d body=%q", code, truncate(body, 300))
	}
	// Audit rows exist for both the add and the delete.
	if n := e.queryInt(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='تسجيل مصروف' AND ActionCategory='مصروفات'`); n != 1 {
		t.Fatalf("add audit rows = %d (want 1)", n)
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='حذف مصروف' AND ActionCategory='مصروفات'`); n != 1 {
		t.Fatalf("delete audit rows = %d (want 1)", n)
	}
}

func TestM5ProfitToggleRoundTrip(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	// Seed legs directly: cash expense 20.00 + admin expense 35.00 on
	// 2026-11-25; no sales, so net profit is 0.00 and after = -55.00.
	if _, err := e.store.DB.Exec(`INSERT INTO Expenses(Description,Amount,Category,UserID,ExpenseDate)
		VALUES('كهرباء',2000,'تشغيل',1,'2026-11-25 09:00:00')`); err != nil {
		t.Fatalf("seed cash expense: %v", err)
	}
	if _, err := e.store.DB.Exec(`INSERT INTO AdminExpenses(ExpenseDate,Category,Description,Amount,UserID,CreatedAt)
		VALUES('2026-11-25','إيجار','إيجار',3500,1,'2026-11-25 10:00:00')`); err != nil {
		t.Fatalf("seed admin expense: %v", err)
	}
	base := "/reports/profit?from=2026-11-25&to=2026-11-25"
	// Default (no param) = after-expenses, Python's default.
	code, body := e.get(admin, base)
	if code != 200 || !strings.Contains(body, "صافي الربح (بعد المصروفات): -55.00 ج.م") {
		t.Fatalf("default toggle: code=%d body=%q", code, truncate(body, 600))
	}
	if !strings.Contains(body, "المصروفات: 55.00 ج.م") {
		t.Fatalf("default toggle: expenses leg missing: %q", truncate(body, 600))
	}
	// Explicit after: same card.
	code, body = e.get(admin, base+"&profit_view=after")
	if code != 200 || !strings.Contains(body, "صافي الربح (بعد المصروفات): -55.00 ج.م") {
		t.Fatalf("after toggle: code=%d body=%q", code, truncate(body, 600))
	}
	// Before: named "صافي الربح" card with the unadjusted net, and no
	// after-card on the page.
	code, body = e.get(admin, base+"&profit_view=before")
	if code != 200 || !strings.Contains(body, "<p>صافي الربح: 0.00 ج.م</p>") {
		t.Fatalf("before toggle: code=%d body=%q", code, truncate(body, 600))
	}
	if strings.Contains(body, "صافي الربح (بعد المصروفات)") {
		t.Fatalf("before toggle: after-card must not render: %q", truncate(body, 600))
	}
	// Toggle form keeps the choice: the before radio is checked.
	if !strings.Contains(body, `value="before" checked`) {
		t.Fatalf("before toggle: radio not checked: %q", truncate(body, 600))
	}
	// Filter disclosure: with a sale-type filter active, expenses are
	// period-level, so the card discloses "(للفترة كلها)".
	code, body = e.get(admin, base+"&sale_type=retail&profit_view=after")
	if code != 200 || !strings.Contains(body, "(للفترة كلها)") {
		t.Fatalf("filter disclosure: code=%d body=%q", code, truncate(body, 600))
	}
}
