// Package web_test — M6: customer accounts on the storefront (phone login,
// saved cart, own inbox, customer session denied on staff endpoints).
package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/store"
)

func m6SeedCustomer(t *testing.T, e *e2eEnv, username, phone string) int64 {
	t.Helper()
	res, err := e.store.DB.Exec(`INSERT INTO Users(UserName,Password,FullName,Role,Phone,IsActive,MustChangePassword,CreatedDate)
		VALUES(?,?,?, 'customer',?,1,0,?)`, username, sha256Hex("CustPass123"), username, phone, store.Today())
	if err != nil {
		t.Fatalf("seed customer %s: %v", username, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func m6SeedProduct(t *testing.T, e *e2eEnv, name string, retail int64) int64 {
	t.Helper()
	res, err := e.store.DB.Exec(`INSERT INTO Products(ProductName,Category,BuyPrice,RetailPrice,
		Quantity,MinQuantity,Unit,IsActive,CreatedDate) VALUES(?,?,?, ?,10000,5,'قطعة',1,?)`,
		name, "مواد غذائية", retail/2, retail, store.Today())
	if err != nil {
		t.Fatalf("seed product %s: %v", name, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func m6CustomerLogin(t *testing.T, e *e2eEnv, phone string) *http.Client {
	t.Helper()
	c := newClient(t, false)
	st, loc, _ := e.postFormLoc(c, "/customer/login", url.Values{
		"phone": {phone}, "password": {"CustPass123"},
	})
	if st != http.StatusSeeOther || loc != "/customer/account" {
		t.Fatalf("customer login %s: want 303 /customer/account, got %d loc %q", phone, st, loc)
	}
	return newClientFollow(t, c)
}

// newClientFollow returns a following client sharing c's cookie jar.
func newClientFollow(t *testing.T, c *http.Client) *http.Client {
	t.Helper()
	return &http.Client{Jar: c.Jar}
}

func TestM6CustomerAccounts(t *testing.T) {
	e := newEnv(t, false)
	tea := m6SeedProduct(t, e, "شاي", 800)
	custAID := m6SeedCustomer(t, e, "custA", "01011111111")
	custBID := m6SeedCustomer(t, e, "custB", "01022222222")
	_ = custBID
	// Link custA to a real Customers row: the API customerId is the
	// LINKED customer id (Python sync.py customer_id), not the user id.
	res, err := e.store.DB.Exec(`INSERT INTO Customers(CustomerName,Phone,IsActive,CreatedDate)
		VALUES('عميل أ','01011111111',1,?)`, store.Today())
	if err != nil {
		t.Fatalf("seed customer row: %v", err)
	}
	linkedCustID, _ := res.LastInsertId()
	if _, err := e.store.DB.Exec(`UPDATE Users SET CustomerID=? WHERE UserID=?`, linkedCustID, custAID); err != nil {
		t.Fatalf("link custA: %v", err)
	}

	// Guest store home: customer login link present, no staff wording.
	guest := newClient(t, true)
	code, body := e.get(guest, "/store")
	if code != http.StatusOK {
		t.Fatalf("guest GET /store = %d", code)
	}
	if !strings.Contains(body, "دخول العملاء") {
		t.Fatalf("guest store home lacks the customer login link")
	}
	if strings.Contains(body, "دخول الموظفين") {
		t.Fatalf("guest store home must never contain staff-login wording")
	}
	// Anonymous customer account redirects to customer login.
	resp, err := noRedirect(guest).Get(e.base + "/customer/account")
	if err != nil {
		t.Fatalf("anon GET /customer/account: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/customer/login" {
		t.Fatalf("anon GET /customer/account = %d loc %q, want 303 /customer/login",
			resp.StatusCode, resp.Header.Get("Location"))
	}

	// Customer login by phone (+20 form) + account page.
	custA := m6CustomerLogin(t, e, "+201011111111")
	code, body = e.get(custA, "/customer/account")
	if code != http.StatusOK || !strings.Contains(body, "سلتي المحفوظة") || !strings.Contains(body, "إشعاراتي") {
		t.Fatalf("GET /customer/account = %d, body lacks cart/inbox: %.300q", code, body)
	}
	// Header shows the logged-in customer.
	code, body = e.get(custA, "/store")
	if code != http.StatusOK || !strings.Contains(body, "custA") || !strings.Contains(body, "حسابي") {
		t.Fatalf("logged-in store home = %d, lacks customer state: %.300q", code, body)
	}

	// Wrong password: no customer session.
	bad := newClient(t, false)
	st, _, _ := e.postFormLoc(bad, "/customer/login", url.Values{
		"phone": {"01011111111"}, "password": {"wrong"},
	})
	if st != http.StatusOK {
		t.Fatalf("bad customer login = %d, want 200 (re-rendered login page)", st)
	}
	code, _ = e.get(bad, "/customer/account")
	if code != http.StatusSeeOther {
		t.Fatalf("bad login then GET /customer/account = %d, want 303 (no session)", code)
	}

	// Saved cart: add, set, remove — persisted server-side.
	st, loc, _ := e.postFormLoc(custA, "/customer/cart/add", url.Values{
		"product_id": {strconv.FormatInt(tea, 10)}, "qty": {"2"},
	})
	if st != http.StatusSeeOther || loc != "/customer/account" {
		t.Fatalf("cart add = %d loc %q", st, loc)
	}
	code, body = e.get(custA, "/customer/account")
	if code != http.StatusOK || !strings.Contains(body, "شاي") || !strings.Contains(body, "الإجمالي: 16.00") {
		t.Fatalf("account after add = %d, lacks cart line/total: %.500q", code, body)
	}
	st, _, _ = e.postFormLoc(custA, "/customer/cart/set", url.Values{
		"product_id": {strconv.FormatInt(tea, 10)}, "qty": {"1"},
	})
	if st != http.StatusSeeOther {
		t.Fatalf("cart set = %d", st)
	}
	code, body = e.get(custA, "/customer/account")
	if !strings.Contains(body, "الإجمالي: 8.00") {
		t.Fatalf("account after set lacks 8.00 total: %.500q", body)
	}
	// Over-stock add is refused (page re-renders with the Arabic error).
	st, body = e.postForm(custA, "/customer/cart/add", url.Values{
		"product_id": {strconv.FormatInt(tea, 10)}, "qty": {"100"},
	})
	if st != http.StatusOK || !strings.Contains(body, "أكبر من المخزون") {
		t.Fatalf("over-stock add = %d, body %.300q", st, body)
	}

	// Inbox isolation: one notification per customer; each sees only theirs.
	admin := &auth.User{ID: 1, UserName: "admin", Role: "admin"}
	ctx := context.Background()
	if _, err := e.store.CreateNotification(ctx, admin, store.NotificationInput{
		Type: "custom", Title: "خاص بـ A", Body: "لعميل أ فقط", Audience: "user:custA",
	}); err != nil {
		t.Fatalf("notify A: %v", err)
	}
	if _, err := e.store.CreateNotification(ctx, admin, store.NotificationInput{
		Type: "custom", Title: "خاص بـ B", Body: "لعميل ب فقط", Audience: "user:custB",
	}); err != nil {
		t.Fatalf("notify B: %v", err)
	}
	code, body = e.get(custA, "/customer/account")
	if !strings.Contains(body, "خاص بـ A") || strings.Contains(body, "خاص بـ B") {
		t.Fatalf("customer A inbox leaks or lacks: %.500q", body)
	}
	custB := m6CustomerLogin(t, e, "01022222222")
	code, body = e.get(custB, "/customer/account")
	if !strings.Contains(body, "خاص بـ B") || strings.Contains(body, "خاص بـ A") {
		t.Fatalf("customer B inbox leaks or lacks: %.500q", body)
	}
	// B's cart is empty even though A has a saved cart.
	if strings.Contains(body, "شاي") {
		t.Fatalf("customer B account shows A's cart line")
	}

	// Customer session denied on staff endpoints (403, not a login redirect).
	for _, p := range []string{"/hub", "/orders", "/users", "/notifications"} {
		code, _ = e.get(custA, p)
		if code != http.StatusForbidden {
			t.Fatalf("customer GET %s = %d, want 403", p, code)
		}
	}
	code, out := e.getJSON(custA, "/api/staff/orders/pending-count")
	if code != http.StatusForbidden {
		t.Fatalf("customer staff API = %d (%v), want 403", code, out)
	}

	// Staff login refuses the customer account (no staff session).
	staffTry := newClient(t, false)
	st, loc, _ = e.loginPOST(staffTry, "custA", "CustPass123")
	if st != http.StatusOK {
		t.Fatalf("staff login as customer = %d loc %q, want 200 (failed login page)", st, loc)
	}
	code, _ = e.get(staffTry, "/hub")
	if code != http.StatusSeeOther {
		t.Fatalf("customer-cred staff client GET /hub = %d, want 303 /login", code)
	}

	// M6-4: API customer login mirrors Python sync.py customer_login.
	anon := newClient(t, true)
	st, out = e.postJSON(anon, "/api/customer/login", map[string]any{
		"phone": "+201011111111", "password": "CustPass123",
	})
	if st != http.StatusOK {
		t.Fatalf("API customer login = %d (%v)", st, out)
	}
	token, _ := out["token"].(string)
	if token == "" {
		t.Fatalf("API customer login returned no token: %v", out)
	}
	cust, _ := out["customer"].(map[string]any)
	if cust == nil || cust["customerId"] == nil || cust["fullName"] == nil ||
		cust["phone"] == nil || cust["email"] == nil {
		t.Fatalf("API customer object lacks sync.py keys: %v", out)
	}
	if cust["phone"] != "01011111111" {
		t.Fatalf("API customer phone = %v, want normalised 01011111111", cust["phone"])
	}
	if cust["customerId"].(float64) != float64(linkedCustID) {
		t.Fatalf("API customerId = %v, want linked customer %d", cust["customerId"], linkedCustID)
	}
	if cust["fullName"] != "custA" {
		t.Fatalf("API fullName = %v, want custA", cust["fullName"])
	}
	// Wrong password → 401; staff phone → 401.
	st, _ = e.postJSON(anon, "/api/customer/login", map[string]any{
		"phone": "01011111111", "password": "wrong",
	})
	if st != http.StatusUnauthorized {
		t.Fatalf("API customer login wrong password = %d, want 401", st)
	}
	// The customer token is NOT a staff JWT: Bearer on a staff API → 401.
	bearerReq, err := http.NewRequest(http.MethodGet, e.base+"/api/staff/orders/pending-count", nil)
	if err != nil {
		t.Fatal(err)
	}
	bearerReq.Header.Set("Authorization", "Bearer "+token)
	resp, err = anon.Do(bearerReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("customer token as staff Bearer = %d, want 401", resp.StatusCode)
	}
	// Staff API login with the customer phone → 401 (no staff JWT).
	st, out = e.postJSON(anon, "/api/auth/login", map[string]any{
		"username": "01011111111", "password": "CustPass123",
	})
	if st != http.StatusUnauthorized {
		t.Fatalf("staff API login with customer phone = %d (%v), want 401", st, out)
	}
}
