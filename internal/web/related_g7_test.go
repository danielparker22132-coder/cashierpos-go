// Package web — Lane G7 unit tests for relatedProducts (the helper
// behind the "منتجات مشابهة" section on the product detail page).
package web

import (
	"testing"

	"cashierpos-go/internal/store"
)

func g7Product(id int64, cat string) *store.StoreProduct {
	return &store.StoreProduct{ID: id, Name: "p", Category: cat}
}

func TestRelatedProducts(t *testing.T) {
	viewed := g7Product(10, "موبايلات")
	products := []*store.StoreProduct{
		g7Product(1, "موبايلات"),
		g7Product(2, "موبايلات"),
		g7Product(15, "إكسسوارات"), // highest ID: would displace a sibling if the category filter were missing
		g7Product(10, "موبايلات"), // the viewed product itself
		g7Product(11, "موبايلات"),
		g7Product(12, "موبايلات"),
		g7Product(13, "موبايلات"),
		g7Product(14, "موبايلات"),
	}
	got := relatedProducts(products, viewed)
	// Cap 4, newest first (highest ID first), viewed + other-category excluded.
	want := []int64{14, 13, 12, 11}
	if len(got) != len(want) {
		t.Fatalf("relatedProducts = %d items, want %d (%v)", len(got), len(want), want)
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("relatedProducts[%d].ID = %d, want %d (full=%v)", i, got[i].ID, id, got)
		}
	}

	// No same-category siblings → empty.
	if got := relatedProducts([]*store.StoreProduct{g7Product(10, "موبايلات"), g7Product(3, "إكسسوارات")}, viewed); len(got) != 0 {
		t.Fatalf("no siblings: relatedProducts = %v, want empty", got)
	}
	// Empty category never matches (an uncategorized product has no
	// "same category" to relate by).
	if got := relatedProducts(products, g7Product(99, "")); len(got) != 0 {
		t.Fatalf("empty category: relatedProducts = %v, want empty", got)
	}
	// Nil viewed → none.
	if got := relatedProducts(products, nil); len(got) != 0 {
		t.Fatalf("nil viewed: relatedProducts = %v, want empty", got)
	}
}
