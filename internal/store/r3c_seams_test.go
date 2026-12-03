// Package store_test — R3-C (seams/integration re-review, fix round 2):
// pin that a database which already carries store settings keeps them
// across a re-open — the seed's INSERT OR IGNORE must never clobber a
// pre-lane store_phone / store_hotline, and a custom store_faq must
// survive a re-open (seedFAQTx only fills a missing key). Live-verified
// 2026-12-02 against the fix2 tree (pre-lane DB: phone 01012345678,
// hotline 01234567890, custom FAQ all intact after open).
package store_test

import (
	"path/filepath"
	"testing"

	"cashierpos-go/internal/store"
)

func TestR3C_PreLaneDBKeepsContactAndFAQ(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cashierpos.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-lane DB: real contact values + a custom FAQ.
	if _, err := s.DB.Exec(`UPDATE AppSettings SET Value='01012345678' WHERE Key='store_phone'`); err != nil {
		t.Fatalf("set phone: %v", err)
	}
	if _, err := s.DB.Exec(`UPDATE AppSettings SET Value='01234567890' WHERE Key='store_hotline'`); err != nil {
		t.Fatalf("set hotline: %v", err)
	}
	customFAQ := `[{"q":"سؤال قديم؟","a":"إجابة قديمة."}]`
	if _, err := s.DB.Exec(`UPDATE AppSettings SET Value=? WHERE Key='store_faq'`, customFAQ); err != nil {
		t.Fatalf("set faq: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := s2.GetSetting("store_phone"); got != "01012345678" {
		t.Fatalf("store_phone after re-open = %q, want 01012345678 (seed clobbered it)", got)
	}
	if got := s2.GetSetting("store_hotline"); got != "01234567890" {
		t.Fatalf("store_hotline after re-open = %q, want 01234567890 (seed clobbered it)", got)
	}
	if got := s2.GetSetting("store_faq"); got != customFAQ {
		t.Fatalf("store_faq after re-open = %.60q, want the custom FAQ untouched", got)
	}
	// Fresh-DB side of the same contract: contact keys seed EMPTY.
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	s3, err := store.Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	for _, k := range []string{"store_hotline", "store_email", "store_whatsapp"} {
		if got := s3.GetSetting(k); got != "" {
			t.Fatalf("fresh DB %s = %q, want empty (never invent a contact value)", k, got)
		}
	}
}
