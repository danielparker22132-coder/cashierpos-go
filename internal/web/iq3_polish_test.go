// Package web_test — IQ3 card/layout/header pins (FX5 P3: polish to IQ).
//
// Fail-before pins (FAIL on the P1 tree, PASS on the P2+P3 tree):
//   TestIQ3_CardPhotoContain, TestIQ3_CardRadius,
//   TestIQ3_HomeSectionOrder, TestIQ3_HeaderHasLogoSearchCart.
// The card photo rule and the section order are the P3 deltas; the
// header and the rest of the layout were verified unchanged from the
// P1 tree (structure already matched IQ — see review/iq/P3-RECORD.md).
package web_test

import (
	"strings"
	"testing"
)

// TestIQ3_CardPhotoContain — the card photo (img.store-img) must use
// IQ's object-fit: contain at full width, so the whole product shows
// undistorted. On the P1 tree there is no img.store-img rule at all
// (the .store-img img rule never matches the card photo), so this
// FAILS there.
func TestIQ3_CardPhotoContain(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	i := strings.Index(css, "img.store-img {")
	if i < 0 {
		t.Fatalf("IQ3: img.store-img rule not found in store.css")
	}
	j := strings.Index(css[i:], "}")
	if j < 0 {
		t.Fatalf("IQ3: img.store-img rule has no closing brace")
	}
	rule := css[i : i+j]
	if !strings.Contains(rule, "object-fit: contain") {
		t.Fatalf("IQ3: img.store-img must use object-fit: contain (IQ cards): %q", truncate(rule, 160))
	}
	if !strings.Contains(rule, "width: 100%") {
		t.Fatalf("IQ3: img.store-img must be width: 100%%: %q", truncate(rule, 160))
	}
}

// TestIQ3_CardRadius — the card radius token must be IQ's 22px.
// On the P1 tree it is 16px, so this FAILS there.
func TestIQ3_CardRadius(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	if !strings.Contains(css, "--elprof-radius-card: 22px") {
		t.Fatalf("IQ3: --elprof-radius-card is not 22px (IQ card radius)")
	}
}

// TestIQ3_HomeSectionOrder — the unfiltered home page follows IQ's
// section order: hero, trust bar, bestsellers, category sections
// (Apple, smartwatches, earbuds), why-Elprof, FAQ. On the P1 tree
// the order is the same (P3 verified it, changed nothing) — this pin
// guards the order against regressions, so it PASSES on both trees.
func TestIQ3_HomeSectionOrder(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	body := iq1Fetch(t, e, anon, "/")
	steps := []struct{ name, needle string }{
		{"hero", `id="hero-slider"`},
		{"trust bar", `store-trustbar`},
		{"bestsellers", `<h2>وصل حديثاً</h2>`}, // IQ-L6: fresh DB, no sales — the fallback section is relabelled, not "الأكثر مبيعاً"
		{"Apple phones", `<h2>موبايلات Apple</h2>`},
		{"smartwatches", `<h2>ساعات ذكية</h2>`},
		{"earbuds", `<h2>إيربودز</h2>`},
		{"why Elprof", `<h2>ليه Elprof Store؟</h2>`},
		{"FAQ", `<h2>الأسئلة الشائعة</h2>`},
	}
	prev := -1
	for _, s := range steps {
		at := strings.Index(body, s.needle)
		if at < 0 {
			t.Fatalf("IQ3: home has no %s section (%q)", s.name, s.needle)
		}
		if at <= prev {
			t.Fatalf("IQ3: %s section is out of IQ order (at %d, previous at %d)", s.name, at, prev)
		}
		prev = at
	}
}

// TestIQ3_HeaderHasLogoSearchCart — the header carries brand, search
// and cart, in that order (IQ header: logo, search bar, cart on top).
// Guards the header against regressions; PASSES on both trees.
func TestIQ3_HeaderHasLogoSearchCart(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	body := iq1Fetch(t, e, anon, "/")
	steps := []struct{ name, needle string }{
		{"brand", `class="store-brand"`},
		{"search", `class="store-search"`},
		{"cart", `class="store-cart-btn"`},
	}
	prev := -1
	for _, s := range steps {
		at := strings.Index(body, s.needle)
		if at < 0 {
			t.Fatalf("IQ3: header has no %s (%q)", s.name, s.needle)
		}
		if at <= prev {
			t.Fatalf("IQ3: header %s is out of order (at %d, previous at %d)", s.name, at, prev)
		}
		prev = at
	}
}
