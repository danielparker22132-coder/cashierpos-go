// Package web_test — R5-C (seams/integration re-review, fix round 5) pins.
//
// R5C-L1 (PROOF-OF-FINDING — FAILS on fix4 code by design): the API
// order representation (orderJSON, handlers_orders.go) serializes
// evidence_ref but drops EvidenceAmount and EvidenceReference, while
// the server-rendered evidence list (orders_list.html:25, pinned by
// TestFX3S_EvidenceListShowsDeclaredAmount) shows the declared amount.
// No browser consumer reads the /all or single-order JSON today (the
// only JS fetches are pending-count / pending-evidence in
// layout.html:203-204), so the user-visible impact is nil — hence Low.
// Carry this pin into fix5: the code fix (add the two fields to
// orderJSON) makes it pass; if the L is ruled won't-fix, delete it.
package web_test

import (
	"testing"
)

func TestR5C_OrderJSONCarriesDeclaredEvidenceAmount(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	code, data := e.postJSON(admin, "/api/staff/orders", orderBody("عميل دليل R5-C", "AWAITING_VERIFICATION"))
	if code != 201 {
		t.Fatalf("setup evidence order: want 201, got %d %v", code, data)
	}
	order, _ := data["order"].(map[string]any)
	oid := int64(order["order_id"].(float64))
	if _, err := e.store.DB.Exec(`UPDATE OnlineOrders SET EvidenceAmount=?, EvidenceReference=? WHERE OrderID=?`, 10000, "REF123", oid); err != nil {
		t.Fatalf("set declared evidence: %v", err)
	}
	code, got := e.getJSON(admin, "/api/staff/orders/"+itoa(oid))
	if code != 200 {
		t.Fatalf("GET order: want 200, got %d %v", code, got)
	}
	o, _ := got["order"].(map[string]any)
	if o == nil {
		t.Fatalf("GET order: no order object in %v", got)
	}
	if o["evidence_amount"] != float64(10000) {
		t.Fatalf("order JSON evidence_amount = %v, want 10000 (field dropped by orderJSON)", o["evidence_amount"])
	}
	if o["evidence_reference"] != "REF123" {
		t.Fatalf("order JSON evidence_reference = %v, want REF123 (field dropped by orderJSON)", o["evidence_reference"])
	}
}
