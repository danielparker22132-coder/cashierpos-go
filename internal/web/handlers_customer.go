// Package web — M6: customer (storefront) accounts.
//
// Python "User" role (app/auth.py:26, app/ui/customer.py): a customer can
// log in, browse, manage their own saved cart, and read their own
// notifications — and nothing else. Customer sessions are separate from
// staff sessions (separate CustomerSessions table + cashierpos_customer
// cookie; see internal/auth/customer.go) and never grant staff access:
// every staff gate reads only staff sessions/JWTs, and RequireLogin /
// RequireStaffAPI explicitly 403 a customer session on staff endpoints.
//
// Guest browse/cart is untouched (localStorage guest cart in store.js);
// accounts ADD login, a server-side saved cart, and an own inbox.
package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/store"
)

// customerCookie is the customer session cookie (separate from the staff
// cashierpos_session cookie).
const customerCookie = "cashierpos_customer"

// registerCustomerRoutes registers the M6 customer-account routes.
func (s *Server) registerCustomerRoutes(m *http.ServeMux) {
	// M6 customer accounts
	m.HandleFunc("GET /customer/login", s.handleCustomerLogin)
	m.HandleFunc("POST /customer/login", s.handleCustomerLogin)
	m.HandleFunc("POST /customer/logout", s.handleCustomerLogout)
	m.HandleFunc("GET /customer/account", s.RequireCustomerLogin(s.handleCustomerAccount))
	m.HandleFunc("POST /customer/cart/add", s.RequireCustomerLogin(s.handleCustomerCartAdd))
	m.HandleFunc("POST /customer/cart/set", s.RequireCustomerLogin(s.handleCustomerCartSet))
	m.HandleFunc("POST /customer/cart/remove", s.RequireCustomerLogin(s.handleCustomerCartRemove))
	m.HandleFunc("POST /customer/cart/clear", s.RequireCustomerLogin(s.handleCustomerCartClear))
	m.HandleFunc("POST /customer/notifications/{id}/read", s.RequireCustomerLogin(s.handleCustomerNotifRead))
	m.HandleFunc("POST /customer/notifications/read-all", s.RequireCustomerLogin(s.handleCustomerNotifReadAll))
	m.HandleFunc("POST /api/customer/login", s.handleAPICustomerLogin)
	// G1 (Elprof APK): customer JSON API. Gated endpoints are cookie-only
	// (RequireCustomerLogin reads the cashierpos_customer cookie; no
	// Bearer acceptance — see handlers_customer_api.go). Register is
	// public; the staff gate on GET /api/offers is untouched.
	m.HandleFunc("POST /api/customer/register", s.handleAPICustomerRegister)
	m.HandleFunc("GET /api/customer/orders", s.RequireCustomerLogin(s.handleAPICustomerOrders))
	m.HandleFunc("GET /api/customer/orders/{id}", s.RequireCustomerLogin(s.handleAPICustomerOrder))
	m.HandleFunc("GET /api/customer/profile", s.RequireCustomerLogin(s.handleAPICustomerProfileGet))
	m.HandleFunc("PUT /api/customer/profile", s.RequireCustomerLogin(s.handleAPICustomerProfilePut))
	m.HandleFunc("GET /api/customer/addresses", s.RequireCustomerLogin(s.handleAPICustomerAddressesGet))
	m.HandleFunc("POST /api/customer/addresses", s.RequireCustomerLogin(s.handleAPICustomerAddressesPost))
	m.HandleFunc("DELETE /api/customer/addresses/{id}", s.RequireCustomerLogin(s.handleAPICustomerAddressDelete))
	m.HandleFunc("GET /api/customer/notifications", s.RequireCustomerLogin(s.handleAPICustomerNotifications))
	m.HandleFunc("POST /api/customer/notifications/{id}/read", s.RequireCustomerLogin(s.handleAPICustomerNotificationRead))
	m.HandleFunc("POST /api/customer/notifications/read-all", s.RequireCustomerLogin(s.handleAPICustomerNotificationsReadAll))
}

// RequireCustomerLogin gates customer-account pages: anonymous users go to
// the customer login page (401 JSON on /api/ paths).
func (s *Server) RequireCustomerLogin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if CurrentCustomer(r) == nil {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "يلزم تسجيل الدخول"})
				return
			}
			http.Redirect(w, r, "/customer/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// customerPageData is the dot Data for customer store pages. It embeds
// storePageData so the store chrome (store-top/store-bottom, which read
// .Data.Profile) renders exactly like every other store page.
type customerPageData struct {
	storePageData
	Customer  *auth.User
	Phone     string
	Cart      []store.CartLine
	CartTotal money.Cents
	Inbox     []store.Notification
	Unread    int
}

func (s *Server) handleCustomerLogin(w http.ResponseWriter, r *http.Request) {
	if CurrentCustomer(r) != nil {
		http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodPost {
		phone := strings.TrimSpace(r.FormValue("phone"))
		password := r.FormValue("password")
		u, err := auth.AuthenticateByPhone(s.Store.DB, phone, password)
		if err != nil {
			// Generic failure for bad credentials (no enumeration);
			// empty/malformed-phone messages come from
			// AuthenticateByPhone (Python authenticate_by_phone).
			LogErr(r, err)
			_ = s.render(w, r, "customer_login.html", Page{Title: "دخول العملاء",
				Error: safeHTMLErr(err), Data: customerPageData{storePageData: s.storeChrome("account"), Phone: phone}})
			return
		}
		if u.Role != auth.RoleCustomer {
			// A staff phone must not log in as a customer.
			LogErr(r, errors.New("staff phone used at customer login"))
			_ = s.render(w, r, "customer_login.html", Page{Title: "دخول العملاء",
				Error: safeHTMLErr(auth.ErrBadCredentials), Data: customerPageData{storePageData: s.storeChrome("account"), Phone: phone}})
			return
		}
		token, err := auth.CreateCustomerSession(s.Store.DB, u)
		if err != nil {
			LogErr(r, err)
			_ = s.render(w, r, "customer_login.html", Page{Title: "دخول العملاء",
				Error: "تعذّر إنشاء الجلسة", Data: customerPageData{storePageData: s.storeChrome("account"), Phone: phone}})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: customerCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(12 * time.Hour)})
		http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
		return
	}
	_ = s.render(w, r, "customer_login.html", Page{Title: "دخول العملاء",
		Data: customerPageData{storePageData: s.storeChrome("account")}})
}

func (s *Server) handleCustomerLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(customerCookie); err == nil {
		auth.DeleteCustomerSession(s.Store.DB, c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: customerCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/store", http.StatusSeeOther)
}

// customerAccountData loads the account page data (saved cart + own inbox).
func (s *Server) customerAccountData(r *http.Request) (customerPageData, error) {
	u := CurrentCustomer(r)
	d := customerPageData{storePageData: s.storeChrome("account"), Customer: u, Phone: u.Phone}
	cart, err := s.Store.ListCart(r.Context(), u, u.ID)
	if err != nil {
		return d, err
	}
	d.Cart = cart
	total, err := store.CartTotal(cart)
	if err != nil {
		return d, err
	}
	d.CartTotal = total
	inbox, err := s.Store.ListInbox(r.Context(), u, 50)
	if err != nil {
		return d, err
	}
	d.Inbox = inbox
	if n, err := s.Store.UnreadNotificationCount(r.Context(), u); err == nil {
		d.Unread = n
	}
	return d, nil
}

func (s *Server) handleCustomerAccount(w http.ResponseWriter, r *http.Request) {
	d, err := s.customerAccountData(r)
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "customer_account.html", Page{Title: "حسابي",
			Error: safeHTMLErr(err), Data: d})
		return
	}
	_ = s.render(w, r, "customer_account.html", Page{Title: "حسابي", Data: d})
}

// renderCustomerAccountErr re-renders the account page with an error
// instead of redirecting (so a refused cart action shows its message).
func (s *Server) renderCustomerAccountErr(w http.ResponseWriter, r *http.Request, err error) {
	d, _ := s.customerAccountData(r)
	LogErr(r, err)
	_ = s.render(w, r, "customer_account.html", Page{Title: "حسابي",
		Error: safeHTMLErr(err), Data: d})
}

func customerCartProductID(r *http.Request) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(r.FormValue("product_id")), 10, 64)
}

func (s *Server) handleCustomerCartAdd(w http.ResponseWriter, r *http.Request) {
	u := CurrentCustomer(r)
	pid, err := customerCartProductID(r)
	if err != nil {
		s.renderCustomerAccountErr(w, r, errors.New("المنتج غير موجود"))
		return
	}
	qty, err := money.ParseQty(r.FormValue("qty"))
	if err != nil {
		// An empty qty means "add one" (the product-grid button posts
		// no qty); anything else unparseable is refused.
		if strings.TrimSpace(r.FormValue("qty")) == "" {
			qty = money.OneUnit
		} else {
			s.renderCustomerAccountErr(w, r, err)
			return
		}
	}
	if _, err := s.Store.AddToCart(r.Context(), u, u.ID, pid, qty); err != nil {
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
}

func (s *Server) handleCustomerCartSet(w http.ResponseWriter, r *http.Request) {
	u := CurrentCustomer(r)
	pid, err := customerCartProductID(r)
	if err != nil {
		s.renderCustomerAccountErr(w, r, errors.New("المنتج غير موجود"))
		return
	}
	qty, err := money.ParseQty(r.FormValue("qty"))
	if err != nil {
		// qty <= 0 (or an unparseable non-positive value) removes the
		// line, like Python set_cart_qty.
		if v := strings.TrimSpace(r.FormValue("qty")); v != "" {
			if f, ferr := strconv.ParseFloat(v, 64); ferr == nil && f <= 0 {
				if _, err := s.Store.SetCartQty(r.Context(), u, u.ID, pid, 0); err != nil {
					s.renderCustomerAccountErr(w, r, err)
					return
				}
				http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
				return
			}
		}
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	if _, err := s.Store.SetCartQty(r.Context(), u, u.ID, pid, qty); err != nil {
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
}

func (s *Server) handleCustomerCartRemove(w http.ResponseWriter, r *http.Request) {
	u := CurrentCustomer(r)
	pid, err := customerCartProductID(r)
	if err != nil {
		s.renderCustomerAccountErr(w, r, errors.New("المنتج غير موجود"))
		return
	}
	if _, err := s.Store.RemoveFromCart(r.Context(), u, u.ID, pid); err != nil {
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
}

func (s *Server) handleCustomerCartClear(w http.ResponseWriter, r *http.Request) {
	u := CurrentCustomer(r)
	if _, err := s.Store.ClearCart(r.Context(), u, u.ID); err != nil {
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
}

func (s *Server) handleCustomerNotifRead(w http.ResponseWriter, r *http.Request) {
	u := CurrentCustomer(r)
	id, err := pathID(r, "id")
	if err != nil {
		s.renderCustomerAccountErr(w, r, errors.New("التنبيه غير موجود"))
		return
	}
	// MarkNotificationRead is owner-scoped (UserName = the customer), so
	// a customer can never mark another account's notification read.
	if err := s.Store.MarkNotificationRead(r.Context(), u, id); err != nil {
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
}

func (s *Server) handleCustomerNotifReadAll(w http.ResponseWriter, r *http.Request) {
	u := CurrentCustomer(r)
	if err := s.Store.MarkAllNotificationsRead(r.Context(), u); err != nil {
		s.renderCustomerAccountErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/customer/account", http.StatusSeeOther)
}

// handleAPICustomerLogin is M6-4 (Python app/sync.py:315 customer_login):
// POST /api/customer/login {phone, password} ->
// {ok, token, customer:{customerId, fullName, phone, email}}.
// Login only — NOT data sync; the honest "local only" notice stays.
// The token is a customer-session token, never a staff JWT, so it cannot
// authenticate any staff endpoint. Users have no email column, so email
// is "" (nothing invented).
func (s *Server) handleAPICustomerLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiErr(w, http.StatusBadRequest, errors.New("طلب غير صحيح"))
		return
	}
	u, err := auth.AuthenticateByPhone(s.Store.DB, req.Phone, req.Password)
	if err != nil {
		LogErr(r, err)
		apiErr(w, http.StatusUnauthorized, errors.New(safeHTMLErr(err)))
		return
	}
	if u.Role != auth.RoleCustomer {
		apiErr(w, http.StatusUnauthorized, errors.New(safeHTMLErr(auth.ErrBadCredentials)))
		return
	}
	token, err := auth.CreateCustomerSession(s.Store.DB, u)
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "token": token,
		"customer": map[string]any{
			"customerId": u.CustomerID,
			"fullName":   u.FullName,
			"phone":      u.Phone,
			"email":      "",
		},
	})
}
