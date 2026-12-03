// Package web_test — FX2-W fix round 2 pins (re-review round 2, lane W).
//
// Each test fails on the fix1-tree base and passes with the fix:
//   R2-M1 chips scroll the wrong way in RTL,
//   R2-M2 search submit never scrolls to results,
//   R2-M3 slides admin table overflows at 360px,
//   R2-M4 header search crushed in the 641–~900px band.
package web_test

import (
	"strings"
	"testing"
)

// TestFX2W_ChipsScrollLeftNoRTLFlip — R2-M1: initChips must scroll the
// chips container by the raw viewport-relative dx, with NO RTL sign flip.
// The old `chips.scrollLeft += rtl ? -dx : dx` inverted the direction in
// Chrome RTL (scrollLeft is 0 at the start position and goes negative),
// so on /?category=موبايلات @360 the active chip sat at left=-293..-211
// (off-screen) while `scrollLeft += dx` lands it at 11–93, visible.
func TestFX2W_ChipsScrollLeftNoRTLFlip(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, js := e.get(anon, "/static/store.js")
	if code != 200 {
		t.Fatalf("GET /static/store.js: status = %d, want 200", code)
	}
	start := strings.Index(js, "function initChips()")
	if start < 0 {
		t.Fatalf("R2-M1: initChips not found in store.js")
	}
	end := strings.Index(js[start:], "initScrollReveal();")
	if end < 0 {
		t.Fatalf("R2-M1: initChips body end not found")
	}
	body := js[start : start+end]
	if !strings.Contains(body, "chips.scrollLeft += dx;") {
		t.Fatalf("R2-M1: initChips does not use `chips.scrollLeft += dx;`: %q", truncate(body, 400))
	}
	if strings.Contains(body, "rtl ? -dx") || strings.Contains(body, "rtl?-dx") {
		t.Fatalf("R2-M1: initChips still flips the scroll sign in RTL (rtl ? -dx)")
	}
	if strings.Contains(body, "getComputedStyle(chips).direction") {
		t.Fatalf("R2-M1: initChips still reads direction for a sign flip")
	}
}

// TestFX2W_SearchScrollsAfterDeferredApply — R2-M2: the search submit
// handler must scroll the grid AFTER the deferred apply completes.
// applyFilters(true) hides the grid and defers filtering 120ms, so a
// scroll issued right after the call runs on a display:none grid (no-op)
// and nothing re-scrolled (base: scrollY stayed 0, gridTop 6888).
// The fix passes a callback that runs at the end of doApply, once the
// grid is unhidden and filtered; the skeleton behaviour is unchanged.
func TestFX2W_SearchScrollsAfterDeferredApply(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, js := e.get(anon, "/static/store.js")
	if code != 200 {
		t.Fatalf("GET /static/store.js: status = %d, want 200", code)
	}
	if !strings.Contains(js, "function applyFilters(showSkeleton, afterApply)") {
		t.Fatalf("R2-M2: applyFilters has no afterApply callback parameter")
	}
	// The callback must fire at the end of doApply, after the grid is
	// unhidden — not before the deferred filtering.
	i := strings.Index(js, "grid.hidden = false;")
	if i < 0 {
		t.Fatalf("R2-M2: doApply grid-unhide not found in store.js")
	}
	if tail := js[i : min(i+80, len(js))]; !strings.Contains(tail, "if (afterApply) { afterApply(); }") {
		t.Fatalf("R2-M2: afterApply is not invoked right after the grid is unhidden: %q", truncate(tail, 80))
	}
	// The submit handler must pass the scroll as the callback, and must
	// not call the bare applyFilters(true) followed by a synchronous scroll.
	start := strings.Index(js, `searchForm.addEventListener("submit"`)
	if start < 0 {
		t.Fatalf("R2-M2: search submit handler not found in store.js")
	}
	end := strings.Index(js[start:], `var decBtn = byId("detail-dec");`)
	if end < 0 {
		t.Fatalf("R2-M2: search submit handler end not found")
	}
	h := js[start : start+end]
	if !strings.Contains(h, "applyFilters(true, function () {") {
		t.Fatalf("R2-M2: submit handler does not pass a callback to applyFilters: %q", truncate(h, 400))
	}
	if strings.Contains(h, "applyFilters(true);") {
		t.Fatalf("R2-M2: submit handler still calls bare applyFilters(true) and scrolls synchronously")
	}
	if !strings.Contains(h, "grid.scrollIntoView()") {
		t.Fatalf("R2-M2: submit handler no longer scrolls to the grid at all")
	}
}

// TestFX2W_SlidesTableWrapped — R2-M3: the slides admin list table must
// sit inside a .table-wrap (overflow-x:auto, style.css) like every other
// list template. The bare table was 568px wide at 360px (sw 580 vs cw 345).
func TestFX2W_SlidesTableWrapped(t *testing.T) {
	e := newEnv(t, false)
	e.changeAdminPassword()
	admin := e.adminClient()
	code, body := e.get(admin, "/settings/slides")
	if code != 200 {
		t.Fatalf("GET /settings/slides: status = %d, want 200", code)
	}
	if !strings.Contains(body, `<div class="table-wrap">`) {
		t.Fatalf("R2-M3: /settings/slides has no .table-wrap div")
	}
	if !strings.Contains(body, `<div class="table-wrap"><table>`) {
		t.Fatalf("R2-M3: the slides table is not directly inside the .table-wrap")
	}
	if strings.Count(body, "</table>") != 1 || !strings.Contains(body, "</table></div>") {
		t.Fatalf("R2-M3: the .table-wrap div does not close right after the table")
	}
}

// TestFX2W_HeaderSearchWrapBreakpoint — R2-M4: the header search must
// wrap to its own full-width row through the 641–~900px band, where the
// single-row header crushed the input to 26px @700 (بحث button overlapping
// the cart button), 54px @768, 86px @800. At >=900px the single row has a
// usable input (186px @900) and stays as before; the 640px block is kept.
func TestFX2W_HeaderSearchWrapBreakpoint(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	code, css := e.get(anon, "/static/store.css")
	if code != 200 {
		t.Fatalf("GET /static/store.css: status = %d, want 200", code)
	}
	i := strings.Index(css, "@media (max-width: 899px)")
	if i < 0 {
		t.Fatalf("R2-M4: no @media (max-width: 899px) wrap rule in store.css")
	}
	block := css[i:min(i+160, len(css))]
	if !strings.Contains(block, ".store-search { flex: 1 1 100%; order: 3; }") {
		t.Fatalf("R2-M4: 899px block does not wrap .store-search full-width: %q", truncate(block, 160))
	}
	if !strings.Contains(css, "@media (max-width: 640px)") {
		t.Fatalf("R2-M4: the original 640px block is gone (360px layout must stay wrapped)")
	}
}
