// Package web_test — IQ2 photo pins (FX5 P2: bundled product + banner photos).
//
// Fail-before pins (FAIL on the P1 tree, PASS on the P2 tree):
//   TestIQ2_HomeRendersAllProductPhotos, TestIQ2_BundledPhotosServe200,
//   TestIQ2_SlidesRenderBannerPhotos.
// Every photo is a real, visually verified product/shop photo bundled
// under internal/web/static/img/ (see review/iq/P2-RECORD.md for the
// source, licence and exact-vs-sibling record of each file). No card
// may render the "لا توجد صورة" fallback, and no slide may render the
// store-name tile.
package web_test

import (
	"strings"
	"testing"
)

// iq2PhotoFiles lists every bundled photo: the 13 product photos and
// the 3 hero banners.
var iq2PhotoFiles = []string{
	"iphone-15-pro.jpg", "iphone-13.jpg", "galaxy-s24.jpg", "galaxy-a55.jpg",
	"redmi-note-13.jpg", "oppo-reno-11.jpg", "airpods-pro.jpg", "anker-earbuds.jpg",
	"charger-25w.jpg", "power-bank.jpg", "phone-case.jpg", "screen-protector.jpg",
	"smartwatch.jpg", "banner-1.jpg", "banner-2.jpg", "banner-3.jpg",
}

// TestIQ2_HomeRendersAllProductPhotos — the home page renders an <img>
// for every seeded product and no "لا توجد صورة" fallback anywhere.
// On the P1 tree all 13 cards render the fallback, so this FAILS there.
func TestIQ2_HomeRendersAllProductPhotos(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	body := iq1Fetch(t, e, anon, "/")
	if strings.Contains(body, "لا توجد صورة") {
		t.Fatalf("IQ2: home still renders the لا توجد صورة fallback (a card has no photo)")
	}
	for _, f := range iq2PhotoFiles[:13] {
		want := `src="/static/img/` + f + `"`
		if !strings.Contains(body, want) {
			t.Fatalf("IQ2: home has no product image %s", want)
		}
	}
}

// TestIQ2_BundledPhotosServe200 — every bundled photo serves 200 as a
// real JPEG (magic bytes FF D8 FF, >10KB — no empty/corrupt file).
// On the P1 tree the img/ directory does not exist (404), so this
// FAILS there.
func TestIQ2_BundledPhotosServe200(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	for _, f := range iq2PhotoFiles {
		path := "/static/img/" + f
		code, s := e.get(anon, path)
		body := []byte(s)
		if code != 200 {
			t.Fatalf("IQ2: GET %s: status = %d, want 200", path, code)
		}
		if len(body) < 10*1024 {
			t.Fatalf("IQ2: %s is %d bytes, want a real photo (>10KB)", path, len(body))
		}
		if len(body) < 3 || body[0] != 0xFF || body[1] != 0xD8 || body[2] != 0xFF {
			t.Fatalf("IQ2: %s is not a JPEG (magic % x)", path, body[:3])
		}
	}
}

// TestIQ2_SlidesRenderBannerPhotos — the hero slider renders the three
// bundled banner images (no store-name tile fallback). On the P1 tree
// the slides have no ImageURL, so this FAILS there.
func TestIQ2_SlidesRenderBannerPhotos(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	body := iq1Fetch(t, e, anon, "/")
	for _, f := range []string{"banner-1.jpg", "banner-2.jpg", "banner-3.jpg"} {
		want := `src="/static/img/` + f + `"`
		if !strings.Contains(body, want) {
			t.Fatalf("IQ2: hero slider has no banner image %s", want)
		}
	}
}
