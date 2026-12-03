// Package web_test — FX7-S pin (review round 7).
//
// R7-L2: on checkout, if AttachPaymentEvidence failed AFTER the
// receipt file was stored, the just-stored file was never removed —
// an orphan on disk (the upload endpoint removes it in the same
// situation). Fault injection: a trigger that aborts every UPDATE
// on OnlineOrders makes the checkout's Attach fail deterministically
// while the order INSERT and the file store still succeed.
package web_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

func TestR7L2_CheckoutAttachFailureRemovesOrphan(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	tea := strconv.FormatInt(ids["tea"], 10)

	dir := t.TempDir()
	evDir := filepath.Join(dir, "evidence")
	oldOverride := store.StoreEvidenceDir
	store.StoreEvidenceDir = evDir
	defer func() { store.StoreEvidenceDir = oldOverride }()

	// Fault injection: fail every UPDATE on OnlineOrders. The
	// checkout's order INSERT still succeeds and the receipt file is
	// still stored, so only the Attach UPDATE fails.
	if _, err := e.store.DB.Exec(`CREATE TRIGGER r7l2_fail_update BEFORE UPDATE ON OnlineOrders BEGIN SELECT RAISE(ABORT, 'r7l2-injected'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	defer func() { _, _ = e.store.DB.Exec(`DROP TRIGGER IF EXISTS r7l2_fail_update`) }()

	st, loc := laneBCheckoutMultipart(t, e, map[string]string{
		"name": "أحمد", "phone": "01012345678", "address": "شارع", "zone": "نجع حمادي",
		"payment_method": "InstaPay", "transfer_amount": "16.00", "reference_number": "REF1",
		"item_id": tea, "item_qty": "2",
	}, "receipt", "receipt.pdf", []byte("%PDF-1.4 fake receipt"))
	if st != http.StatusSeeOther {
		t.Fatalf("checkout with injected Attach failure: want 303, got %d (Location %q)", st, loc)
	}
	if !strings.Contains(loc, "evidence_missing=1") {
		t.Fatalf("Location %q lacks evidence_missing=1", loc)
	}
	oid := storefrontOrderID(t, loc)
	_, payStatus, evidenceRef, _ := laneBOrderRow(t, e, oid)
	if payStatus != store.PayPending || evidenceRef != "" {
		t.Fatalf("evidence-missing order: pay=%s ref=%q, want PENDING + empty", payStatus, evidenceRef)
	}
	entries, err := os.ReadDir(evDir)
	if err != nil {
		t.Fatalf("read evidence dir: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, en := range entries {
			names = append(names, en.Name())
		}
		t.Fatalf("orphaned receipt files after failed attach: %v", names)
	}
}
