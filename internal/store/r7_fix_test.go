// Package store — FX7-S pins (review round 7).
//
// R7-M1: the R6B-L1 cleanup deleted whatever path was stored in
// EvidenceRef, and staff intake accepted an arbitrary evidence_ref —
// a planted absolute path was deleted by an ordinary guest
// re-upload. Desired: the delete is confined to EvidenceDir(), and
// intake refuses absolute / ".." refs. R7-L1: two concurrent
// corrected re-uploads of the same order could orphan the loser's
// receipt — the read + UPDATE + delete sequence must be serialised
// per order.
package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cashierpos-go/internal/money"
)

func TestR7M1_EvidenceRefInsideDir(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "evidence")
	inside := filepath.Join(dir, "1_ab12.jpg")
	outside := filepath.Join(base, "other", "x.jpg")
	if !evidenceRefInsideDir(dir, inside) {
		t.Fatalf("inside ref %q judged outside dir %q", inside, dir)
	}
	if evidenceRefInsideDir(dir, outside) {
		t.Fatalf("outside ref %q judged inside dir %q", outside, dir)
	}
	if evidenceRefInsideDir(dir, dir) {
		t.Fatalf("the dir itself %q judged inside", dir)
	}
	if evidenceRefInsideDir(dir, filepath.Join(dir, "..", "escape.jpg")) {
		t.Fatalf(".. escape judged inside dir %q", dir)
	}
	if evidenceRefInsideDir(dir, "/etc/passwd") {
		t.Fatalf("absolute outside ref judged inside dir %q", dir)
	}
}

func TestR7M1_AttachDeletesOnlyInsideEvidenceDir(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)

	// Isolated evidence dir for this test (the default temp dir is
	// shared with other tests in the package).
	evDir := t.TempDir()
	oldOverride := StoreEvidenceDir
	StoreEvidenceDir = evDir
	defer func() { StoreEvidenceDir = oldOverride }()

	in := storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "InstaPay"
	in.TransferAmount = 4000
	in.ReferenceNumber = "REF-R7M1-1"
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("create e-payment order: %v", err)
	}
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatalf("mkdir evidence dir: %v", err)
	}
	writeReceipt := func(name string) string {
		t.Helper()
		p := filepath.Join(evDir, name)
		if err := os.WriteFile(p, []byte("receipt"), 0o644); err != nil {
			t.Fatalf("write receipt %s: %v", name, err)
		}
		return p
	}

	// First upload: legitimate file, order AWAITING_VERIFICATION.
	firstPath := writeReceipt("1_first.jpg")
	if _, err := s.AttachPaymentEvidence(ctx, o.ID, o.GuestToken, "", firstPath, 4000, "REF-R7M1-1"); err != nil {
		t.Fatalf("first attach: %v", err)
	}

	// Plant a foreign ref the way the R7 lanes did — a pre-existing
	// row holding an absolute path outside the evidence dir (direct
	// SQL, simulating a legacy / pre-fix row that intake validation
	// can no longer create).
	sentinelDir := t.TempDir()
	sentinel := filepath.Join(sentinelDir, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("SENTINEL"), 0o644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	if _, err := s.DB.Exec(`UPDATE OnlineOrders SET EvidenceRef=? WHERE OrderID=?`, sentinel, o.ID); err != nil {
		t.Fatalf("plant sentinel ref: %v", err)
	}

	// Corrected re-upload: must succeed, record the new ref — and
	// must NOT delete the planted sentinel.
	newPath := writeReceipt("1_new.jpg")
	attached, err := s.AttachPaymentEvidence(ctx, o.ID, o.GuestToken, "", newPath, 4200, "REF-R7M1-2")
	if err != nil {
		t.Fatalf("corrected re-upload: %v", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("planted sentinel %q was deleted by the re-upload: %v", sentinel, err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new receipt missing from disk: %v", err)
	}
	if attached.EvidenceRef != newPath {
		t.Fatalf("EvidenceRef = %q, want the new file %q", attached.EvidenceRef, newPath)
	}
	if attached.PaymentStatus != PayAwaitingVerification || attached.EvidenceAmount != 4200 || attached.EvidenceReference != "REF-R7M1-2" {
		t.Fatalf("order after corrected re-upload = %+v, want AWAITING_VERIFICATION / 4200 / REF-R7M1-2", attached)
	}
}

func TestR7M1_IntakeRejectsAbsoluteAndDotDotRef(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	admin := b1Admin(t, s)

	bad := []string{
		"/tmp/r7m1-abs.jpg",
		"../../r7m1-esc.jpg",
		"PrivateUploads/../../r7m1-esc.jpg",
		"/home/hatch/sentinel.txt",
	}
	for _, ref := range bad {
		in := onlineOrderInput()
		in.EvidenceRef = ref
		if _, err := s.CreateOnlineOrder(ctx, admin, in); err == nil {
			t.Fatalf("staff intake accepted evidence_ref %q, want refusal", ref)
		} else if !strings.Contains(err.Error(), "مرجع الإيصال") {
			t.Fatalf("staff intake evidence_ref %q: err=%v, want the evidence-ref refusal", ref, err)
		}
	}
	good := []string{
		"",
		"pay-proof-007.jpg",
		"PrivateUploads/store_evidence/1_ab12.jpg",
	}
	for _, ref := range good {
		in := onlineOrderInput()
		in.EvidenceRef = ref
		if _, err := s.CreateOnlineOrder(ctx, admin, in); err != nil {
			t.Fatalf("staff intake refused evidence_ref %q: %v", ref, err)
		}
	}

	// Same rule on the public order entry point.
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	pub := storefrontOrderInput(pid, 2000)
	pub.PaymentMethod = "InstaPay"
	pub.TransferAmount = 4000
	pub.ReferenceNumber = "REF-R7M1-3"
	pub.EvidenceRef = "/tmp/r7m1-pub-abs.jpg"
	if _, err := s.CreatePublicOnlineOrder(ctx, pub); err == nil {
		t.Fatalf("public order accepted absolute evidence_ref, want refusal")
	}
	pub.EvidenceRef = "PrivateUploads/store_evidence/1_ab12.jpg"
	if _, err := s.CreatePublicOnlineOrder(ctx, pub); err != nil {
		t.Fatalf("public order refused relative evidence_ref: %v", err)
	}
}

func TestR7L1_ConcurrentReuploadsLeaveNoOrphans(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)

	evDir := t.TempDir()
	oldOverride := StoreEvidenceDir
	StoreEvidenceDir = evDir
	defer func() { StoreEvidenceDir = oldOverride }()
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatalf("mkdir evidence dir: %v", err)
	}

	in := storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "InstaPay"
	in.TransferAmount = 4000
	in.ReferenceNumber = "REF-R7L1-0"
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("create e-payment order: %v", err)
	}

	const n = 8
	paths := make([]string, n)
	for i := range paths {
		paths[i] = filepath.Join(evDir, "1_c"+string(rune('a'+i))+".jpg")
		if err := os.WriteFile(paths[i], []byte("receipt"), 0o644); err != nil {
			t.Fatalf("write receipt %d: %v", i, err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range paths {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.AttachPaymentEvidence(ctx, o.ID, o.GuestToken, "", paths[i], money.Cents(4000+i), "REF-R7L1-"+string(rune('1'+i)))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent re-upload %d: %v", i, err)
		}
	}
	// Exactly one file may remain, and it must be the DB-referenced one.
	entries, err := os.ReadDir(evDir)
	if err != nil {
		t.Fatalf("read evidence dir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, en := range entries {
			names = append(names, en.Name())
		}
		t.Fatalf("evidence dir holds %d files %v, want exactly 1 (the DB ref)", len(entries), names)
	}
	admin := b1Admin(t, s)
	got, err := s.GetOnlineOrder(ctx, admin, o.ID)
	if err != nil {
		t.Fatalf("get order: %v", err)
	}
	if got.EvidenceRef != filepath.Join(evDir, entries[0].Name()) {
		t.Fatalf("DB EvidenceRef = %q, disk holds %q", got.EvidenceRef, entries[0].Name())
	}
	if got.PaymentStatus != PayAwaitingVerification {
		t.Fatalf("PaymentStatus = %s, want AWAITING_VERIFICATION", got.PaymentStatus)
	}
}
