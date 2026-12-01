// M3 lane web tests — vendor add-balance (Python → Go parity Phase 2).
//
// The "إضافة رصيد" button/form next to "سداد مورد" on the vendor page
// (M3-1), the POST handler, and the JSON API. Store-level semantics
// live in internal/store/m3_vendor_balance_test.go; the Python UI
// checks (dialog validation, button visibility per role) map to these
// web checks: the form is present for admin/manager only, absent for
// cashier/warehouse, and the POST refuses bad amounts with nothing
// stored.
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func m3CreateVendor(t *testing.T, e *e2eEnv, c *http.Client, name string) int64 {
	t.Helper()
	code, data := e.postJSON(c, "/api/vendors", map[string]any{"name": name})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("create vendor: want 200 ok, got %d %v", code, data)
	}
	vid, _ := data["vendor_id"].(float64)
	return int64(vid)
}

func TestM3_AddBalanceFormVisibleToAdminOnly(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	manager := e.managerClient()
	cashier := e.cashierClient()
	wh := e.warehouseClient()
	vid := m3CreateVendor(t, e, admin, "مورد زر الرصيد")
	path := fmt.Sprintf("/vendors/%d", vid)
	// Give the vendor a balance first: the pay form only renders
	// while CurrentBalance > 0.
	code, data := e.postJSON(admin, fmt.Sprintf("/api/vendors/%d/add-balance", vid),
		map[string]any{"amount": "100", "reason": "رصيد افتتاحي"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("seed balance: want 200 ok, got %d %v", code, data)
	}

	// Admin and manager (Manager = Admin) see the form.
	for name, c := range map[string]*http.Client{"admin": admin, "manager": manager} {
		code, html := e.get(c, path)
		if code != http.StatusOK {
			t.Fatalf("%s GET %s: want 200, got %d", name, path, code)
		}
		if !strings.Contains(html, "إضافة رصيد") || !strings.Contains(html, `/add-balance"`) {
			t.Fatalf("%s: vendor page must show the add-balance form", name)
		}
	}
	// Cashier keeps the pay form but must NOT see the add-balance form.
	code, html := e.get(cashier, path)
	if code != http.StatusOK {
		t.Fatalf("cashier GET %s: want 200, got %d", path, code)
	}
	if !strings.Contains(html, "سداد مورد") {
		t.Fatal("cashier: vendor page must still show the pay form")
	}
	if strings.Contains(html, `/add-balance"`) {
		t.Fatal("cashier: vendor page must NOT show the add-balance form")
	}
	// Warehouse sees neither money form.
	code, html = e.get(wh, path)
	if code != http.StatusOK {
		t.Fatalf("warehouse GET %s: want 200, got %d", path, code)
	}
	if strings.Contains(html, `/add-balance"`) || strings.Contains(html, `/pay"`) {
		t.Fatal("warehouse: vendor page must show no money form")
	}
}

func TestM3_AddBalancePostHappyPath(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	vid := m3CreateVendor(t, e, admin, "مورد الإضافة")
	path := fmt.Sprintf("/vendors/%d/add-balance", vid)

	// "100.250" is accepted as exactly 100.25 (M3-1 A-D4).
	code, loc, _ := e.postFormLoc(admin, path, url.Values{"amount": {"100.250"}, "reason": {"رصيد افتتاحي"}})
	if code != http.StatusSeeOther {
		t.Fatalf("add-balance POST: want 303, got %d", code)
	}
	if !strings.HasPrefix(loc, fmt.Sprintf("/vendors/%d", vid)) {
		t.Fatalf("add-balance redirect = %q, want /vendors/%d", loc, vid)
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 10025 {
		t.Fatalf("balance = %d, want 10025", got)
	}
	// The ledger page shows the adjustment move and ends at the balance.
	code, html := e.get(admin, fmt.Sprintf("/vendors/%d/ledger", vid))
	if code != http.StatusOK {
		t.Fatalf("ledger GET: want 200, got %d", code)
	}
	for _, s := range []string{"إضافة رصيد", "100.25", "رصيد افتتاحي"} {
		if !strings.Contains(html, s) {
			t.Fatalf("ledger page must contain %q", s)
		}
	}
	// A second add accumulates.
	code, _, _ = e.postFormLoc(admin, path, url.Values{"amount": {"49.50"}, "reason": {"تسوية"}})
	if code != http.StatusSeeOther {
		t.Fatalf("second add: want 303, got %d", code)
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 14975 {
		t.Fatalf("balance = %d, want 14975", got)
	}
}

func TestM3_AddBalancePostRefusals(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	vid := m3CreateVendor(t, e, admin, "مورد الرفض")
	path := fmt.Sprintf("/vendors/%d/add-balance", vid)

	// Sub-piastre, zero, blank reason, and over-cap are all refused
	// with nothing stored.
	for _, tc := range []struct {
		name   string
		amount string
		reason string
	}{
		{"sub-piastre", "10.005", "رصيد افتتاحي"},
		{"zero", "0", "رصيد افتتاحي"},
		{"blank reason", "100", "   "},
		{"over cap", "10000001", "رصيد افتتاحي"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := e.postForm(admin, path, url.Values{"amount": {tc.amount}, "reason": {tc.reason}})
			if code != http.StatusOK {
				t.Fatalf("refused add: want 200 (error page), got %d", code)
			}
			if !strings.Contains(body, "الحد الأقصى") && !strings.Contains(body, "خانتين عشريتين") &&
				!strings.Contains(body, "أكبر من صفر") && !strings.Contains(body, "سبب إضافة الرصيد مطلوب") {
				t.Fatalf("refused add: error message missing in body: %q", truncate(body, 300))
			}
			// FX-E #1: the refusal re-renders the vendor DETAIL page
			// (the add-balance form stays), never the vendors list —
			// including the sub-piastre PARSE error, which used to
			// land on the list page.
			if !strings.Contains(body, "إضافة رصيد") {
				t.Fatalf("refused add (%s): detail page must keep the add-balance form: %q", tc.name, truncate(body, 300))
			}
			if strings.Contains(body, "<h1>الموردون</h1>") {
				t.Fatalf("refused add (%s): landed on the vendors list instead of the detail page", tc.name)
			}
			if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 0 {
				t.Fatalf("refused add moved the balance to %d", got)
			}
			if got := e.queryInt(`SELECT COUNT(*) FROM VendorBalanceAdjustments WHERE VendorID=?`, vid); got != 0 {
				t.Fatalf("refused add wrote %d adjustments", got)
			}
		})
	}

	// Cashier POST is 403 at the route gate (service layer refuses
	// too — the store test pins that).
	cashier := e.cashierClient()
	code, _ := e.postForm(cashier, path, url.Values{"amount": {"100"}, "reason": {"رصيد افتتاحي"}})
	if code != http.StatusForbidden {
		t.Fatalf("cashier POST add-balance: want 403, got %d", code)
	}
	if got := e.queryInt(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vid); got != 0 {
		t.Fatalf("cashier add moved the balance to %d", got)
	}
}

func TestM3_AddBalanceAPI(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	vid := m3CreateVendor(t, e, admin, "مورد API")
	path := fmt.Sprintf("/api/vendors/%d/add-balance", vid)

	code, data := e.postJSON(admin, path, map[string]any{"amount": "100.250", "reason": "رصيد افتتاحي"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("API add: want 200 ok, got %d %v", code, data)
	}
	if data["balance_after_cents"] != float64(10025) {
		t.Fatalf("API balance_after_cents = %v, want 10025", data["balance_after_cents"])
	}
	// amount_cents wins when present.
	code, data = e.postJSON(admin, path, map[string]any{"amount_cents": 5000, "reason": "تسوية"})
	if code != http.StatusOK || data["ok"] != true {
		t.Fatalf("API add cents: want 200 ok, got %d %v", code, data)
	}
	if data["balance_after_cents"] != float64(15025) {
		t.Fatalf("API balance_after_cents = %v, want 15025", data["balance_after_cents"])
	}
	// Cashier API is 403; missing vendor is 404.
	cashier := e.cashierClient()
	code, _ = e.postJSON(cashier, path, map[string]any{"amount": "100", "reason": "x"})
	if code != http.StatusForbidden {
		t.Fatalf("cashier API add: want 403, got %d", code)
	}
	code, _ = e.postJSON(admin, "/api/vendors/99999/add-balance", map[string]any{"amount": "100", "reason": "x"})
	if code != http.StatusNotFound {
		t.Fatalf("missing vendor API add: want 404, got %d", code)
	}
}
