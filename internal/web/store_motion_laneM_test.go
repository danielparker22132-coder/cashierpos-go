// Package web_test — Lane M (motion) pins: hero slider markers,
// offer-first hero pick, category chips, and the no-offer
// single-slide fallback. Markers are HTML classes/attributes only —
// never JS comment markers (templates strip those).
package web_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestStoreMotionLaneM_HeroSlider(t *testing.T) {
	e := newEnv(t, false)
	// Lane S2 seeds 3 active admin slides on a fresh DB; the lane M
	// fallback (intro + offer slides) only renders with none active.
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("clear slides: %v", err)
	}
	ids := storefrontSeed(t, e)
	clearSeedPhotos(t, e)
	anon := newClient(t, true)
	// Tea is the offer product (with an image); sugar also has an
	// image but no offer, so the offer-first hero rule must pick tea.
	if _, err := e.store.DB.Exec(`UPDATE Products SET
		ImageURL='https://images.unsplash.com/photo-TEA123?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["tea"]); err != nil {
		t.Fatalf("set tea image: %v", err)
	}
	if _, err := e.store.DB.Exec(`UPDATE Products SET
		ImageURL='https://images.unsplash.com/photo-SUGAR123?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["sugar"]); err != nil {
		t.Fatalf("set sugar image: %v", err)
	}
	storefrontOffer(t, e, "خصم الشاي 10%", "product_pct", "10", ids["tea"])

	_, body := e.get(anon, "/")
	for _, marker := range []string{
		`id="hero-slider"`,
		`class="store-hero-slide is-active" data-hero-slide`,
		`data-hero-slide`,
		`store-hero-dot`,
		`data-hero-prev`,
		`data-hero-next`,
		`خصم الشاي 10%`,
		`/store/product/`,
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("home lacks hero-slider marker %q: %q", marker, truncate(body, 600))
		}
	}
	// Offer-first hero pick: the #hero-image img is tea's photo at
	// w=1200, not sugar's (sugar is first-with-image only if the
	// offer rule is ignored).
	heroAt := strings.Index(body, `id="hero-image"`)
	if heroAt < 0 {
		t.Fatalf("home lacks hero-image div: %q", truncate(body, 600))
	}
	heroDiv := body[heroAt:]
	if end := strings.Index(heroDiv, "</div>"); end >= 0 {
		heroDiv = heroDiv[:end]
	}
	if !strings.Contains(heroDiv, "photo-TEA123") || !strings.Contains(heroDiv, "w=1200") {
		t.Fatalf("hero image is not the offer product at w=1200: %q", truncate(heroDiv, 300))
	}
	if strings.Contains(heroDiv, "photo-SUGAR123") {
		t.Fatalf("hero image picked the non-offer product: %q", truncate(heroDiv, 300))
	}
	// Chips: server filter links (raw or URL-escaped Arabic — the
	// template's URL escaper emits lowercase hex, url.QueryEscape
	// uppercase, so compare case-insensitively) + active chip marked.
	lower := strings.ToLower(body)
	if !strings.Contains(lower, strings.ToLower("/?category=مشروبات")) &&
		!strings.Contains(lower, strings.ToLower("/?category="+url.QueryEscape("مشروبات"))) {
		t.Fatalf("home lacks chips category link: %q", truncate(body, 600))
	}
	for _, marker := range []string{
		`id="store-chips"`,
		`aria-current="page"`,
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("home lacks chips marker %q: %q", marker, truncate(body, 600))
		}
	}
	// The old Juhayna hero preference is gone from the render.
	if strings.Contains(body, "جهينة") {
		t.Fatalf("home still renders a Juhayna hero reference")
	}
}

func TestStoreMotionLaneM_HeroPrefersPhones(t *testing.T) {
	e := newEnv(t, false)
	// Lane S2: clear the seeded admin slides — see HeroSlider above.
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("clear slides: %v", err)
	}
	ids := storefrontSeed(t, e)
	clearSeedPhotos(t, e)
	anon := newClient(t, true)
	// Tea is on offer (with an image) and sugar has an image — but a
	// موبايلات phone with an image must win the hero (lane B rule,
	// kept primary by lane M's combined pick).
	if _, err := e.store.DB.Exec(`UPDATE Products SET
		ImageURL='https://images.unsplash.com/photo-TEA123?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["tea"]); err != nil {
		t.Fatalf("set tea image: %v", err)
	}
	if _, err := e.store.DB.Exec(`UPDATE Products SET
		ImageURL='https://images.unsplash.com/photo-SUGAR123?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["sugar"]); err != nil {
		t.Fatalf("set sugar image: %v", err)
	}
	if _, err := e.store.DB.Exec(`UPDATE Products SET ProductName='آيفون 15',
		Category='موبايلات',
		ImageURL='https://images.unsplash.com/photo-IPHONE15?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["rice"]); err != nil {
		t.Fatalf("set phone image: %v", err)
	}
	storefrontOffer(t, e, "خصم الشاي 10%", "product_pct", "10", ids["tea"])

	_, body := e.get(anon, "/")
	heroAt := strings.Index(body, `id="hero-image"`)
	if heroAt < 0 {
		t.Fatalf("home lacks hero-image div: %q", truncate(body, 600))
	}
	heroDiv := body[heroAt:]
	if end := strings.Index(heroDiv, "</div>"); end >= 0 {
		heroDiv = heroDiv[:end]
	}
	if !strings.Contains(heroDiv, "photo-IPHONE15") || !strings.Contains(heroDiv, "w=1200") {
		t.Fatalf("hero image is not the موبايلات phone at w=1200: %q", truncate(heroDiv, 300))
	}
	if strings.Contains(heroDiv, "photo-TEA123") || strings.Contains(heroDiv, "photo-SUGAR123") {
		t.Fatalf("hero image picked a non-phone product over the phone: %q", truncate(heroDiv, 300))
	}
}

func TestStoreMotionLaneM_NoOfferSingleSlide(t *testing.T) {
	e := newEnv(t, false)
	// Lane S2: clear the seeded admin slides — see HeroSlider above.
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("clear slides: %v", err)
	}
	_ = storefrontSeed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	// The slider shell + intro slide still render, but with no offer
	// there are no dots/arrows and no extra slide.
	if !strings.Contains(body, `id="hero-slider"`) {
		t.Fatalf("home lacks hero-slider shell: %q", truncate(body, 600))
	}
	if strings.Contains(body, "store-hero-dot") || strings.Contains(body, "data-hero-prev") {
		t.Fatalf("home renders slider controls with no offer slides: %q", truncate(body, 600))
	}
	if n := strings.Count(body, "data-hero-slide"); n != 1 {
		t.Fatalf("home has %d hero slides with no offers, want 1", n)
	}
}
