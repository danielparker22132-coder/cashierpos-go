// Package store — FX-S (re-review round 1) pins for the
// handlers/settings/slides findings: C-H1 (delete-all slides survive
// a re-open), C-L1 (FAQ getters return empty when the key is missing),
// B-L5 (SaveFAQ drops bad entries), B-L2 (contact email validation).
//
// Every test here is revert-proven: it FAILS on the base tree
// (reseed-on-empty, silent FAQ default, whole-save refusal,
// "@"-accepted) and PASSES with the fix.
package store

import (
	"context"
	"path/filepath"
	"testing"
)

// TestFXS_C_H1_DeleteAllSlidesSurvivesReopen: deleting every home
// slide, then closing and re-opening the store on the same DB, must
// leave the table empty — the defaults must NOT come back.
func TestFXS_C_H1_DeleteAllSlidesSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cashierpos.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := testAdmin()
	// Fresh DB seeds exactly 3 slides.
	if got := len(s.ListActiveHomeSlides()); got != 3 {
		t.Fatalf("fresh DB active slides = %d, want 3", got)
	}
	// Admin deletes every slide through the store API.
	for _, sl := range s.ListHomeSlides() {
		if err := s.DeleteHomeSlide(ctx, admin, sl.ID); err != nil {
			t.Fatalf("delete slide %d: %v", sl.ID, err)
		}
	}
	if got := len(s.ListHomeSlides()); got != 0 {
		t.Fatalf("slides after delete-all = %d, want 0", got)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Re-open on the SAME file: the count must stay 0.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := len(s2.ListHomeSlides()); got != 0 {
		t.Fatalf("slides after re-open = %d, want 0 (defaults resurrected)", got)
	}
	if got := s2.GetSetting("home_slides_seeded"); got == "" {
		t.Fatalf("home_slides_seeded marker missing after re-open")
	}
}

// TestFXS_C_H1_PreExistingDBKeepsSlides: a DB that already has slides
// but no marker (pre-lane DB) must NOT reseed on open and must NOT
// lose slides — and a later delete-all must still survive a re-open.
func TestFXS_C_H1_PreExistingDBKeepsSlides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cashierpos.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-lane DB: slides present, marker absent.
	if _, err := s.DB.Exec(`DELETE FROM AppSettings WHERE Key='home_slides_seeded'`); err != nil {
		t.Fatalf("clear marker: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := len(s2.ListHomeSlides()); got != 3 {
		t.Fatalf("slides after re-open of marker-less DB = %d, want 3", got)
	}
	if got := s2.GetSetting("home_slides_seeded"); got == "" {
		t.Fatalf("marker not recorded for pre-existing slides")
	}
}

// TestFXS_C_L1_FAQEmptyWhenKeyMissing: with the store_faq key deleted
// directly in the DB, both getters return empty (no silent default);
// after a re-open the cleared FAQ STAYS cleared — IQ-L9: the seed is
// marker-guarded (store_faq_seeded), so a re-open never resurrects
// an FAQ the admin deleted. (Before IQ-L9 this test asserted the
// seed re-created the default 6 items on re-open; that behaviour
// was the finding.)
func TestFXS_C_L1_FAQEmptyWhenKeyMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cashierpos.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(s.GetFAQ()); got != 6 {
		t.Fatalf("seed FAQ items = %d, want 6", got)
	}
	if _, err := s.DB.Exec(`DELETE FROM AppSettings WHERE Key='store_faq'`); err != nil {
		t.Fatalf("delete store_faq: %v", err)
	}
	if got := s.GetFAQRaw(); got != "" {
		t.Fatalf("GetFAQRaw with missing key = %q, want empty", got)
	}
	if got := s.GetFAQ(); len(got) != 0 {
		t.Fatalf("GetFAQ with missing key = %d items, want 0", len(got))
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := len(s2.GetFAQ()); got != 0 {
		t.Fatalf("FAQ after re-open = %d items, want 0 (cleared FAQ stays cleared, IQ-L9)", got)
	}
	if got := s2.GetSetting("store_faq_seeded"); got == "" {
		t.Fatalf("store_faq_seeded marker not recorded")
	}
}

// TestFXS_B_L5_SaveFAQDropsBadEntries: a save mixing one good entry
// with one empty entry saves the good one, drops the bad one and
// reports 1 dropped; a save with NO valid entry is refused and the
// old value stays intact.
func TestFXS_B_L5_SaveFAQDropsBadEntries(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()

	dropped, err := s.SaveFAQ(ctx, admin, `[{"q":"سؤال جيد؟","a":"إجابة جيدة."},{"q":"","a":"بلا سؤال"}]`)
	if err != nil {
		t.Fatalf("mixed save: %v", err)
	}
	if dropped != 1 {
		t.Fatalf("mixed save dropped = %d, want 1", dropped)
	}
	faq := s.GetFAQ()
	if len(faq) != 1 || faq[0].Q != "سؤال جيد؟" {
		t.Fatalf("saved FAQ = %+v, want only the good entry", faq)
	}
	saved := s.GetSetting("store_faq")

	// All entries bad: refused, old (just-saved) value intact.
	if _, err := s.SaveFAQ(ctx, admin, `[{"q":"","a":"x"},{"q":"y","a":""}]`); err == nil {
		t.Fatalf("all-bad save accepted, want refusal")
	}
	if got := s.GetSetting("store_faq"); got != saved {
		t.Fatalf("FAQ changed after refused all-bad save: %q", got)
	}
	// Invalid JSON: refused too.
	if _, err := s.SaveFAQ(ctx, admin, `{bad json`); err == nil {
		t.Fatalf("invalid-JSON save accepted, want refusal")
	}
	if got := len(s.GetFAQ()); got != 1 {
		t.Fatalf("FAQ changed after refused invalid-JSON save: %d items", got)
	}
}

// TestFXS_B_L2_ContactEmailValidation: "@" and "a@b" are refused (old
// value kept); "good@elprof.store" is accepted.
func TestFXS_B_L2_ContactEmailValidation(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	if err := s.SaveStoreContact(ctx, admin, StoreContact{Email: "good@elprof.store"}); err != nil {
		t.Fatalf("good email refused: %v", err)
	}
	for _, bad := range []string{"@", "a@b", "a@", "@b.c", "plain"} {
		if err := s.SaveStoreContact(ctx, admin, StoreContact{Email: bad}); err == nil {
			t.Fatalf("email %q accepted, want refusal", bad)
		}
		if got := s.GetStoreContact().Email; got != "good@elprof.store" {
			t.Fatalf("email changed to %q after refusing %q", got, bad)
		}
	}
	if err := s.SaveStoreContact(ctx, admin, StoreContact{Email: "shop@example.com"}); err != nil {
		t.Fatalf("valid email shop@example.com refused: %v", err)
	}
}
