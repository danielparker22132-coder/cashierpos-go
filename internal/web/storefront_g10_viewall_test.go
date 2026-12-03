// Package web_test — Lane G10 (view-all links on name-matched sections).
//
// G10: the "عرض الكل" link of the two name-matched home sections
// pointed at the broad category — Apple linked to /?category=موبايلات
// (ALL phones) and إيربودز to /?category=سماعات (ALL headphones).
// The fix links each to its own filtered view (/?section=apple /
// ?section=earbuds) whose grid shows only that section's products,
// using the same predicates buildHomeSections uses. A ?search= link
// could not express them: each predicate is an OR over needles in
// two languages (iphone/apple/ابل, airpods/إيربودز).
package web_test

import (
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// g10Insert adds one product directly (same shape as s1Seed).
func g10Insert(t *testing.T, e *e2eEnv, name, cat string, retail int64) {
	t.Helper()
	if _, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Category,Supplier,BuyPrice,RetailPrice,
		WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,ExpiryDate,IsWeighted,IsActive,CreatedDate)
		VALUES(?,?,?,?,?,?,?,?,5,'قطعة','',0,1,?)`,
		name, cat, "مورد سري", retail, retail, retail, retail,
		10000, store.Today()); err != nil {
		t.Fatalf("insert product %s: %v", name, err)
	}
}

// g10SectionHref extracts the "عرض الكل" href of the home section
// whose heading is title, "" when the section/link is absent. It
// anchors on the section heading (<h2>title</h2>): the bare title
// also appears in the category-chip nav above the sections, so a
// plain Index would return a chip's href instead.
func g10SectionHref(body, title string) string {
	i := strings.Index(body, "<h2>"+title+"</h2>")
	if i < 0 {
		return ""
	}
	rest := body[i:]
	j := strings.Index(rest, `href="`)
	if j < 0 {
		return ""
	}
	rest = rest[j+len(`href="`):]
	k := strings.Index(rest, `"`)
	if k < 0 {
		return ""
	}
	return rest[:k]
}

// g10Home fetches the home page and returns its body.
func g10Home(t *testing.T, e *e2eEnv) string {
	t.Helper()
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	return body
}

// TestG10SectionViewAllResolves is the end-to-end pin (a)/(b): take
// the exact AllHref the home page renders for each name-matched
// section, follow it, and assert the landing grid lists ONLY that
// section's products.
func TestG10SectionViewAllResolves(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	home := g10Home(t, e)
	for _, tc := range []struct {
		title string
		want  []string // must be listed
		ban   []string // must NOT be listed
	}{
		{"موبايلات Apple", []string{"iPhone 15 Pro", "iPhone 13"},
			[]string{"Samsung Galaxy S24", "Samsung Galaxy A55", "Xiaomi Redmi Note 13", "Oppo Reno 11", "AirPods Pro", "سماعة بلوتوث Anker", "ساعة ذكية", "شاحن سريع 25W"}},
		{"إيربودز", []string{"AirPods Pro"},
			[]string{"سماعة بلوتوث Anker", "iPhone 15 Pro", "iPhone 13", "Samsung Galaxy S24", "ساعة ذكية", "شاحن سريع 25W"}},
	} {
		href := g10SectionHref(home, tc.title)
		if href == "" {
			t.Fatalf("section %q has no عرض الكل link on home", tc.title)
		}
		_, body := e.get(anon, href)
		for _, w := range tc.want {
			if !strings.Contains(body, w) {
				t.Fatalf("section %q view-all %q missing product %q", tc.title, href, w)
			}
		}
		for _, b := range tc.ban {
			if strings.Contains(body, b) {
				t.Fatalf("section %q view-all %q lists non-section product %q", tc.title, href, b)
			}
		}
		// A filtered view, not the home page: no home sections render
		// above the grid.
		if strings.Contains(body, "موبايلات Apple") || strings.Contains(body, "وصل حديثاً") {
			t.Fatalf("section %q view-all %q still renders home sections", tc.title, href)
		}
	}
}

func TestG10SectionAppleView(t *testing.T) {
	e := newEnv(t, false)
	// Arabic-named Apple phone + an Apple-named product in the WRONG
	// category (a watch must not leak into the Apple-phones view).
	g10Insert(t, e, "ابل ايفون 17 برو", "موبايلات", 7000000)
	g10Insert(t, e, "Apple Watch SE", "ساعات ذكية", 300000)
	anon := newClient(t, true)
	_, body := e.get(anon, "/?section=apple")
	for _, w := range []string{"iPhone 15 Pro", "iPhone 13", "ابل ايفون 17 برو"} {
		if !strings.Contains(body, w) {
			t.Fatalf("/?section=apple missing Apple product %q", w)
		}
	}
	for _, b := range []string{"Samsung Galaxy S24", "Samsung Galaxy A55", "Xiaomi Redmi Note 13", "Oppo Reno 11", "AirPods Pro", "سماعة بلوتوث Anker", "Apple Watch SE", "ساعة ذكية"} {
		if strings.Contains(body, b) {
			t.Fatalf("/?section=apple lists non-Apple product %q", b)
		}
	}
}

func TestG10SectionEarbudsView(t *testing.T) {
	e := newEnv(t, false)
	// Arabic-named earbuds + an AirPods-named product in the WRONG
	// category (a case must not leak into the earbuds view).
	g10Insert(t, e, "إيربودز برو", "سماعات", 950000)
	g10Insert(t, e, "AirPods Case", "جرابات وحماية", 50000)
	anon := newClient(t, true)
	_, body := e.get(anon, "/?section=earbuds")
	for _, w := range []string{"AirPods Pro", "إيربودز برو"} {
		if !strings.Contains(body, w) {
			t.Fatalf("/?section=earbuds missing earbuds product %q", w)
		}
	}
	for _, b := range []string{"سماعة بلوتوث Anker", "AirPods Case", "iPhone 15 Pro", "iPhone 13", "Samsung Galaxy S24", "ساعة ذكية"} {
		if strings.Contains(body, b) {
			t.Fatalf("/?section=earbuds lists non-earbuds product %q", b)
		}
	}
}

// TestG10OtherSectionsUnchanged pins (c): the plain-category
// sections keep their /?category= links and behaviour, and an
// unknown ?section= value falls back to the unfiltered home.
func TestG10OtherSectionsUnchanged(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	home := g10Home(t, e)
	// html/template escapes the "+" QueryEscape puts in a space's
	// place as &#43; inside the href attribute; normalise it back
	// before comparing (the link target is the same either way).
	normalise := func(h string) string { return strings.ReplaceAll(h, "&#43;", "+") }
	for title, href := range map[string]string{
		"موبايلات":        "/?category=%D9%85%D9%88%D8%A8%D8%A7%D9%8A%D9%84%D8%A7%D8%AA",
		"سماعات":          "/?category=%D8%B3%D9%85%D8%A7%D8%B9%D8%A7%D8%AA",
		"ساعات ذكية":      "/?category=%D8%B3%D8%A7%D8%B9%D8%A7%D8%AA+%D8%B0%D9%83%D9%8A%D8%A9",
		"شواحن وباور بانك": "/?category=%D8%B4%D9%88%D8%A7%D8%AD%D9%86+%D9%88%D8%A8%D8%A7%D9%88%D8%B1+%D8%A8%D8%A7%D9%86%D9%83",
		"جرابات وحماية":   "/?category=%D8%AC%D8%B1%D8%A7%D8%A8%D8%A7%D8%AA+%D9%88%D8%AD%D9%85%D8%A7%D9%8A%D8%A9",
	} {
		if got := normalise(g10SectionHref(home, title)); got != href {
			t.Fatalf("section %q AllHref = %q, want %q", title, got, href)
		}
	}
	// /?category=موبايلات still lists ALL phones (the old Apple-link
	// target, now only the موبايلات section's link).
	_, body := e.get(anon, "/?category=%D9%85%D9%88%D8%A8%D8%A7%D9%8A%D9%84%D8%A7%D8%AA")
	for _, w := range []string{"iPhone 15 Pro", "iPhone 13", "Samsung Galaxy S24", "Samsung Galaxy A55", "Xiaomi Redmi Note 13", "Oppo Reno 11"} {
		if !strings.Contains(body, w) {
			t.Fatalf("/?category=موبايلات missing phone %q", w)
		}
	}
	if strings.Contains(body, "AirPods Pro") {
		t.Fatalf("/?category=موبايلات lists a headphone")
	}
	// Unknown ?section= value: unfiltered home (no crash, no empty
	// grid) — same fallback as an unparseable sort/maxPrice.
	_, body = e.get(anon, "/?section=banana")
	for _, w := range []string{"iPhone 15 Pro", "Samsung Galaxy S24", "AirPods Pro", "موبايلات Apple"} {
		if !strings.Contains(body, w) {
			t.Fatalf("/?section=banana missing %q (unknown section must not filter)", w)
		}
	}
}

// TestG10SectionComposition (R1-A F2): the ?section= filter composes
// with the other filters as AND. A section view further narrowed by
// search shows only the intersection, with no home sections above it.
func TestG10SectionComposition(t *testing.T) {
	e := newEnv(t, false)
	anon := newClient(t, true)
	// ?section=apple & search=Samsung: no Apple phone is a Samsung —
	// the grid is empty and the empty-grid message renders.
	_, body := e.get(anon, "/?section=apple&search=Samsung")
	for _, b := range []string{"iPhone 15 Pro", "iPhone 13", "Samsung Galaxy S24", "موبايلات Apple", "وصل حديثاً"} {
		if strings.Contains(body, b) {
			t.Fatalf("/?section=apple&search=Samsung shows %q", b)
		}
	}
	if !strings.Contains(body, "لا توجد منتجات متاحة حالياً.") {
		t.Fatalf("/?section=apple&search=Samsung must render the empty-grid message")
	}
	// ?section=apple & search=iPhone: the intersection — both iPhones,
	// no Samsung, and still no home sections above the grid.
	_, body = e.get(anon, "/?section=apple&search=iPhone")
	for _, w := range []string{"iPhone 15 Pro", "iPhone 13"} {
		if !strings.Contains(body, w) {
			t.Fatalf("/?section=apple&search=iPhone missing Apple product %q", w)
		}
	}
	for _, b := range []string{"Samsung Galaxy S24", "موبايلات Apple", "وصل حديثاً"} {
		if strings.Contains(body, b) {
			t.Fatalf("/?section=apple&search=iPhone shows %q", b)
		}
	}
}
