// Package store — FX6-S pin (review round 6, money/domain lane).
//
// R6B-L1: a successful corrected evidence re-upload left the superseded
// receipt file on disk — AttachPaymentEvidence overwrote EvidenceRef
// with no deletion of the old file, while the upload handler only
// removed the orphaned NEW file on refusal. Desired: on a successful
// re-upload the previous evidence file is deleted (best-effort, after
// the DB update commits), so only the DB-referenced file remains.
// A failed delete must never fail the upload or corrupt the order.
// First upload (no previous file) is a no-op.
package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestR6B_CorrectedReuploadDeletesSupersededReceipt(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)

	in := storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "InstaPay"
	in.TransferAmount = 4000
	in.ReferenceNumber = "REF-R6B-1"
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("create e-payment order: %v", err)
	}

	dir := s.EvidenceDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir evidence dir: %v", err)
	}
	writeReceipt := func(name string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("receipt"), 0o644); err != nil {
			t.Fatalf("write receipt %s: %v", name, err)
		}
		return p
	}

	// First upload: no previous file — must succeed and keep the file.
	oldPath := writeReceipt("1_old.jpg")
	if _, err := s.AttachPaymentEvidence(ctx, o.ID, o.GuestToken, "", oldPath, 4000, "REF-R6B-1"); err != nil {
		t.Fatalf("first attach: %v", err)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatalf("first-upload receipt missing from disk: %v", err)
	}

	// Corrected re-upload while AWAITING_VERIFICATION.
	newPath := writeReceipt("1_new.jpg")
	attached, err := s.AttachPaymentEvidence(ctx, o.ID, o.GuestToken, "", newPath, 4200, "REF-R6B-2")
	if err != nil {
		t.Fatalf("corrected re-upload: %v", err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("superseded receipt still on disk: %s (err=%v)", oldPath, err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new receipt missing from disk: %v", err)
	}
	if attached.EvidenceRef != newPath {
		t.Fatalf("EvidenceRef = %q, want the new file %q", attached.EvidenceRef, newPath)
	}
	if attached.PaymentStatus != PayAwaitingVerification || attached.EvidenceAmount != 4200 || attached.EvidenceReference != "REF-R6B-2" {
		t.Fatalf("order after corrected re-upload = %+v, want AWAITING_VERIFICATION / 4200 / REF-R6B-2", attached)
	}

	// DB agrees with the returned order: only the new file is referenced.
	admin := b1Admin(t, s)
	got, err := s.GetOnlineOrder(ctx, admin, o.ID)
	if err != nil {
		t.Fatalf("get order: %v", err)
	}
	if got.EvidenceRef != newPath || got.PaymentStatus != PayAwaitingVerification || got.EvidenceAmount != 4200 || got.EvidenceReference != "REF-R6B-2" {
		t.Fatalf("DB order after corrected re-upload = %+v, want ref %q / AWAITING_VERIFICATION / 4200 / REF-R6B-2", got, newPath)
	}
}
