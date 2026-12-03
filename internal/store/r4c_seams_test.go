// Package store_test — R4-C (seams/integration re-review, fix round 4) pin.
//
// R4C-3 (store side): GetFAQ trims Q/A exactly like the render path
// (web parseStoreFAQ) — the two parsers of the same store_faq setting
// must agree. A padded entry set directly in the DB reads back
// trimmed, and entries that are empty after trimming are dropped.
// No existing store test pins GetFAQ trimming (fx_s_r1_test.go pins
// only counts); the web side of the agreement is pinned by
// TestR4C_GetFAQAndParseStoreFAQAgree.
package store_test

import (
	"testing"

	"cashierpos-go/internal/store"
)

func TestR4C_GetFAQTrimsLikeRender(t *testing.T) {
	s, err := store.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	raw := `[{"q":"  سؤال مبطّن؟  ","a":"  إجابة مبطّنة.  "},{"q":"   ","a":"بلا سؤال"},{"q":"سؤال بلا إجابة","a":"   "},{"q":"سؤال ثانٍ","a":"إجابة ثانية"}]`
	if _, err := s.DB.Exec(`UPDATE AppSettings SET Value=? WHERE Key='store_faq'`, raw); err != nil {
		t.Fatalf("set padded faq: %v", err)
	}
	got := s.GetFAQ()
	if len(got) != 2 {
		t.Fatalf("GetFAQ returned %d items, want 2 (whitespace-only Q/A dropped)", len(got))
	}
	if got[0].Q != "سؤال مبطّن؟" || got[0].A != "إجابة مبطّنة." {
		t.Fatalf("GetFAQ item 0 = %+v, want trimmed Q/A", got[0])
	}
	if got[1].Q != "سؤال ثانٍ" || got[1].A != "إجابة ثانية" {
		t.Fatalf("GetFAQ item 1 = %+v, want trimmed Q/A", got[1])
	}
}
