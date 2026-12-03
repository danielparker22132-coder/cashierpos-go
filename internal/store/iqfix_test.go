// IQ fix-round pins (2026-12-02), store package.
package store

import "testing"

// TestIQFix_L12_ProtocolRelativeImageRejected: a value starting with
// "//" is a protocol-relative external URL, not a site path — both
// validators must refuse it (IQ-L12). A single leading "/" stays
// accepted, as do https URLs.
func TestIQFix_L12_ProtocolRelativeImageRejected(t *testing.T) {
	// Slides validator: image and link URLs alike.
	slideCases := []struct {
		sl   HomeSlide
		want bool // true = accepted
	}{
		{HomeSlide{Title: "x", ImageURL: "//evil.com/x.jpg"}, false},
		{HomeSlide{Title: "x", LinkURL: "//evil.com/x.jpg"}, false},
		{HomeSlide{Title: "x", ImageURL: "/static/img/banner-1.jpg"}, true},
		{HomeSlide{Title: "x", LinkURL: "/?category=موبايلات"}, true},
		{HomeSlide{Title: "x", ImageURL: "https://example.com/x.jpg"}, true},
		{HomeSlide{Title: "x", ImageURL: ""}, true},
	}
	for _, c := range slideCases {
		err := ValidateHomeSlide(c.sl)
		if c.want && err != nil {
			t.Fatalf("ValidateHomeSlide(%+v) rejected: %v", c.sl, err)
		}
		if !c.want && err == nil {
			t.Fatalf("ValidateHomeSlide(%+v) accepted, want rejection", c.sl)
		}
	}
	// Product validator: same rule for ImageURL.
	base := ProductInput{
		Name: "x", BuyPrice: 100, BulkPrice: 100,
		WholesalePrice: 100, RetailPrice: 100,
	}
	for _, c := range []struct {
		url  string
		want bool
	}{
		{"//evil.com/x.jpg", false},
		{"/static/img/iphone-13.jpg", true},
		{"https://example.com/x.jpg", true},
		{"", true},
	} {
		in := base
		in.ImageURL = c.url
		err := validateProductInput(in)
		if c.want && err != nil {
			t.Fatalf("product ImageURL %q rejected: %v", c.url, err)
		}
		if !c.want && err == nil {
			t.Fatalf("product ImageURL %q accepted, want rejection", c.url)
		}
	}
}
