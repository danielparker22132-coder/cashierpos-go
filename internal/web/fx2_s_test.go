// Package web_test — FX2-S (re-review round 2) pins for R2B-L1 and
// R2B-L2, both in whatsappLink (internal/web/handlers_store.go):
//
//   - R2B-L1: only a valid Egyptian international mobile gets a wa.me
//     link (12 digits, "20" + 01[0125] + 8 digits). Bare non-Egyptian
//     digit strings ("123456789", short "0…" numbers, wrong-shape
//     "020123456789") render no link.
//   - R2B-L2: parenthesized numbers ("(010) 0123-4567") are accepted
//     by the shape gate and normalize to wa.me/201001234567.
//
// Every test here is revert-proven: it FAILS on the fix1 base tree
// and PASSES with the fix.
package web_test

import (
	"strings"
	"testing"
)

// TestFX2S_R2B_L1_NonEgyptianDigitsNoLink: bare digit strings that
// are not valid Egyptian international mobiles render no wa.me link
// in the footer.
func TestFX2S_R2B_L1_NonEgyptianDigitsNoLink(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	set := func(v string) {
		t.Helper()
		if err := e.store.SetSetting("store_whatsapp", v); err != nil {
			t.Fatalf("set store_whatsapp %q: %v", v, err)
		}
	}
	for _, in := range []string{
		"123456789",    // R2B-L1 headline: bare 9-digit string
		"012345",       // short 0… number
		"020123456789", // 12 digits but wrong shape (not 20 + 01…)
		"201991234567", // 12 digits, 20 prefix, operator digit 9
		"442071234567", // non-Egyptian (UK) international number
	} {
		set(in)
		_, body := e.get(anon, "/")
		if strings.Contains(body, "wa.me") {
			t.Fatalf("whatsapp %q: want no wa.me link, body has one: %q", in, truncate(body, 300))
		}
	}
}

// TestFX2S_R2B_L2_ParenthesizedNumberLinks: a parenthesized Egyptian
// number normalizes to the international wa.me link, and the
// previously-passing forms are unchanged.
func TestFX2S_R2B_L2_ParenthesizedNumberLinks(t *testing.T) {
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
		{"(010) 0123-4567", "https://wa.me/201001234567"},
		{"(010)01234567", "https://wa.me/201001234567"},
		{"01001234567", "https://wa.me/201001234567"},
		{"+201001234567", "https://wa.me/201001234567"},
		{"https://wa.me/201001234567", "https://wa.me/201001234567"},
		{"call me 123456789", ""},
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
	}
}
