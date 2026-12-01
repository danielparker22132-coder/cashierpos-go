// Package web_test — R2F-B pins (wave-2 re-review round 1, web lane):
// L-3 customer inbox no-seconds, L-4 profit CSV keeps sale_type /
// profit_view, L-5 failed customer login refills the phone, L-6
// admin-expense error refills the form, L-7 profit toggle has no
// nested <label>.
package web_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/store"
)

func TestR2FB_ProfitExportKeepsFilter(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	// Two products, one sold retail, one wholesale, both today.
	// createProduct: buy 5.00, retail price as given.
	retailPID := e.createProduct(admin, "R2FB-RET", "R2FB-RetailProd", "10.00", "100")
	wholesalePID := e.createProduct(admin, "R2FB-WS", "R2FB-WholesaleProd", "10.00", "100")
	e.openShift(admin, 10000)
	code, body := e.sell(admin, map[string]any{
		"sale_type": "retail",
		"lines":     []map[string]any{{"product_id": retailPID, "qty": "1"}},
		"paid":      1000, "payment_method": "Cash",
	})
	expectOK(t, "retail sale", code, body)
	code, body = e.sell(admin, map[string]any{
		"sale_type": "wholesale",
		"lines":     []map[string]any{{"product_id": wholesalePID, "qty": "1"}},
		"paid":      800, "payment_method": "Cash",
	})
	expectOK(t, "wholesale sale", code, body)
	// One 20.00 cash expense today, so before-net (500) and
	// after-net (500-2000 = -1500) differ and the profit_view leg
	// is observable in the export.
	if _, err := e.store.DB.Exec(`INSERT INTO Expenses(Description,Amount,Category,UserID,ExpenseDate)
		VALUES('كهرباء',2000,'تشغيل',1,?)`, store.Today()+" 09:00:00"); err != nil {
		t.Fatalf("seed cash expense: %v", err)
	}
	today := store.Today()
	base := "/reports/profit?from=" + today + "&to=" + today

	// L-7: no <label> contains another <label> anywhere on the
	// rendered profit page, and the caption is a plain span.
	code, page := e.get(admin, base+"&profit_view=before&sale_type=retail")
	if code != 200 {
		t.Fatalf("profit page: code=%d", code)
	}
	if !strings.Contains(page, "<span>عرض صافي الربح:</span>") {
		t.Fatalf("profit toggle caption is not a plain span: %q", truncate(page, 600))
	}
	labelRe := regexp.MustCompile(`(?s)<label[^>]*>.*?</label>`)
	for _, m := range labelRe.FindAllString(page, -1) {
		if strings.Count(m, "<label") > 1 {
			t.Fatalf("nested <label> on profit page: %q", truncate(m, 300))
		}
	}
	// L-4: the export link on the filtered page carries both filters.
	if !strings.Contains(page, "sale_type=retail") || !strings.Contains(page, "profit_view=before") {
		t.Fatalf("export link drops the filters: %q", truncate(page, 600))
	}

	// L-4: filtered export contains only the filtered rows.
	code, csvBody := e.get(admin, "/reports/export?kind=profit&from="+today+"&to="+today+"&sale_type=retail&profit_view=before")
	if code != 200 {
		t.Fatalf("filtered profit export: code=%d body=%q", code, truncate(csvBody, 300))
	}
	if !strings.Contains(csvBody, "R2FB-RetailProd") {
		t.Fatalf("filtered export lacks the retail row: %q", truncate(csvBody, 500))
	}
	if strings.Contains(csvBody, "R2FB-WholesaleProd") {
		t.Fatalf("filtered export leaks the wholesale row: %q", truncate(csvBody, 500))
	}
	// Before-view total row carries the pre-expenses net (500).
	if !strings.Contains(csvBody, "الإجمالي,,1000,500") {
		t.Fatalf("before export total row wrong: %q", truncate(csvBody, 500))
	}
	if strings.Contains(csvBody, "المصروفات (للفترة كلها)") {
		t.Fatalf("before export must not carry the expenses row: %q", truncate(csvBody, 500))
	}
	// After-view total row carries the after-expenses net (-1500)
	// plus the expenses row.
	code, csvBody = e.get(admin, "/reports/export?kind=profit&from="+today+"&to="+today+"&sale_type=retail&profit_view=after")
	if code != 200 {
		t.Fatalf("after profit export: code=%d body=%q", code, truncate(csvBody, 300))
	}
	if !strings.Contains(csvBody, "الإجمالي,,1000,-1500") {
		t.Fatalf("after export total row wrong: %q", truncate(csvBody, 500))
	}
	if !strings.Contains(csvBody, "المصروفات (للفترة كلها),,,2000") {
		t.Fatalf("after export lacks the expenses row: %q", truncate(csvBody, 500))
	}
	// Unfiltered export still contains both rows (no regression), and
	// pins the changed unfiltered default: after-expenses net, like
	// the page's default toggle — total sales 1800, profit 500+300
	// = 800, minus the 2000 expense = -1200, plus the expenses row.
	code, csvBody = e.get(admin, "/reports/export?kind=profit&from="+today+"&to="+today)
	if code != 200 || !strings.Contains(csvBody, "R2FB-RetailProd") || !strings.Contains(csvBody, "R2FB-WholesaleProd") {
		t.Fatalf("unfiltered profit export: code=%d body=%q", code, truncate(csvBody, 500))
	}
	if !strings.Contains(csvBody, "الإجمالي,,1800,-1200") {
		t.Fatalf("unfiltered export total row wrong: %q", truncate(csvBody, 500))
	}
	if !strings.Contains(csvBody, "المصروفات (للفترة كلها),,,2000") {
		t.Fatalf("unfiltered export lacks the expenses row: %q", truncate(csvBody, 500))
	}
	// L-4 (profit-analysis page): its export link carries
	// kind=profit-analysis, which the old switch rejected as an
	// unknown kind — the filtered export must work the same way.
	code, csvBody = e.get(admin, "/reports/export?kind=profit-analysis&from="+today+"&to="+today+"&sale_type=retail&profit_view=before")
	if code != 200 || !strings.Contains(csvBody, "R2FB-RetailProd") || strings.Contains(csvBody, "R2FB-WholesaleProd") {
		t.Fatalf("profit-analysis export: code=%d body=%q", code, truncate(csvBody, 500))
	}
}

func TestR2FB_CustomerInboxNoSeconds(t *testing.T) {
	e := newEnv(t, false)
	m6SeedCustomer(t, e, "custR2FB", "01033333333")
	admin := &auth.User{ID: 1, UserName: "admin", Role: "admin"}
	if _, err := e.store.CreateNotification(context.Background(), admin, store.NotificationInput{
		Type: "custom", Title: "R2FB-Notice", Body: "hello", Audience: "user:custR2FB",
	}); err != nil {
		t.Fatalf("notify: %v", err)
	}
	cust := m6CustomerLogin(t, e, "01033333333")
	code, body := e.get(cust, "/customer/account")
	if code != http.StatusOK || !strings.Contains(body, "R2FB-Notice") {
		t.Fatalf("account page: code=%d body=%q", code, truncate(body, 400))
	}
	// Every inbox <small> timestamp must be "hh:mm | yyyy-MM-dd"
	// (no seconds); CreatedAt is stamped with seconds, so a raw
	// render would fail this.
	smallRe := regexp.MustCompile(`<small>([^<]*)</small>`)
	matches := smallRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		t.Fatalf("no inbox timestamp rendered: %q", truncate(body, 400))
	}
	want := regexp.MustCompile(`^\d{2}:\d{2} \| \d{4}-\d{2}-\d{2}$`)
	for _, m := range matches {
		if !want.MatchString(m[1]) {
			t.Fatalf("inbox timestamp %q is not hh:mm | yyyy-MM-dd", m[1])
		}
	}
	if regexp.MustCompile(`\d{2}:\d{2}:\d{2}`).MatchString(body) {
		t.Fatalf("account page still renders a seconds timestamp: %q", truncate(body, 500))
	}
}

func TestR2FB_CustomerLoginKeepsPhone(t *testing.T) {
	e := newEnv(t, false)
	m6SeedCustomer(t, e, "custR2FB", "01033333333")
	bad := newClient(t, false)
	code, body := e.postForm(bad, "/customer/login", url.Values{
		"phone": {"01033333333"}, "password": {"wrong"},
	})
	if code != http.StatusOK {
		t.Fatalf("bad customer login: code=%d", code)
	}
	if !strings.Contains(body, `value="01033333333"`) {
		t.Fatalf("failed login drops the typed phone: %q", truncate(body, 400))
	}
	if strings.Contains(body, `value="wrong"`) {
		t.Fatalf("failed login must never re-fill the password")
	}
}

func TestR2FB_AdminExpenseErrorKeepsInput(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	// Unparseable amount: the error re-render must keep everything.
	code, body := e.postForm(admin, "/admin-expenses", url.Values{
		"expense_date": {"2026-11-25"}, "category": {"صيانة"},
		"custom_category": {""}, "description": {"R2FB-UNIQUE-DESC"}, "amount": {"not-a-number"},
	})
	if code != 200 {
		t.Fatalf("bad expense post: code=%d", code)
	}
	for _, want := range []string{
		`value="2026-11-25"`,
		`<option selected>صيانة</option>`,
		`value="R2FB-UNIQUE-DESC"`,
		`value="not-a-number"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("error re-render drops input, missing %s: %q", want, truncate(body, 600))
		}
	}
	// "أخرى" + custom category: both survive too.
	code, body = e.postForm(admin, "/admin-expenses", url.Values{
		"expense_date": {"2026-11-26"}, "category": {"أخرى"},
		"custom_category": {"R2FB-CUSTOM"}, "description": {"R2FB-UNIQUE-DESC2"}, "amount": {"bad"},
	})
	if code != 200 {
		t.Fatalf("bad custom-category expense post: code=%d", code)
	}
	for _, want := range []string{
		`value="2026-11-26"`,
		`<option selected>أخرى</option>`,
		`value="R2FB-CUSTOM"`,
		`value="R2FB-UNIQUE-DESC2"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("custom-category re-render drops input, missing %s: %q", want, truncate(body, 600))
		}
	}
	// Nothing was saved by either refused post.
	if n := e.queryInt(`SELECT COUNT(*) FROM AdminExpenses WHERE Description LIKE 'R2FB-%'`); n != 0 {
		t.Fatalf("refused expenses were saved: %d rows", n)
	}
}
