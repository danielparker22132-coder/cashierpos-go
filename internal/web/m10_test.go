// Package web_test — M10 (notifications / bells polish) end-to-end tests.
//
// Every test drives the real HTTP server (httptest) with a real client
// against a fresh database, like e2e_test.go. Seed rows go in with plain
// SQL; assertions read the rendered HTML.
package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"cashierpos-go/internal/store"
)

func m10SeedAuditAlert(t *testing.T, e *e2eEnv, msg string) {
	t.Helper()
	if _, err := e.store.DB.Exec(`INSERT INTO AuditAlerts(UserName,AlertType,AlertMessage,AlertValue,Threshold,IsRead,IsResolved,AlertDate)
		VALUES('admin','cancel_amount',?,1000,0,0,0,'2026-12-01 10:00:00')`, msg); err != nil {
		t.Fatalf("seed audit alert: %v", err)
	}
}

func m10SeedOnlineOrder(t *testing.T, e *e2eEnv, name, status, pay string) {
	t.Helper()
	if _, err := e.store.DB.Exec(`INSERT INTO OnlineOrders(CustomerName,ItemsJSON,TotalAmount,Status,PaymentStatus,CreatedAt)
		VALUES(?, '[]', 1000, ?, ?, ?)`, name, status, pay, store.Today()); err != nil {
		t.Fatalf("seed online order: %v", err)
	}
}

// M10-2: the audit bell renders Python's exact text "تنبيه جديد: N"
// (hub.py _refresh_audit_badge), admin-only, hidden at 0, click opens Audit.
func TestM10_AuditBellExactText(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	mgr := e.managerClient()
	cash := e.cashierClient()

	// Count 0: no audit bell text anywhere for the admin.
	if code, body := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub admin: want 200, got %d", code)
	} else if strings.Contains(body, "تنبيه جديد:") {
		t.Fatalf("admin hub with 0 alerts should not show the audit bell text")
	}
	// One unread alert: exact text + live count + Audit target.
	m10SeedAuditAlert(t, e, "تنبيه تدقيق تجريبي")
	if code, body := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub admin: want 200, got %d", code)
	} else {
		if !strings.Contains(body, `تنبيه جديد: <span class="count num">1</span>`) {
			t.Fatalf("admin hub should show exact 'تنبيه جديد: 1' text; body=%q", truncate(body, 2000))
		}
		if !strings.Contains(body, `<a class="bell-link" href="/audit"`) {
			t.Fatalf("audit bell should link to /audit")
		}
	}
	// Manager = Admin: the manager sees the same bell.
	if code, body := e.get(mgr, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub manager: want 200, got %d", code)
	} else if !strings.Contains(body, "تنبيه جديد:") {
		t.Fatalf("manager hub should show the audit bell")
	}
	// Cashier never sees it.
	if code, body := e.get(cash, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub cashier: want 200, got %d", code)
	} else if strings.Contains(body, "تنبيه جديد:") {
		t.Fatalf("cashier hub should never show the audit bell")
	}
}

// M10-3 + M10-4: the web-orders live banner carries Python's exact
// evidence sentence + a "تحديث الآن" button that re-polls; the evidence
// chip opens the orders page on the evidence tab.
func TestM10_WebOrdersBannerAndEvidenceTab(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()

	// Nothing pending: the banner is hidden (both counts zero).
	if code, body := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub: want 200, got %d", code)
	} else {
		if !strings.Contains(body, `id="orders-banner" class="alert warn" role="alert" style="display:none"`) {
			t.Fatalf("banner should be hidden with nothing pending; body=%q", truncate(body, 1500))
		}
		if !strings.Contains(body, `id="orders-banner-evidence-wrap" style="display:none"`) {
			t.Fatalf("evidence wrap should be hidden with no evidence")
		}
	}
	m10SeedOnlineOrder(t, e, "أحمد", "CREATED", "AWAITING_VERIFICATION")
	m10SeedOnlineOrder(t, e, "سارة", "CREATED", "PAID")

	// The live poll endpoints report the fresh counts.
	if code, body := e.getJSON(admin, "/api/staff/orders/pending-evidence"); code != http.StatusOK {
		t.Fatalf("pending-evidence API: want 200, got %d", code)
	} else if body["pendingEvidence"] != float64(1) {
		t.Fatalf("pendingEvidence = %v, want 1", body["pendingEvidence"])
	}
	// The banner shows Python's exact evidence sentence + refresh button.
	if code, body := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "تنبيه عمليات فوري: يوجد") || !strings.Contains(body, "إيصال تحويل إلكتروني بانتظار الاعتماد المالي.") {
			t.Fatalf("hub should show Python's exact banner sentence; body=%q", truncate(body, 2000))
		}
		if !strings.Contains(body, `<span id="orders-banner-evidence">1</span>`) {
			t.Fatalf("banner evidence count should be 1")
		}
		if !strings.Contains(body, `class="btn btn-small orders-refresh-now">تحديث الآن</button>`) {
			t.Fatalf("banner should have the 'تحديث الآن' refresh button")
		}
		// The nav evidence chip links to the orders evidence tab.
		if !strings.Contains(body, `href="/orders?tab=evidence"`) {
			t.Fatalf("evidence chip should link to /orders?tab=evidence")
		}
	}
	// The evidence tab lists only the evidence-pending order.
	if code, body := e.get(admin, "/orders?tab=evidence"); code != http.StatusOK {
		t.Fatalf("GET /orders?tab=evidence: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "أحمد") {
			t.Fatalf("evidence tab should list the evidence-pending order")
		}
		if strings.Contains(body, "سارة") {
			t.Fatalf("evidence tab should not list the paid order")
		}
		if !strings.Contains(body, "تعرض الطلبات بانتظار مراجعة دليل الدفع فقط") {
			t.Fatalf("evidence tab should say it filters to evidence-pending orders")
		}
	}
	// The unfiltered list still shows both.
	if code, body := e.get(admin, "/orders"); code != http.StatusOK {
		t.Fatalf("GET /orders: want 200, got %d", code)
	} else if !strings.Contains(body, "أحمد") || !strings.Contains(body, "سارة") {
		t.Fatalf("unfiltered orders list should show both orders")
	}
}

// M10-5: the dedicated /alerts screen — three sections + mark-all-read.
// The hub alerts band stays as-is (still lists the low-stock count).
func TestM10_AlertsScreen(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()

	today, _ := time.Parse("2006-01-02", store.Today())
	expiry := today.AddDate(0, 0, 3).Format("2006-01-02")
	if _, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,RetailPrice,Quantity,MinQuantity,IsActive)
		VALUES('سكر',5000,1000,5000,1)`); err != nil {
		t.Fatalf("seed low-stock product: %v", err)
	}
	if _, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,RetailPrice,Quantity,MinQuantity,IsActive,IsExpiryTracked,ExpiryDate,ExpiryAlertDays)
		VALUES('لبن',3000,10000,5000,1,1,?,30)`, expiry); err != nil {
		t.Fatalf("seed expiring product: %v", err)
	}
	m10SeedAuditAlert(t, e, "تنبيه تدقيق غير محلول")

	// Cashier is denied (same gate as the audit screen).
	if code, _ := e.get(cash, "/alerts"); code != http.StatusForbidden {
		t.Fatalf("cashier GET /alerts: want 403, got %d", code)
	}
	if code, body := e.get(admin, "/alerts"); code != http.StatusOK {
		t.Fatalf("GET /alerts admin: want 200, got %d", code)
	} else {
		for _, want := range []string{
			"منخفض المخزون (1)", "سكر — الكمية 1 / الحد الأدنى 5",
			"قارب الانتهاء (1)", "لبن — ينتهي في",
			"تنبيهات التدقيق غير المحلولة (1)", "تنبيه تدقيق غير محلول",
			"تعليم الكل كمقروء",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("/alerts should contain %q; body=%q", want, truncate(body, 2000))
			}
		}
	}
	// The hub band still lists the low-stock count (band stays as-is).
	if code, body := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub: want 200, got %d", code)
	} else if !strings.Contains(body, "صنف وصل للحد الأدنى في المخزون") {
		t.Fatalf("hub alerts band should still list low stock")
	}
	// Mark-all-read marks audit alerts READ (Python mark_alerts_read:
	// UPDATE AuditAlerts SET IsRead=1) — it does NOT resolve them, so
	// the section still lists the unresolved alert (Python _load
	// re-reads unresolved_audit_alerts); what clears is the bell,
	// which counts IsRead=0.
	if code, body := e.postForm(admin, "/alerts/read-all", url.Values{}); code != http.StatusOK {
		t.Fatalf("POST /alerts/read-all: want 200, got %d", code)
	} else if !strings.Contains(body, "تم تعليم كل تنبيهات التدقيق كمقروءة") {
		t.Fatalf("mark-all-read should confirm; body=%q", truncate(body, 1500))
	}
	if code, body := e.get(admin, "/alerts"); code != http.StatusOK {
		t.Fatalf("GET /alerts after read-all: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "تنبيهات التدقيق غير المحلولة (1)") {
			t.Fatalf("audit section still lists the unresolved alert after mark-all-read (read != resolved)")
		}
		// Low-stock and near-expiry sections are untouched (read-all
		// marks audit alerts only — it never clears stock alerts).
		if !strings.Contains(body, "منخفض المخزون (1)") || !strings.Contains(body, "قارب الانتهاء (1)") {
			t.Fatalf("stock sections should be untouched by mark-all-read")
		}
	}
	// The bell clears: it counts unread (IsRead=0) audit alerts.
	if code, body := e.get(admin, "/hub"); code != http.StatusOK {
		t.Fatalf("GET /hub after read-all: want 200, got %d", code)
	} else if strings.Contains(body, "تنبيه جديد:") {
		t.Fatalf("audit bell should clear after mark-all-read")
	}
}

// M10-1 (web): the notifications settings screen carries the admin
// global toggles + templates; an invalid template is refused and the
// stored template is unchanged; cashiers never see the admin section.
func TestM10_NotificationSettingsAdmin(t *testing.T) {
	e := readyEnv(t, false)
	mgr := e.managerClient()
	cash := e.cashierClient()

	if code, body := e.get(mgr, "/notifications/settings"); code != http.StatusOK {
		t.Fatalf("GET /notifications/settings manager: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "الإعدادات العامة (للمدير)") {
			t.Fatalf("manager settings should show the admin section")
		}
		if !strings.Contains(body, "خبر سار! سعر المنتج {product}") {
			t.Fatalf("manager settings should show the default price-drop template")
		}
	}
	if code, body := e.get(cash, "/notifications/settings"); code != http.StatusOK {
		t.Fatalf("GET /notifications/settings cashier: want 200, got %d", code)
	} else if strings.Contains(body, "الإعدادات العامة (للمدير)") {
		t.Fatalf("cashier settings should not show the admin section")
	}

	allTypes := url.Values{}
	for _, typ := range []string{"price_drop", "offer", "custom", "scheduled", "low_stock", "audit_alert"} {
		allTypes.Set("type_"+typ, "1")
	}
	// Save: price-drop toggle OFF (checkbox absent) + edited template.
	v := url.Values{}
	for k, vs := range allTypes {
		v[k] = vs
	}
	v.Set("template_price_drop", "تخفيض {product} {old_price} {new_price}")
	v.Set("template_offer", "عرض مميز! أصبح المنتج {product} الموجود في سلة التسوق الخاصة بك متاحاً بسعر مخفض ({offer}). لا تفوّت الفرصة!")
	v.Set("template_custom", "")
	if code, body := e.postForm(mgr, "/notifications/settings", v); code != http.StatusOK {
		t.Fatalf("POST settings: want 200, got %d", code)
	} else if !strings.Contains(body, "تم حفظ إعدادات التنبيهات") {
		t.Fatalf("settings save should confirm; body=%q", truncate(body, 1500))
	}
	if code, body := e.get(mgr, "/notifications/settings"); code != http.StatusOK {
		t.Fatalf("GET settings after save: want 200, got %d", code)
	} else {
		if !strings.Contains(body, "تخفيض {product} {old_price} {new_price}") {
			t.Fatalf("edited template should be shown after save")
		}
		if !strings.Contains(body, `name="global_price_drop_enabled" value="1">`) {
			t.Fatalf("price-drop global toggle should be OFF after save")
		}
	}
	// Invalid template: refused with an Arabic message, stored value kept.
	v.Set("global_price_drop_enabled", "1")
	v.Set("template_price_drop", "نص {foo}")
	if code, body := e.postForm(mgr, "/notifications/settings", v); code != http.StatusOK {
		t.Fatalf("POST invalid template: want 200, got %d", code)
	} else if !strings.Contains(body, "غير معروف") {
		t.Fatalf("invalid template should be refused with an Arabic message; body=%q", truncate(body, 1500))
	}
	if code, body := e.get(mgr, "/notifications/settings"); code != http.StatusOK {
		t.Fatalf("GET settings after refused save: want 200, got %d", code)
	} else if !strings.Contains(body, "تخفيض {product} {old_price} {new_price}") {
		t.Fatalf("refused template edit must leave the stored template unchanged")
	}
	// A cashier POST carrying global fields must not change them.
	v2 := url.Values{}
	for k, vs := range allTypes {
		v2[k] = vs
	}
	v2.Set("global_price_drop_enabled", "1")
	v2.Set("template_price_drop", "عبث {product}")
	_, _ = e.postForm(cash, "/notifications/settings", v2)
	if code, body := e.get(mgr, "/notifications/settings"); code != http.StatusOK {
		t.Fatalf("GET settings after cashier POST: want 200, got %d", code)
	} else if !strings.Contains(body, "تخفيض {product} {old_price} {new_price}") {
		t.Fatalf("cashier POST must not change the admin template")
	}
}
