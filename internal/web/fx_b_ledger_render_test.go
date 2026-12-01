// Package web_test — FX-B close-out lane (review-m1 fix2): render-level
// pin for #3. The vendor ledger page must show NO seconds anywhere in
// its rendered dates — the كشف الحساب moves table (timestamp moves)
// and the payments table (Now() PaymentDate) alike — while the
// formatted "hh:mm | yyyy-MM-dd" shape is present.
package web_test

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"
)

var (
	fxbSecondsRe   = regexp.MustCompile(`\d{2}:\d{2}:\d{2}`)
	fxbLedgerTimeRe = regexp.MustCompile(`\d{2}:\d{2} \| \d{4}-\d{2}-\d{2}`)
)

func TestFXB_LedgerPageRendersNoSeconds(t *testing.T) {
	e, admin, _, _ := fix25BEnv(t)
	vid := fix25BVendor(t, e, admin, "مورد ب-3")
	fix25BPurchase(t, e, admin, vid) // 10 × 10.00 Visa, paid 0 → balance 100.00
	code, body := e.postJSON(admin, fmt.Sprintf("/api/vendors/%d/pay", vid),
		map[string]any{"amount": "50.00", "method": "Visa"})
	if code != http.StatusOK || body["ok"] != true {
		t.Fatalf("pay vendor: want 200 ok, got %d %v", code, body)
	}
	code, html := e.get(admin, fmt.Sprintf("/vendors/%d/ledger", vid))
	if code != http.StatusOK {
		t.Fatalf("GET ledger: want 200, got %d", code)
	}
	if m := fxbSecondsRe.FindString(html); m != "" {
		t.Fatalf("ledger page still renders seconds %q", m)
	}
	if !fxbLedgerTimeRe.MatchString(html) {
		t.Fatalf("ledger page shows no \"hh:mm | yyyy-MM-dd\" date at all")
	}
}
