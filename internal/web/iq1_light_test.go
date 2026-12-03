// Package web_test — IQ1 light-only pins (FX5: light theme + IQ copy).
//
// These pins REPLACE the five dark-theme pins deleted with the dark
// theme (PREP.md dark-pin reconciliation rule):
//   TestR3A_HubChipDarkContrast + TestR3A_StepperGlyphDarkContrast
//     (r3a_visual_test.go, deleted)
//   TestR5A_AnchorPrimaryCtaDarkContrast + TestR5A_DiscountBadgeDarkContrast
//     + TestR5A_RedTextDarkContrastGuard (r5a_visual_test.go, deleted)
//   TestFXW_StoreDarkModeFromServer (fx_w_fix1_test.go, deleted — the
//     A-L2 pin asserted the storefront follows the dark_mode setting)
// The re-review must NOT count the removed dark pins as regressions:
// the dark theme no longer exists, so there is nothing to regress.
//
// Fail-before pins (FAIL on the fix7-tree, PASS on the IQ1 tree):
//   TestIQ1_StoreAlwaysLight, TestIQ1_AnchorPrimaryCtaLightContrast,
//   TestIQ1_DiscountBadgeLightContrast, TestIQ1_HubChipLightContrast,
//   TestIQ1_StepperLightContrast, TestIQ1_StaffLinksLightContrast,
//   TestIQ1_GreenAndMutedLightContrast, TestIQ1_NoDarkThemeInServedPages.
// Guards (pass on both trees, pin the light values against regressions):
//   TestIQ1_RedTextLightContrastGuard.
//
// Contrast values (WCAG, verified before editing): link #33383e on
// white 11.82:1, on #faf9f7 11.24:1; green #15803d on white 5.02:1;
// muted-2 #5e554a on warm #efe9df 6.05:1; CTA #111 on #FDD316 13.04:1;
// badge white on #dc2626 4.83:1; price #111 on white 18.88:1.
package web_test

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// iq1Hex parses a #rgb or #rrggbb color into 0-255 channels.
func iq1Hex(hex string) (r, g, b int, ok bool) {
	hex = strings.TrimSpace(hex)
	if !strings.HasPrefix(hex, "#") {
		return 0, 0, 0, false
	}
	hex = hex[1:]
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if len(hex) != 6 {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(n >> 16 & 0xff), int(n >> 8 & 0xff), int(n & 0xff), true
}

func iq1Lum(hex string) (float64, bool) {
	r, g, b, ok := iq1Hex(hex)
	if !ok {
		return 0, false
	}
	lin := func(c int) float64 {
		f := float64(c) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b), true
}

// iq1Contrast returns the WCAG contrast ratio of fg on bg.
func iq1Contrast(fg, bg string) (float64, bool) {
	lf, ok1 := iq1Lum(fg)
	lb, ok2 := iq1Lum(bg)
	if !ok1 || !ok2 {
		return 0, false
	}
	if lf < lb {
		lf, lb = lb, lf
	}
	return (lf + 0.05) / (lb + 0.05), true
}

// iq1Token returns the first --name: #hex value in a CSS text.
func iq1Token(css, name string) (string, bool) {
	i := strings.Index(css, "--"+name+":")
	if i < 0 {
		return "", false
	}
	rest := css[i+len("--"+name+":"):]
	rest = strings.TrimLeft(rest, " \t")
	if !strings.HasPrefix(rest, "#") {
		return "", false
	}
	end := 0
	for end < len(rest) && (rest[end] >= '0' && rest[end] <= '9' || rest[end] >= 'a' && rest[end] <= 'f' || rest[end] >= 'A' && rest[end] <= 'F' || rest[end] == '#') {
		end++
	}
	return rest[:end], true
}

// iq1Fetch GETs a path and fails unless it is 200.
func iq1Fetch(t *testing.T, e *e2eEnv, c *http.Client, path string) string {
	t.Helper()
	code, body := e.get(c, path)
	if code != 200 {
		t.Fatalf("GET %s: status = %d, want 200", path, code)
	}
	return body
}

// TestIQ1_StoreAlwaysLight — replaces A-L2 (TestFXW_StoreDarkModeFromServer).
// The storefront must render data-theme="light" whatever the dark_mode
// setting holds, and must contain no toggle button and no saved-theme
// override. On the fix7-tree dark_mode=1 renders data-theme="dark" with
// a "الوضع الفاتح" toggle, so this FAILS there.
func TestIQ1_StoreAlwaysLight(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	for _, v := range []string{"1", "0"} {
		if err := e.store.SetSetting("dark_mode", v); err != nil {
			t.Fatalf("set dark_mode=%s: %v", v, err)
		}
		body := iq1Fetch(t, e, anon, "/")
		if !strings.Contains(body, `data-theme="light"`) {
			t.Fatalf("IQ1: dark_mode=%s does not render data-theme=\"light\": %q", v, truncate(body, 200))
		}
		for _, bad := range []string{`data-theme="dark"`, `id="theme-toggle"`, "elprof_theme", "theme-toggle"} {
			if strings.Contains(body, bad) {
				t.Fatalf("IQ1: dark_mode=%s home still contains %q (dark theme remnant)", v, bad)
			}
		}
	}
}

// TestIQ1_AnchorPrimaryCtaLightContrast — replaces R5A-1. Anchor primary
// CTAs must win the accent text over the generic main-a rule, and the
// light tokens must be IQ yellow #FDD316 with #111 text (13.04:1). On
// the fix7-tree the accent is cyan #38bdf8 with #082f49 text, so the
// token assertion FAILS there.
func TestIQ1_AnchorPrimaryCtaLightContrast(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	if !strings.Contains(css, "body.store-page main a.store-btn-primary") {
		t.Fatalf("IQ1: anchor .store-btn-primary rule missing from store.css")
	}
	accent, ok := iq1Token(css, "elprof-accent")
	if !ok || accent != "#fdd316" {
		t.Fatalf("IQ1: --elprof-accent is %q, want #fdd316 (IQ yellow)", accent)
	}
	accentText, ok := iq1Token(css, "elprof-accent-text")
	if !ok || accentText != "#111111" {
		t.Fatalf("IQ1: --elprof-accent-text is %q, want #111111", accentText)
	}
	ratio, ok := iq1Contrast(accentText, accent)
	if !ok || ratio < 4.5 {
		t.Fatalf("IQ1: anchor CTA contrast %.2f:1 (%s on %s), below WCAG AA 4.5:1", ratio, accentText, accent)
	}
}

// TestIQ1_DiscountBadgeLightContrast — replaces R5A-2. The discount
// badge's effective background (base rule via --elprof-red) must give
// white text >= 4.5:1. On the fix7-tree the dark token #f87171 gives
// 2.77:1, so this FAILS there; on the IQ1 tree #dc2626 gives 4.83:1.
func TestIQ1_DiscountBadgeLightContrast(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	if !strings.Contains(css, ".store-discount-badge") {
		t.Fatalf("IQ1: .store-discount-badge rule not found in store.css")
	}
	red, ok := iq1Token(css, "elprof-red")
	if !ok || red != "#dc2626" {
		t.Fatalf("IQ1: --elprof-red is %q, want #dc2626 (white text on it is 4.83:1)", red)
	}
	ratio, ok := iq1Contrast("#ffffff", red)
	if !ok || ratio < 4.5 {
		t.Fatalf("IQ1: discount badge white on %s is %.2f:1, below WCAG AA 4.5:1", red, ratio)
	}
}

// TestIQ1_RedTextLightContrastGuard — replaces R5A-3 (guard). The red
// TEXT usages must keep using var(--elprof-red) and stay >= 4.5:1 on
// the white card and page background.
func TestIQ1_RedTextLightContrastGuard(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	red, ok := iq1Token(css, "elprof-red")
	if !ok || red != "#dc2626" {
		t.Fatalf("IQ1 guard: --elprof-red is %q, want #dc2626", red)
	}
	for _, bg := range []string{"#ffffff"} {
		ratio, ok := iq1Contrast(red, bg)
		if !ok || ratio < 4.5 {
			t.Fatalf("IQ1 guard: red text %s on %s is %.2f:1, below WCAG AA 4.5:1", red, bg, ratio)
		}
	}
	for _, sel := range []string{".store-stock.out", ".store-error", ".store-line-del"} {
		i := strings.Index(css, sel)
		if i < 0 {
			t.Fatalf("IQ1 guard: red-text selector %s not found in store.css", sel)
		}
		j := strings.Index(css[i:], "}")
		if j < 0 || !strings.Contains(css[i:i+j], "var(--elprof-red)") {
			t.Fatalf("IQ1 guard: %s no longer uses var(--elprof-red) for its red text", sel)
		}
	}
}

// TestIQ1_HubChipLightContrast — replaces R3A-M1. The hub page must
// carry NO dark expanded-chip rule, and the expanded chip's effective
// pair (staff --text on --surface-muted) must reach >= 4.5:1. On the
// fix7-tree the [data-theme="dark"] rule is present in /hub, so this
// FAILS there.
func TestIQ1_HubChipLightContrast(t *testing.T) {
	e := newEnv(t, false)
	e.changeAdminPassword()
	admin := e.adminClient()
	body := iq1Fetch(t, e, admin, "/hub")
	if strings.Contains(body, `[data-theme="dark"]`) {
		t.Fatalf("IQ1: /hub still contains a [data-theme=\"dark\"] hub-chip rule (dark theme remnant)")
	}
	if !strings.Contains(body, `.hub-chip[aria-expanded="true"]`) {
		t.Fatalf("IQ1: expanded hub-chip rule not found in /hub")
	}
	anon := newClient(t, true)
	staff := iq1Fetch(t, e, anon, "/static/style.css")
	text, ok := iq1Token(staff, "elprof-text")
	if !ok || text != "#111111" {
		t.Fatalf("IQ1: staff --elprof-text is %q, want #111111", text)
	}
	muted, ok := iq1Token(staff, "elprof-surface-muted")
	if !ok || muted != "#f5f5f4" {
		t.Fatalf("IQ1: staff --elprof-surface-muted is %q, want #f5f5f4", muted)
	}
	ratio, ok := iq1Contrast(text, muted)
	if !ok || ratio < 4.5 {
		t.Fatalf("IQ1: expanded hub chip %s on %s is %.2f:1, below WCAG AA 4.5:1", text, muted, ratio)
	}
}

// TestIQ1_StepperLightContrast — replaces R3A-M2. The stepper buttons
// must set both background and color, and the light tokens must be the
// white card #ffffff with #111111 text. On the fix7-tree the first
// --elprof-card token is the dark #0f172a, so the token assertion
// FAILS there.
func TestIQ1_StepperLightContrast(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	i := strings.Index(css, ".store-stepper button {")
	if i < 0 {
		t.Fatalf("IQ1: .store-stepper button rule not found in store.css")
	}
	j := strings.Index(css[i:], "}")
	if j < 0 {
		t.Fatalf("IQ1: .store-stepper button rule has no closing brace")
	}
	rule := css[i : i+j]
	if !strings.Contains(rule, "background:") {
		t.Fatalf("IQ1: .store-stepper button lost its background: %q", truncate(rule, 160))
	}
	if !strings.Contains(rule, "color:") {
		t.Fatalf("IQ1: .store-stepper button sets a background with no color (invisible −/+ glyphs): %q", truncate(rule, 160))
	}
	card, ok := iq1Token(css, "elprof-card")
	if !ok || card != "#ffffff" {
		t.Fatalf("IQ1: --elprof-card is %q, want #ffffff", card)
	}
	text, ok := iq1Token(css, "elprof-text")
	if !ok || text != "#111111" {
		t.Fatalf("IQ1: --elprof-text is %q, want #111111", text)
	}
	ratio, ok := iq1Contrast(text, card)
	if !ok || ratio < 4.5 {
		t.Fatalf("IQ1: stepper %s on %s is %.2f:1, below WCAG AA 4.5:1", text, card, ratio)
	}
}

// TestIQ1_StaffLinksLightContrast — closes R6X-M3 in light. Staff bare
// links and header links must be #33383e on white (>= 4.5:1), and
// style.css must carry no data-theme selectors. On the fix7-tree the
// link token is cyan #38bdf8 (dark) / #0284c7 (light, 4.10:1), so the
// token assertion FAILS there.
func TestIQ1_StaffLinksLightContrast(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/style.css")
	if strings.Contains(css, "[data-theme") {
		t.Fatalf("IQ1: style.css still contains a [data-theme] selector (dark theme remnant)")
	}
	link, ok := iq1Token(css, "elprof-link")
	if !ok || link != "#33383e" {
		t.Fatalf("IQ1: staff --elprof-link is %q, want #33383e (11.82:1 on white)", link)
	}
	headerLink, ok := iq1Token(css, "elprof-header-link")
	if !ok || headerLink != "#33383e" {
		t.Fatalf("IQ1: staff --elprof-header-link is %q, want #33383e", headerLink)
	}
	bg, ok := iq1Token(css, "elprof-bg")
	if !ok || bg != "#ffffff" {
		t.Fatalf("IQ1: staff --elprof-bg is %q, want #ffffff", bg)
	}
	for _, pair := range []struct{ name, fg, bg string }{
		{"bare link", link, bg},
		{"header link", headerLink, bg},
	} {
		ratio, ok := iq1Contrast(pair.fg, pair.bg)
		if !ok || ratio < 4.5 {
			t.Fatalf("IQ1: staff %s %s on %s is %.2f:1, below WCAG AA 4.5:1", pair.name, pair.fg, pair.bg, ratio)
		}
	}
}

// TestIQ1_GreenAndMutedLightContrast — closes R6A-M2 + R6A-L1 in light.
// In-stock green must be #15803d on white (>= 4.5:1); muted-2 must be
// #5e554a on the warm image face #efe9df (>= 4.5:1). On the fix7-tree
// the first green token is #4ade80 and muted-2 is #7d8aa0, so this
// FAILS there.
func TestIQ1_GreenAndMutedLightContrast(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	css := iq1Fetch(t, e, anon, "/static/store.css")
	green, ok := iq1Token(css, "elprof-green")
	if !ok || green != "#15803d" {
		t.Fatalf("IQ1: --elprof-green is %q, want #15803d (5.02:1 on white)", green)
	}
	ratio, ok := iq1Contrast(green, "#ffffff")
	if !ok || ratio < 4.5 {
		t.Fatalf("IQ1: in-stock green %s on white is %.2f:1, below WCAG AA 4.5:1", green, ratio)
	}
	muted2, ok := iq1Token(css, "elprof-muted-2")
	if !ok || muted2 != "#5e554a" {
		t.Fatalf("IQ1: --elprof-muted-2 is %q, want #5e554a (6.05:1 on warm #efe9df)", muted2)
	}
	warm, ok := iq1Token(css, "elprof-warm")
	if !ok || warm != "#efe9df" {
		t.Fatalf("IQ1: --elprof-warm is %q, want #efe9df", warm)
	}
	ratio, ok = iq1Contrast(muted2, warm)
	if !ok || ratio < 4.5 {
		t.Fatalf("IQ1: placeholder text %s on %s is %.2f:1, below WCAG AA 4.5:1", muted2, warm, ratio)
	}
}

// TestIQ1_NoDarkThemeInServedPages — the light-only enforcement pin:
// no served page or stylesheet may mention the dark theme at all.
// On the fix7-tree the home page renders data-theme="dark" (seed
// dark_mode=1), so this FAILS there.
func TestIQ1_NoDarkThemeInServedPages(t *testing.T) {
	e := newEnv(t, false)
	e.changeAdminPassword()
	admin := e.adminClient()
	anon := newClient(t, true)
	bad := []string{`data-theme="dark"`, "elprof_theme", "theme-toggle", `[data-theme="dark"]`, `:root[data-theme`, `:root:not([data-theme`}
	for _, path := range []string{"/", "/login", "/hub"} {
		c := anon
		if path == "/hub" {
			c = admin
		}
		body := iq1Fetch(t, e, c, path)
		for _, b := range bad {
			if strings.Contains(body, b) {
				t.Fatalf("IQ1: %s still contains %q (dark theme remnant)", path, b)
			}
		}
		if !strings.Contains(body, `data-theme="light"`) {
			t.Fatalf("IQ1: %s does not render data-theme=\"light\"", path)
		}
	}
	for _, path := range []string{"/static/store.css", "/static/style.css"} {
		css := iq1Fetch(t, e, anon, path)
		// Comments may cite the old selectors as history (the store.css
		// header names them); only live code must be clean.
		for {
			i := strings.Index(css, "/*")
			if i < 0 {
				break
			}
			j := strings.Index(css[i+2:], "*/")
			if j < 0 {
				break
			}
			css = css[:i] + css[i+2+j+2:]
		}
		for _, b := range bad {
			if strings.Contains(css, b) {
				t.Fatalf("IQ1: %s still contains %q (dark theme remnant)", path, b)
			}
		}
	}
}
