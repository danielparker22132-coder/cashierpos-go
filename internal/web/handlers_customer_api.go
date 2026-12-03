// Package web — G1 (Elprof APK): customer JSON API.
//
// Auth (L0-proved, cookie-only): every gated endpoint here runs
// behind RequireCustomerLogin, which reads the customer session ONLY
// from the `cashierpos_customer` cookie — the token the JSON login
// returns in its body must be sent back as
// `Cookie: cashierpos_customer=<token>`. A Bearer header is ignored
// server-wide for customers (server.go reads only the cookie), so
// these handlers deliberately add NO Bearer acceptance. Unauthenticated
// /api/ calls answer 401 JSON {ok:false, error:"يلزم تسجيل الدخول"}.
//
// POST /api/customer/register is the only public endpoint here. It
// creates the same Users row a staff-created account has (see
// store.RegisterCustomer): role customer, normalised phone as username
// + phone, SHA-256 password — one shared Users table for app and
// website, no new accounts table, no Customers debt-row at signup.
package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/store"
)

// customerJSON is the public customer identity shape, shared by login,
// register and profile (email is always "" — Users has no email column;
// customerId is the linked Customers debt-row id, 0 when unlinked).
func customerJSON(u *auth.User) map[string]any {
	return map[string]any{
		"customerId": u.CustomerID,
		"username":   u.UserName,
		"fullName":   u.FullName,
		"phone":      u.Phone,
		"email":      "",
	}
}

// handleAPICustomerRegister is POST /api/customer/register — public
// signup. Body: {full_name?, phone, password}. The phone must be a
// valid Egyptian mobile; the password must be at least 6 chars; a
// phone already held by an ACTIVE user answers 409 (no enumeration
// beyond the phone itself — the caller supplied it). On success it
// returns 201 with a fresh session token, exactly like the login
// response, so the app can continue signed in. It sets NO cookie —
// the app stores the token and sends it as the cashierpos_customer
// cookie, like the JSON login.
func (s *Server) handleAPICustomerRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FullName string `json:"full_name"`
		Name     string `json:"name"`
		Phone    string `json:"phone"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiErr(w, http.StatusBadRequest, errors.New("طلب غير صحيح"))
		return
	}
	name := strings.TrimSpace(req.FullName)
	if name == "" {
		name = strings.TrimSpace(req.Name)
	}
	u, err := s.Store.RegisterCustomer(r.Context(), name, req.Phone, req.Password)
	if err != nil {
		if errors.Is(err, store.ErrCustomerPhoneTaken) {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if isDriverErr(err) {
			apiErrInternal(w, r, err)
			return
		}
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	token, err := auth.CreateCustomerSession(s.Store.DB, u)
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "token": token, "customer": customerJSON(u),
	})
}

// handleAPICustomerOrders is GET /api/customer/orders — the signed-in
// customer's order history, newest first, keyed by the account phone
// (OnlineOrders carries no UserID). Items ride along in the same
// tracking shape as GET /api/store/track; the guest token is never
// returned (the caller is session-authenticated).
func (s *Server) handleAPICustomerOrders(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	orders, err := s.Store.ListCustomerOrders(r.Context(), u.Phone)
	if err != nil {
		apiErrForStore(w, r, err, http.StatusBadRequest)
		return
	}
	out := make([]storeTrackOrder, 0, len(orders))
	for _, o := range orders {
		out = append(out, storeTrackView(o))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "orders": out})
}

// handleAPICustomerOrder is GET /api/customer/orders/{id} — one order
// from the signed-in customer's history. An id that is not theirs (or
// does not exist) answers the same generic 404 as the guest tracking
// endpoint, so order ids cannot be enumerated through this API.
func (s *Server) handleAPICustomerOrder(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	id, err := pathID(r, "id")
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	o, err := s.Store.GetPublicOrder(r.Context(), id, u.Phone)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "الطلب غير موجود"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": storeTrackView(o)})
}

// handleAPICustomerProfileGet is GET /api/customer/profile.
func (s *Server) handleAPICustomerProfileGet(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "customer": customerJSON(CurrentCustomer(r))})
}

// handleAPICustomerProfilePut is PUT /api/customer/profile — updates
// the display name only ({full_name}). The phone is the login identity
// AND the order-history key, so it is not updatable here (a phone
// change goes through staff). The password is not changed here either
// (no in-app change-password screen exists — see PLAN §1.3).
func (s *Server) handleAPICustomerProfilePut(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	var req struct {
		FullName string `json:"full_name"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiErr(w, http.StatusBadRequest, errors.New("طلب غير صحيح"))
		return
	}
	name := strings.TrimSpace(req.FullName)
	if name == "" {
		name = strings.TrimSpace(req.Name)
	}
	u := CurrentCustomer(r)
	if err := s.Store.UpdateCustomerProfile(r.Context(), u, name); err != nil {
		if isDriverErr(err) {
			apiErrInternal(w, r, err)
			return
		}
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	u.FullName = name
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "customer": customerJSON(u)})
}

// --- Saved addresses ---

// customerAddressJSON is one saved address as the API returns it.
func customerAddressJSON(a store.CustomerAddress) map[string]any {
	return map[string]any{
		"id": a.ID, "label": a.Label, "address": a.Address,
		"zone": a.Zone, "phone": a.Phone, "is_default": a.IsDefault,
		"created_at": a.CreatedAt,
	}
}

// handleAPICustomerAddressesGet is GET /api/customer/addresses.
func (s *Server) handleAPICustomerAddressesGet(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	addrs, err := s.Store.ListCustomerAddresses(r.Context(), u.ID)
	if err != nil {
		apiErrForStore(w, r, err, http.StatusBadRequest)
		return
	}
	out := make([]map[string]any, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, customerAddressJSON(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "addresses": out})
}

// handleAPICustomerAddressesPost is POST /api/customer/addresses.
// Body: {label?, address, zone?, phone?, is_default?}. The zone, when
// given, must be an active delivery zone; the phone, when given, must
// be a valid Egyptian mobile (normalised on write).
func (s *Server) handleAPICustomerAddressesPost(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	var req struct {
		Label     string `json:"label"`
		Address   string `json:"address"`
		Zone      string `json:"zone"`
		Phone     string `json:"phone"`
		IsDefault bool   `json:"is_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiErr(w, http.StatusBadRequest, errors.New("طلب غير صحيح"))
		return
	}
	u := CurrentCustomer(r)
	a, err := s.Store.CreateCustomerAddress(r.Context(), u.ID, store.CustomerAddressInput{
		Label: req.Label, Address: req.Address, Zone: req.Zone,
		Phone: req.Phone, IsDefault: req.IsDefault,
	})
	if err != nil {
		if isDriverErr(err) {
			apiErrInternal(w, r, err)
			return
		}
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "address": customerAddressJSON(*a)})
}

// handleAPICustomerAddressDelete is DELETE /api/customer/addresses/{id}.
// Owner-scoped: another customer's id (or an unknown id) answers the
// same generic 404.
func (s *Server) handleAPICustomerAddressDelete(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	id, err := pathID(r, "id")
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Store.DeleteCustomerAddress(r.Context(), u.ID, id); err != nil {
		if isDriverErr(err) {
			apiErrInternal(w, r, err)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "العنوان غير موجود"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Customer inbox ---

// customerNotificationJSON is one inbox row. Same 50-latest rule as
// the HTML inbox (ListInbox limit 50).
func customerNotificationJSON(n store.Notification) map[string]any {
	return map[string]any{
		"id": n.ID, "type": n.Type, "title": n.Title, "body": n.Body,
		"linked_product_id": n.LinkedProductID, "audience": n.Audience,
		"is_read": n.IsRead, "created_at": n.CreatedAt,
		"send_at": n.SendAt, "status": n.Status,
	}
}

// handleAPICustomerNotifications is GET /api/customer/notifications —
// the signed-in customer's inbox (50 latest, newest first) + unread
// count for the bell badge.
func (s *Server) handleAPICustomerNotifications(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	inbox, err := s.Store.ListInbox(r.Context(), u, 50)
	if err != nil {
		apiErrForStore(w, r, err, http.StatusBadRequest)
		return
	}
	unread, _ := s.Store.UnreadNotificationCount(r.Context(), u)
	out := make([]map[string]any, 0, len(inbox))
	for _, n := range inbox {
		out = append(out, customerNotificationJSON(n))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "notifications": out, "unread": unread})
}

// handleAPICustomerNotificationRead is POST
// /api/customer/notifications/{id}/read — marks one inbox row read.
// Owner-scoped (MarkNotificationRead matches UserName): another
// customer's id answers the same generic 404.
func (s *Server) handleAPICustomerNotificationRead(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	id, err := pathID(r, "id")
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Store.MarkNotificationRead(r.Context(), u, id); err != nil {
		if isDriverErr(err) {
			apiErrInternal(w, r, err)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "التنبيه غير موجود"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAPICustomerNotificationsReadAll is POST
// /api/customer/notifications/read-all — marks the whole inbox read
// (the JSON form of the HTML read-all action).
func (s *Server) handleAPICustomerNotificationsReadAll(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	u := CurrentCustomer(r)
	if err := s.Store.MarkAllNotificationsRead(r.Context(), u); err != nil {
		apiErrForStore(w, r, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
