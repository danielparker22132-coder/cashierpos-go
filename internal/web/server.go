// Package web is the single HTTP server: Arabic RTL HTML UI (embedded
// templates) plus a JSON API under /api. Handlers are methods on *Server;
// each domain registers its routes via registerXxxRoutes (see routes.go).
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
	"cashierpos-go/internal/store"
)

//go:embed templates
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// Server holds the store and parsed templates.
type Server struct {
	Store *store.Store
	Mux   *http.ServeMux
	tmpl  *template.Template
	// jwtSecret signs staff JWTs (FIX-3 H1); generated once per database
	// and persisted in AppSettings ("jwt_secret").
	jwtSecret string
}

type ctxKey int

const userKey ctxKey = 1

// customerKey carries the storefront customer user (M6: a separate session
// namespace from staff — a customer session never populates userKey).
const customerKey ctxKey = 2

// bellContext is the dot of the shared "bells" partial: the page plus
// which rendering the caller wants ("link" for the topbar / hub bells
// row, "nav" for the nav's التنبيهات link).
type bellContext struct {
	Page    Page
	Variant string
}

// formatLedgerTime renders a stored date ("2006-01-02") or datetime
// ("2006-01-02 15:04:05") as "hh:mm | yyyy-MM-dd" with NO seconds
// (FX-B #3 — the program-wide no-seconds law; same shape as the
// store's formatHistoryTime). A date-only value renders at midnight
// ("00:00 | yyyy-MM-dd"). An unparsable or empty value passes through
// unchanged — the display never invents or drops a date.
func formatLedgerTime(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", v, time.Local); err == nil {
		return t.Format("15:04 | 2006-01-02")
	}
	if t, err := time.ParseInLocation("2006-01-02", v, time.Local); err == nil {
		return t.Format("15:04 | 2006-01-02")
	}
	return v
}

// signedQty renders a stocktake difference with an explicit sign:
// "+5" for a surplus, "-5" for a shortage (FormatQty supplies the "-"),
// plain "0" for zero — Python stocktake.py:533-536. The template wraps
// the result in a dir="ltr" span: in an RTL page a bare "+5" flips to
// "5+" in a centre-aligned cell (Python live defect, 2026-11-30).
// Returns template.HTML: html/template escapes "+" as &#43; in text, so
// a plain string return would render "&#43;5" in the source (browsers
// display it identically, but the e2e pin on literal "+5" would fail
// and the source is harder to grep). Safe: the value is built only
// from a number — "+" plus FormatQty's digits/dot/minus, no user input.
func signedQty(q money.Qty) template.HTML {
	if q > 0 {
		return template.HTML("+" + money.FormatQty(q))
	}
	return template.HTML(money.FormatQty(q))
}

// New builds a Server and registers all routes.
func New(st *store.Store) (*Server, error) {
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"egp": func(c money.Cents) string { return money.FormatEGP(c) },
		"qty": func(q money.Qty) string { return money.FormatQty(q) },
		// discountPct renders the whole-percent saving of an offer
		// price against the original price (lane S1 discount badge):
		// 0 when there is no discount (or a bad price), so the badge
		// never shows a negative or zero percent.
		"discountPct": func(orig, disp money.Cents) int {
			if orig <= 0 || disp >= orig {
				return 0
			}
			return int((orig - disp) * 100 / orig)
		},
		// dateAr renders a stored datetime as "dd/MM/yyyy HH:mm"
		// (M9-3: Python print_invoice.py:138 format_date_ar for the
		// later-payments dates on the printed receipt; unparseable
		// values pass through unchanged).
		"dateAr": func(v string) string { return store.FormatDateAr(v) },
		// signedQty renders a stocktake difference with an explicit
		// sign: "+5" surplus, "-5" shortage, plain "0" (M7-3, Python
		// stocktake.py:533-536: sign = "+" if diff > 0, "0" for zero;
		// FormatQty already renders the "-" for negatives).
		"signedQty": signedQty,
		// approxSaleLine / approxReturn (parity ≈ markers, GAP-REPORT
		// §C G-2/G-3/G-4; see parity_markers.go): true exactly when
		// the displayed average unit price does not multiply back to
		// the exact line gross / refund. Render-time checks — the
		// multi-price flag is in-memory only and never persisted.
		"approxSaleLine": approxSaleLine,
		"approxReturn":   approxReturn,
		// avgUnit / avgApprox (parity ≈ markers, G-4 analysis):
		// truncated per-unit average of an aggregate and whether it
		// multiplies back to the exact total.
		"avgUnit":   avgUnit,
		"avgApprox": avgApprox,
		// can reports whether a user holds a permission (manager counts as
		// admin). Templates use it to hide links/cards the role lacks:
		//   {{if can .User "create_invoice"}} ... {{end}}
		// Nil user (login page) holds nothing.
		"can": func(u *auth.User, perm string) bool {
			if u == nil {
				return false
			}
			return rbac.Can(u.Role, perm)
		},
		// roleName renders the Arabic display name of a role.
		"roleName": func(role string) string { return rbac.RoleDisplayName(role) },
		// saleTypeAr / payMethodAr render the stored Latin enum values in
		// Arabic tables and print views (unslop P6). Unknown values fall
		// through unchanged — nothing is invented.
		"saleTypeAr": func(v string) string {
			switch v {
			case "retail":
				return "قطاعي"
			case "wholesale":
				return "جملة"
			case "bulk":
				return "جملة الجملة"
			}
			return v
		},
		"payMethodAr": func(v string) string {
			switch v {
			case "Cash":
				return "كاش"
			case "Visa":
				return "فيزا"
			case "Vodafone Cash":
				return "فودافون كاش"
			// Transfer methods are already stored in Arabic
			// (transfers_form.html options); they map to themselves
			// so every payMethodAr call site is handled, not just
			// the three Latin sale methods above.
			case "فودافون كاش", "إنستاباي", "فيزا", "بطاقة", "تحويل بنكي":
				return v
			}
			return v
		},
		// vendorLedgerKindAr renders a VendorLedgerMove Kind slug in
		// Arabic on the ledger page (M3-2). Unknown kinds fall through
		// unchanged — nothing is invented.
		"vendorLedgerKindAr": func(v string) string {
			switch v {
			case "purchase":
				return "فاتورة شراء"
			case "payment":
				return "دفعة مورد"
			case "payable_add":
				return "إضافة مستحق"
			case "payable_settle":
				return "سداد مستحق"
			case "payable_cancel":
				return "إلغاء مستحق"
			case "adjustment":
				return "إضافة رصيد"
			}
			return v
		},
		// dateTimeLocal renders a stored datetime ("2006-01-02
		// 15:04:05", or a date-only value) as a type="datetime-local"
		// input value ("2006-01-02T15:04"). The promo form keeps the
		// time part so an edit-save that touches only the name cannot
		// move the promo window (round-2 F9/E F1: type="date" plus
		// datePart silently reset a 15:00 start to midnight and a
		// 12:00 end to 23:59:59). A date-only stored value renders
		// as midnight; the store re-normalises it on save.
		"dateTimeLocal": func(v string) string {
			v = strings.TrimSpace(v)
			if v == "" {
				return ""
			}
			if len(v) == 10 {
				return v + "T00:00"
			}
			if i := strings.Index(v, " "); i >= 0 {
				tm := v[i+1:]
				if len(tm) > 5 {
					tm = tm[:5]
				}
				return v[:i] + "T" + tm
			}
			return v
		},
		// dateTime renders a stored datetime ("2006-01-02 15:04:05",
		// or a date-only value) date-first as "02/01/2006 15:04",
		// matching the hub clock convention (round-5 L2). Seconds are
		// dropped; a value that does not parse passes through
		// unchanged — the display never invents or drops a date.
		"dateTime": func(v string) string {
			v = strings.TrimSpace(v)
			if v == "" {
				return ""
			}
			if t, err := time.Parse("2006-01-02 15:04:05", v); err == nil {
				return t.Format("02/01/2006 15:04")
			}
			if t, err := time.Parse("2006-01-02", v); err == nil {
				return t.Format("02/01/2006")
			}
			return v
		},
		// ledgerTime renders a stored date or datetime as
		// "hh:mm | yyyy-MM-dd" with NO seconds (FX-B #3) — used by
		// the vendor ledger's كشف الحساب moves table and its
		// payments table, whose dates mix date-only purchase dates
		// with Now() timestamps. The stored .Date stays raw in Go.
		"ledgerTime": formatLedgerTime,
		// bellCtx bundles the page with the bells variant for the
		// shared "bells" partial: a {{template}} call passes a single
		// dot, so the variant ("link" | "nav") rides along with the
		// page. ($ is NOT the root inside a nested template call —
		// it resets to the argument — so the page must be passed
		// explicitly.)
		"bellCtx": func(p Page, variant string) bellContext {
			return bellContext{Page: p, Variant: variant}
		},
		// notifAudience renders a notification audience code in Arabic.
		"notifAudience": func(v string) string {
			switch {
			case v == "all":
				return "كل المستخدمين"
			case strings.HasPrefix(v, "user:"):
				return "مستخدم: " + strings.TrimPrefix(v, "user:")
			case strings.HasPrefix(v, "product:"):
				return "منتج: " + strings.TrimPrefix(v, "product:")
			}
			return v
		},
		// B5 fix 2026-11-25: "templates/**/*.html" matches NOTHING in Go 1.24
		// fs.Glob for files directly under templates/ (** needs a subdirectory
		// level) — web.New always failed with "pattern matches no files", so
		// the server could never start. ParseFS also errors when ANY pattern
		// matches nothing, so the subdirectory pattern is only added when
		// such files exist (domain subdirs B1-B4 will add later).
	}).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	if matches, _ := fs.Glob(templatesFS, "templates/*/*.html"); len(matches) > 0 {
		if tmpl, err = tmpl.ParseFS(templatesFS, "templates/*/*.html"); err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	s := &Server{Store: st, Mux: http.NewServeMux(), tmpl: tmpl}
	s.routes()
	// FIX-3 H1: the JWT signing secret is generated once per database
	// (a missing secret only disables token login, never the UI).
	s.jwtSecret = strings.TrimSpace(st.GetSetting("jwt_secret"))
	if s.jwtSecret == "" {
		if secret, err := auth.NewJWTSecret(); err == nil {
			if err := st.SetSetting("jwt_secret", secret); err == nil {
				s.jwtSecret = secret
			}
		}
	}
	return s, nil
}

// Handler returns the root handler (session loading + idle auto-lock
// on every request).
func (s *Server) Handler() http.Handler {
	return s.withSession(s.autoLock(s.Mux))
}

// CurrentUser returns the logged-in user for this request, or nil.
func CurrentUser(r *http.Request) *auth.User {
	u, _ := r.Context().Value(userKey).(*auth.User)
	return u
}

// CurrentCustomer returns the logged-in storefront customer for this
// request (M6), or nil. It is never a staff user.
func CurrentCustomer(r *http.Request) *auth.User {
	u, _ := r.Context().Value(customerKey).(*auth.User)
	return u
}

func (s *Server) withSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("cashierpos_session"); err == nil {
			if u := auth.UserFromSession(s.Store.DB, c.Value); u != nil {
				r = r.WithContext(context.WithValue(r.Context(), userKey, u))
			}
		}
		// M6: load the customer session into its own context key. A
		// customer cookie never creates a staff user.
		if c, err := r.Cookie("cashierpos_customer"); err == nil {
			if u := auth.CustomerUserFromSession(s.Store.DB, c.Value); u != nil {
				r = r.WithContext(context.WithValue(r.Context(), customerKey, u))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireLogin redirects anonymous users to /login (HTML) or 401 (API).
// A user flagged MustChangePassword is forced to /change-password on every
// protected page except the change-password page itself and /logout.
func (s *Server) RequireLogin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := CurrentUser(r)
		if u == nil {
			// M6: a logged-in customer presenting only a customer
			// session is explicitly denied on staff endpoints (403),
			// not silently redirected to the staff login — a customer
			// session must never grant staff access.
			if CurrentCustomer(r) != nil {
				s.deny(w, r, "غير مسموح — حساب العميل لا يصل إلى صفحات الموظفين")
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "يلزم تسجيل الدخول"})
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if u.MustChangePassword && r.URL.Path != "/change-password" && r.URL.Path != "/logout" {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "يجب تغيير كلمة السر أولاً"})
				return
			}
			http.Redirect(w, r, "/change-password?forced=1", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// RequirePerm enforces a permission (service layer re-checks as well).
func (s *Server) RequirePerm(perm string, next http.HandlerFunc) http.HandlerFunc {
	return s.RequireLogin(func(w http.ResponseWriter, r *http.Request) {
		u := CurrentUser(r)
		if err := rbac.Require(u.Role, perm); err != nil {
			s.deny(w, r, err.Error())
			return
		}
		next(w, r)
	})
}

func (s *Server) deny(w http.ResponseWriter, r *http.Request, msg string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": msg})
		return
	}
	// FIX-12 SW-L02: renderStatus writes the header itself — writing it
	// here first produced "superfluous response.WriteHeader" log spam.
	_ = s.renderStatus(w, r, "error.html", Page{Title: "غير مسموح", Error: msg}, http.StatusForbidden)
}

// Page is the common template data.
type Page struct {
	Title       string
	User        *auth.User
	Customer    *auth.User // M6: logged-in storefront customer (store pages only)
	Error       string
	Notice      string
	Data        any
	StoreName   string
	ActiveNav   string
	MustChange  bool
	UnreadNotif int
	UnreadAudit int
	// FIX-3 H1: web-bell counts, filled centrally so every page shows them.
	PendingOrders   int
	PendingEvidence int
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, p Page) error {
	return s.renderStatus(w, r, name, p, http.StatusOK)
}

// renderToBuffer executes a template into a buffer without writing
// anything to the ResponseWriter, so callers can fall back to another
// page when the first template fails (R23-C-F2: a template that needs
// Data must never turn an Arabic error message into a generic 500
// after the header is already sent).
func (s *Server) renderToBuffer(r *http.Request, name string, p Page) ([]byte, error) {
	u := CurrentUser(r)
	p.User = u
	p.Customer = CurrentCustomer(r)
	if p.StoreName == "" {
		p.StoreName = s.Store.GetSetting("store_name")
	}
	if u != nil {
		p.MustChange = u.MustChangePassword
		// Bell counters, filled centrally so every page shows them.
		if n, err := s.Store.UnreadAuditAlertsCount(r.Context(), u); err == nil {
			p.UnreadAudit = n
		}
		if n, err := s.Store.UnreadNotificationCount(r.Context(), u); err == nil {
			p.UnreadNotif = n
		}
		if n, err := s.Store.PendingOrdersCount(r.Context(), u); err == nil {
			p.PendingOrders = n
		}
		if n, err := s.Store.PendingEvidenceCount(r.Context(), u); err == nil {
			p.PendingEvidence = n
		}
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, p); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// renderStatus renders a page with an explicit HTTP status code.
func (s *Server) renderStatus(w http.ResponseWriter, r *http.Request, name string, p Page, status int) error {
	// FIX-1 H3: render into a buffer first. Executing straight to the
	// ResponseWriter sends a 200 header before a template error surfaces,
	// so a broken page used to answer 200 with an empty body and the error
	// was silently discarded by every `_ = s.render(...)` caller. On
	// failure log the error and answer 500 with no partial body.
	buf, err := s.renderToBuffer(r, name, p)
	if err != nil {
		LogErr(r, err)
		http.Error(w, "خطأ في عرض الصفحة", http.StatusInternalServerError)
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err = w.Write(buf)
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteJSON is the exported helper for handlers.
func WriteJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }

// LogErr logs a server-side error (English, short).
func LogErr(r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
}
