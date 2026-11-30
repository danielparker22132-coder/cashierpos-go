// Package web_test — FD lane E-L3b: the edit form's "مفعّل" checkbox must
// be able to deactivate a product again.
//
// The edit form carries a hidden is_active=0 input directly after the
// checkbox: checked sends ["1","0"] so formBool (first value) reads
// active; unchecked sends ["0"] so it reads inactive. The create form
// has no is_active field at all (create defaults active).
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestFD_EL3b_ProductFormIsActiveHiddenInput(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	pid := e.createProduct(admin, "FD3B01", "صنف FD-L3b", "10.00", "100")

	// Edit form: checkbox immediately followed by the hidden input.
	editBody := e.getBody(admin, fmt.Sprintf("/products/%d/edit", pid))
	if !strings.Contains(editBody, `name="is_active" value="1" checked><input type="hidden" name="is_active" value="0">`) {
		t.Fatalf("edit form: want checkbox directly followed by hidden is_active=0 input; body excerpt: %q", truncate(editBody, 600))
	}

	// Create form: no is_active field at all.
	newBody := e.getBody(admin, "/products/new")
	if strings.Contains(newBody, "is_active") {
		t.Fatalf("create form: must not contain any is_active field")
	}

	// Behaviour: the exact values the rendered form sends.
	// Unchecked: only the hidden input, ["0"]. Checked: checkbox first,
	// then the hidden input, ["1","0"] — formBool reads the FIRST value.
	editVals := func(active []string) url.Values {
		return url.Values{
			"name":            {"صنف FD-L3b"},
			"barcode":         {"FD3B01"},
			"buy_price":       {"5.00"},
			"bulk_price":      {"7.00"},
			"wholesale_price": {"8.00"},
			"retail_price":    {"10.00"},
			"quantity":        {"100"},
			"min_quantity":    {"1"},
			"unit":            {"قطعة"},
			"is_active":       active,
		}
	}
	isActive := func() int {
		var v int
		if err := e.store.DB.QueryRow(`SELECT IsActive FROM Products WHERE ProductID=?`, pid).Scan(&v); err != nil {
			t.Fatalf("read IsActive: %v", err)
		}
		return v
	}
	if got := isActive(); got != 1 {
		t.Fatalf("precondition: product must start active, got IsActive=%d", got)
	}

	// Unchecked box: the browser sends only the hidden ["0"].
	code, _, _ := e.postFormLoc(admin, fmt.Sprintf("/products/%d/edit", pid), editVals([]string{"0"}))
	if code != http.StatusSeeOther {
		t.Fatalf("POST edit is_active=0: want 303, got %d", code)
	}
	if got := isActive(); got != 0 {
		t.Fatalf("POST edit is_active=0: want IsActive=0 (deactivated), got %d", got)
	}

	// Checked box: the browser sends ["1","0"], first value wins.
	code, _, _ = e.postFormLoc(admin, fmt.Sprintf("/products/%d/edit", pid), editVals([]string{"1", "0"}))
	if code != http.StatusSeeOther {
		t.Fatalf("POST edit is_active=1: want 303, got %d", code)
	}
	if got := isActive(); got != 1 {
		t.Fatalf("POST edit is_active=1: want IsActive=1 (still active), got %d", got)
	}
}
