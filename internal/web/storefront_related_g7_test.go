// Package web_test — Lane G7: related products on the store product page.
//
// Drives the real HTTP server (httptest) against a fresh DB per test.
// A product page shows a "منتجات مشابهة" section of same-category
// siblings (newest first, capped at 4, viewed product excluded) built
// from the shared home-page product card; a product with no
// same-category siblings renders no related section at all.
package web_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// g7SeedProduct inserts one visible catalog product directly with SQL
// (same shape as storefrontSeed: active, not weighted, no expiry,
// MinQuantity 5 milliunits so MinQtyUnits == 0). qty is in milliunits
// (10000 == 10 units). Returns the product id.
func g7SeedProduct(t *testing.T, e *e2eEnv, name, cat string, retail, qty int64) int64 {
	t.Helper()
	res, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Category,Supplier,BuyPrice,RetailPrice,
		WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,ExpiryDate,IsWeighted,IsActive,CreatedDate)
		VALUES(?,?,?,?,?,?,?,?,5,'قطعة','',0,1,?)`,
		name, cat, "مورد سري", retail, retail, retail, retail, qty, store.Today())
	if err != nil {
		t.Fatalf("seed product %s: %v", name, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// (a) A product page with same-category siblings renders a related
// section listing them, newest first, capped at 4; (b) the viewed
// product itself is NOT in the related list; (d) the related links
// point at real product pages. A stock-0 sibling renders out of stock
// with a disabled Add button, never as buyable.
func TestStoreProduct_RelatedProducts(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	viewed := g7SeedProduct(t, e, "هاتف G7 الرئيسي", "موبايلات G7", 5000, 10000)
	// Six same-category siblings, inserted oldest → newest; the newest
	// (أ6) is stock-0 so its card must show «نفذت الكمية».
	names := []string{"هاتف G7 أ1", "هاتف G7 أ2", "هاتف G7 أ3", "هاتف G7 أ4", "هاتف G7 أ5", "هاتف G7 أ6"}
	sibs := make([]int64, 0, len(names))
	for i, name := range names {
		qty := int64(10000)
		if i == len(names)-1 {
			qty = 0
		}
		sibs = append(sibs, g7SeedProduct(t, e, name, "موبايلات G7", 4000+int64(i)*100, qty))
	}
	other := g7SeedProduct(t, e, "سماعة G7", "إكسسوارات G7", 900, 10000)

	code, body := e.get(anon, "/store/product/"+strconv.FormatInt(viewed, 10))
	if code != http.StatusOK {
		t.Fatalf("GET viewed product: want 200, got %d body=%q", code, truncate(body, 200))
	}
	if !strings.Contains(body, "منتجات مشابهة") || !strings.Contains(body, "store-related") {
		t.Fatalf("product page with siblings renders no related section, body=%q", truncate(body, 400))
	}
	// (b) The viewed product itself is never a related link: the detail
	// page links to itself nowhere, so any such href is a related card.
	if strings.Contains(body, "/store/product/"+strconv.FormatInt(viewed, 10)) {
		t.Fatalf("related section links the viewed product itself")
	}
	// Cap 4, newest first: أ6..أ3 shown, أ2/أ1 cut off.
	if n := strings.Count(body, `class="store-card"`); n != 4 {
		t.Fatalf("related cards = %d, want 4 (cap)", n)
	}
	for _, name := range []string{"هاتف G7 أ6", "هاتف G7 أ5", "هاتف G7 أ4", "هاتف G7 أ3"} {
		if !strings.Contains(body, name) {
			t.Fatalf("related section missing sibling %q", name)
		}
	}
	for _, name := range []string{"هاتف G7 أ2", "هاتف G7 أ1"} {
		if strings.Contains(body, name) {
			t.Fatalf("related section shows sibling %q beyond the cap of 4", name)
		}
	}
	prev := -1
	for _, name := range []string{"هاتف G7 أ6", "هاتف G7 أ5", "هاتف G7 أ4", "هاتف G7 أ3"} {
		idx := strings.Index(body, name)
		if idx <= prev {
			t.Fatalf("related order wrong around %q (want newest first)", name)
		}
		prev = idx
	}
	// A different-category product is never related, by name or by link.
	if strings.Contains(body, "سماعة G7") || strings.Contains(body, "/store/product/"+strconv.FormatInt(other, 10)) {
		t.Fatalf("related section shows the other-category product")
	}
	// Stock-0 sibling renders out of stock with a disabled Add button.
	if !strings.Contains(body, "نفذت الكمية") {
		t.Fatalf("stock-0 sibling card must show نفذت الكمية")
	}
	if !strings.Contains(body, `data-add-to-cart="`+strconv.FormatInt(sibs[5], 10)+`" disabled`) {
		t.Fatalf("stock-0 sibling card must have a disabled Add button")
	}
	// (d) Every shown related link points at a real product page:
	// extract the hrefs the page actually renders in the related
	// section (not URLs constructed from seeded IDs) and GET those.
	// The distinct IDs must be exactly the shown set (sibs[2:]).
	secStart := strings.Index(body, `aria-label="منتجات مشابهة"`)
	if secStart < 0 {
		t.Fatal("related section missing for href extraction")
	}
	sec := body[secStart:]
	if end := strings.Index(sec, "</section>"); end >= 0 {
		sec = sec[:end]
	}
	seen := map[int64]bool{}
	for {
		i := strings.Index(sec, `href="/store/product/`)
		if i < 0 {
			break
		}
		sec = sec[i+len(`href="/store/product/`):]
		j := strings.Index(sec, `"`)
		if j < 0 {
			t.Fatal("unterminated related href")
		}
		id, err := strconv.ParseInt(sec[:j], 10, 64)
		if err != nil {
			t.Fatalf("related href has non-numeric id %q", sec[:j])
		}
		sec = sec[j:]
		if seen[id] {
			continue
		}
		seen[id] = true
		code, _ := e.get(anon, "/store/product/"+strconv.FormatInt(id, 10))
		if code != http.StatusOK {
			t.Fatalf("related link /store/product/%d: want 200, got %d", id, code)
		}
	}
	if len(seen) != len(sibs[2:]) {
		t.Fatalf("related section links %d distinct products, want %d", len(seen), len(sibs[2:]))
	}
	for _, id := range sibs[2:] {
		if !seen[id] {
			t.Fatalf("related section missing link to shown sibling %d", id)
		}
	}
}

// (c) A product with no same-category siblings renders no related
// section — no heading, no section markup, no cards, no placeholder.
func TestStoreProduct_NoRelatedWhenNoSiblings(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	id := g7SeedProduct(t, e, "وحيد G7", "فئة G7 وحيدة", 700, 10000)

	code, body := e.get(anon, "/store/product/"+strconv.FormatInt(id, 10))
	if code != http.StatusOK {
		t.Fatalf("GET lone product: want 200, got %d body=%q", code, truncate(body, 200))
	}
	for _, banned := range []string{"منتجات مشابهة", "store-related", "store-section-grid", `class="store-card"`} {
		if strings.Contains(body, banned) {
			t.Fatalf("lone product page renders related markup %q", banned)
		}
	}
}
