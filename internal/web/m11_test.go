package web_test

import (
	"net/url"
	"strings"
	"testing"
)

// M11 lane tests (Python→Go parity, Wave 3).
//
// M11-1: permissions matrix page (rows = Go's catalogue, columns = the
// 6 roles) + per-role summary; M11-2: hub full-row primary sell button
// (already built — H-4 — verified here, pixels in REPORT.md); M11-3:
// sales + lock clocks (hh:mm | yyyy-MM-dd, no seconds, hub JS mirror);
// M11-4: customer-report CSV export wiring; M11-5: hub tile for
// إدارة الإشعارات (Python hub s5 tile, page already existed).
func TestM11_MatrixPage(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	code, body := e.get(admin, "/users/permissions-matrix")
	if code != 200 {
		t.Fatalf("GET /users/permissions-matrix as admin: want 200, got %d body=%q", code, truncate(body, 300))
	}
	for _, want := range []string{
		"مصفوفة الصلاحيات", "كاشير", "مدير النظام", "مشرف", "أمين مخزن", "مستخدم عادي",
		"edit_purchase_price", "manage_orders", "approve_stocktake", "ملخص صلاحيات الدور",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("matrix page missing %q", want)
		}
	}
	// The per-role summary for the default (admin) role is on the page.
	if !strings.Contains(body, "ملخص صلاحيات الدور: مدير النظام") {
		t.Fatalf("matrix page missing admin summary heading: %q", truncate(body, 500))
	}
	// Role switch: cashier summary heading + the summary table.
	code, body = e.get(admin, "/users/permissions-matrix?role=cashier")
	if code != 200 || !strings.Contains(body, "ملخص صلاحيات الدور: كاشير") {
		t.Fatalf("matrix ?role=cashier: want 200 + cashier summary, got %d body=%q", code, truncate(body, 300))
	}
	// Unknown role falls back to admin.
	code, body = e.get(admin, "/users/permissions-matrix?role=nope")
	if code != 200 || !strings.Contains(body, "ملخص صلاحيات الدور: مدير النظام") {
		t.Fatalf("matrix ?role=nope: want 200 + admin fallback, got %d", code)
	}
	// Cashier may not open the matrix (manage_users gate).
	cashier := e.cashierClient()
	code, _ = e.get(cashier, "/users/permissions-matrix")
	if code != 403 {
		t.Fatalf("GET /users/permissions-matrix as cashier: want 403, got %d", code)
	}
	// The users list links to the matrix.
	code, body = e.get(admin, "/users")
	if code != 200 || !strings.Contains(body, "/users/permissions-matrix") {
		t.Fatalf("GET /users: want 200 + matrix link, got %d", code)
	}
}

func TestM11_HubSellButtonAndTiles(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	code, body := e.get(admin, "/hub")
	if code != 200 {
		t.Fatalf("GET /hub as admin: want 200, got %d", code)
	}
	// M11-2: the single full-row primary sell button to /sales.
	if !strings.Contains(body, `class="btn btn-primary hub-sell" href="/sales"`) {
		t.Fatalf("hub missing full-row primary sell button: %q", truncate(body, 600))
	}
	if strings.Count(body, `class="btn btn-primary hub-sell"`) != 1 {
		t.Fatalf("hub must have exactly one full-row sell button, got %d", strings.Count(body, `class="btn btn-primary hub-sell"`))
	}
	// M11-5: the إدارة الإشعارات tile (Python hub s5) is present for admin.
	if !strings.Contains(body, `href="/notifications/manage"`) || !strings.Contains(body, "إدارة الإشعارات") {
		t.Fatalf("hub missing إدارة الإشعارات tile for admin")
	}
	// …and absent for a cashier (manage_notifications gate).
	cashier := e.cashierClient()
	code, body = e.get(cashier, "/hub")
	if code != 200 {
		t.Fatalf("GET /hub as cashier: want 200, got %d", code)
	}
	if strings.Contains(body, `href="/notifications/manage"`) {
		t.Fatal("hub must not show إدارة الإشعارات to a cashier")
	}
	// The cashier still gets the sell button (create_invoice).
	if !strings.Contains(body, `class="btn btn-primary hub-sell" href="/sales"`) {
		t.Fatal("hub must show the sell button to a cashier")
	}
}

func TestM11_Clocks(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	// M11-3: sales page carries the hub-mirror clock (same format
	// string pieces as hub.html — code markers only, never comments).
	code, body := e.get(admin, "/sales")
	if code != 200 {
		t.Fatalf("GET /sales as admin: want 200, got %d", code)
	}
	for _, want := range []string{
		`id="clock"`, `getElementById("clock")`,
		`d.getHours() % 12 || 12`, `d.getMonth() + 1`,
		`setInterval(tick, 1000)`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("sales page missing clock marker %q", want)
		}
	}
	if strings.Contains(body, "getSeconds") {
		t.Fatal("sales clock must not use seconds")
	}

	// Lock page: GET /lock redirects while the session is active, but
	// a wrong-password POST /lock re-renders lock.html (200) — that
	// is the rendered lock page to assert the clock on.
	code, body = e.postForm(admin, "/lock", url.Values{"password": {"wrong-password"}})
	if code != 200 {
		t.Fatalf("POST /lock (wrong password): want 200 with lock page, got %d", code)
	}
	if !strings.Contains(body, "الشاشة مقفلة") {
		t.Fatalf("POST /lock: lock page not rendered: %q", truncate(body, 300))
	}
	for _, want := range []string{
		`id="clock"`, `getElementById("clock")`,
		`d.getHours() % 12 || 12`, `setInterval(tick, 1000)`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("lock page missing clock marker %q", want)
		}
	}
	if strings.Contains(body, "getSeconds") {
		t.Fatal("lock clock must not use seconds")
	}
}

func TestM11_CustomerCSVExportWiring(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	// Seed one customer with no invoices: export still answers 200
	// with Python's header (content covered at store level).
	if _, err := e.store.DB.Exec(
		`INSERT INTO Customers(CustomerID,CustomerName,Phone,Balance,CreditLimit,IsActive)
		 VALUES(9,'عميل اختبار','01000000000',0,0,1)`); err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	code, body := e.get(admin, "/reports/export?kind=customer&customer_id=9&from=2026-11-25&to=2026-11-25")
	if code != 200 {
		t.Fatalf("GET /reports/export?kind=customer: want 200, got %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "رقم الفاتورة,التاريخ,الصافي,المدفوع,المتبقي") {
		t.Fatalf("customer CSV missing Python header: %q", truncate(body, 300))
	}
	// The customer report page links the export with the customer id.
	code, body = e.get(admin, "/reports/customer?customer_id=9&from=2026-11-25&to=2026-11-25")
	if code != 200 || !strings.Contains(body, "customer_id=9") {
		t.Fatalf("GET /reports/customer: want 200 + export link carrying customer_id=9, got %d", code)
	}
	// …and carries the print-statement button (Python print_statement).
	if !strings.Contains(body, "طباعة كشف الحساب") {
		t.Fatal("customer report page missing print-statement button")
	}
	// Cashier (may view the report) must not export (export_csv gate).
	cashier := e.cashierClient()
	code, _ = e.get(cashier, "/reports/export?kind=customer&customer_id=9&from=2026-11-25&to=2026-11-25")
	if code != 403 {
		t.Fatalf("customer CSV as cashier: want 403, got %d", code)
	}
}
