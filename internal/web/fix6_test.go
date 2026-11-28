// Package web_test — FIX-6 tests (Review-6, 0H / 0M / 4L).
//
// R6-L1: the two missed "new" CTAs render as btn-primary.
// R6-L2: no trailing period in any confirm()/alert() dialog string.
// R6-L4: the HTML resolve-evidence refusal on a CANCELLED order
// answers 400 like the API path, and the order stays unresolved.
// (R6-L3 is JS-only; its parsers are verified by node against the
// extracted functions — see ~/workspace/go-cashierpos-fix6/REPORT.md.)
package web_test

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestFix6_HTMLResolveCanceledOrderReturns400(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	mgr := e.managerClient()

	// Intake an evidence-awaiting order, then cancel it.
	code, data := e.postJSON(admin, "/api/staff/orders", orderBody("عميل دليل ملغى", "AWAITING_VERIFICATION"))
	if code != http.StatusCreated {
		t.Fatalf("intake evidence order: want 201, got %d %v", code, data)
	}
	order, _ := data["order"].(map[string]any)
	oid := itoa(int64(order["order_id"].(float64)))
	if code, data := e.postJSON(admin, "/api/staff/orders/"+oid+"/status", map[string]any{"status": "CANCELED"}); code != http.StatusOK {
		t.Fatalf("cancel: want 200, got %d %v", code, data)
	}

	// The HTML resolve form must refuse with 400 (FIX-6 R6-L4), not 200.
	if code, body := e.postForm(mgr, "/orders/"+oid+"/resolve-evidence", nil); code != http.StatusBadRequest {
		t.Fatalf("HTML resolve on cancelled order: want 400, got %d body=%q", code, truncate(body, 300))
	} else if !strings.Contains(body, "لا يمكن مراجعة دليل دفع طلب ملغى") {
		t.Fatalf("HTML resolve 400 body lacks the refusal message: %q", truncate(body, 300))
	}

	// The order stays unresolved in the DB: still CANCELED and still
	// awaiting payment review.
	if code, data := e.getJSON(admin, "/api/staff/orders/"+oid); code != http.StatusOK {
		t.Fatalf("GET order after refused resolve: want 200, got %d %v", code, data)
	} else if o, _ := data["order"].(map[string]any); o["status"] != "CANCELED" || o["payment_status"] != "AWAITING_VERIFICATION" {
		t.Fatalf("order after refused HTML resolve: want CANCELED/AWAITING_VERIFICATION, got %v", o)
	}
}

func TestFix6_NewCTAsArePrimaryButtons(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	if code, body := e.get(admin, "/users"); code != http.StatusOK {
		t.Fatalf("GET /users: want 200, got %d", code)
	} else if !strings.Contains(body, `<a class="btn btn-primary" href="/users/new">`) ||
		!strings.Contains(body, "مستخدم جديد</a>") ||
		strings.Contains(body, `+ مستخدم جديد`) ||
		!strings.Contains(body, `<path d="M12 5v14"/>`) {
		t.Fatalf("GET /users: '+ مستخدم جديد' is not a btn-primary button with the icon-plus glyph")
	}
	if code, body := e.get(admin, "/notifications/manage"); code != http.StatusOK {
		t.Fatalf("GET /notifications/manage: want 200, got %d", code)
	} else if !strings.Contains(body, `<a class="btn btn-primary" href="/notifications/new">`) ||
		!strings.Contains(body, "إنشاء تنبيه</a>") ||
		strings.Contains(body, `+ إنشاء تنبيه`) ||
		!strings.Contains(body, `<path d="M12 5v14"/>`) {
		t.Fatalf("GET /notifications/manage: '+ إنشاء تنبيه' is not a btn-primary button with the icon-plus glyph")
	}
}

// TestFix6_DialogStringsHaveNoTrailingPeriod guards R6-L2, reworked
// for the shared styled confirm (D3, unslop round 2): the one
// <dialog> in layout.html asks through data-confirm="…" strings — so
// the scan now asserts zero native literal-string calls remain AND
// that every data-confirm string still ends without a period. Dialog
// strings are visible UI text, not exempt paragraphs. The single
// native call left in the tree is the <dialog>-unsupported fallback
// in layout.html, window.confirm(text) with a variable argument —
// the regex below only matches literal-string calls, so the fallback
// (modern browsers never take it) is out of this scan by design.
func TestFix6_DialogStringsHaveNoTrailingPeriod(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "templates")
	nativeRe := regexp.MustCompile(`(?:confirm|alert)\('([^']*)'\)`)
	attrRe := regexp.MustCompile(`data-confirm="([^"]*)"`)
	var checked int
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range nativeRe.FindAllStringSubmatch(string(b), -1) {
			t.Errorf("%s: native dialog call remains: %q", path, m[0])
		}
		for _, m := range attrRe.FindAllStringSubmatch(string(b), -1) {
			checked++
			if strings.HasSuffix(strings.TrimSpace(m[1]), ".") {
				t.Errorf("%s: dialog string ends with a period: %q", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
	// The guard fails only when ZERO data-confirm strings are found:
	// the count is deliberately NOT pinned to a number (the round-2
	// commit message said "expects 14", but no test asserts 14 —
	// deleting one data-confirm would still pass; that is a known
	// limitation of this guard, not a count assertion).
	if checked == 0 {
		t.Fatal("no data-confirm strings found — scan is vacuous")
	}
	t.Logf("checked %d dialog strings", checked)
}
