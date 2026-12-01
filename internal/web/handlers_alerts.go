// Package web — the dedicated alerts screen (M10-5).
//
// Python app/ui/alerts.py AlertsDialog: the three alert kinds the hub
// bell badge counts — low-stock products, products expiring within their
// per-product alert window, unresolved audit alerts — plus "تعليم الكل
// كمقروء" (mark-all-read), which marks the audit alerts read (Python
// services.mark_alerts_read: GLOBAL, not per-user). The hub alerts band
// stays as-is; this page is the dedicated screen.
package web

import (
	"net/http"
	"strings"
	"time"

	"cashierpos-go/internal/money"
	"cashierpos-go/internal/store"
)

// alertsPageData is the /alerts page data: three pre-formatted lists, in
// Python AlertsDialog order (low-stock, near-expiry, unresolved audit
// alerts). Dates render dd/MM/yyyy (expiry) / dd/MM/yyyy HH:mm (audit),
// like Python format_date_only_ar / format_date_ar.
type alertsPageData struct {
	LowStock []string
	Expiring []string
	Audit    []string
	HasAudit bool // unresolved audit alerts exist (the section lists them)
	// HasUnreadAudit gates the mark-all-read button (R3 UI-L1): the
	// button stays enabled while any listed alert is unread, and
	// disables once all are read — read != resolved, so the section
	// can still list alerts while the button is disabled.
	HasUnreadAudit bool
	Marked         int // set after a mark-all-read POST (shown as a notice)
}

func formatAlertDate(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if t, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(raw)); err == nil {
		return t.Format("02/01/2006 15:04")
	}
	if t, err := time.Parse("2006-01-02", strings.TrimSpace(raw)); err == nil {
		return t.Format("02/01/2006")
	}
	return strings.TrimSpace(raw)
}

func formatAlertDateOnly(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if t, err := time.Parse("2006-01-02", strings.TrimSpace(raw)); err == nil {
		return t.Format("02/01/2006")
	}
	return strings.TrimSpace(raw)
}

func (s *Server) loadAlertsData(r *http.Request) (alertsPageData, error) {
	u := CurrentUser(r)
	ctx := r.Context()
	var data alertsPageData
	low, err := s.Store.LowStockProducts(ctx, u)
	if err != nil {
		return data, err
	}
	for _, p := range low {
		data.LowStock = append(data.LowStock,
			p.Name+" — الكمية "+money.FormatQty(p.Quantity)+" / الحد الأدنى "+money.FormatQty(p.MinQuantity))
	}
	exp, err := s.Store.ExpiringProducts(ctx, u)
	if err != nil {
		return data, err
	}
	today := store.Today()
	for _, p := range exp {
		state := "ينتهي في"
		if p.ExpiryDate != "" && p.ExpiryDate < today {
			state = "منتهي في"
		}
		data.Expiring = append(data.Expiring,
			p.Name+" — "+state+" "+formatAlertDateOnly(p.ExpiryDate))
	}
	aud, err := s.Store.UnresolvedAuditAlerts(ctx, u, 100)
	if err != nil {
		return data, err
	}
	for _, a := range aud {
		text := a.AlertMessage
		if when := formatAlertDate(a.AlertDate); when != "" {
			text += " (" + when + ")"
		}
		data.Audit = append(data.Audit, text)
		if !a.IsRead {
			data.HasUnreadAudit = true
		}
	}
	data.HasAudit = len(data.Audit) > 0
	return data, nil
}

// handleAlerts renders the dedicated alerts screen (GET /alerts,
// Admin/Manager only — same gate as the audit screen, matching Python's
// admin-only hub bell that opens it).
func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	data, err := s.loadAlertsData(r)
	if err != nil {
		s.renderAdminErr(w, r, "alerts.html", Page{Title: "التنبيهات", ActiveNav: "alerts"}, err)
		return
	}
	_ = s.render(w, r, "alerts.html", Page{Title: "التنبيهات", ActiveNav: "alerts", Data: data})
}

// handleAlertsReadAll marks every audit alert read (POST /alerts/read-all)
// and returns to the screen with the count.
func (s *Server) handleAlertsReadAll(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	n, err := s.Store.MarkAllAuditAlertsRead(r.Context(), u)
	if err != nil {
		s.renderAdminErr(w, r, "alerts.html", Page{Title: "التنبيهات", ActiveNav: "alerts"}, err)
		return
	}
	data, err := s.loadAlertsData(r)
	if err != nil {
		s.renderAdminErr(w, r, "alerts.html", Page{Title: "التنبيهات", ActiveNav: "alerts"}, err)
		return
	}
	data.Marked = n
	_ = s.render(w, r, "alerts.html", Page{Title: "التنبيهات", ActiveNav: "alerts",
		Notice: "تم تعليم كل تنبيهات التدقيق كمقروءة", Data: data})
}
