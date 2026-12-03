// Package web_test — FX-W fix round 1 pins (re-review round 1, lane A).
//
// Each test fails on the base final-tree and passes with the fix:
//   A-H1 initChips page scroll, A-H2 360px grid overflow,
//   A-M1 slider chevrons in RTL, A-L2 storefront dark_mode —
//   SUPERSEDED by IQ1 light-only (TestIQ1_StoreAlwaysLight in
//   iq1_light_test.go): the dark theme and its toggle are gone, so
//   TestFXW_StoreDarkModeFromServer was deleted with them.
package web_test

import (
	"strings"
	"testing"
)

// TestFXW_ChipsNeverScrollPage — A-H1: initChips must never call
// scrollIntoView on the active chip (that scrolled the whole document
// to the near-bottom chips row on every home load: scrollY 6005 @1600,
// 9475 @360). It must scroll the chips CONTAINER horizontally only.
func TestFXW_ChipsNeverScrollPage(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, js := e.get(anon, "/static/store.js")
	if code != 200 {
		t.Fatalf("GET /static/store.js: status = %d, want 200", code)
	}
	if strings.Contains(js, "active.scrollIntoView") {
		t.Fatalf("A-H1: store.js still calls active.scrollIntoView (page scroll on load)")
	}
	// The initChips body must not contain any scrollIntoView at all.
	start := strings.Index(js, "function initChips()")
	if start < 0 {
		t.Fatalf("A-H1: initChips not found in store.js")
	}
	end := strings.Index(js[start:], "initScrollReveal();")
	if end < 0 {
		t.Fatalf("A-H1: initChips body end not found")
	}
	if body := js[start : start+end]; strings.Contains(body, "scrollIntoView") {
		t.Fatalf("A-H1: initChips still uses scrollIntoView: %q", truncate(body, 300))
	} else if !strings.Contains(body, "chips.scrollLeft") {
		t.Fatalf("A-H1: initChips does not scroll the chips container (no chips.scrollLeft)")
	}
}

// TestFXW_GridMinmaxZero — A-H2: both product grids must use
// minmax(0,1fr) tracks so a discounted card's nowrap price row cannot
// inflate them past the viewport at 360px (base: scrollWidth 385 vs
// clientWidth 345).
func TestFXW_GridMinmaxZero(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, css := e.get(anon, "/static/store.css")
	if code != 200 {
		t.Fatalf("GET /static/store.css: status = %d, want 200", code)
	}
	for _, want := range []string{
		"repeat(2, minmax(0, 1fr))",
		"repeat(3, minmax(0, 1fr))",
		"repeat(4, minmax(0, 1fr))",
	} {
		if n := strings.Count(css, want); n != 2 {
			t.Fatalf("A-H2: %q occurs %d times in store.css, want 2 (.store-grid + .store-section-grid)", want, n)
		}
	}
	for _, sel := range []string{".store-grid {", ".store-section-grid {"} {
		i := strings.Index(css, sel)
		if i < 0 {
			t.Fatalf("A-H2: %q not found in store.css", sel)
		}
		block := css[i:min(i+220, len(css))]
		if !strings.Contains(block, "minmax(0, 1fr)") {
			t.Fatalf("A-H2: %s still uses minmax(auto,1fr): %q", sel, truncate(block, 220))
		}
	}
	// Follow-on pin: at 2-col widths the 20px nowrap new-price span
	// (~144px) is wider than the 120.5px card content, so the price
	// must shrink below the 3-col breakpoint to stay inside the card.
	if !strings.Contains(css, ".store-price { font-size: 16px; }") {
		t.Fatalf("A-H2: narrow-width .store-price 16px rule missing (price pokes out of the 152.5px card at 360px)")
	}
}

// TestFXW_SliderChevronsRTL — A-M1: in RTL the prev control sits on
// the right and next on the left, so prev must show › and next ‹
// (matching the ArrowLeft → next keyboard mapping). Base had them
// swapped (prev ‹, next ›).
func TestFXW_SliderChevronsRTL(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, `data-hero-prev aria-label="الشريحة السابقة">›</button>`) {
		t.Fatalf("A-M1: prev chevron is not › in served home")
	}
	if !strings.Contains(body, `data-hero-next aria-label="الشريحة التالية">‹</button>`) {
		t.Fatalf("A-M1: next chevron is not ‹ in served home")
	}
	if strings.Contains(body, `data-hero-prev aria-label="الشريحة السابقة">‹</button>`) ||
		strings.Contains(body, `data-hero-next aria-label="الشريحة التالية">›</button>`) {
		t.Fatalf("A-M1: old (swapped) chevron glyphs still present in served home")
	}
}
