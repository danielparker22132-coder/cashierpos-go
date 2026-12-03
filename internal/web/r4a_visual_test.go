// Package web_test — R4-A re-review round 4 pins (visual/theme lane).
//
// Both pins guard live-verified behaviour on the fix3-tree; each FAILS on
// a temp copy with the guarded token reverted (see R4-A REPORT §6).
//
//   R4A-1 slider active class: the hero slider's JS and its
//     server-rendered template agree on the class `is-active` —
//     store.js show() toggles `is-active`, the first slide and first
//     dot carry `is-active` in the served home. The R3-A probe
//     measured `classList.contains('active')` and got activeIdx -1
//     for every slide; the live slider was in fact working
//     (0 "أحدث الموبايلات" → auto-advance → 1 "سماعات أصلية",
//     click-next 1→2, click-prev 2→1, dot-click →2, ArrowLeft 2→0).
//     If either side is renamed to `active` alone, show() and the
//     template disagree and no slide is ever marked active.
//   R4A-2 centered text fields: the program-wide rule in style.css
//     centers text in text inputs (checkout phone/name/address,
//     login, store search — all measured center live). If the rule
//     loses text-align:center, every storefront text field goes
//     start-aligned in RTL.
package web_test

import (
	"strings"
	"testing"
)

// TestR4A_SliderActiveClassIsActive — R4A-1: hero slider JS and template
// must agree on the `is-active` class.
func TestR4A_SliderActiveClassIsActive(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, js := e.get(anon, "/static/store.js")
	if code != 200 {
		t.Fatalf("GET /static/store.js: status = %d, want 200", code)
	}
	if !strings.Contains(js, `s.classList.toggle("is-active", i === current)`) {
		t.Fatalf("R4A-1: store.js show() does not toggle is-active on slides: %q", truncate(js[strings.Index(js, "function show(n)"):], 200))
	}
	if !strings.Contains(js, `d.classList.toggle("is-active", i === current)`) {
		t.Fatalf("R4A-1: store.js show() does not toggle is-active on dots")
	}
	code, body := e.get(anon, "/")
	if code != 200 {
		t.Fatalf("GET /: status = %d, want 200", code)
	}
	if !strings.Contains(body, `class="store-hero-slide is-active"`) {
		t.Fatalf("R4A-1: served home has no is-active first slide (JS/template class mismatch — slider shows no active slide)")
	}
	if !strings.Contains(body, `class="store-hero-dot is-active"`) {
		t.Fatalf("R4A-1: served home has no is-active first dot")
	}
}

// TestR4A_CenteredTextFieldsGlobalRule — R4A-2: the global input rule in
// style.css must center text in text fields.
func TestR4A_CenteredTextFieldsGlobalRule(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, css := e.get(anon, "/static/style.css")
	if code != 200 {
		t.Fatalf("GET /static/style.css: status = %d, want 200", code)
	}
	i := strings.Index(css, `input:not([type]),input[type="text"]`)
	if i < 0 {
		t.Fatalf("R4A-2: global input rule not found in style.css")
	}
	j := strings.Index(css[i:], "}")
	if j < 0 {
		t.Fatalf("R4A-2: global input rule has no closing brace")
	}
	rule := css[i : i+j]
	if !strings.Contains(rule, "text-align:center") {
		t.Fatalf("R4A-2: global input rule lost text-align:center — text fields go start-aligned: %q", truncate(rule, 300))
	}
}
