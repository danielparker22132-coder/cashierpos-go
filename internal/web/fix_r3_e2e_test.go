// Package web_test — R3 fix-round pins needing the e2e harness
// (readyEnv, truncate, m10SeedAuditAlert live in package web_test).
package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// R3 SERVER-L2: a settings save with a rejected template changes
// NOTHING — per-user toggles, global toggles and all templates stay
// exactly as before. Mutation: drop the pre-validation in
// handleNotifSettingsSave and the user toggle flips + the global
// toggle flips before the template error returns.
func TestR3_BadTemplateSavesNothing(t *testing.T) {
	e := readyEnv(t, false)
	mgr := e.managerClient()
	allTypes := url.Values{}
	for _, typ := range []string{"price_drop", "offer", "custom", "scheduled", "low_stock", "audit_alert"} {
		allTypes.Set("type_"+typ, "1")
	}
	// Baseline valid save: user price_drop toggle OFF (absent),
	// global price_drop ON, edited templates.
	v := url.Values{}
	for k, vs := range allTypes {
		v[k] = vs
	}
	delete(v, "type_price_drop")
	v.Set("global_price_drop_enabled", "1")
	v.Set("global_offer_enabled", "1")
	v.Set("template_price_drop", "تخفيض {product} {old_price} {new_price}")
	v.Set("template_offer", "عرض {product} {offer}")
	v.Set("template_custom", "")
	if code, body := e.postForm(mgr, "/notifications/settings", v); code != http.StatusOK || !strings.Contains(body, "تم حفظ إعدادات التنبيهات") {
		t.Fatalf("baseline save: want 200 + confirmation, got %d body=%q", code, truncate(body, 500))
	}
	readSetting := func(key string) string {
		var val string
		if err := e.store.DB.QueryRow(`SELECT Value FROM AppSettings WHERE Key=?`, key).Scan(&val); err != nil {
			t.Fatalf("read setting %s: %v", key, err)
		}
		return val
	}
	readToggle := func(typ string) int {
		var n int
		if err := e.store.DB.QueryRow(`SELECT Enabled FROM NotificationSettings WHERE UserName='manager' AND NotifType=?`, typ).Scan(&n); err != nil {
			t.Fatalf("read user toggle %s: %v", typ, err)
		}
		return n
	}
	if got := readToggle("price_drop"); got != 0 {
		t.Fatalf("baseline user price_drop toggle = %d, want 0", got)
	}
	if got := readSetting("notif_price_drop_enabled"); got != "1" {
		t.Fatalf("baseline global price_drop = %q, want 1", got)
	}
	if got := readSetting("notif_template_offer"); got != "عرض {product} {offer}" {
		t.Fatalf("baseline offer template = %q", got)
	}

	// Bad save: user toggle ON + global OFF + a template with an
	// unknown placeholder — all three must be refused together.
	v2 := url.Values{}
	for k, vs := range allTypes {
		v2[k] = vs
	}
	v2.Set("template_price_drop", "تخفيض {product} {old_price} {new_price}")
	v2.Set("template_offer", "عرض {unknown}")
	v2.Set("template_custom", "")
	if code, body := e.postForm(mgr, "/notifications/settings", v2); code != http.StatusOK || !strings.Contains(body, "غير معروف") {
		t.Fatalf("bad-template save: want 200 with غير معروف, got %d body=%q", code, truncate(body, 500))
	}
	if got := readToggle("price_drop"); got != 0 {
		t.Fatalf("after refused save user price_drop toggle = %d, want 0 (unchanged)", got)
	}
	if got := readSetting("notif_price_drop_enabled"); got != "1" {
		t.Fatalf("after refused save global price_drop = %q, want 1 (unchanged)", got)
	}
	if got := readSetting("notif_template_offer"); got != "عرض {product} {offer}" {
		t.Fatalf("after refused save offer template = %q, want unchanged", got)
	}
	if got := readSetting("notif_template_price_drop"); got != "تخفيض {product} {old_price} {new_price}" {
		t.Fatalf("after refused save price-drop template = %q, want unchanged", got)
	}
}

// R3 UI-L1: the mark-all-read button disables once every audit alert
// is read — while the unresolved section still lists them (read !=
// resolved). Mutation: gate the button on HasAudit again and it stays
// enabled after read-all.
func TestR3_MarkAllReadDisablesButton(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	m10SeedAuditAlert(t, e, "تنبيه تدقيق غير محلول")
	if code, body := e.get(admin, "/alerts"); code != http.StatusOK {
		t.Fatalf("GET /alerts: want 200, got %d", code)
	} else if strings.Contains(body, "disabled>تعليم الكل كمقروء") {
		t.Fatalf("button must be enabled while an alert is unread; body=%q", truncate(body, 1500))
	}
	if code, body := e.postForm(admin, "/alerts/read-all", url.Values{}); code != http.StatusOK || !strings.Contains(body, "تم تعليم كل تنبيهات التدقيق كمقروءة") {
		t.Fatalf("POST /alerts/read-all: want 200 + confirmation, got %d body=%q", code, truncate(body, 500))
	}
	if code, body := e.get(admin, "/alerts"); code != http.StatusOK {
		t.Fatalf("GET /alerts after read-all: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "disabled>تعليم الكل كمقروء") {
			t.Fatalf("button must be disabled once all alerts are read; body=%q", truncate(body, 1500))
		}
		if !strings.Contains(body, "تنبيهات التدقيق غير المحلولة (1)") {
			t.Fatalf("unresolved section must still list the read alert; body=%q", truncate(body, 1500))
		}
	}
}

// R3 UI-M1: the two wave-3-changed surfaces render the standing clock
// format hh:mm | yyyy-MM-dd with NO seconds — the print date line and
// the orders-list CreatedAt cell. Mutation: render either raw value
// again and the ":00" seconds reappear in the body.
func TestR3_TimestampsHaveNoSeconds(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	res, err := e.store.DB.Exec(`INSERT INTO OnlineOrders(CustomerName,ItemsJSON,TotalAmount,Status,PaymentStatus,CreatedAt)
		VALUES('أحمد', '[]', 1000, 'CREATED', 'PAID', '2026-12-01 16:00:00')`)
	if err != nil {
		t.Fatalf("seed online order: %v", err)
	}
	_ = res
	if code, body := e.get(admin, "/orders"); code != http.StatusOK {
		t.Fatalf("GET /orders: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "16:00 | 2026-12-01") {
			t.Fatalf("orders list should render 16:00 | 2026-12-01; body=%q", truncate(body, 2000))
		}
		if strings.Contains(body, "16:00:00") {
			t.Fatalf("orders list must not render seconds (16:00:00); body=%q", truncate(body, 2000))
		}
	}
	res, err = e.store.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,CustomerID,TotalAmount,NetAmount,PaidAmount,PaymentMethod,UserName,UserID,InvoiceDate)
		VALUES(1,1,3000,3000,3000,'Cash','admin',1,'2026-12-01 17:40:00')`)
	if err != nil {
		t.Fatalf("seed invoice: %v", err)
	}
	invID, _ := res.LastInsertId()
	if code, body := e.get(admin, "/sales/"+strconv.FormatInt(invID, 10)+"/print"); code != http.StatusOK {
		t.Fatalf("GET /sales/%d/print: want 200, got %d", invID, code)
	} else {
		if !strings.Contains(body, "17:40 | 2026-12-01") {
			t.Fatalf("print page should render 17:40 | 2026-12-01; body=%q", truncate(body, 2000))
		}
		if strings.Contains(body, "17:40:00") {
			t.Fatalf("print page must not render seconds (17:40:00); body=%q", truncate(body, 2000))
		}
	}
}
