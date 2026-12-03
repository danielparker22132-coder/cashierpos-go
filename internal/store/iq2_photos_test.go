// Package store — IQ2 photo pins (FX5 P2: bundled product + banner photos).
//
// Fail-before pins (FAIL on the P1 tree, PASS on the P2 tree):
//   TestIQ2_SeedProductsHavePhotos, TestIQ2_SeedSlidesHaveBannerPhotos,
//   TestIQ2_ProductImageURLRelativeAccepted.
// The seed only fills a FRESH database (the established pattern — the
// live DB resets on every deploy); a pre-existing database keeps the
// admin's own photos, settable through the product/slide forms. No
// backfill migration: one that re-added photos on every open would
// resurrect a photo the admin deliberately cleared.
package store

import (
	"testing"

	"cashierpos-go/internal/money"
)

// iq2SeedPhotos maps each seeded product barcode to its bundled photo.
var iq2SeedPhotos = map[string]string{
	"6220000010001": "/static/img/iphone-15-pro.jpg",
	"6220000010002": "/static/img/iphone-13.jpg",
	"6220000010003": "/static/img/galaxy-s24.jpg",
	"6220000010004": "/static/img/galaxy-a55.jpg",
	"6220000010005": "/static/img/redmi-note-13.jpg",
	"6220000010006": "/static/img/oppo-reno-11.jpg",
	"6220000010007": "/static/img/airpods-pro.jpg",
	"6220000010008": "/static/img/anker-earbuds.jpg",
	"6220000010009": "/static/img/charger-25w.jpg",
	"6220000010010": "/static/img/power-bank.jpg",
	"6220000010011": "/static/img/phone-case.jpg",
	"6220000010012": "/static/img/screen-protector.jpg",
	"6220000010013": "/static/img/smartwatch.jpg",
}

// TestIQ2_SeedProductsHavePhotos — every seeded catalog product carries
// its bundled /static/img/... photo. On the P1 tree ImageURL is "" for
// all 13, so this FAILS there.
func TestIQ2_SeedProductsHavePhotos(t *testing.T) {
	s := testStore(t)
	rows, err := s.DB.Query(`SELECT Barcode, ImageURL FROM Products ORDER BY Barcode`)
	if err != nil {
		t.Fatalf("seed products: %v", err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var barcode, imageURL string
		if err := rows.Scan(&barcode, &imageURL); err != nil {
			t.Fatalf("seed products scan: %v", err)
		}
		got[barcode] = imageURL
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("seed products rows: %v", err)
	}
	if len(got) != len(iq2SeedPhotos) {
		t.Fatalf("IQ2: fresh DB has %d products, want %d seeded catalog rows", len(got), len(iq2SeedPhotos))
	}
	for barcode, want := range iq2SeedPhotos {
		if got[barcode] != want {
			t.Fatalf("IQ2: product %s ImageURL = %q, want %q", barcode, got[barcode], want)
		}
	}
}

// TestIQ2_SeedSlidesHaveBannerPhotos — the three seed slides carry the
// bundled banner photos. On the P1 tree ImageURL is "" for all 3, so
// this FAILS there.
func TestIQ2_SeedSlidesHaveBannerPhotos(t *testing.T) {
	s := testStore(t)
	slides := s.ListHomeSlides()
	if len(slides) != 3 {
		t.Fatalf("IQ2: fresh DB has %d home slides, want 3", len(slides))
	}
	for i, want := range []string{"/static/img/banner-1.jpg", "/static/img/banner-2.jpg", "/static/img/banner-3.jpg"} {
		if slides[i].ImageURL != want {
			t.Fatalf("IQ2: slide %d (%s) ImageURL = %q, want %q", i+1, slides[i].Title, slides[i].ImageURL, want)
		}
	}
}

// TestIQ2_ProductImageURLRelativeAccepted — the product validator accepts
// a site-relative bundled photo path (mirroring ValidateHomeSlide) and
// still accepts https URLs and rejects javascript: / bare words. On the
// P1 tree the relative path FAILS validation, so this FAILS there.
func TestIQ2_ProductImageURLRelativeAccepted(t *testing.T) {
	base := ProductInput{
		Name: "x", BuyPrice: 100, BulkPrice: 100,
		WholesalePrice: 100, RetailPrice: 100,
	}
	cases := []struct {
		url  string
		want bool // true = accepted
	}{
		{"/static/img/iphone-13.jpg", true},
		{"https://example.com/x.jpg", true},
		{"", true},
		{"javascript:alert(1)", false},
		{"images/x.jpg", false},
		{"ftp://example.com/x.jpg", false},
	}
	for _, c := range cases {
		in := base
		in.ImageURL = c.url
		err := validateProductInput(in)
		if c.want && err != nil {
			t.Fatalf("IQ2: ImageURL %q rejected: %v", c.url, err)
		}
		if !c.want && err == nil {
			t.Fatalf("IQ2: ImageURL %q accepted, want rejection", c.url)
		}
	}
	// The seeded values must also pass the store-layer price rules
	// untouched (guard: the ImageURL change must not disturb them).
	if err := validateProductPrices(money.Cents(100), money.Cents(100), money.Cents(100), money.Cents(100)); err != nil {
		t.Fatalf("IQ2: price guard: %v", err)
	}
}
