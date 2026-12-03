// Package web_test — Lane S2 (Elprof) pins: admin-settable home
// slides (seed defaults, home render, fallback to the lane M offer
// slides, admin-only CRUD + validation), FAQ JSON validation, and
// contact-settings save/load.
package web_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestLaneS2_SeedDefaults(t *testing.T) {
	e := newEnv(t, false)
	slides := e.store.ListActiveHomeSlides()
	if len(slides) != 3 {
		t.Fatalf("fresh DB active slides = %d, want 3: %+v", len(slides), slides)
	}
	wantTitles := []string{"أحدث الموبايلات", "سماعات أصلية", "توصيل مجاني في نجع حمادي"}
	for i, want := range wantTitles {
		if slides[i].Title != want {
			t.Fatalf("slide %d title = %q, want %q", i, slides[i].Title, want)
		}
		if slides[i].SortOrder != i+1 {
			t.Fatalf("slide %d sort = %d, want %d", i, slides[i].SortOrder, i+1)
		}
	}
	if slides[0].LinkURL != "/?category=موبايلات" {
		t.Fatalf("slide 0 link = %q, want /?category=موبايلات", slides[0].LinkURL)
	}
	// No installment wording in any seed slide.
	for _, sl := range slides {
		if strings.Contains(sl.Title, "قسط") || strings.Contains(sl.Subtitle, "قسط") ||
			strings.Contains(sl.Title, "تقسيط") || strings.Contains(sl.Subtitle, "تقسيط") {
			t.Fatalf("seed slide carries installment wording: %+v", sl)
		}
	}
	// FAQ seed: 6 real answers, no invented contact values.
	faq := e.store.GetFAQ()
	if len(faq) != 6 {
		t.Fatalf("seed FAQ items = %d, want 6: %+v", len(faq), faq)
	}
	if faq[0].Q != "هل المنتجات أصلية؟" {
		t.Fatalf("FAQ[0].Q = %q", faq[0].Q)
	}
	for _, it := range faq {
		if strings.Contains(it.A, "16782") || strings.Contains(it.A, "1007674743") {
			t.Fatalf("FAQ answer carries an invented contact value: %+v", it)
		}
	}
	// Contact keys seed EMPTY.
	c := e.store.GetStoreContact()
	if c.Hotline != "" || c.Email != "" || c.WhatsApp != "" {
		t.Fatalf("seed contact not empty: %+v", c)
	}
}

func TestLaneS2_HomeRendersAdminSlides(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	if _, err := e.store.DB.Exec(`UPDATE Products SET
		ImageURL='https://images.unsplash.com/photo-TEA123?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["tea"]); err != nil {
		t.Fatalf("set tea image: %v", err)
	}
	storefrontOffer(t, e, "خصم الشاي 10%", "product_pct", "10", ids["tea"])

	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	// All three admin slides render; the offer slide must NOT (the
	// admin branch replaces the lane M block, it does not add to it).
	// The offer name legitimately appears on the product CARD in the
	// grid, so scope this check to the hero section.
	for _, title := range []string{"أحدث الموبايلات", "سماعات أصلية", "توصيل مجاني في نجع حمادي"} {
		if !strings.Contains(body, title) {
			t.Fatalf("home lacks admin slide %q: %q", title, truncate(body, 600))
		}
	}
	heroAt := strings.Index(body, `id="hero-slider"`)
	heroEnd := strings.Index(body[heroAt:], "</section>")
	if heroAt < 0 || heroEnd < 0 {
		t.Fatalf("home lacks hero section: %q", truncate(body, 600))
	}
	hero := body[heroAt : heroAt+heroEnd]
	if strings.Contains(hero, "خصم الشاي 10%") {
		t.Fatalf("hero renders the offer slide alongside admin slides: %q", truncate(hero, 600))
	}
	if strings.Contains(hero, "موبايلات وإكسسوارات أصلية من") {
		t.Fatalf("hero renders the intro slide alongside admin slides: %q", truncate(hero, 600))
	}
	if n := strings.Count(body, "data-hero-slide"); n != 3 {
		t.Fatalf("home has %d hero slides, want 3 (admin only)", n)
	}
	// Slider controls still render (3 slides > 1) — lane M JS contract.
	for _, marker := range []string{`id="hero-slider"`, `data-hero-prev`, `data-hero-next`, `store-hero-dot`} {
		if !strings.Contains(body, marker) {
			t.Fatalf("home lacks slider marker %q", marker)
		}
	}
}

func TestLaneS2_HomeFallsBackWithNoSlides(t *testing.T) {
	e := newEnv(t, false)
	ids := storefrontSeed(t, e)
	if _, err := e.store.DB.Exec(`UPDATE Products SET
		ImageURL='https://images.unsplash.com/photo-TEA123?auto=format&fit=crop&w=500&q=80'
		WHERE ProductID=?`, ids["tea"]); err != nil {
		t.Fatalf("set tea image: %v", err)
	}
	storefrontOffer(t, e, "خصم الشاي 10%", "product_pct", "10", ids["tea"])
	// Admin deletes every slide: the home page must fall back to the
	// lane M behaviour (intro slide + offer slides).
	if _, err := e.store.DB.Exec(`DELETE FROM HomeSlides`); err != nil {
		t.Fatalf("delete slides: %v", err)
	}
	if got := len(e.store.ListActiveHomeSlides()); got != 0 {
		t.Fatalf("slides after delete = %d, want 0", got)
	}

	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	if !strings.Contains(body, "خصم الشاي 10%") {
		t.Fatalf("fallback home lacks the offer slide: %q", truncate(body, 600))
	}
	if !strings.Contains(body, "موبايلات وإكسسوارات أصلية من") {
		t.Fatalf("fallback home lacks the intro slide: %q", truncate(body, 600))
	}
	// A single disabled slide also falls back (no active slides).
	if _, err := e.store.DB.Exec(`INSERT INTO HomeSlides(Title,Subtitle,ImageURL,LinkURL,SortOrder,IsActive)
		VALUES('مخفية','','','',1,0)`); err != nil {
		t.Fatalf("insert disabled slide: %v", err)
	}
	_, body = e.get(anon, "/")
	if strings.Contains(body, "مخفية") {
		t.Fatalf("disabled slide renders on home: %q", truncate(body, 600))
	}
	if !strings.Contains(body, "خصم الشاي 10%") {
		t.Fatalf("disabled-only home lacks the offer fallback: %q", truncate(body, 600))
	}
}

func TestLaneS2_SlidesAdminOnly(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	cashier := e.cashierClient()
	code, body := e.get(cashier, "/settings/slides")
	if code != 403 {
		t.Fatalf("cashier GET /settings/slides: want 403, got %d", code)
	}
	if !strings.Contains(body, "غير مسموح") {
		t.Fatalf("403 page lacks denial text: %q", truncate(body, 300))
	}
	code, _ = e.postForm(cashier, "/settings/slides/new", url.Values{
		"title": {"x"}, "is_active": {"1"},
	})
	if code != 403 {
		t.Fatalf("cashier POST /settings/slides/new: want 403, got %d", code)
	}
	if got := len(e.store.ListHomeSlides()); got != 3 {
		t.Fatalf("cashier create changed slide count to %d", got)
	}
	// Admin can open the list and the form.
	admin := e.adminClient()
	code, body = e.get(admin, "/settings/slides")
	if code != 200 || !strings.Contains(body, "أحدث الموبايلات") {
		t.Fatalf("admin GET /settings/slides: code %d body=%q", code, truncate(body, 300))
	}
	code, body = e.get(admin, "/settings/slides/new")
	if code != 200 || !strings.Contains(body, "شريحة جديدة") {
		t.Fatalf("admin GET /settings/slides/new: code %d body=%q", code, truncate(body, 300))
	}
}

func TestLaneS2_SlideCRUDValidation(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()

	// Empty title is refused and nothing is saved.
	code, body := e.postForm(admin, "/settings/slides/new", url.Values{
		"title": {""}, "subtitle": {"s"}, "is_active": {"1"}, "sort_order": {"9"},
	})
	if code != 200 || !strings.Contains(body, "عنوان الشريحة مطلوب") {
		t.Fatalf("empty title: want refusal, got code %d body=%q", code, truncate(body, 300))
	}
	if got := len(e.store.ListHomeSlides()); got != 3 {
		t.Fatalf("slide count after refused create = %d, want 3", got)
	}
	// Bad URL is refused too.
	code, body = e.postForm(admin, "/settings/slides/new", url.Values{
		"title": {"بدون رابط صحيح"}, "image_url": {"notaurl"}, "is_active": {"1"},
	})
	if !strings.Contains(body, "الرابط غير صحيح") {
		t.Fatalf("bad image URL: want refusal, got code %d body=%q", code, truncate(body, 300))
	}

	// Valid create redirects to the list and the slide renders on home.
	code, loc, _ := e.postFormLoc(admin, "/settings/slides/new", url.Values{
		"title": {"شريحة اختبار"}, "subtitle": {"فرعي"}, "link_url": {"/?category=سماعات"},
		"is_active": {"1"}, "sort_order": {"4"},
	})
	if code != 303 || loc != "/settings/slides" {
		t.Fatalf("create: want 303 to /settings/slides, got %d loc %q", code, loc)
	}
	_, body = e.get(admin, "/settings/slides")
	if !strings.Contains(body, "شريحة اختبار") {
		t.Fatalf("list lacks the new slide: %q", truncate(body, 400))
	}
	var id int64
	for _, sl := range e.store.ListHomeSlides() {
		if sl.Title == "شريحة اختبار" {
			id = sl.ID
		}
	}
	if id == 0 {
		t.Fatal("new slide has no ID")
	}

	// Edit renames it; delete removes it.
	code, loc, _ = e.postFormLoc(admin, "/settings/slides/"+fmt.Sprint(id)+"/edit", url.Values{
		"title": {"شريحة معدلة"}, "is_active": {"1"}, "sort_order": {"4"},
	})
	if code != 303 || loc != "/settings/slides" {
		t.Fatalf("edit: want 303 to /settings/slides, got %d loc %q", code, loc)
	}
	if _, err := e.store.GetHomeSlide(id); err != nil {
		t.Fatalf("edited slide missing: %v", err)
	}
	sl, _ := e.store.GetHomeSlide(id)
	if sl.Title != "شريحة معدلة" {
		t.Fatalf("edited title = %q, want شريحة معدلة", sl.Title)
	}
	code, loc, _ = e.postFormLoc(admin, "/settings/slides/"+fmt.Sprint(id)+"/delete", url.Values{})
	if code != 303 || loc != "/settings/slides" {
		t.Fatalf("delete: want 303 to /settings/slides, got %d loc %q", code, loc)
	}
	if _, err := e.store.GetHomeSlide(id); err == nil {
		t.Fatal("deleted slide still loads")
	}
}

func TestLaneS2_FAQValidation(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()
	before := e.store.GetSetting("store_faq")

	// Invalid JSON is refused and nothing is saved.
	code, body := e.postForm(admin, "/settings/faq", url.Values{"faq_json": {"{bad json"}})
	if code != 200 || !strings.Contains(body, "صيغة JSON غير صحيحة") {
		t.Fatalf("invalid FAQ JSON: want refusal, got code %d body=%q", code, truncate(body, 300))
	}
	if got := e.store.GetSetting("store_faq"); got != before {
		t.Fatalf("FAQ changed after refused save: %q", truncate(got, 200))
	}
	// An item with an empty answer is refused too.
	code, body = e.postForm(admin, "/settings/faq", url.Values{
		"faq_json": {`[{"q":"س؟","a":""}]`},
	})
	if !strings.Contains(body, "سؤال وإجابة") {
		t.Fatalf("empty-answer FAQ: want refusal, got code %d body=%q", code, truncate(body, 300))
	}
	if got := e.store.GetSetting("store_faq"); got != before {
		t.Fatalf("FAQ changed after empty-answer refusal")
	}
	// Valid JSON saves and parses back.
	code, body = e.postForm(admin, "/settings/faq", url.Values{
		"faq_json": {`[{"q":"سؤال جديد؟","a":"إجابة جديدة."}]`},
	})
	if code != 200 || !strings.Contains(body, "تم حفظ الأسئلة الشائعة") {
		t.Fatalf("valid FAQ save: code %d body=%q", code, truncate(body, 300))
	}
	faq := e.store.GetFAQ()
	if len(faq) != 1 || faq[0].Q != "سؤال جديد؟" || faq[0].A != "إجابة جديدة." {
		t.Fatalf("saved FAQ = %+v", faq)
	}
	// The settings page shows the saved JSON in the editor.
	_, body = e.get(admin, "/settings")
	if !strings.Contains(body, "سؤال جديد؟") {
		t.Fatalf("settings page lacks saved FAQ: %q", truncate(body, 400))
	}
}

func TestLaneS2_ContactSaveLoad(t *testing.T) {
	e := newEnv(t, false)
	e.seedUsers()
	e.changeAdminPassword()
	admin := e.adminClient()

	code, body := e.postForm(admin, "/settings/contact", url.Values{
		"store_hotline":  {"19000"},
		"store_email":    {"shop@example.com"},
		"store_whatsapp": {"01001234567"},
	})
	if code != 200 || !strings.Contains(body, "تم حفظ بيانات التواصل") {
		t.Fatalf("contact save: code %d body=%q", code, truncate(body, 300))
	}
	c := e.store.GetStoreContact()
	if c.Hotline != "19000" || c.Email != "shop@example.com" || c.WhatsApp != "01001234567" {
		t.Fatalf("saved contact = %+v", c)
	}
	// The settings page echoes the saved values back.
	_, body = e.get(admin, "/settings")
	for _, v := range []string{"19000", "shop@example.com", "01001234567"} {
		if !strings.Contains(body, v) {
			t.Fatalf("settings page lacks contact value %q", v)
		}
	}
	// A bad email is refused and the old value stays.
	code, body = e.postForm(admin, "/settings/contact", url.Values{
		"store_hotline": {"19000"}, "store_email": {"not-an-email"}, "store_whatsapp": {""},
	})
	if !strings.Contains(body, "البريد الإلكتروني غير صحيح") {
		t.Fatalf("bad email: want refusal, got code %d body=%q", code, truncate(body, 300))
	}
	if got := e.store.GetStoreContact().Email; got != "shop@example.com" {
		t.Fatalf("email changed after refused save: %q", got)
	}
}
