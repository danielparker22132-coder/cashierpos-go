// Package web_test — R4-C (seams/integration re-review, fix round 4) pins.
//
// R4C-1: the served home page carries no installment wording in either
// language — including the English words "installment"/"monthly", which
// appear in a Go-template comment (store_home.html, the Lane S1 note)
// and must never leak into served output. The pre-existing S1 pin
// checks the Arabic words only.
// R4C-2: the fallback H1 ELEMENT (not just the hero section) contains
// none of the three seeded slide titles — the exact H1-collision
// regression the fix-3 coordinator fix addressed. The FXS pin scopes
// its deleted-title check to the hero section and exempts the third
// title (it legitimately appears in the fallback tagline and info
// cards); this pin scopes to the <h1> itself, where no seeded title
// may appear at all.
// R4C-3: store.GetFAQ and the render path (parseStoreFAQ) agree on the
// SAME stored value: a padded entry set directly in the DB (bypassing
// SaveFAQ's canonicalisation) renders trimmed on the home page and
// reads back trimmed from GetFAQ, and empty-after-trim entries are
// dropped on both sides.
package web_test

import (
	"strings"
	"testing"
)

func TestR4C_ServedHomeHasNoInstallmentWords(t *testing.T) {
	e := newEnv(t, false)
	_ = storefrontSeed(t, e)
	anon := newClient(t, true)
	bad := []string{"قسط", "تقسيط", "monthly", "installment"}
	_, body := e.get(anon, "/")
	for _, w := range bad {
		if strings.Contains(body, w) {
			t.Fatalf("seeded home contains %q", w)
		}
	}
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("delete slides: %v", err)
	}
	_, body = e.get(anon, "/")
	for _, w := range bad {
		if strings.Contains(body, w) {
			t.Fatalf("fallback home contains %q", w)
		}
	}
	if !strings.Contains(body, "موبايلات وإكسسوارات أصلية من") {
		t.Fatalf("fallback home lacks phone-shop H1")
	}
}

func TestR4C_FallbackH1ElementHasNoSeededTitle(t *testing.T) {
	e, path := fxSFileEnv(t)
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("delete slides: %v", err)
	}
	e = fxSReopen(t, e, path)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	heroAt := strings.Index(body, `id="hero-slider"`)
	if heroAt < 0 {
		t.Fatalf("home lacks hero section after re-open")
	}
	h1At := strings.Index(body[heroAt:], "<h1>")
	h1End := strings.Index(body[heroAt+h1At:], "</h1>")
	if h1At < 0 || h1End < 0 {
		t.Fatalf("hero lacks an h1 after re-open")
	}
	h1 := body[heroAt+h1At : heroAt+h1At+h1End]
	for _, title := range []string{"أحدث الموبايلات", "سماعات أصلية", "توصيل مجاني في نجع حمادي"} {
		if strings.Contains(h1, title) {
			t.Fatalf("fallback H1 %q contains seeded slide title %q", h1, title)
		}
	}
	if !strings.Contains(h1, "موبايلات وإكسسوارات أصلية من") {
		t.Fatalf("fallback H1 = %q, want the phone-shop copy", h1)
	}
}

func TestR4C_GetFAQAndParseStoreFAQAgree(t *testing.T) {
	e := newEnv(t, false)
	raw := `[{"q":"  سؤال مبطّن؟  ","a":"  إجابة مبطّنة.  "},{"q":"   ","a":"بلا سؤال"},{"q":"سؤال بلا إجابة","a":"   "},{"q":"سؤال ثانٍ","a":"إجابة ثانية"}]`
	if _, err := e.store.DB.Exec(`UPDATE AppSettings SET Value=? WHERE Key='store_faq'`, raw); err != nil {
		t.Fatalf("set padded faq: %v", err)
	}
	got := e.store.GetFAQ()
	if len(got) != 2 {
		t.Fatalf("GetFAQ returned %d items, want 2 (whitespace-only Q/A dropped)", len(got))
	}
	if got[0].Q != "سؤال مبطّن؟" || got[0].A != "إجابة مبطّنة." {
		t.Fatalf("GetFAQ item 0 = %+v, want trimmed Q/A", got[0])
	}
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "<summary>سؤال مبطّن؟</summary>") {
		t.Fatalf("home FAQ lacks trimmed question: %q", truncate(body, 600))
	}
	if !strings.Contains(body, "<p>إجابة مبطّنة.</p>") {
		t.Fatalf("home FAQ lacks trimmed answer")
	}
	if strings.Contains(body, "  سؤال مبطّن؟  ") || strings.Contains(body, "سؤال بلا إجابة") {
		t.Fatalf("home FAQ renders padded or empty-after-trim entry")
	}
}
