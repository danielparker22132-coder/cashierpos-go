// Package web_test — Lane S1 (homepage structure, IQ-mobiles layout)
// tests: trust bar, bestseller/category sections, offers banner +
// offer filter, discount badge, FAQ + footer contacts from settings.
package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

// s1Seed inserts phone-shop products with unique names (the test DB
// already holds the 13-product seed catalog via store.Open -> seed()).
// Returns key -> ProductID.
func s1Seed(t *testing.T, e *e2eEnv) map[string]int64 {
	t.Helper()
	rows := []struct {
		key    string
		name   string
		cat    string
		buy    int64
		retail int64
		qty    int64 // milliunits
	}{
		{"iphone", "S1 iPhone 15 Pro", "موبايلات", 5800000, 6500000, 10000},
		{"samsung", "S1 Samsung A55", "موبايلات", 1650000, 1900000, 20000},
		{"airpods", "S1 AirPods Pro", "سماعات", 750000, 890000, 15000},
		{"watch", "S1 Smart Watch X", "ساعات ذكية", 150000, 220000, 20000},
		{"charger", "S1 Fast Charger 25W", "شواحن وباور بانك", 35000, 50000, 50000},
		{"cover", "S1 Protective Cover", "جرابات وحماية", 12000, 20000, 100000},
		{"screen", "S1 Glass Protector", "جرابات وحماية", 8000, 15000, 100000},
	}
	ids := map[string]int64{}
	for _, r := range rows {
		res, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Category,Supplier,BuyPrice,RetailPrice,
			WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,ExpiryDate,IsWeighted,IsActive,CreatedDate)
			VALUES(?,?,?,?,?,?,?,?,5,'قطعة','',0,1,?)`,
			r.name, r.cat, "مورد سري", r.buy, r.retail, r.retail, r.retail,
			r.qty, store.Today())
		if err != nil {
			t.Fatalf("seed product %s: %v", r.name, err)
		}
		id, _ := res.LastInsertId()
		ids[r.key] = id
	}
	return ids
}

// s1Section returns the HTML of the home section whose heading is title
// (from the heading to the section's close tag), "" when absent.
func s1Section(body, title string) string {
	i := strings.Index(body, title)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	j := strings.Index(rest, "</section>")
	if j < 0 {
		return rest
	}
	return rest[:j]
}

func TestStorefrontLaneS1_HomeSections(t *testing.T) {
	e := newEnv(t, false)
	// Assembler: lane S2 seeds a default FAQ on a fresh DB; this test
	// pins the no-FAQ branch, so clear the setting first (same pattern
	// as S2's DELETE FROM HomeSlides preambles).
	if _, err := e.store.DB.Exec(`DELETE FROM AppSettings WHERE Key='store_faq'`); err != nil {
		t.Fatalf("clear faq: %v", err)
	}
	ids := s1Seed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	// Trust bar (hotline cell absent: no store_hotline setting yet).
	for _, cell := range []string{"ضمان الوكيل", "منتجات أصلية", "شحن لكل المحافظات", "توصيل سريع", "الفروع"} {
		if !strings.Contains(body, cell) {
			t.Fatalf("trust bar missing %q", cell)
		}
	}
	if strings.Contains(body, "الخط الساخن") {
		t.Fatalf("hotline cell rendered with no store_hotline setting")
	}
	// Sections, each with a title + "عرض الكل". IQ-L6: on a fresh DB
	// with zero sales the bestsellers fallback is relabelled
	// "وصل حديثاً" — the "الأكثر مبيعاً" heading asserts a sales
	// ranking that does not exist yet.
	for _, title := range []string{"وصل حديثاً", "موبايلات Apple", "ساعات ذكية", "إيربودز", "موبايلات", "سماعات", "شواحن وباور بانك", "جرابات وحماية"} {
		if !strings.Contains(body, title) {
			t.Fatalf("home section %q missing", title)
		}
	}
	if !strings.Contains(body, "عرض الكل") {
		t.Fatalf("no عرض الكل link on home")
	}
	// G10: the Apple section's "عرض الكل" links to the Apple-only
	// filtered view (/?section=apple), NOT to the broad موبايلات
	// category — the old /?category=موبايلات link listed every phone.
	if apple := s1Section(body, "موبايلات Apple"); !strings.Contains(apple, `href="/?section=apple"`) {
		t.Fatalf("Apple section عرض الكل link is not /?section=apple: %q", truncate(apple, 400))
	}
	if buds := s1Section(body, "إيربودز"); !strings.Contains(buds, `href="/?section=earbuds"`) {
		t.Fatalf("earbuds section عرض الكل link is not /?section=earbuds: %q", truncate(buds, 400))
	}
	// Bestsellers fallback (no sales yet): newest in-stock product —
	// the last S1 insert — is in the relabelled "وصل حديثاً" section.
	bs := s1Section(body, "وصل حديثاً")
	if bs == "" {
		t.Fatalf("bestsellers section not found")
	}
	if !strings.Contains(bs, "S1 Glass Protector") {
		t.Fatalf("bestsellers fallback missing newest in-stock product: %q", truncate(bs, 400))
	}
	// Apple section holds the iPhone, earbuds section the AirPods.
	if apple := s1Section(body, "موبايلات Apple"); !strings.Contains(apple, "S1 iPhone 15 Pro") {
		t.Fatalf("Apple section missing iPhone: %q", truncate(apple, 400))
	}
	if buds := s1Section(body, "إيربودز"); !strings.Contains(buds, "S1 AirPods Pro") {
		t.Fatalf("earbuds section missing AirPods: %q", truncate(buds, 400))
	}
	// "ليه Elprof؟" renders; offers banner + FAQ do not (no offers,
	// no store_faq setting).
	if !strings.Contains(body, "ليه Elprof Store؟") {
		t.Fatalf("why-Elprof section missing")
	}
	if strings.Contains(body, "خصومات نهاية العام") || strings.Contains(body, "شوف العروض") {
		t.Fatalf("offers banner rendered with no offers")
	}
	if strings.Contains(body, "الأسئلة الشائعة") {
		t.Fatalf("FAQ rendered with no store_faq setting")
	}
	// No installment wording anywhere on the home page, no IQ contact
	// details, no IQ hotline.
	for _, bad := range []string{"قسط", "تقسيط", "16782", "قسط شهري"} {
		if strings.Contains(body, bad) {
			t.Fatalf("home contains forbidden %q", bad)
		}
	}
	// Footer contacts hidden when the settings are empty.
	if strings.Contains(body, "mailto:") || strings.Contains(body, "wa.me") {
		t.Fatalf("footer contact rendered with empty settings")
	}
	_ = ids
}

func TestStorefrontLaneS1_FilteredHomeHidesSections(t *testing.T) {
	e := newEnv(t, false)
	s1Seed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/?category="+url.QueryEscape("موبايلات"))
	if strings.Contains(body, "الأكثر مبيعاً") || strings.Contains(body, "وصل حديثاً") || strings.Contains(body, "موبايلات Apple") {
		t.Fatalf("category view renders home sections")
	}
	if !strings.Contains(body, "S1 iPhone 15 Pro") || strings.Contains(body, "S1 AirPods Pro") {
		t.Fatalf("category filter body wrong")
	}
	_, body = e.get(anon, "/?search="+url.QueryEscape("S1 iPhone"))
	if strings.Contains(body, "الأكثر مبيعاً") || strings.Contains(body, "وصل حديثاً") {
		t.Fatalf("search view renders home sections")
	}
}

func TestStorefrontLaneS1_OffersBannerBadgeAndFilter(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم S1 10%", "product_pct", "10", ids["iphone"])
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	// Offers banner shows only when an active offer exists.
	if !strings.Contains(body, "خصومات نهاية العام") || !strings.Contains(body, "شوف العروض") {
		t.Fatalf("offers banner missing with a live offer")
	}
	if !strings.Contains(body, "/?offer=1") {
		t.Fatalf("offers banner button does not link to /?offer=1")
	}
	// Discount % badge on the offer card (10% off 65000 -> 58500).
	if !strings.Contains(body, "خصم 10%") {
		t.Fatalf("discount badge خصم 10%% missing: %q", truncate(body, 500))
	}
	// Offer filter: only the offer product, sections hidden.
	_, body = e.get(anon, "/?offer=1")
	if !strings.Contains(body, "S1 iPhone 15 Pro") || strings.Contains(body, "S1 Samsung A55") {
		t.Fatalf("offer=1 body wrong: %q", truncate(body, 500))
	}
	if strings.Contains(body, "الأكثر مبيعاً") || strings.Contains(body, "وصل حديثاً") {
		t.Fatalf("offer view renders home sections")
	}
}

func TestStorefrontLaneS1_BestsellersRankedBySales(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	// iPhone sells 5 units, Samsung 2; a 4-unit return on the iPhone
	// leaves it net 1 — Samsung must rank first. A canceled invoice
	// with a huge quantity for the charger must not RANK at all:
	// R2-L2 (coordinator ruling — RULE CHANGE, reverses the
	// fix-round-1 B-L4 top-up rule): a ranked list shows ONLY ranked
	// products, so the charger must not appear in the section at all.
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.store.DB.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO Invoices(InvoiceNumber,IsCanceled,InvoiceDate) VALUES(1,0,?)`, store.Today())
	mustExec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(1,?, 'S1 iPhone 15 Pro',5000,6500000,5800000,32500000)`, ids["iphone"])
	mustExec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(1,?, 'S1 Samsung A55',2000,1900000,1650000,3800000)`, ids["samsung"])
	mustExec(`INSERT INTO Returns(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,TotalRefund,ReturnDate)
		VALUES(1,?, 'S1 iPhone 15 Pro',4000,6500000,26000000,?)`, ids["iphone"], store.Today())
	mustExec(`INSERT INTO Invoices(InvoiceNumber,IsCanceled,InvoiceDate) VALUES(2,1,?)`, store.Today())
	mustExec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(2,?, 'S1 Fast Charger 25W',999000,50000,35000,49950000)`, ids["charger"])
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	bs := s1Section(body, "الأكثر مبيعاً")
	if bs == "" {
		t.Fatalf("bestsellers section not found")
	}
	iSam := strings.Index(bs, "S1 Samsung A55")
	iPho := strings.Index(bs, "S1 iPhone 15 Pro")
	if iSam < 0 || iPho < 0 || iSam > iPho {
		t.Fatalf("bestsellers order wrong (Samsung must precede iPhone): %q", truncate(bs, 600))
	}
	if strings.Contains(bs, "S1 Fast Charger 25W") {
		t.Fatalf("canceled-invoice product appears in ranked bestsellers (R2-L2 ranked-only): %q", truncate(bs, 600))
	}
	// R2-L2: exactly the ranked products, no fillers.
	if n := strings.Count(bs, `class="store-card"`); n != 2 {
		t.Fatalf("ranked bestsellers must show exactly the 2 ranked products, got %d cards: %q", n, truncate(bs, 600))
	}
}

// TestIQFix_R2L2_RankedOnlyBestsellers pins the R2-L2 rule: a ranked
// bestsellers section shows ONLY ranked products (1 sale → exactly
// 1 card under "الأكثر مبيعاً"); with zero sales the "وصل حديثاً"
// fallback keeps the newest 8.
func TestIQFix_R2L2_RankedOnlyBestsellers(t *testing.T) {
	// 0 sales: fallback heading + 8 newest cards.
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if strings.Contains(body, "الأكثر مبيعاً") {
		t.Fatalf("fresh DB renders a sales ranking with zero sales")
	}
	bs := s1Section(body, "وصل حديثاً")
	if bs == "" {
		t.Fatalf("fallback section not found")
	}
	if n := strings.Count(bs, `class="store-card"`); n != 8 {
		t.Fatalf("unranked fallback must show 8 newest cards, got %d: %q", n, truncate(bs, 600))
	}
	// 1 sale: exactly 1 card under "الأكثر مبيعاً", and it is the
	// product that sold.
	if _, err := e.store.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,IsCanceled,InvoiceDate) VALUES(1,0,?)`, store.Today()); err != nil {
		t.Fatalf("invoice: %v", err)
	}
	if _, err := e.store.DB.Exec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(1,?, 'S1 iPhone 15 Pro',1000,6500000,5800000,6500000)`, ids["iphone"]); err != nil {
		t.Fatalf("invoice detail: %v", err)
	}
	_, body = e.get(anon, "/")
	bs = s1Section(body, "الأكثر مبيعاً")
	if bs == "" {
		t.Fatalf("ranked bestsellers section not found after 1 sale")
	}
	if n := strings.Count(bs, `class="store-card"`); n != 1 {
		t.Fatalf("1 sale must show exactly 1 card under الأكثر مبيعاً, got %d: %q", n, truncate(bs, 600))
	}
	if !strings.Contains(bs, "S1 iPhone 15 Pro") {
		t.Fatalf("the 1 card must be the sold iPhone: %q", truncate(bs, 600))
	}
}

func TestStorefrontLaneS1_FAQAndFooterContacts(t *testing.T) {
	e := newEnv(t, false)
	s1Seed(t, e)
	anon := newClient(t, true)
	// FAQ renders from the store_faq setting (S2's contract).
	if err := e.store.SetSetting("store_faq",
		`[{"q":"هل التوصيل مجاني؟","a":"التوصيل مجاني في نجع حمادي."},{"q":"هل الدفع عند الاستلام متاح؟","a":"نعم، كاش أو محفظة إلكترونية."}]`); err != nil {
		t.Fatalf("set faq: %v", err)
	}
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "الأسئلة الشائعة") || !strings.Contains(body, "هل التوصيل مجاني؟") ||
		!strings.Contains(body, "التوصيل مجاني في نجع حمادي.") {
		t.Fatalf("FAQ not rendered from setting: %q", truncate(body, 500))
	}
	// Footer + trust-bar contacts appear once their settings are set.
	if err := e.store.SetSetting("store_hotline", "01234567890"); err != nil {
		t.Fatalf("set hotline: %v", err)
	}
	if err := e.store.SetSetting("store_email", "s1@example.com"); err != nil {
		t.Fatalf("set email: %v", err)
	}
	if err := e.store.SetSetting("store_whatsapp", "01234567890"); err != nil {
		t.Fatalf("set whatsapp: %v", err)
	}
	_, body = e.get(anon, "/")
	if !strings.Contains(body, "الخط الساخن") || !strings.Contains(body, "01234567890") {
		t.Fatalf("hotline not rendered after setting it")
	}
	if !strings.Contains(body, "mailto:s1@example.com") {
		t.Fatalf("footer email link missing")
	}
	// FX-S R1 (B-M4): a bare local number is normalized to
	// international form — 01234567890 becomes wa.me/201234567890,
	// not the unroutable wa.me/01234567890.
	if !strings.Contains(body, "https://wa.me/201234567890") {
		t.Fatalf("footer WhatsApp link missing (phone -> wa.me/20…)")
	}
	// Unparseable FAQ renders nothing (no placeholder text).
	if err := e.store.SetSetting("store_faq", `{not json`); err != nil {
		t.Fatalf("set bad faq: %v", err)
	}
	_, body = e.get(anon, "/")
	if strings.Contains(body, "الأسئلة الشائعة") {
		t.Fatalf("FAQ rendered from unparseable setting")
	}
}

func TestStorefrontLaneS1_DiscountPctUnit(t *testing.T) {
	// discountPct via the live offer path is covered above; here the
	// no-discount card must carry no badge at all.
	e := newEnv(t, false)
	s1Seed(t, e)
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if strings.Contains(body, "store-discount-badge") {
		t.Fatalf("discount badge rendered with no offers")
	}
	// The handler + templates must still answer every store page
	// (footer fields come from storePageData on all of them).
	for _, p := range []string{"/", "/store", "/returns.html", "/privacy.html"} {
		code, _ := e.get(anon, p)
		if code != http.StatusOK {
			t.Fatalf("GET %s: status %d", p, code)
		}
	}
}
