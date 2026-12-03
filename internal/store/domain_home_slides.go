// Package store — Lane S2 (Elprof): admin-settable home hero slides,
// the store FAQ setting, and the store contact settings. The slider
// table is created by the schema string (schema.go); the seed rows
// and the FAQ default are inserted by seed() only on the FIRST open
// (guarded by the home_slides_seeded marker — an empty table after
// the first seed is the admin's choice, never re-seeded), so a fresh
// DB opens with a working hero and a re-open never overwrites the
// admin's edits or resurrects deleted slides.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/rbac"
)

// HomeSlide is one admin-settable slide of the home hero slider.
// ImageURL is a URL (empty = no photo, the store name tile shows
// instead); LinkURL is where the slide button goes (empty = no
// button). No installment wording may appear in any slide copy —
// cash only.
type HomeSlide struct {
	ID        int64
	Title     string
	Subtitle  string
	ImageURL  string
	LinkURL   string
	SortOrder int
	IsActive  bool
}

// ValidateHomeSlide checks a slide: the title is required; a
// non-empty image/link URL must be an http(s) URL or a site-relative
// path ("/...") — a bare word or a javascript: URL is refused.
// IQ-L12: exactly ONE leading "/" — "//host/..." is a
// protocol-relative external URL, not a site path, and is refused.
func ValidateHomeSlide(sl HomeSlide) error {
	if strings.TrimSpace(sl.Title) == "" {
		return errors.New("عنوان الشريحة مطلوب")
	}
	for _, u := range []string{sl.ImageURL, sl.LinkURL} {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if strings.HasPrefix(u, "//") {
			return fmt.Errorf("الرابط غير صحيح: %s", u)
		}
		if strings.HasPrefix(u, "/") {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("الرابط غير صحيح: %s", u)
		}
	}
	return nil
}

func scanHomeSlide(row *sql.Row) (HomeSlide, error) {
	var sl HomeSlide
	var active int
	err := row.Scan(&sl.ID, &sl.Title, &sl.Subtitle, &sl.ImageURL, &sl.LinkURL, &sl.SortOrder, &active)
	if err != nil {
		return sl, err
	}
	sl.IsActive = active != 0
	return sl, nil
}

const homeSlideCols = `ID, Title, Subtitle, ImageURL, LinkURL, SortOrder, IsActive`

// ListHomeSlides returns every slide, ordered by SortOrder then ID
// (the admin list order).
func (s *Store) ListHomeSlides() []HomeSlide {
	rows, err := s.DB.Query(`SELECT ` + homeSlideCols + ` FROM HomeSlides ORDER BY SortOrder, ID`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []HomeSlide
	for rows.Next() {
		var sl HomeSlide
		var active int
		if err := rows.Scan(&sl.ID, &sl.Title, &sl.Subtitle, &sl.ImageURL, &sl.LinkURL, &sl.SortOrder, &active); err != nil {
			continue
		}
		sl.IsActive = active != 0
		out = append(out, sl)
	}
	return out
}

// ListActiveHomeSlides returns the active slides in slider order
// (SortOrder, then ID) — what the home handler renders.
func (s *Store) ListActiveHomeSlides() []HomeSlide {
	var out []HomeSlide
	for _, sl := range s.ListHomeSlides() {
		if sl.IsActive {
			out = append(out, sl)
		}
	}
	return out
}

// GetHomeSlide loads one slide by ID.
func (s *Store) GetHomeSlide(id int64) (HomeSlide, error) {
	sl, err := scanHomeSlide(s.DB.QueryRow(`SELECT `+homeSlideCols+` FROM HomeSlides WHERE ID=?`, id))
	if err == sql.ErrNoRows {
		return sl, errors.New("الشريحة غير موجودة")
	}
	return sl, err
}

// CreateHomeSlide inserts a slide (admin/settings only, audited).
func (s *Store) CreateHomeSlide(ctx context.Context, user *auth.User, sl HomeSlide) (int64, error) {
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return 0, err
	}
	if err := ValidateHomeSlide(sl); err != nil {
		return 0, err
	}
	active := 0
	if sl.IsActive {
		active = 1
	}
	var id int64
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO HomeSlides(Title,Subtitle,ImageURL,LinkURL,SortOrder,IsActive)
			VALUES(?,?,?,?,?,?)`,
			strings.TrimSpace(sl.Title), strings.TrimSpace(sl.Subtitle),
			strings.TrimSpace(sl.ImageURL), strings.TrimSpace(sl.LinkURL),
			sl.SortOrder, active)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "create_home_slide", "settings", nil, 0, 0, "",
			"إضافة شريحة للصفحة الرئيسية: "+strings.TrimSpace(sl.Title))
	})
	return id, err
}

// UpdateHomeSlide rewrites a slide (admin/settings only, audited).
func (s *Store) UpdateHomeSlide(ctx context.Context, user *auth.User, id int64, sl HomeSlide) error {
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return err
	}
	if err := ValidateHomeSlide(sl); err != nil {
		return err
	}
	active := 0
	if sl.IsActive {
		active = 1
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE HomeSlides SET Title=?,Subtitle=?,ImageURL=?,
			LinkURL=?,SortOrder=?,IsActive=? WHERE ID=?`,
			strings.TrimSpace(sl.Title), strings.TrimSpace(sl.Subtitle),
			strings.TrimSpace(sl.ImageURL), strings.TrimSpace(sl.LinkURL),
			sl.SortOrder, active, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("الشريحة غير موجودة")
		}
		return AuditTx(tx, user.ID, user.UserName, "update_home_slide", "settings", nil, 0, 0, "",
			"تعديل شريحة الصفحة الرئيسية: "+strings.TrimSpace(sl.Title))
	})
}

// DeleteHomeSlide removes a slide (admin/settings only, audited).
func (s *Store) DeleteHomeSlide(ctx context.Context, user *auth.User, id int64) error {
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return err
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM HomeSlides WHERE ID=?`, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("الشريحة غير موجودة")
		}
		return AuditTx(tx, user.ID, user.UserName, "delete_home_slide", "settings", nil, 0, 0, "",
			fmt.Sprintf("حذف شريحة من الصفحة الرئيسية (معرّف %d)", id))
	})
}

// defaultHomeSlides are the three seed slides with bundled banner photos
// (internal/web/static/img/banner-*.jpg — real phone-shop photos; the
// slide titles/subtitles stay Elprof copy, never IQ's branded art).
// Cash-only copy; no installment wording anywhere. Links point at real catalog
// categories (موبايلات / سماعات) or the unfiltered home page.
var defaultHomeSlides = []HomeSlide{
	{Title: "أحدث الموبايلات", Subtitle: "أحدث الأجهزة بأسعار معتمدة — والدفع كاش عند الاستلام", ImageURL: "/static/img/banner-1.jpg", LinkURL: "/?category=موبايلات", SortOrder: 1, IsActive: true},
	{Title: "سماعات أصلية", Subtitle: "سماعات بلوتوث أصلية بأفضل الأسعار — كل ما يكمل موبايلك", ImageURL: "/static/img/banner-2.jpg", LinkURL: "/?category=سماعات", SortOrder: 2, IsActive: true},
	{Title: "توصيل مجاني في نجع حمادي", Subtitle: "اطلب أونلاين واستلم عند بابك — والدفع عند الاستلام", ImageURL: "/static/img/banner-3.jpg", LinkURL: "/", SortOrder: 3, IsActive: true},
}

// homeSlidesSeededKey marks that the default slides were seeded once.
// seedHomeSlidesTx sets it after the first seed (and when it finds a
// non-empty table on a pre-lane DB); once present, an empty table is
// the admin's deliberate choice and is never re-seeded.
const homeSlidesSeededKey = "home_slides_seeded"

// seedHomeSlidesTx inserts the default slides only on the FIRST open:
// when the marker is present, or the table is non-empty, it inserts
// nothing — a re-open never re-adds slides the admin deleted, and an
// admin edit is never overwritten. Called from seed().
func seedHomeSlidesTx(tx *sql.Tx) error {
	if strings.TrimSpace(GetSettingTx(tx, homeSlidesSeededKey)) != "" {
		return nil
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM HomeSlides`).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		// Pre-lane DB that already has slides: record the seed as
		// done so a later delete-all is never undone by a re-open.
		return SetSettingTx(tx, homeSlidesSeededKey, "1")
	}
	for _, sl := range defaultHomeSlides {
		active := 0
		if sl.IsActive {
			active = 1
		}
		if _, err := tx.Exec(`INSERT INTO HomeSlides(Title,Subtitle,ImageURL,LinkURL,SortOrder,IsActive)
			VALUES(?,?,?,?,?,?)`, sl.Title, sl.Subtitle, sl.ImageURL, sl.LinkURL, sl.SortOrder, active); err != nil {
			return fmt.Errorf("seed home slide %s: %w", sl.Title, err)
		}
	}
	return SetSettingTx(tx, homeSlidesSeededKey, "1")
}

// --- FAQ (setting key "store_faq", CONTRACT with the rendering lane:
// JSON array [{"q":"...","a":"..."}] — do not change the key or shape) ---

// FAQItem is one question/answer pair of the store FAQ.
type FAQItem struct {
	Q string `json:"q"`
	A string `json:"a"`
}

// defaultFAQJSON is the seeded store FAQ: real Elprof answers, no
// placeholder text, and no invented hotline, email, or branch
// address — no answer depends on a contact value.
const defaultFAQJSON = `[{"q":"هل المنتجات أصلية؟","a":"نعم، جميع الموبايلات والإكسسوارات في المتجر أصلية وتُسلَّم بعلبتها وملحقاتها كاملة."},{"q":"ما هو الضمان على الموبايلات؟","a":"الموبايلات بضمان الوكيل حسب سياسة الوكيل لكل جهاز، ويُفعَّل من تاريخ الشراء مع الاحتفاظ بالفاتورة."},{"q":"كيف أطلب من المتجر؟","a":"أضف المنتجات إلى السلة وأكمل طلبك من صفحة إتمام الطلب، ويمكنك تتبع طلبك من قسم «تتبع طلبك» برقم الطلب ورقم هاتفك."},{"q":"ما هي طرق الدفع؟","a":"الدفع كاش عند الاستلام، أو عبر انستاباي وفودافون كاش مع إرفاق الإيصال في صفحة الطلب."},{"q":"هل يوجد توصيل خارج نجع حمادي؟","a":"نعم، التوصيل متاح للمناطق المفعّلة من المدير، والتوصيل مجاني داخل نجع حمادي. المناطق المتاحة ورسومها تظهر أثناء إتمام الطلب."},{"q":"ما هي سياسة الاسترجاع؟","a":"عاين طلبك عند الاستلام؛ لو وصل منتج غلط أو تالف أو ناقص، تواصل معنا فور الاستلام عبر واتساب الدعم وسنراجع طلبك. المنتجات المفتوحة أو المستخدمة لا تُسترجع إلا إذا كانت تالفة."}]`

// GetFAQRaw returns the stored store_faq JSON, or "" when the key is
// unset. There is deliberately NO silent default here (fix R1 C-L1):
// the settings editor and the storefront must agree — both show
// nothing when the key is missing. The default FAQ is seeded
// first-open-only (seedFAQTx guards with the store_faq_seeded
// marker): a missing/empty FAQ after that is the admin's choice and
// is never re-seeded.
func (s *Store) GetFAQRaw() string {
	return strings.TrimSpace(s.GetSetting("store_faq"))
}

// GetFAQ parses the store_faq setting. A missing key parses to no
// FAQ (no silent default — see GetFAQRaw); malformed JSON is treated
// as no FAQ (the page renders without one) — a bad stored value never
// breaks the storefront.
func (s *Store) GetFAQ() []FAQItem {
	raw := strings.TrimSpace(s.GetSetting("store_faq"))
	if raw == "" {
		return nil
	}
	var items []FAQItem
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	out := items[:0]
	for _, it := range items {
		it.Q = strings.TrimSpace(it.Q)
		it.A = strings.TrimSpace(it.A)
		if it.Q == "" || it.A == "" {
			continue
		}
		out = append(out, it)
	}
	return out
}

// SaveFAQ validates raw JSON and saves it as store_faq (admin/settings
// only, audited). Invalid JSON is refused and NOTHING is saved — the
// previous FAQ stays in place. Entries with an empty question or
// answer are DROPPED (the render path drops them too, so save and
// render now agree) and the dropped count is returned; the save is
// refused only when NO valid entry remains. Returns (dropped, err).
func (s *Store) SaveFAQ(ctx context.Context, user *auth.User, raw string) (int, error) {
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return 0, err
	}
	raw = strings.TrimSpace(raw)
	var items []FAQItem
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return 0, errors.New("صيغة JSON غير صحيحة — راجع الأسئلة ولم يُحفظ شيء")
	}
	if len(items) == 0 || len(items) > 50 {
		return 0, errors.New("الأسئلة الشائعة يجب أن تحتوي على سؤال واحد على الأقل (50 كحد أقصى)")
	}
	clean := make([]FAQItem, 0, len(items))
	dropped := 0
	for _, it := range items {
		it.Q = strings.TrimSpace(it.Q)
		it.A = strings.TrimSpace(it.A)
		if it.Q == "" || it.A == "" {
			dropped++
			continue
		}
		clean = append(clean, it)
	}
	if len(clean) == 0 {
		return 0, errors.New("كل الأسئلة غير مكتملة — يجب أن يكون لكل سؤال سؤال وإجابة")
	}
	canon, err := json.Marshal(clean)
	if err != nil {
		return 0, err
	}
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		if err := SetSettingTx(tx, "store_faq", string(canon)); err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "save_store_faq", "settings", nil, 0, 0, "",
			fmt.Sprintf("حفظ الأسئلة الشائعة (%d سؤال)", len(clean)))
	})
	return dropped, err
}

// faqSeededKey marks that the default FAQ was seeded once.
// seedFAQTx sets it after the first seed (and when it finds a
// non-empty store_faq on a pre-lane DB); once present, a missing or
// empty FAQ is the admin's deliberate choice and is never re-seeded.
const faqSeededKey = "store_faq_seeded"

// seedFAQTx inserts the default FAQ only on the FIRST open: when the
// marker is present, or the FAQ is already set, it inserts nothing —
// a re-open never re-adds an FAQ the admin cleared, and an admin
// edit is never overwritten. Called from seed().
func seedFAQTx(tx *sql.Tx) error {
	if strings.TrimSpace(GetSettingTx(tx, faqSeededKey)) != "" {
		return nil
	}
	if strings.TrimSpace(GetSettingTx(tx, "store_faq")) != "" {
		// Pre-lane DB that already has an FAQ: record the seed as
		// done so a later delete is never undone by a re-open.
		return SetSettingTx(tx, faqSeededKey, "1")
	}
	if err := SetSettingTx(tx, "store_faq", defaultFAQJSON); err != nil {
		return err
	}
	return SetSettingTx(tx, faqSeededKey, "1")
}

// --- Store contact settings (keys store_hotline / store_email /
// store_whatsapp). Seeded EMPTY — Elprof's real values are unknown;
// never a personal number, never another store's number. ---

// StoreContact is the store's public contact values.
type StoreContact struct {
	Hotline  string
	Email    string
	WhatsApp string
}

// GetStoreContact reads the three contact keys ("" when unset).
func (s *Store) GetStoreContact() StoreContact {
	return StoreContact{
		Hotline:  s.GetSetting("store_hotline"),
		Email:    s.GetSetting("store_email"),
		WhatsApp: s.GetSetting("store_whatsapp"),
	}
}

// validStoreEmail requires a non-empty local part and a domain
// containing "." (so "@" and "a@b" are refused).
func validStoreEmail(email string) bool {
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return false
	}
	local, domain := parts[0], parts[1]
	if local == "" || domain == "" {
		return false
	}
	if !strings.Contains(domain, ".") {
		return false
	}
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	return true
}

// SaveStoreContact saves the contact values (admin/settings only,
// audited). A non-empty email must have a non-empty local part and a
// domain containing "."; the other two are stored trimmed, as typed.
func (s *Store) SaveStoreContact(ctx context.Context, user *auth.User, c StoreContact) error {
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return err
	}
	c.Hotline = strings.TrimSpace(c.Hotline)
	c.Email = strings.TrimSpace(c.Email)
	c.WhatsApp = strings.TrimSpace(c.WhatsApp)
	if c.Email != "" && !validStoreEmail(c.Email) {
		return errors.New("البريد الإلكتروني غير صحيح")
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		for k, v := range map[string]string{
			"store_hotline":  c.Hotline,
			"store_email":    c.Email,
			"store_whatsapp": c.WhatsApp,
		} {
			if err := SetSettingTx(tx, k, v); err != nil {
				return err
			}
		}
		return AuditTx(tx, user.ID, user.UserName, "save_store_contact", "settings", nil, 0, 0, "",
			"حفظ بيانات التواصل للمتجر")
	})
}
