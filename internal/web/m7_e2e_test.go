// Lane M7 — Python→Go parity, Wave 2 (e2e: stocktake sign rendering,
// sales picker cash customer, management list hide).
package web_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// TestM7_StocktakeDetailSignRendering (M7-3, Python stocktake.py:533-545):
// the detail page renders "+5" (green surplus), "-5" (red shortage) and
// plain "0", each inside a dir="ltr" span so the sign cannot flip in RTL.
func TestM7_StocktakeDetailSignRendering(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	p1 := e.createProduct(admin, "M7P1", "صنف زائد", "10", "10")
	p2 := e.createProduct(admin, "M7P2", "صنف ناقص", "10", "10")
	p3 := e.createProduct(admin, "M7P3", "صنف متعادل", "10", "10")
	sid := fix26AStocktake(t, e, admin)
	set := func(pid int64, qty string) {
		code, _ := e.postForm(admin, fmt.Sprintf("/stocktake/%d/set", sid),
			url.Values{"product_id": {fmt.Sprint(pid)}, "qty": {qty}})
		if code != 303 {
			t.Fatalf("set counted %d=%s: status = %d, want 303", pid, qty, code)
		}
	}
	set(p1, "15") // system 10 -> +5
	set(p2, "5")  // system 10 -> -5
	set(p3, "10") // system 10 -> 0
	code, body := e.get(admin, fmt.Sprintf("/stocktake/%d", sid))
	if code != 200 {
		t.Fatalf("stocktake detail: status = %d, want 200", code)
	}
	for _, want := range []string{
		`<span dir="ltr">+5</span>`,
		`<span dir="ltr">-5</span>`,
		`<span dir="ltr">0</span>`,
		"diff-surplus",
		"diff-shortage",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("stocktake detail missing %q", want)
		}
	}
}

// TestM7_SalesPickerStillOffersCashCustomer (M7-4, Python
// ui/sales.py _load_customers): the sales picker still offers the cash
// customer (ID 1, 'عميل نقدي') as the default, while the management
// list hides it.
func TestM7_SalesPickerStillOffersCashCustomer(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	code, body := e.get(admin, "/sales")
	if code != 200 {
		t.Fatalf("sales page: status = %d, want 200", code)
	}
	if !strings.Contains(body, "عميل نقدي") || !strings.Contains(body, `value="1"`) {
		t.Fatal("sales picker does not offer the cash customer (ID 1)")
	}
}

// TestM7_ManagementListHidesCashCustomer (M7-4): the /customers page
// never shows 'عميل نقدي'; the generic JSON API still lists it
// (Python list_customers default include_cash_customer=True).
func TestM7_ManagementListHidesCashCustomer(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	code, body := e.get(admin, "/customers")
	if code != 200 {
		t.Fatalf("customers page: status = %d, want 200", code)
	}
	if strings.Contains(body, "عميل نقدي") {
		t.Fatal("management list shows the cash customer")
	}
	code, apiBody := e.get(admin, "/api/customers")
	if code != 200 {
		t.Fatalf("api customers: status = %d, want 200", code)
	}
	if !strings.Contains(apiBody, "عميل نقدي") {
		t.Fatal("generic customers API lost the cash customer")
	}
}
