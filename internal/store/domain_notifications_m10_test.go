package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
)

// M10: notification templates + global toggles (Python
// app/notifications.py:176-221) and targeting (P-20, resolve_targets).

func m10SeedProduct(t *testing.T, s *Store) int64 {
	t.Helper()
	res, err := s.DB.Exec(`INSERT INTO Products(ProductName,RetailPrice,Quantity,MinQuantity,IsActive)
		VALUES('سكر',5000,100,5,1)`)
	if err != nil {
		t.Fatalf("seed product: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func m10SeedCustomer(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	res, err := s.DB.Exec(`INSERT INTO Customers(CustomerName,IsActive) VALUES(?,1)`, name)
	if err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

// m10SeedCustomerUser creates a customer-role login account linked to a
// Customers row (Users.CustomerID), like Python's linked User accounts.
func m10SeedCustomerUser(t *testing.T, s *Store, userName string, customerID int64) int64 {
	t.Helper()
	id := mustCreateUser(t, s, userName, auth.RoleCustomer)
	if _, err := s.DB.Exec(`UPDATE Users SET CustomerID=? WHERE UserID=?`, customerID, id); err != nil {
		t.Fatalf("link customer user: %v", err)
	}
	return id
}

func m10SeedBuyerInvoice(t *testing.T, s *Store, invoiceNumber int64, customerID, productID int64, seller string) {
	t.Helper()
	res, err := s.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,CustomerID,UserName,NetAmount,IsCanceled,InvoiceDate)
		VALUES(?,?,?,1000,0,?)`, invoiceNumber, customerID, seller, Today())
	if err != nil {
		t.Fatalf("seed invoice: %v", err)
	}
	invID, _ := res.LastInsertId()
	if _, err := s.DB.Exec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,TotalPrice)
		VALUES(?,?, 'سكر',1000,5000,5000)`, invID, productID); err != nil {
		t.Fatalf("seed invoice detail: %v", err)
	}
}

// m10Targets seeds the P-20 fixture: a cart holder (cart1), a previous
// buyer (buyer1, linked to a real customer), a cash-customer account
// (cash1, linked to CustomerID=1) and a staff seller (cash1staff).
// Returns the product id and the three customer-role auth.Users.
func m10Targets(t *testing.T, s *Store) (int64, *auth.User, *auth.User, *auth.User) {
	t.Helper()
	pid := m10SeedProduct(t, s)
	buyerCust := m10SeedCustomer(t, s, "مشتري سابق")
	cartCust := m10SeedCustomer(t, s, "صاحب سلة")
	buyerID := m10SeedCustomerUser(t, s, "buyer1", buyerCust)
	cartID := m10SeedCustomerUser(t, s, "cart1", cartCust)
	m10SeedCustomerUser(t, s, "cashcust", 1)
	mustCreateUser(t, s, "cash1staff", "cashier")
	// Cart holder: cart1 holds the product in CustomerCarts.
	if _, err := s.DB.Exec(`INSERT INTO CustomerCarts(UserID,ProductID,Quantity,CreatedDate)
		VALUES(?,?, '1', ?)`, cartID, pid, Today()); err != nil {
		t.Fatalf("seed cart: %v", err)
	}
	// Previous buyer: buyer1's customer bought the product (cashier sold it).
	m10SeedBuyerInvoice(t, s, 1001, buyerCust, pid, "cash1staff")
	// Cash sale: the generic cash customer (ID 1) also bought it — its
	// linked account must NOT be targeted (Python excludes CustomerID=1).
	m10SeedBuyerInvoice(t, s, 1002, 1, pid, "cash1staff")
	return pid,
		&auth.User{ID: buyerID, UserName: "buyer1", Role: auth.RoleCustomer},
		&auth.User{ID: cartID, UserName: "cart1", Role: auth.RoleCustomer},
		&auth.User{UserName: "cashcust", Role: auth.RoleCustomer}
}

func m10SkipDisabledCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM NotificationSendLog WHERE Status='skipped_disabled'`).Scan(&n); err != nil {
		t.Fatalf("count skip rows: %v", err)
	}
	return n
}

func m10InboxBody(t *testing.T, s *Store, user *auth.User, want string) {
	t.Helper()
	inbox, err := s.ListInbox(context.Background(), user, 50)
	if err != nil {
		t.Fatalf("ListInbox: %v", err)
	}
	for _, n := range inbox {
		if n.Body == want {
			return
		}
	}
	t.Fatalf("inbox of %s has no notification with body %q (got %d rows)", user.UserName, want, len(inbox))
}

func TestM10_GlobalSettingsDefaults(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	got := s.GetGlobalNotificationSettings(ctx)
	if !got.PriceDropEnabled || !got.OfferEnabled {
		t.Fatalf("fresh DB toggles: price_drop=%v offer=%v, want both ON", got.PriceDropEnabled, got.OfferEnabled)
	}
	if got.TemplatePriceDrop != notifDefaultTemplatePriceDrop {
		t.Fatalf("fresh price_drop template = %q, want Python default", got.TemplatePriceDrop)
	}
	if got.TemplateOffer != notifDefaultTemplateOffer {
		t.Fatalf("fresh offer template = %q, want Python default", got.TemplateOffer)
	}
	if got.TemplateCustom != "" {
		t.Fatalf("fresh custom template = %q, want empty", got.TemplateCustom)
	}
}

func TestM10_SetGlobalNotificationSetting(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	cashier := &auth.User{ID: 2, UserName: "cash1", Role: "cashier"}
	mustCreateUser(t, s, "cash1", "cashier")

	// Cashier cannot change global settings (manage_notifications).
	if _, err := s.SetGlobalNotificationSetting(ctx, cashier, "price_drop_enabled", "0"); err == nil {
		t.Fatal("cashier should not set global notification settings")
	}
	// Unknown key is refused.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "nope", "1"); err == nil || !strings.Contains(err.Error(), "إعداد الإشعار غير صحيح") {
		t.Fatalf("unknown key err = %v, want Arabic 'إعداد الإشعار غير صحيح'", err)
	}
	// Toggle off/on (incl. the "false" spelling Python _truthy rejects).
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "price_drop_enabled", "false"); err != nil {
		t.Fatalf("toggle false: %v", err)
	}
	if got := s.GetGlobalNotificationSettings(ctx); got.PriceDropEnabled {
		t.Fatal("price_drop toggle should be OFF after 'false'")
	}
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "price_drop_enabled", "1"); err != nil {
		t.Fatalf("toggle on: %v", err)
	}
	if got := s.GetGlobalNotificationSettings(ctx); !got.PriceDropEnabled {
		t.Fatal("price_drop toggle should be ON after '1'")
	}
	// Invalid template (unknown placeholder) is refused, changes nothing.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "template_price_drop", "نص {foo}"); err == nil || !strings.Contains(err.Error(), "غير معروف") {
		t.Fatalf("unknown placeholder err = %v, want Arabic 'غير معروف'", err)
	}
	if got := s.GetNotifTemplate(NotifPriceDrop); got != notifDefaultTemplatePriceDrop {
		t.Fatalf("template after refused edit = %q, want default (unchanged)", got)
	}
	// Unclosed brace is refused too.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "template_offer", "نص {offer"); err == nil {
		t.Fatal("unclosed brace template should be refused")
	}
	// A valid edit sticks; an empty text resets to the Python default.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "template_price_drop", "مخصص {product}"); err != nil {
		t.Fatalf("valid template edit: %v", err)
	}
	if got := s.GetNotifTemplate(NotifPriceDrop); got != "مخصص {product}" {
		t.Fatalf("edited template = %q, want 'مخصص {product}'", got)
	}
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "template_price_drop", ""); err != nil {
		t.Fatalf("empty template reset: %v", err)
	}
	if got := s.GetNotifTemplate(NotifPriceDrop); got != notifDefaultTemplatePriceDrop {
		t.Fatalf("template after empty reset = %q, want Python default", got)
	}
}

func TestM10_PriceDropTargetingAndToggle(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	pid, buyer, cart, cashCust := m10Targets(t, s)
	staff := &auth.User{UserName: "cash1staff", Role: "cashier"}

	// P-20: cart holder + previous buyer are targeted; the cash-customer
	// account (CustomerID=1) and the staff seller are NOT.
	sent, err := s.NotifyPriceDrop(ctx, admin, pid, "سكر", 5000, 4000)
	if err != nil {
		t.Fatalf("NotifyPriceDrop: %v", err)
	}
	if sent != 2 {
		t.Fatalf("NotifyPriceDrop sent = %d, want 2 (buyer + cart holder)", sent)
	}
	if n := inboxCount(t, s, buyer); n != 1 {
		t.Fatalf("buyer unread = %d, want 1", n)
	}
	if n := inboxCount(t, s, cart); n != 1 {
		t.Fatalf("cart holder unread = %d, want 1", n)
	}
	if n := inboxCount(t, s, cashCust); n != 0 {
		t.Fatalf("cash-customer account unread = %d, want 0 (CustomerID=1 excluded)", n)
	}
	if n := inboxCount(t, s, staff); n != 0 {
		t.Fatalf("staff seller unread = %d, want 0 (sellers are not targets)", n)
	}
	// Same drop again: dedupe, no re-fire.
	if sent, err := s.NotifyPriceDrop(ctx, admin, pid, "سكر", 5000, 4000); err != nil || sent != 0 {
		t.Fatalf("duplicate drop: sent=%d err=%v, want 0", sent, err)
	}
	// Global toggle OFF suppresses exactly price_drop (and logs the
	// suppression, Python F-M3); a re-fire after ON still delivers.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "price_drop_enabled", "0"); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	before := m10SkipDisabledCount(t, s)
	if sent, err := s.NotifyPriceDrop(ctx, admin, pid, "سكر", 4000, 3000); err != nil || sent != 0 {
		t.Fatalf("toggle-off drop: sent=%d err=%v, want 0", sent, err)
	}
	if got := m10SkipDisabledCount(t, s) - before; got != 2 {
		t.Fatalf("toggle-off skip rows = %d, want 2 (one per would-be recipient)", got)
	}
	if n := inboxCount(t, s, buyer); n != 1 {
		t.Fatalf("buyer unread after toggle-off drop = %d, want 1 (unchanged)", n)
	}
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "price_drop_enabled", "1"); err != nil {
		t.Fatalf("toggle on: %v", err)
	}
	if sent, err := s.NotifyPriceDrop(ctx, admin, pid, "سكر", 4000, 3000); err != nil || sent != 2 {
		t.Fatalf("toggle-on re-fire: sent=%d err=%v, want 2", sent, err)
	}
}

func TestM10_TemplateRendersInPriceDropAndOffer(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	pid, _, cart, _ := m10Targets(t, s)

	// Edited price-drop template renders with Python's placeholders.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "template_price_drop",
		"تخفيض! {product} من {old_price} إلى {new_price}"); err != nil {
		t.Fatalf("edit template: %v", err)
	}
	if sent, err := s.NotifyPriceDrop(ctx, admin, pid, "سكر", 3000, 2000); err != nil || sent != 2 {
		t.Fatalf("NotifyPriceDrop: sent=%d err=%v, want 2", sent, err)
	}
	m10InboxBody(t, s, cart, "تخفيض! سكر من 30.00 ج.م إلى 20.00 ج.م")

	// Offer: default template renders with {product} + {offer}; the
	// toggle OFF suppresses only offers.
	if _, err := s.DB.Exec(`INSERT INTO OfferTargets(OfferID,TargetType,TargetID) VALUES(1,'product',?)`, pid); err != nil {
		t.Fatalf("seed offer target: %v", err)
	}
	if sent, err := s.NotifyOffer(ctx, admin, 1, "عرض التوفير"); err != nil || sent != 2 {
		t.Fatalf("NotifyOffer: sent=%d err=%v, want 2", sent, err)
	}
	m10InboxBody(t, s, cart, "عرض مميز! أصبح المنتج سكر الموجود في سلة التسوق الخاصة بك متاحاً بسعر مخفض (عرض التوفير). لا تفوّت الفرصة!")
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "offer_enabled", "0"); err != nil {
		t.Fatalf("offer toggle off: %v", err)
	}
	if _, err := s.DB.Exec(`INSERT INTO OfferTargets(OfferID,TargetType,TargetID) VALUES(2,'product',?)`, pid); err != nil {
		t.Fatalf("seed offer 2 target: %v", err)
	}
	before := m10SkipDisabledCount(t, s)
	if sent, err := s.NotifyOffer(ctx, admin, 2, "عرض ثان"); err != nil || sent != 0 {
		t.Fatalf("toggle-off offer: sent=%d err=%v, want 0", sent, err)
	}
	if got := m10SkipDisabledCount(t, s) - before; got != 2 {
		t.Fatalf("toggle-off offer skip rows = %d, want 2", got)
	}
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "offer_enabled", "1"); err != nil {
		t.Fatalf("offer toggle on: %v", err)
	}
	if sent, err := s.NotifyOffer(ctx, admin, 2, "عرض ثان"); err != nil || sent != 2 {
		t.Fatalf("toggle-on offer re-fire: sent=%d err=%v, want 2", sent, err)
	}
	// Custom notifications have no global toggle (Python): they still
	// send while the price_drop toggle is OFF.
	if _, err := s.SetGlobalNotificationSetting(ctx, admin, "price_drop_enabled", "0"); err != nil {
		t.Fatalf("price toggle off: %v", err)
	}
	cashier := &auth.User{ID: 2, UserName: "cash1staff", Role: "cashier"}
	beforeUnread := inboxCount(t, s, cashier)
	if _, err := s.CreateNotification(ctx, admin, NotificationInput{
		Type: NotifCustom, Title: "عام", Body: "نص عام", Audience: "all",
	}); err != nil {
		t.Fatalf("custom while toggle off: %v", err)
	}
	if n := inboxCount(t, s, cashier); n != beforeUnread+1 {
		t.Fatalf("cashier unread after custom = %d, want %d", n, beforeUnread+1)
	}
}

func TestM10_ListPendingEvidenceOrders(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	staff := &auth.User{ID: 1, UserName: "admin", Role: "admin"}
	for _, o := range []struct {
		name, status, pay string
	}{
		{"أحمد", "CREATED", "AWAITING_VERIFICATION"},
		{"سارة", "PREPARED", "AWAITING_VERIFICATION"},
		{"ملغى", "CANCELED", "AWAITING_VERIFICATION"},
		{"مدفوع", "CREATED", "PAID"},
	} {
		if _, err := s.DB.Exec(`INSERT INTO OnlineOrders(CustomerName,ItemsJSON,TotalAmount,Status,PaymentStatus,CreatedAt)
			VALUES(?, '[]', 1000, ?, ?, ?)`, o.name, o.status, o.pay, Today()); err != nil {
			t.Fatalf("seed order %s: %v", o.name, err)
		}
	}
	got, err := s.ListPendingEvidenceOrders(ctx, staff)
	if err != nil {
		t.Fatalf("ListPendingEvidenceOrders: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("evidence orders = %d, want 2 (CANCELED + PAID excluded)", len(got))
	}
	for _, o := range got {
		if o.PaymentStatus != "AWAITING_VERIFICATION" || o.Status == "CANCELED" {
			t.Fatalf("evidence order %+v should not be listed", o)
		}
	}
}
