// Package web_test — FX-S (re-review round 1) pins for the
// handlers/settings/slides findings: B-M1 (offer view hides hero +
// trust bar), B-M2 (offers banner respects maxPrice), B-M4 + B-L1
// (whatsappLink normalization + phone-shape gate), B-L2 (contact
// email via the settings form), C-H1 (delete-all slides survive a
// re-open, live), C-L1 (missing store_faq: editor and home agree,
// then the seed re-creates it on restart), B-L5 (SaveFAQ drops bad
// entries via the settings form).
//
// Every test here is revert-proven: it FAILS on the base tree and
// PASSES with the fix.
package web_test

import (
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
	"cashierpos-go/internal/web"
)

// fxSFileEnv builds a fresh server on a REAL file DB (so the test can
// close and re-open the store on the same file) and returns the env
// plus the DB path.
func fxSFileEnv(t *testing.T) (*e2eEnv, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cashierpos.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open file store: %v", err)
	}
	srv, err := web.New(st)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	e := &e2eEnv{t: t, srv: ts, store: st, base: ts.URL, userID: map[string]int64{}}
	t.Cleanup(func() { ts.Close(); _ = st.Close() })
	return e, path
}

// fxSReopen closes the env's server + store and re-opens both on the
// same DB file (a restart), returning the new env.
func fxSReopen(t *testing.T, e *e2eEnv, path string) *e2eEnv {
	t.Helper()
	e.srv.Close()
	if err := e.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("re-open store: %v", err)
	}
	srv, err := web.New(st)
	if err != nil {
		t.Fatalf("web.New after re-open: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	ne := &e2eEnv{t: t, srv: ts, store: st, base: ts.URL, userID: map[string]int64{}}
	t.Cleanup(func() { ts.Close(); _ = st.Close() })
	return ne
}

// TestFXS_B_M1_OfferViewHidesHeroAndTrustBar: /?offer=1 renders no
// intro hero, no trust bar and no info grid, while the offer product
// is still shown; the default home is unchanged.
func TestFXS_B_M1_OfferViewHidesHeroAndTrustBar(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم S1 10%", "product_pct", "10", ids["iphone"])
	anon := newClient(t, true)

	_, body := e.get(anon, "/?offer=1")
	if !strings.Contains(body, "S1 iPhone 15 Pro") || strings.Contains(body, "S1 Samsung A55") {
		t.Fatalf("offer=1 grid wrong: %q", truncate(body, 500))
	}
	for _, marker := range []string{`id="hero-slider"`, "store-trustbar", "store-info-grid", "الأكثر مبيعاً", "وصل حديثاً"} {
		if strings.Contains(body, marker) {
			t.Fatalf("offer view renders %q", marker)
		}
	}

	// Default home unchanged: hero + trust bar still render.
	_, body = e.get(anon, "/")
	for _, marker := range []string{`id="hero-slider"`, "store-trustbar", "store-info-grid"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("default home lacks %q", marker)
		}
	}
}

// TestFXS_B_M2_OffersBannerRespectsMaxPrice: with a live 10% offer on
// the iPhone (display 58,500 EGP — a non-zero price, so the filter
// genuinely hides it), /?maxPrice=10 shows no offers banner and no
// product cards, while the unfiltered home shows the banner.
func TestFXS_B_M2_OffersBannerRespectsMaxPrice(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم S1 10%", "product_pct", "10", ids["iphone"])
	anon := newClient(t, true)

	_, body := e.get(anon, "/")
	if !strings.Contains(body, "خصومات نهاية العام") {
		t.Fatalf("unfiltered home lacks offers banner")
	}
	_, body = e.get(anon, "/?maxPrice=10")
	if strings.Contains(body, "خصومات نهاية العام") || strings.Contains(body, "شوف العروض") {
		t.Fatalf("maxPrice=10 still renders the offers banner")
	}
	for _, name := range []string{"S1 iPhone 15 Pro", "S1 Samsung A55", "S1 AirPods Pro"} {
		if strings.Contains(body, name) {
			t.Fatalf("maxPrice=10 still renders product %q", name)
		}
	}
}

// TestFXS_B_M4_B_L1_WhatsAppLink: the footer wa.me link is built from
// the store_whatsapp setting — bare local numbers are normalized to
// international form, digit-garbage and non-phones yield no link, a
// full wa.me URL passes through unchanged, empty yields no link.
func TestFXS_B_M4_B_L1_WhatsAppLink(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	set := func(v string) {
		t.Helper()
		if err := e.store.SetSetting("store_whatsapp", v); err != nil {
			t.Fatalf("set store_whatsapp %q: %v", v, err)
		}
	}
	cases := []struct {
		in       string
		wantLink string // "" = no wa.me link at all
	}{
		{"01001234567", "https://wa.me/201001234567"},
		{"00201001234567", "https://wa.me/201001234567"},
		{"201001234567", "https://wa.me/201001234567"},
		{"+201001234567", "https://wa.me/201001234567"},
		{"0100 123 4567", "https://wa.me/201001234567"},
		{"https://wa.me/201001234567", "https://wa.me/201001234567"},
		{"call me 123456789", ""},
		{"not-a-phone", ""},
		{"", ""},
	}
	for _, c := range cases {
		set(c.in)
		_, body := e.get(anon, "/")
		if c.wantLink == "" {
			if strings.Contains(body, "wa.me") {
				t.Fatalf("whatsapp %q: want no wa.me link, body has one: %q", c.in, truncate(body, 300))
			}
			continue
		}
		if !strings.Contains(body, c.wantLink) {
			t.Fatalf("whatsapp %q: want link %q, body=%q", c.in, c.wantLink, truncate(body, 300))
		}
		if c.in == "01001234567" && strings.Contains(body, "wa.me/01001234567") {
			t.Fatalf("whatsapp %q: unroutable wa.me/01001234567 still rendered", c.in)
		}
	}
}

// TestFXS_B_L2_ContactEmailViaSettings: the settings contact form
// refuses "@" and "a@b" (old value kept) and accepts
// "good@elprof.store".
func TestFXS_B_L2_ContactEmailViaSettings(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()

	code, body := e.postForm(admin, "/settings/contact", url.Values{
		"store_email": {"good@elprof.store"},
	})
	if code != 200 || !strings.Contains(body, "تم حفظ بيانات التواصل") {
		t.Fatalf("good email save: code %d body=%q", code, truncate(body, 300))
	}
	for _, bad := range []string{"@", "a@b"} {
		code, body = e.postForm(admin, "/settings/contact", url.Values{
			"store_email": {bad},
		})
		if !strings.Contains(body, "البريد الإلكتروني غير صحيح") {
			t.Fatalf("email %q: want refusal, got code %d body=%q", bad, code, truncate(body, 300))
		}
		if got := e.store.GetStoreContact().Email; got != "good@elprof.store" {
			t.Fatalf("email changed to %q after refusing %q", got, bad)
		}
	}
}

// TestFXS_C_H1_DeleteAllSlidesSurvivesReopenLive: admin deletes all
// slides, the store is closed and re-opened on the same DB, and the
// home still falls back to the intro hero with 0 slides.
func TestFXS_C_H1_DeleteAllSlidesSurvivesReopenLive(t *testing.T) {
	e, path := fxSFileEnv(t)
	if got := len(e.store.ListActiveHomeSlides()); got != 3 {
		t.Fatalf("fresh DB active slides = %d, want 3", got)
	}
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("delete slides: %v", err)
	}
	e = fxSReopen(t, e, path)
	if got := len(e.store.ListHomeSlides()); got != 0 {
		t.Fatalf("slides after re-open = %d, want 0", got)
	}
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "موبايلات وإكسسوارات أصلية من") {
		t.Fatalf("fallback hero missing after re-open: %q", truncate(body, 500))
	}
	// Scope the deleted-title check to the hero section: the
	// "توصيل مجاني في نجع حمادي" string also legitimately appears
	// in the info-grid card below the hero.
	heroAt := strings.Index(body, `id="hero-slider"`)
	heroEnd := strings.Index(body[heroAt:], "</section>")
	if heroAt < 0 || heroEnd < 0 {
		t.Fatalf("home lacks hero section after re-open: %q", truncate(body, 500))
	}
	hero := body[heroAt : heroAt+heroEnd]
	// Only the two distinctive titles are checked: the third
	// ("توصيل مجاني في نجع حمادي") is also a phrase of the intro
	// slide's own copy, so it is legitimately present in the hero.
	for _, title := range []string{"أحدث الموبايلات", "سماعات أصلية"} {
		if strings.Contains(hero, title) {
			t.Fatalf("deleted slide %q resurrected in hero after re-open", title)
		}
	}
	if n := strings.Count(body, "data-hero-slide"); n != 1 {
		t.Fatalf("home has %d hero slides after re-open, want 1 (intro only)", n)
	}
}

// TestFXS_C_L1_FAQMissingKeyStaysCleared: with the store_faq key
// deleted directly in the DB, the settings editor shows empty AND
// the home shows no FAQ (both agree); after a restart the cleared FAQ
// STAYS cleared (IQ-L9 — the seed is marker-guarded, so a re-open
// never resurrects an FAQ the admin deleted). Before IQ-L9 this test
// asserted the seed re-created the default after restart; that
// behaviour was the finding.
func TestFXS_C_L1_FAQMissingKeyStaysCleared(t *testing.T) {
	e, path := fxSFileEnv(t)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	if _, err := e.store.DB.Exec(`DELETE FROM AppSettings WHERE Key='store_faq'`); err != nil {
		t.Fatalf("delete store_faq: %v", err)
	}
	_, body := e.get(admin, "/settings")
	if strings.Contains(body, "هل المنتجات أصلية؟") {
		t.Fatalf("settings editor shows the default FAQ with the key missing")
	}
	anon := newClient(t, true)
	_, body = e.get(anon, "/")
	if strings.Contains(body, "الأسئلة الشائعة") {
		t.Fatalf("home shows FAQ with the key missing")
	}

	e = fxSReopen(t, e, path)
	admin = e.adminClient()
	_, body = e.get(admin, "/settings")
	if strings.Contains(body, "هل المنتجات أصلية؟") {
		t.Fatalf("IQ-L9: settings editor resurrects the default FAQ after restart: %q", truncate(body, 400))
	}
	_, body = e.get(anon, "/")
	if strings.Contains(body, "الأسئلة الشائعة") || strings.Contains(body, "هل المنتجات أصلية؟") {
		t.Fatalf("IQ-L9: home resurrects the default FAQ after restart: %q", truncate(body, 400))
	}
}

// TestFXS_B_L5_SaveFAQDropsBadViaSettings: saving [{good},{empty}]
// through the settings form saves the good question, drops the bad
// one, and the notice says 1 was dropped; saving all-bad is refused
// and the old value stays.
func TestFXS_B_L5_SaveFAQDropsBadViaSettings(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()

	code, body := e.postForm(admin, "/settings/faq", url.Values{
		"faq_json": {`[{"q":"سؤال جيد؟","a":"إجابة جيدة."},{"q":"","a":"بلا سؤال"}]`},
	})
	if code != 200 || !strings.Contains(body, "تم حفظ الأسئلة الشائعة") {
		t.Fatalf("mixed FAQ save: code %d body=%q", code, truncate(body, 300))
	}
	if !strings.Contains(body, "تم تجاهل 1") {
		t.Fatalf("mixed FAQ save notice lacks the dropped count: %q", truncate(body, 300))
	}
	faq := e.store.GetFAQ()
	if len(faq) != 1 || faq[0].Q != "سؤال جيد؟" {
		t.Fatalf("saved FAQ = %+v, want only the good entry", faq)
	}

	before := e.store.GetSetting("store_faq")
	code, body = e.postForm(admin, "/settings/faq", url.Values{
		"faq_json": {`[{"q":"","a":"x"},{"q":"y","a":""}]`},
	})
	if !strings.Contains(body, "سؤال وإجابة") {
		t.Fatalf("all-bad FAQ save: want refusal, got code %d body=%q", code, truncate(body, 300))
	}
	if got := e.store.GetSetting("store_faq"); got != before {
		t.Fatalf("FAQ changed after refused all-bad save")
	}
}
