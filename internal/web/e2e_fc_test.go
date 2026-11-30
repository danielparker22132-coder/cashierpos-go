// E2E live round, lane FC: handler-level pins for E-L3 (product edit
// preserves IsActive when is_active is absent) and E-L4 (lock notice).
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// e2eFCProductForm builds a minimal valid product edit form. The
// is_active entry is added by the caller only when the case wants it.
func e2eFCProductForm() url.Values {
	return url.Values{
		"name":            {"سكر"},
		"buy_price":       {"10.00"},
		"retail_price":    {"15.00"},
		"wholesale_price": {"13.00"},
		"bulk_price":      {"12.00"},
		"quantity":        {"10"},
		"min_quantity":    {"1"},
	}
}

// TestE2EFC_ProductEditPreservesIsActive (E2E E-L3): on EDIT, an
// absent is_active field preserves the stored value in both
// directions; a present field is honored; on CREATE the absent field
// still defaults to active.
func TestE2EFC_ProductEditPreservesIsActive(t *testing.T) {
	cases := []struct {
		name     string
		cur      *store.Product
		withForm string // "" = absent, else the is_active value sent
		want     bool
	}{
		{"edit active, field absent", &store.Product{IsActive: true}, "", true},
		{"edit inactive, field absent", &store.Product{IsActive: false}, "", false},
		{"edit active, field 1", &store.Product{IsActive: true}, "1", true},
		{"edit inactive, field 1", &store.Product{IsActive: false}, "1", true},
		{"edit active, field 0", &store.Product{IsActive: true}, "0", false},
		{"create, field absent", nil, "", true},
		{"create, field 1", nil, "1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := e2eFCProductForm()
			if tc.withForm != "" {
				form.Set("is_active", tc.withForm)
			}
			req := httptest.NewRequest(http.MethodPost, "/products/1/edit", nil)
			req.Form = form
			in, err := productInputFromForm(req, tc.cur)
			if err != nil {
				t.Fatalf("productInputFromForm: %v", err)
			}
			if in.IsActive != tc.want {
				t.Fatalf("IsActive = %v, want %v", in.IsActive, tc.want)
			}
		})
	}
}

// TestE2EFC_PerUserLockSaveNoticeWhenGlobalSet (E2E E-L4): a cashier
// saving a per-user value while the global is > 0 gets a confirmation
// that says the value applies only when the global is 0 — not the old
// unconditional "saved your setting". Precedence itself is unchanged
// (FIX-17 SW2-L07): the value is saved, the global still wins. With
// the global at 0 the plain notice stays.
func TestE2EFC_PerUserLockSaveNoticeWhenGlobalSet(t *testing.T) {
	e := newLockEnv(t)
	if err := e.st.SetSetting("auto_lock_minutes", "30"); err != nil {
		t.Fatal(err)
	}
	code, _, body := e.postForm(e.cash, "/lock/settings", url.Values{"own_minutes": {"5"}})
	if code != http.StatusOK {
		t.Fatalf("cashier save own: status %d", code)
	}
	if !strings.Contains(body, "عندما تكون المدة العامة 0") {
		t.Fatalf("global>0 save notice missing the only-when-global-0 qualifier")
	}
	if strings.Contains(body, "تم حفظ إعداد القفل التلقائي الخاص بك") {
		t.Fatalf("global>0 save notice still uses the unconditional wording")
	}
	if got := e.st.GetSetting("auto_lock_minutes:cashier"); got != "5" {
		t.Fatalf("cashier own minutes = %q, want \"5\" (value still saved)", got)
	}
	// Global 0: the personal value applies, so the plain notice stays.
	if err := e.st.SetSetting("auto_lock_minutes", "0"); err != nil {
		t.Fatal(err)
	}
	code, _, body = e.postForm(e.cash, "/lock/settings", url.Values{"own_minutes": {"5"}})
	if code != http.StatusOK || !strings.Contains(body, "تم حفظ إعداد القفل التلقائي الخاص بك") {
		t.Fatalf("global 0 save: status %d, want the plain personal notice", code)
	}
}
