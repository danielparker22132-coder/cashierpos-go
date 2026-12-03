// IQ fix-round pins (2026-12-02): one test per behavioural finding in
// CONSOLIDATION-IQ.md. Each pin FAILS on the pre-fix tree and PASSES
// on the fixed tree (revert-proven where noted).
package web_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIQFix_M3_HeroHiddenByMaxPriceAndInStock: the hero + admin slides
// + home sections render only when NO filter is active (IQ-M3). With
// ?maxPrice=10 the grid is empty yet the pre-fix page still showed the
// hero (a 16,500 EGP Oppo above an "up to 10 EGP" grid); with
// ?inStock=1 and every product out of stock the same contradiction
// appeared. Both must now render no hero, no trust bar, no sections.
func TestIQFix_M3_HeroHiddenByMaxPriceAndInStock(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم S1 10%", "product_pct", "10", ids["iphone"])
	anon := newClient(t, true)

	// Unfiltered home still has the hero (control).
	_, body := e.get(anon, "/")
	if !strings.Contains(body, `id="hero-slider"`) {
		t.Fatalf("unfiltered home lacks hero (control)")
	}

	// maxPrice=10: empty grid, no hero, no sections.
	_, body = e.get(anon, "/?maxPrice=10")
	if strings.Contains(body, `id="hero-slider"`) {
		t.Fatalf("maxPrice=10 still renders the hero")
	}
	for _, marker := range []string{"store-trustbar", "store-info-grid", "الأكثر مبيعاً", "وصل حديثاً", "موبايلات Apple"} {
		if strings.Contains(body, marker) {
			t.Fatalf("maxPrice=10 still renders %q", marker)
		}
	}
	if !strings.Contains(body, "0</span> منتج متاح") {
		t.Fatalf("maxPrice=10 grid is not empty: %q", truncate(body, 500))
	}

	// inStock=1 with every product out of stock: empty grid, no hero.
	if _, err := e.store.DB.Exec(`UPDATE Products SET Quantity=0`); err != nil {
		t.Fatalf("zero stock: %v", err)
	}
	_, body = e.get(anon, "/?inStock=1")
	if strings.Contains(body, `id="hero-slider"`) {
		t.Fatalf("inStock=1 (empty grid) still renders the hero")
	}
	for _, marker := range []string{"الأكثر مبيعاً", "وصل حديثاً"} {
		if strings.Contains(body, marker) {
			t.Fatalf("inStock=1 (empty grid) still renders %q", marker)
		}
	}
	if !strings.Contains(body, "0</span> منتج متاح") {
		t.Fatalf("inStock=1 grid is not empty: %q", truncate(body, 500))
	}
}

// TestIQFix_M3_SortDoesNotHideHero: sort is ordering-only, not a
// filter (IQ-M3) — a sorted home still shows the hero and sections.
func TestIQFix_M3_SortDoesNotHideHero(t *testing.T) {
	e := newEnv(t, false)
	s1Seed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/?sort=price_desc")
	if !strings.Contains(body, `id="hero-slider"`) {
		t.Fatalf("sorted home hides the hero — sort must not count as a filter")
	}
	if !strings.Contains(body, "وصل حديثاً") {
		t.Fatalf("sorted home hides the bestsellers section")
	}
}

// TestIQFix_L5_Sub1PctOfferBadgeAndStruckPrice: a 1-cent fixed offer
// on a 65,000 EGP product truncates discountPct to 0 — the pre-fix
// card showed the struck old price with NO discount badge (IQ-L5).
// Badge and struck price now share one condition (IsOffer), so both
// must render, and the badge must never read "خصم 0%".
func TestIQFix_L5_Sub1PctOfferBadgeAndStruckPrice(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم سنت واحد", "product_fixed", "1", ids["iphone"])
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "store-discount-badge") {
		t.Fatalf("sub-1%% offer renders no discount badge")
	}
	if strings.Contains(body, "خصم 0%") {
		t.Fatalf("badge reads خصم 0%% — a zero percent must never render")
	}
	if !strings.Contains(body, "store-old-price") {
		t.Fatalf("sub-1%% offer renders no struck old price")
	}
	if !strings.Contains(body, "خصم سنت واحد") {
		t.Fatalf("sub-1%% offer name missing from the card")
	}
}

// TestIQFix_L6_BestsellersFallbackRelabelled: on a fresh DB with zero
// sales the bestsellers fallback is relabelled "وصل حديثاً" (IQ-L6) —
// the "الأكثر مبيعاً" heading must not assert a sales ranking that
// does not exist. (The ranked heading is pinned by the existing
// BestsellersRankedBySales tests.)
func TestIQFix_L6_BestsellersFallbackRelabelled(t *testing.T) {
	e := newEnv(t, false)
	s1Seed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "<h2>وصل حديثاً</h2>") {
		t.Fatalf("fresh-DB bestsellers section is not relabelled وصل حديثاً")
	}
	if strings.Contains(body, "الأكثر مبيعاً") {
		t.Fatalf("fresh DB still renders the الأكثر مبيعاً heading with zero sales")
	}
}

// TestIQFix_L7_CatalogJSONHasOfferName: the embedded catalog JSON
// carries the live offer name (IQ-L7) so the quick-view modal can
// show it instead of the generic "عرض خاص".
func TestIQFix_L7_CatalogJSONHasOfferName(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم S1 10%", "product_pct", "10", ids["iphone"])
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, `"offer_name":"خصم S1 10%"`) {
		t.Fatalf("catalog JSON lacks the offer name: %q", truncate(body, 800))
	}
}

// TestIQFix_M1_DetailPhotoContain: the detail + quick-view photo uses
// object-fit: contain (IQ-M1) — cover cropped ~63% of a portrait
// photo. Static-asset pin: read the shipped CSS, not a render.
func TestIQFix_M1_DetailPhotoContain(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("static", "store.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	i := strings.Index(css, ".store-detail-img img")
	if i < 0 {
		t.Fatal(".store-detail-img img rule missing from store.css")
	}
	rule := css[i:]
	if j := strings.Index(rule, "}"); j >= 0 {
		rule = rule[:j]
	}
	if !strings.Contains(rule, "object-fit: contain") {
		t.Fatalf("detail photo rule is not contain: %q", rule)
	}
	if strings.Contains(rule, "object-fit: cover") {
		t.Fatalf("detail photo rule still uses cover: %q", rule)
	}
}
