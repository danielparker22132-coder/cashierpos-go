// Package store — B4: notifications domain.
//
// Internal (polling-only) notifications. No FCM / no cloud push.
// One Notifications row is the admin "definition" (UserName=”); delivery
// creates one row per recipient (UserName=recipient) so IsRead is per user.
// Dedupe is enforced by NotificationSendLog UNIQUE(UserName, EventKey).
// A trigger that reaches nobody leaves no definition row behind: a 'sent'
// row with zero recipients would read as delivered in the admin manage
// view (PR-L2) — see dropEmptyDefinitionTx.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

// Notification types.
const (
	NotifPriceDrop  = "price_drop"
	NotifOffer      = "offer"
	NotifCustom     = "custom"
	NotifScheduled  = "scheduled"
	NotifLowStock   = "low_stock"
	NotifAuditAlert = "audit_alert"
)

// NotifTypeNames are the Arabic labels for notification types.
var NotifTypeNames = map[string]string{
	NotifPriceDrop:  "انخفاض سعر",
	NotifOffer:      "عرض",
	NotifCustom:     "مخصص",
	NotifScheduled:  "مجدول",
	NotifLowStock:   "مخزون منخفض",
	NotifAuditAlert: "تنبيه تدقيق",
}

// ValidNotifTypes lists every supported notification type.
var ValidNotifTypes = []string{NotifPriceDrop, NotifOffer, NotifCustom, NotifScheduled, NotifLowStock, NotifAuditAlert}

// Notification is one Notifications row.
type Notification struct {
	ID              int64
	Type            string
	Title           string
	Body            string
	LinkedProductID int64
	Audience        string // "all" | "user:<name>" | "product:<id>"
	UserName        string // "" = admin definition row; otherwise recipient
	IsRead          bool
	CreatedAt       string
	SendAt          string
	Status          string // sent | scheduled | disabled
}

// NotificationInput is the admin form for creating/editing a notification.
type NotificationInput struct {
	Type            string
	Title           string
	Body            string
	LinkedProductID int64
	Audience        string
	SendAt          string // "" = send now; otherwise "2006-01-02 15:04:05"
	EventKey        string // "" = auto-generated unique key "<type>:<definition id>";
	// an explicit key enables cross-definition dedupe for that key
}

// NotificationSetting is one per-user per-type toggle.
type NotificationSetting struct {
	UserName string
	Type     string
	Enabled  bool
}

// SendLogEntry is one NotificationSendLog row.
type SendLogEntry struct {
	ID             int64
	NotificationID int64
	UserName       string
	EventKey       string
	SentAt         string
	Status         string // sent | skipped_disabled | skipped_duplicate
}

// Send-log statuses (FIX-12 SW-M13): a skip is never silent.
const (
	SendStatusSent             = "sent"
	SendStatusSkippedDisabled  = "skipped_disabled"
	SendStatusSkippedDuplicate = "skipped_duplicate"
)

// validRole reports whether role is one of the known roles. M6: "customer"
// (the storefront account role, Python "User") is a valid Users.Role so
// admins can create customer accounts — but it is NOT a staff role: it
// appears in NO rbac permission matrix, so rbac.Can("customer", …) is
// false for every permission and staff gates refuse it.
func validRole(role string) bool {
	switch role {
	case rbac.RoleAdmin, rbac.RoleManager, rbac.RoleCashier, rbac.RoleSupervisor, rbac.RoleWarehouse, auth.RoleCustomer:
		return true
	}
	return false
}

// validateRange checks a YYYY-MM-DD range (from <= to).
func validateRange(from, to string) error {
	if from == "" || to == "" {
		return errors.New("تاريخ البداية والنهاية مطلوبان")
	}
	f, err1 := time.Parse("2006-01-02", from)
	t, err2 := time.Parse("2006-01-02", to)
	if err1 != nil || err2 != nil {
		return errors.New("صيغة التاريخ غير صحيحة (YYYY-MM-DD)")
	}
	if f.After(t) {
		return errors.New("تاريخ البداية يجب أن يكون قبل تاريخ النهاية")
	}
	return nil
}

// notifTypeLabel returns the Arabic label for a type.
func notifTypeLabel(t string) string {
	if l, ok := NotifTypeNames[t]; ok {
		return l
	}
	return t
}

// isNotifTypeValid reports whether t is a known notification type.
func isNotifTypeValid(t string) bool {
	for _, v := range ValidNotifTypes {
		if v == t {
			return true
		}
	}
	return false
}

// audienceRecipients resolves an audience string to recipient usernames
// (active users only). Audience forms:
//   - "all": every active user.
//   - "user:<name>": that one active user.
//   - "product:<id>": Python notifications.py resolve_targets (M10 P-20):
//     customer-role accounts (Python "User") that (a) hold the product in
//     their local CustomerCarts cart, or (b) are linked (Users.CustomerID)
//     to a Customers row that bought the product in a non-canceled local
//     invoice. The generic cash customer (CustomerID=1, anonymous walk-in
//     sales) is EXCLUDED from the buyer leg. A customer row with no login
//     account is never a target (there is no account to notify).
//     Staff sellers are NOT targets: the old staff-seller reading of this
//     audience (PR-H2) contradicted Python, where a sale to cash customer
//     1 has no User-role buyer at all.
func audienceRecipients(tx *sql.Tx, audience string) ([]string, error) {
	audience = strings.TrimSpace(audience)
	if audience == "" || audience == "all" {
		return activeUserNames(tx)
	}
	if strings.HasPrefix(audience, "user:") {
		name := strings.TrimSpace(strings.TrimPrefix(audience, "user:"))
		if name == "" {
			return nil, errors.New("اسم المستخدم المستهدف مطلوب")
		}
		var n int
		err := tx.QueryRow(`SELECT COUNT(*) FROM Users WHERE UserName=? AND IsActive=1`, name).Scan(&n)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, fmt.Errorf("المستخدم %q غير موجود أو غير مفعّل", name)
		}
		return []string{name}, nil
	}
	if strings.HasPrefix(audience, "product:") {
		var pid int64
		if _, err := fmt.Sscanf(strings.TrimPrefix(audience, "product:"), "%d", &pid); err != nil || pid <= 0 {
			return nil, errors.New("معرّف المنتج المستهدف غير صحيح")
		}
		return resolveProductTargetsTx(tx, pid)
	}
	return nil, fmt.Errorf("استهداف غير معروف: %q", audience)
}

// resolveProductTargetsTx is Python notifications.py resolve_targets
// (cart holders UNION previous buyers), returning recipient usernames
// sorted and deduplicated. Customer-role accounts only; the cash
// customer (CustomerID=1) is excluded from the previous-buyer leg.
func resolveProductTargetsTx(tx *sql.Tx, pid int64) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	collect := func(rows *sql.Rows, err error) error {
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
		return rows.Err()
	}
	// (a) cart holders: active customer-role accounts with a
	// CustomerCarts row for the product.
	if err := collect(tx.Query(`SELECT DISTINCT u.UserName FROM CustomerCarts c
		JOIN Users u ON u.UserID=c.UserID
		WHERE c.ProductID=? AND u.Role=? AND u.IsActive=1`, pid, auth.RoleCustomer)); err != nil {
		return nil, err
	}
	// (b) previous buyers: active customer-role accounts whose linked
	// Customers row bought the product in a non-canceled local invoice.
	// CustomerID=1 (generic cash customer) is excluded.
	if err := collect(tx.Query(`SELECT DISTINCT u.UserName FROM Users u
		JOIN Invoices i ON i.CustomerID=u.CustomerID
		JOIN InvoiceDetails d ON d.InvoiceID=i.InvoiceID
		WHERE u.Role=? AND u.IsActive=1
		AND u.CustomerID IS NOT NULL AND u.CustomerID<>1
		AND d.ProductID=? AND COALESCE(i.IsCanceled,0)=0`, auth.RoleCustomer, pid)); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// dropEmptyDefinitionTx deletes a definition row that reached nobody.
// Call inside the same Tx right after delivery when sent == 0: a 'sent'
// row with zero recipients would be listed by ListNotificationsAdmin as
// a delivered notification (PR-L2). Safe for dedupe: dedupe lives in
// NotificationSendLog UNIQUE(UserName, EventKey) on the real event key,
// not in the definition row — and skip rows (FIX-12 SW-M13) use synthetic
// event keys, so they never block a re-fire either. A dropped definition
// may still own skip rows; they stay as the audit trail of the attempt
// and keep its NotificationID.
func dropEmptyDefinitionTx(tx *sql.Tx, defID int64) error {
	_, err := tx.Exec(`DELETE FROM Notifications WHERE NotificationID=? AND UserName=''`, defID)
	return err
}

func activeUserNames(tx *sql.Tx) ([]string, error) {
	rows, err := tx.Query(`SELECT UserName FROM Users WHERE IsActive=1 ORDER BY UserName`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// userNotifEnabled reports whether user has this type enabled.
// No row = enabled (default on).
func userNotifEnabled(tx *sql.Tx, userName, notifType string) (bool, error) {
	var enabled int
	err := tx.QueryRow(`SELECT Enabled FROM NotificationSettings WHERE UserName=? AND NotifType=?`,
		userName, notifType).Scan(&enabled)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return enabled == 1, nil
}

// insertSkipLogTx records a skipped delivery (FIX-12 SW-M13). The row uses
// a synthetic event key (real key + reason + definition id) so it can never
// collide with — or block — the real (UserName, EventKey) dedupe slot: a
// later re-fire with the same real key must still deliver once the
// recipient re-enables the type or the duplicate is genuinely new.
func insertSkipLogTx(tx *sql.Tx, defID int64, userName, eventKey, status string) error {
	key := eventKey
	if key == "" {
		key = "none"
	}
	key = fmt.Sprintf("%s:skipped:%s:%d", key, status, defID)
	_, err := tx.Exec(`INSERT OR IGNORE INTO NotificationSendLog
		(NotificationID,UserName,EventKey,SentAt,Status) VALUES(?,?,?,?,?)`,
		defID, userName, key, Now(), status)
	return err
}

// --- M10-1: global toggles + admin-editable templates -------------
// Python app/notifications.py:176-221: AppSettings keys notif_*; the two
// global toggles (notif_price_drop_enabled, notif_offer_enabled, default
// 1) and the three templates (notif_template_price_drop/offer/custom).
// Custom notifications have NO global toggle in Python — always enabled.
// An empty stored template falls back to the SPEC §1 default (Python
// set_template: empty text resets to the default).

// notifDefaultTemplates are Python DEFAULT_TEMPLATES, verbatim.
const (
	notifDefaultTemplatePriceDrop = "خبر سار! سعر المنتج {product} الموجود في سلة التسوق الخاصة بك انخفض من {old_price} إلى {new_price}. اكتشف السعر الجديد الآن."
	notifDefaultTemplateOffer     = "عرض مميز! أصبح المنتج {product} الموجود في سلة التسوق الخاصة بك متاحاً بسعر مخفض ({offer}). لا تفوّت الفرصة!"
)

const (
	notifKeyPriceDropEnabled   = "notif_price_drop_enabled"
	notifKeyOfferEnabled       = "notif_offer_enabled"
	notifKeyTemplatePriceDrop  = "notif_template_price_drop"
	notifKeyTemplateOffer      = "notif_template_offer"
	notifKeyTemplateCustom     = "notif_template_custom"
)

// notifTemplatePlaceholders lists the placeholders each template may use
// (Python _render substitutes {product} {old_price} {new_price} {offer}).
// Any other {…} is refused by validateNotifTemplate.
var notifTemplatePlaceholders = map[string][]string{
	NotifPriceDrop: {"product", "old_price", "new_price"},
	NotifOffer:     {"product", "offer"},
	NotifCustom:    {"product", "old_price", "new_price", "offer"},
}

var notifBraceRe = regexp.MustCompile(`\{[^}]*\}`)

// validateNotifTemplate refuses a template with an unknown placeholder
// (or an unclosed brace) with an Arabic message; nothing is stored.
func validateNotifTemplate(ntype, text string) error {
	allowed, ok := notifTemplatePlaceholders[ntype]
	if !ok {
		return errors.New("نوع الإشعار غير صحيح")
	}
	if strings.Count(text, "{") != strings.Count(text, "}") {
		return errors.New("قالب الإشعار غير صحيح — قوس غير مغلق")
	}
	for _, m := range notifBraceRe.FindAllString(text, -1) {
		name := m[1 : len(m)-1]
		known := false
		for _, a := range allowed {
			if a == name {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("قالب الإشعار يحتوي على عنصر غير معروف: %s", m)
		}
	}
	return nil
}

// ValidateNotifTemplate checks one admin template value the same way
// SetGlobalNotificationSetting does at save time (unknown placeholder /
// unclosed brace refused) WITHOUT storing anything, so the settings
// form can validate every template before it saves any setting (R3
// SERVER-L2: a rejected template must not leave earlier writes saved).
// key is the admin form key ("template_price_drop" / "template_offer" /
// "template_custom"); a non-template key is a no-op success.
func (s *Store) ValidateNotifTemplate(key, value string) error {
	kind, ntype, ok := notifGlobalSettingKey(key)
	if !ok {
		return errors.New("إعداد الإشعار غير صحيح")
	}
	if kind != "template" {
		return nil
	}
	return validateNotifTemplate(ntype, value)
}

// renderNotifTemplate substitutes placeholders by plain replacement
// (Python _render: unknown braces survive verbatim — but validation
// above refuses them at save time, so a stored template never has one).
func renderNotifTemplate(tmpl string, values map[string]string) string {
	out := tmpl
	for k, v := range values {
		out = strings.ReplaceAll(out, "{"+k+"}", v)
	}
	return out
}

// notifTruthy mirrors Python _truthy: "" counts as the default, "0" /
// "false" / "False" are off, anything else is on.
func notifTruthy(v string, def bool) bool {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v) != "0" && v != "false" && v != "False"
}

// GlobalNotificationSettings is the admin notification settings page:
// global toggles + templates (Python get_notification_settings).
type GlobalNotificationSettings struct {
	PriceDropEnabled  bool
	OfferEnabled      bool
	TemplatePriceDrop string
	TemplateOffer     string
	TemplateCustom    string
}

// GetNotifTemplate returns the stored admin text for ntype, or the
// Python SPEC §1 default when never edited (stored empty).
func (s *Store) GetNotifTemplate(ntype string) string {
	switch ntype {
	case NotifPriceDrop:
		if v := s.GetSetting(notifKeyTemplatePriceDrop); v != "" {
			return v
		}
		return notifDefaultTemplatePriceDrop
	case NotifOffer:
		if v := s.GetSetting(notifKeyTemplateOffer); v != "" {
			return v
		}
		return notifDefaultTemplateOffer
	case NotifCustom:
		return s.GetSetting(notifKeyTemplateCustom)
	default:
		return ""
	}
}

// globalNotifEnabled reports the global toggle for ntype (default ON).
// Custom notifications have no toggle — always enabled (Python).
func globalNotifEnabled(s *Store, ntype string) bool {
	switch ntype {
	case NotifPriceDrop:
		return notifTruthy(s.GetSetting(notifKeyPriceDropEnabled), true)
	case NotifOffer:
		return notifTruthy(s.GetSetting(notifKeyOfferEnabled), true)
	default:
		return true
	}
}

// globalNotifEnabledTx is globalNotifEnabled inside a transaction.
func globalNotifEnabledTx(tx *sql.Tx, ntype string) bool {
	switch ntype {
	case NotifPriceDrop:
		return notifTruthy(GetSettingTx(tx, notifKeyPriceDropEnabled), true)
	case NotifOffer:
		return notifTruthy(GetSettingTx(tx, notifKeyOfferEnabled), true)
	default:
		return true
	}
}

// GetGlobalNotificationSettings returns all admin notification settings.
func (s *Store) GetGlobalNotificationSettings(ctx context.Context) GlobalNotificationSettings {
	return GlobalNotificationSettings{
		PriceDropEnabled:  globalNotifEnabled(s, NotifPriceDrop),
		OfferEnabled:      globalNotifEnabled(s, NotifOffer),
		TemplatePriceDrop: s.GetNotifTemplate(NotifPriceDrop),
		TemplateOffer:     s.GetNotifTemplate(NotifOffer),
		TemplateCustom:    s.GetNotifTemplate(NotifCustom),
	}
}

// notifGlobalSettingKeys maps the admin form keys (Python _SETTING_KEYS)
// to (kind, type).
func notifGlobalSettingKey(key string) (kind, ntype string, ok bool) {
	switch key {
	case "price_drop_enabled":
		return "toggle", NotifPriceDrop, true
	case "offer_enabled":
		return "toggle", NotifOffer, true
	case "template_price_drop":
		return "template", NotifPriceDrop, true
	case "template_offer":
		return "template", NotifOffer, true
	case "template_custom":
		return "template", NotifCustom, true
	default:
		return "", "", false
	}
}

// SetGlobalNotificationSetting sets one admin notification setting
// (Admin/Manager only, PermManageNotifications). Toggle values are
// stored "1"/"0"; template values are stored verbatim — an empty text
// resets the template to the Python default (stored empty, so the
// getter falls back). An invalid template is refused and changes
// nothing.
func (s *Store) SetGlobalNotificationSetting(ctx context.Context, user *auth.User, key, value string) (GlobalNotificationSettings, error) {
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return GlobalNotificationSettings{}, err
	}
	kind, ntype, ok := notifGlobalSettingKey(key)
	if !ok {
		return GlobalNotificationSettings{}, errors.New("إعداد الإشعار غير صحيح")
	}
	if kind == "template" {
		if err := validateNotifTemplate(ntype, value); err != nil {
			return GlobalNotificationSettings{}, err
		}
	}
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		var setKey, setVal string
		switch key {
		case "price_drop_enabled":
			setKey, setVal = notifKeyPriceDropEnabled, "0"
			if notifTruthy(value, false) {
				setVal = "1"
			}
		case "offer_enabled":
			setKey, setVal = notifKeyOfferEnabled, "0"
			if notifTruthy(value, false) {
				setVal = "1"
			}
		case "template_price_drop":
			setKey, setVal = notifKeyTemplatePriceDrop, value
		case "template_offer":
			setKey, setVal = notifKeyTemplateOffer, value
		case "template_custom":
			setKey, setVal = notifKeyTemplateCustom, value
		}
		if err := SetSettingTx(tx, setKey, setVal); err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "تعديل إعدادات الإشعارات", "إشعارات", nil, 0, 0, "",
			"تعديل إعداد الإشعارات: "+key)
	})
	if err != nil {
		return GlobalNotificationSettings{}, err
	}
	return s.GetGlobalNotificationSettings(ctx), nil
}

// deliverNotificationTx delivers an already-stored definition row (id) to its
// audience: one Notifications row per recipient, one NotificationSendLog row
// per (recipient, eventKey). Recipients with the type disabled in their
// settings are skipped, but the skip is logged as skipped_disabled; an
// existing send-log row for (user, eventKey) skips that user (dedupe) and
// the skip is logged as skipped_duplicate. Returns the number of recipients
// actually sent.
func deliverNotificationTx(tx *sql.Tx, defID int64, notifType, title, body string, productID int64, audience, eventKey string) (int, error) {
	recipients, err := audienceRecipients(tx, audience)
	if err != nil {
		return 0, err
	}
	// M10-1 (Python _dispatch + F-M3): a global toggle OFF suppresses
	// the dispatch but the suppression is LOGGED — one
	// 'skipped_disabled' row per would-be recipient, never silently
	// dropped. Custom notifications have no toggle (always enabled).
	if !globalNotifEnabledTx(tx, notifType) {
		for _, name := range recipients {
			if err := insertSkipLogTx(tx, defID, name, eventKey, SendStatusSkippedDisabled); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
	sent := 0
	for _, name := range recipients {
		enabled, err := userNotifEnabled(tx, name, notifType)
		if err != nil {
			return sent, err
		}
		if !enabled {
			if err := insertSkipLogTx(tx, defID, name, eventKey, SendStatusSkippedDisabled); err != nil {
				return sent, err
			}
			continue
		}
		if eventKey != "" {
			res, err := tx.Exec(`INSERT OR IGNORE INTO NotificationSendLog
				(NotificationID,UserName,EventKey,SentAt,Status) VALUES(?,?,?,?,'sent')`,
				defID, name, eventKey, Now())
			if err != nil {
				return sent, err
			}
			n, _ := res.RowsAffected()
			if n == 0 {
				if err := insertSkipLogTx(tx, defID, name, eventKey, SendStatusSkippedDuplicate); err != nil {
					return sent, err
				}
				continue // duplicate (user + event) — already sent
			}
		} else {
			if _, err := tx.Exec(`INSERT INTO NotificationSendLog
				(NotificationID,UserName,EventKey,SentAt,Status) VALUES(?,?,?,?,'sent')`,
				defID, name, "", Now()); err != nil {
				return sent, err
			}
		}
		if _, err := tx.Exec(`INSERT INTO Notifications
			(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
			VALUES(?,?,?,?,?,?,0,?,?, 'sent')`,
			notifType, title, body, nullableInt(productID), audience, name, Now(), Now()); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

// CreateNotification creates a notification definition (admin) and, unless
// scheduled for the future, delivers it immediately. Returns the definition id.
// When immediate delivery reaches nobody, no definition row is kept
// (PR-L2) and 0 is returned.
func (s *Store) CreateNotification(ctx context.Context, user *auth.User, in NotificationInput) (int64, error) {
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return 0, err
	}
	if !isNotifTypeValid(in.Type) {
		return 0, errors.New("نوع التنبيه غير معروف")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return 0, errors.New("عنوان التنبيه مطلوب")
	}
	// FIX-12 SW-L11: price_drop / offer require a linked product.
	if (in.Type == NotifPriceDrop || in.Type == NotifOffer) && in.LinkedProductID <= 0 {
		return 0, errors.New("المنتج المرتبط مطلوب لتنبيهات انخفاض السعر والعروض")
	}
	// FIX-12 SW-L12: a custom notification requires a non-empty body.
	if in.Type == NotifCustom && strings.TrimSpace(in.Body) == "" {
		return 0, errors.New("نص التنبيه مطلوب للتنبيهات المخصصة")
	}
	if in.Audience == "" {
		in.Audience = "all"
	}
	status := "sent"
	sendAt := in.SendAt
	if sendAt != "" {
		if _, err := time.Parse("2006-01-02 15:04:05", sendAt); err != nil {
			return 0, errors.New("صيغة وقت الإرسال غير صحيحة (YYYY-MM-DD HH:MM:SS)")
		}
		if sendAt > Now() {
			status = "scheduled"
		} else {
			sendAt = Now()
		}
	} else {
		sendAt = Now()
	}
	var defID int64
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO Notifications
			(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
			VALUES(?,?,?,?,?,'',0,?,?,?)`,
			in.Type, in.Title, in.Body, nullableInt(in.LinkedProductID), in.Audience, Now(), sendAt, status)
		if err != nil {
			return err
		}
		defID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		if status == "sent" {
			eventKey := in.EventKey
			// FIX-12 SW-H11: auto-generate a key for custom notifications
			// too — the form's optional event_key means "no dedup", and
			// an empty key used to collide on UNIQUE(UserName, EventKey)
			// from the second custom notification on.
			if eventKey == "" {
				eventKey = fmt.Sprintf("%s:%d", in.Type, defID)
			}
			sent, err := deliverNotificationTx(tx, defID, in.Type, in.Title, in.Body, in.LinkedProductID, in.Audience, eventKey)
			if err != nil {
				return err
			}
			if sent == 0 {
				// PR-L2: reached nobody — leave no 'sent' definition row
				// behind (it would read as delivered). Dedupe is
				// unaffected (see dropEmptyDefinitionTx).
				if err := dropEmptyDefinitionTx(tx, defID); err != nil {
					return err
				}
				defID = 0
			}
		}
		return AuditTx(tx, user.ID, user.UserName, "create_notification", "notifications", nil, 0, 0, "",
			fmt.Sprintf("إنشاء تنبيه %s: %s", notifTypeLabel(in.Type), in.Title))
	})
	if err != nil {
		return 0, err
	}
	return defID, nil
}

// UpdateNotification edits a definition row (admin). Scheduled rows keep
// their schedule; sent rows are not re-delivered.
func (s *Store) UpdateNotification(ctx context.Context, user *auth.User, id int64, in NotificationInput) error {
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return err
	}
	if !isNotifTypeValid(in.Type) {
		return errors.New("نوع التنبيه غير معروف")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return errors.New("عنوان التنبيه مطلوب")
	}
	// FIX-12 SW-L11 / SW-L12: same validation as CreateNotification.
	if (in.Type == NotifPriceDrop || in.Type == NotifOffer) && in.LinkedProductID <= 0 {
		return errors.New("المنتج المرتبط مطلوب لتنبيهات انخفاض السعر والعروض")
	}
	if in.Type == NotifCustom && strings.TrimSpace(in.Body) == "" {
		return errors.New("نص التنبيه مطلوب للتنبيهات المخصصة")
	}
	if in.Audience == "" {
		in.Audience = "all"
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRow(`SELECT Status FROM Notifications WHERE NotificationID=? AND UserName=''`, id).Scan(&status); err == sql.ErrNoRows {
			return errors.New("التنبيه غير موجود")
		} else if err != nil {
			return err
		}
		sendAt := in.SendAt
		if sendAt == "" {
			sendAt = Now()
		} else if _, err := time.Parse("2006-01-02 15:04:05", sendAt); err != nil {
			return errors.New("صيغة وقت الإرسال غير صحيحة (YYYY-MM-DD HH:MM:SS)")
		}
		if status == "scheduled" && sendAt > Now() {
			// stays scheduled
		} else if status == "scheduled" {
			status = "sent"
		}
		_, err := tx.Exec(`UPDATE Notifications SET Type=?,Title=?,Body=?,LinkedProductID=?,
			Audience=?,SendAt=?,Status=? WHERE NotificationID=? AND UserName=''`,
			in.Type, in.Title, in.Body, nullableInt(in.LinkedProductID), in.Audience, sendAt, status, id)
		if err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "update_notification", "notifications", nil, 0, 0, "",
			fmt.Sprintf("تعديل تنبيه: %s", in.Title))
	})
}

// SetNotificationStatus enables/disables a definition row (admin).
// Disabling stops future scheduled delivery; already-sent rows are untouched.
func (s *Store) SetNotificationStatus(ctx context.Context, user *auth.User, id int64, enabled bool) error {
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return err
	}
	status := "sent"
	if !enabled {
		status = "disabled"
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE Notifications SET Status=? WHERE NotificationID=? AND UserName='' AND Status IN ('sent','scheduled','disabled')`,
			status, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return errors.New("التنبيه غير موجود")
		}
		return AuditTx(tx, user.ID, user.UserName, "toggle_notification", "notifications", nil, 0, 0, "",
			fmt.Sprintf("تفعيل/تعطيل تنبيه %d: %v", id, enabled))
	})
}

// PublishDueNotifications delivers scheduled definitions whose SendAt has
// arrived. Safe to call on read paths and from a future ticker; idempotent
// per (user, eventKey). Returns the number of recipients sent.
func (s *Store) PublishDueNotifications(ctx context.Context) (int, error) {
	var due []Notification
	rows, err := s.DB.Query(`SELECT NotificationID,Type,Title,Body,
		COALESCE(NULLIF(LinkedProductID,''),0),Audience,SendAt FROM Notifications
		WHERE UserName='' AND Status='scheduled' AND SendAt<=?`, Now())
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.LinkedProductID, &n.Audience, &n.SendAt); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	total := 0
	for _, n := range due {
		err := s.Tx(ctx, func(tx *sql.Tx) error {
			sent, err := deliverNotificationTx(tx, n.ID, n.Type, n.Title, n.Body, n.LinkedProductID, n.Audience,
				fmt.Sprintf("scheduled:%d", n.ID))
			if err != nil {
				return err
			}
			total += sent
			if sent == 0 {
				// PR-L2: reached nobody — do not flip it to 'sent'
				// (it would read as delivered). Leave it scheduled so
				// a later publish pass retries once an audience exists
				// or a recipient re-enables the type.
				return nil
			}
			_, err = tx.Exec(`UPDATE Notifications SET Status='sent' WHERE NotificationID=? AND UserName=''`, n.ID)
			return err
		})
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// ListNotificationsAdmin lists definition rows (admin manage view).
func (s *Store) ListNotificationsAdmin(ctx context.Context, user *auth.User) ([]Notification, error) {
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT NotificationID,Type,Title,Body,
		COALESCE(NULLIF(LinkedProductID,''),0),Audience,CreatedAt,COALESCE(SendAt,''),Status
		FROM Notifications WHERE UserName='' ORDER BY NotificationID DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.LinkedProductID, &n.Audience, &n.CreatedAt, &n.SendAt, &n.Status); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// GetNotification returns one definition row (admin).
func (s *Store) GetNotification(ctx context.Context, user *auth.User, id int64) (Notification, error) {
	var n Notification
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return n, err
	}
	err := s.DB.QueryRow(`SELECT NotificationID,Type,Title,Body,
		COALESCE(NULLIF(LinkedProductID,''),0),Audience,CreatedAt,COALESCE(SendAt,''),Status
		FROM Notifications WHERE NotificationID=? AND UserName=''`, id).
		Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.LinkedProductID, &n.Audience, &n.CreatedAt, &n.SendAt, &n.Status)
	if err == sql.ErrNoRows {
		return n, errors.New("التنبيه غير موجود")
	}
	return n, err
}

// ListInbox lists the recipient's delivered notifications (newest first).
// Publishing of due scheduled notifications runs first (best effort).
func (s *Store) ListInbox(ctx context.Context, user *auth.User, limit int) ([]Notification, error) {
	_, _ = s.PublishDueNotifications(ctx)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.Query(`SELECT NotificationID,Type,Title,Body,
		COALESCE(NULLIF(LinkedProductID,''),0),Audience,IsRead,CreatedAt,COALESCE(SendAt,''),Status
		FROM Notifications WHERE UserName=? AND Status='sent' ORDER BY NotificationID DESC LIMIT ?`,
		user.UserName, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		var n Notification
		var isRead int
		if err := rows.Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.LinkedProductID, &n.Audience, &isRead, &n.CreatedAt, &n.SendAt, &n.Status); err != nil {
			return nil, err
		}
		n.UserName = user.UserName
		n.IsRead = isRead == 1
		out = append(out, n)
	}
	return out, rows.Err()
}

// UnreadNotificationCount returns the recipient's unread count (bell badge).
func (s *Store) UnreadNotificationCount(ctx context.Context, user *auth.User) (int, error) {
	_, _ = s.PublishDueNotifications(ctx)
	var n int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM Notifications
		WHERE UserName=? AND Status='sent' AND IsRead=0`, user.UserName).Scan(&n)
	return n, err
}

// MarkNotificationRead marks one inbox row read (only its owner).
func (s *Store) MarkNotificationRead(ctx context.Context, user *auth.User, id int64) error {
	res, err := s.DB.Exec(`UPDATE Notifications SET IsRead=1
		WHERE NotificationID=? AND UserName=? AND Status='sent'`, id, user.UserName)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("التنبيه غير موجود")
	}
	return nil
}

// MarkAllNotificationsRead marks the whole inbox read.
func (s *Store) MarkAllNotificationsRead(ctx context.Context, user *auth.User) error {
	_, err := s.DB.Exec(`UPDATE Notifications SET IsRead=1 WHERE UserName=? AND Status='sent'`, user.UserName)
	return err
}

// GetUserNotificationSettings returns all per-type toggles for a user
// (missing rows default to enabled).
func (s *Store) GetUserNotificationSettings(ctx context.Context, user *auth.User) ([]NotificationSetting, error) {
	rows, err := s.DB.Query(`SELECT NotifType,Enabled FROM NotificationSettings WHERE UserName=?`, user.UserName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]bool{}
	for rows.Next() {
		var t string
		var e int
		if err := rows.Scan(&t, &e); err != nil {
			return nil, err
		}
		m[t] = e == 1
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]NotificationSetting, 0, len(ValidNotifTypes))
	for _, t := range ValidNotifTypes {
		enabled, ok := m[t]
		if !ok {
			enabled = true
		}
		out = append(out, NotificationSetting{UserName: user.UserName, Type: t, Enabled: enabled})
	}
	return out, nil
}

// SetUserNotificationSetting sets one per-user per-type toggle.
// A user edits their own settings; an admin may edit anyone's.
func (s *Store) SetUserNotificationSetting(ctx context.Context, user *auth.User, targetUser, notifType string, enabled bool) error {
	if !isNotifTypeValid(notifType) {
		return errors.New("نوع التنبيه غير معروف")
	}
	targetUser = strings.TrimSpace(targetUser)
	if targetUser == "" {
		return errors.New("اسم المستخدم مطلوب")
	}
	if targetUser != user.UserName {
		if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
			return err
		}
	}
	e := 0
	if enabled {
		e = 1
	}
	_, err := s.DB.Exec(`INSERT INTO NotificationSettings(UserName,NotifType,Enabled) VALUES(?,?,?)
		ON CONFLICT(UserName,NotifType) DO UPDATE SET Enabled=excluded.Enabled`,
		targetUser, notifType, e)
	return err
}

// ListSendLog returns the full send log for a definition (admin), newest first.
func (s *Store) ListSendLog(ctx context.Context, user *auth.User, notificationID int64, limit int) ([]SendLogEntry, error) {
	if err := rbac.Require(user.Role, rbac.PermManageNotifications); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.DB.Query(`SELECT LogID,NotificationID,UserName,EventKey,SentAt,
		COALESCE(Status,'sent') FROM NotificationSendLog WHERE NotificationID=? ORDER BY LogID DESC LIMIT ?`, notificationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SendLogEntry
	for rows.Next() {
		var e SendLogEntry
		if err := rows.Scan(&e.ID, &e.NotificationID, &e.UserName, &e.EventKey, &e.SentAt, &e.Status); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Automatic triggers (called by other domain builders) ---

// NotifyPriceDrop sends a price-drop alert for a product to its cart
// holders + previous buyers (Python resolve_targets, M10 P-20), deduped
// per product + new price. The body renders the admin-editable
// price-drop template (Python DEFAULT_TEMPLATES) with {product}
// {old_price} {new_price} formatted as "25.00 ج.م". A global toggle OFF
// suppresses the send but logs one skipped_disabled row per would-be
// recipient (Python F-M3, via deliverNotificationTx). Returns recipients sent.
func (s *Store) NotifyPriceDrop(ctx context.Context, actor *auth.User, productID int64, productName string, oldPrice, newPrice int64) (int, error) {
	if newPrice >= oldPrice {
		return 0, errors.New("السعر الجديد ليس أقل من السعر القديم")
	}
	// Rendered outside the Tx (GetNotifTemplate reads AppSettings on a
	// separate connection; a read inside the write Tx risks SQLITE_BUSY).
	body := renderNotifTemplate(s.GetNotifTemplate(NotifPriceDrop), map[string]string{
		"product":   productName,
		"old_price": money.FormatEGP(money.Cents(oldPrice)),
		"new_price": money.FormatEGP(money.Cents(newPrice)),
	})
	title := "انخفاض سعر: " + productName
	var defID int64
	sent := 0
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO Notifications
			(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
			VALUES('price_drop',?,?,?,'product:'||?, '',0,?,?,'sent')`,
			title, body,
			nullableInt(productID), productID, Now(), Now())
		if err != nil {
			return err
		}
		defID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		n, err := deliverNotificationTx(tx, defID, NotifPriceDrop,
			title, body,
			productID, fmt.Sprintf("product:%d", productID),
			fmt.Sprintf("price_drop:%d:%d", productID, newPrice))
		if err != nil {
			return err
		}
		sent = n
		if sent == 0 {
			// PR-L2: reached nobody (no cart holders / previous buyers,
			// or all deduped / disabled) — leave no 'sent' definition
			// row behind.
			if err := dropEmptyDefinitionTx(tx, defID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return sent, nil
}

// NotifyOffer sends an offer alert. If the offer targets specific products,
// only the cart holders + previous buyers of those products are targeted
// (Python resolve_targets, M10 P-20); otherwise all active users.
// The body renders the admin-editable offer template (Python
// DEFAULT_TEMPLATES) with {product} (up to 3 product names, "…" past 3)
// and {offer} (the offer name). Dedupe per offer id. A global toggle OFF
// suppresses the send but logs one skipped_disabled row per would-be
// recipient (Python F-M3, via deliverNotificationTx).
func (s *Store) NotifyOffer(ctx context.Context, actor *auth.User, offerID int64, offerName string) (int, error) {
	audience := "all"
	var productIDs []int64
	rows, err := s.DB.Query(`SELECT TargetID FROM OfferTargets WHERE OfferID=? AND TargetType='product'`, offerID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var pid sql.NullInt64
			if err := rows.Scan(&pid); err == nil && pid.Valid && pid.Int64 > 0 {
				productIDs = append(productIDs, pid.Int64)
			}
		}
		rows.Close()
	}
	if len(productIDs) > 0 {
		audience = "product"
		// R3 SERVER-L1: Python notify_offer iterates
		// sorted(product_ids) (notifications.py:753), so the
		// {product} names render sorted, not in insertion order.
		sort.Slice(productIDs, func(i, j int) bool { return productIDs[i] < productIDs[j] })
	}
	// Rendered outside the Tx (reads Products + AppSettings on separate
	// connections; reads inside the write Tx risk SQLITE_BUSY).
	var names []string
	for _, pid := range productIDs {
		var nm string
		if err := s.DB.QueryRow(`SELECT ProductName FROM Products WHERE ProductID=?`, pid).Scan(&nm); err == nil && nm != "" {
			names = append(names, nm)
		}
	}
	productText := strings.Join(names, ", ")
	if len(names) > 3 {
		productText = strings.Join(names[:3], ", ") + "…"
	}
	title := "عرض جديد: " + offerName
	body := renderNotifTemplate(s.GetNotifTemplate(NotifOffer), map[string]string{
		"product": productText,
		"offer":   offerName,
	})
	sent := 0
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO Notifications
			(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
			VALUES('offer',?,?,NULL,?,'',0,?,?,'sent')`,
			title, body, audience, Now(), Now())
		if err != nil {
			return err
		}
		defID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		total := 0
		if len(productIDs) == 0 {
			n, err := deliverNotificationTx(tx, defID, NotifOffer, title,
				body, 0, "all", fmt.Sprintf("offer:%d", offerID))
			if err != nil {
				return err
			}
			total = n
		} else {
			for _, pid := range productIDs {
				n, err := deliverNotificationTx(tx, defID, NotifOffer, title,
					body, pid, fmt.Sprintf("product:%d", pid),
					fmt.Sprintf("offer:%d", offerID))
				if err != nil {
					return err
				}
				total += n
			}
		}
		sent = total
		if total == 0 {
			// PR-L2: reached nobody (empty product audience, or all
			// deduped / disabled) — leave no 'sent' definition row behind.
			if err := dropEmptyDefinitionTx(tx, defID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return sent, nil
}

// NotifyLowStock sends a low-stock alert to admin/manager users only.
// Dedupe per product + current quantity, so it re-fires when stock drops further.
func (s *Store) NotifyLowStock(ctx context.Context, actor *auth.User, productID int64, productName string, qtyMilli, minQtyMilli int64) (int, error) {
	sent := 0
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO Notifications
			(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
			VALUES('low_stock',?,?,?,'admins','',0,?,?,'sent')`,
			"مخزون منخفض: "+productName,
			fmt.Sprintf("وصل مخزون %s إلى الحد الأدنى", productName),
			nullableInt(productID), Now(), Now())
		if err != nil {
			return err
		}
		defID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		admins, err := tx.Query(`SELECT UserName FROM Users WHERE IsActive=1 AND Role IN ('admin','manager')`)
		if err != nil {
			return err
		}
		defer admins.Close()
		var names []string
		for admins.Next() {
			var nm string
			if err := admins.Scan(&nm); err != nil {
				return err
			}
			names = append(names, nm)
		}
		admins.Close()
		eventKey := fmt.Sprintf("low_stock:%d:%d", productID, qtyMilli)
		for _, name := range names {
			enabled, err := userNotifEnabled(tx, name, NotifLowStock)
			if err != nil {
				return err
			}
			if !enabled {
				// FIX-12 SW-M13: a disabled-type skip leaves a log row.
				if err := insertSkipLogTx(tx, defID, name, eventKey, SendStatusSkippedDisabled); err != nil {
					return err
				}
				continue
			}
			res, err := tx.Exec(`INSERT OR IGNORE INTO NotificationSendLog
				(NotificationID,UserName,EventKey,SentAt,Status) VALUES(?,?,?,?,'sent')`, defID, name, eventKey, Now())
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			if n == 0 {
				// FIX-12 SW-M13: a duplicate re-dispatch leaves a log row.
				if err := insertSkipLogTx(tx, defID, name, eventKey, SendStatusSkippedDuplicate); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(`INSERT INTO Notifications
				(Type,Title,Body,LinkedProductID,Audience,UserName,IsRead,CreatedAt,SendAt,Status)
				VALUES('low_stock',?,?,?,'admins',?,0,?,?,'sent')`,
				"مخزون منخفض: "+productName,
				fmt.Sprintf("وصل مخزون %s إلى الحد الأدنى", productName),
				nullableInt(productID), name, Now(), Now()); err != nil {
				return err
			}
			sent++
		}
		if sent == 0 {
			// PR-L2: reached nobody (all deduped / disabled) — leave no
			// 'sent' definition row behind.
			if err := dropEmptyDefinitionTx(tx, defID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return sent, nil
}
