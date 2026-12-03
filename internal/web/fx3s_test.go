// Package web_test — FX3-S HTTP pins (review round 3).
//
// R3B-L1: the staff evidence-review list renders the declared
// transfer amount next to the order total.
// R3C-L1: the no-slides fallback hero carries phone-shop copy.
package web_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestFX3S_FallbackHeroPhoneCopy(t *testing.T) {
	e := newEnv(t, false)
	_ = storefrontSeed(t, e)
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("delete slides: %v", err)
	}
	if got := len(e.store.ListActiveHomeSlides()); got != 0 {
		t.Fatalf("slides after delete = %d, want 0", got)
	}
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "موبايلات وإكسسوارات أصلية من") {
		t.Fatalf("fallback hero lacks phone-shop H1: %q", truncate(body, 600))
	}
	if strings.Contains(body, "طلبات بيتك") {
		t.Fatalf("fallback hero still carries grocery-era copy: %q", truncate(body, 600))
	}
}

func TestFX3S_EvidenceListShowsDeclaredAmount(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	code, data := e.postJSON(admin, "/api/staff/orders", orderBody("عميل دليل FX3-S", "AWAITING_VERIFICATION"))
	if code != http.StatusCreated {
		t.Fatalf("setup evidence order: want 201, got %d %v", code, data)
	}
	order, _ := data["order"].(map[string]any)
	oid := int64(order["order_id"].(float64))
	// Declared transfer 4000c against the 9000c total (underpaid —
	// the list must show it so the reviewer can see it).
	if _, err := e.store.DB.Exec(`UPDATE OnlineOrders SET EvidenceAmount=? WHERE OrderID=?`, 4000, oid); err != nil {
		t.Fatalf("set EvidenceAmount: %v", err)
	}
	_, body := e.get(admin, "/orders?tab=evidence")
	if !strings.Contains(body, "المحوّل: 40.00 ج.م") {
		t.Fatalf("evidence list lacks declared amount: %q", truncate(body, 800))
	}
	if !strings.Contains(body, "90.00 ج.م") {
		t.Fatalf("evidence list lacks order total: %q", truncate(body, 800))
	}
}
