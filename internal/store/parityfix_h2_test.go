package store

import (
	"context"
	"testing"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// Parity fix PR-H2 + PR-L2 tests.
//
// M10 P-20 REWRITE (2026-12-01): PR-H2's staff-seller reading of the
// "product:" audience is OVERTURNED — it contradicts Python, the spec
// for this lane. Python app/notifications.py resolve_targets
// (lines 13-35, _cart_holder_ids/_previous_buyer_ids): price-drop /
// offer notifications go ONLY to customer-role ("User") accounts that
// (a) hold the product in their local CustomerCarts cart, or (b) are
// linked (Users.CustomerID) to a Customers row that bought the product
// in a non-canceled local invoice — and the generic cash customer
// (CustomerID=1) is EXCLUDED from the buyer leg. A sale to cash
// customer 1 therefore targets NOBODY (there is no login account to
// notify), and a staff seller is never a target. The tests below now
// pin the Python rule; the PR-L2 half (empty audience leaves no 'sent'
// definition row; dedupe lives in NotificationSendLog) is unchanged.
// Dedupe must survive the fix: it lives in NotificationSendLog
// UNIQUE(UserName, EventKey), not in the definition row.

func h2DefCount(t *testing.T, s *Store, typ string) int {
	t.Helper()
	var n int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM Notifications
		WHERE UserName='' AND Type=?`, typ).Scan(&n)
	if err != nil {
		t.Fatalf("def count %s: %v", typ, err)
	}
	return n
}

func h2AdminDefCount(t *testing.T, s *Store, admin *auth.User, typ string) int {
	t.Helper()
	list, err := s.ListNotificationsAdmin(context.Background(), admin)
	if err != nil {
		t.Fatalf("ListNotificationsAdmin: %v", err)
	}
	n := 0
	for _, row := range list {
		if row.Type == typ {
			n++
		}
	}
	return n
}

func h2DropPrice(t *testing.T, s *Store, admin *auth.User, p *Product, newRetail money.Cents) {
	t.Helper()
	cur, err := s.GetProduct(context.Background(), admin, p.ID)
	if err != nil {
		t.Fatalf("GetProduct: %v", err)
	}
	in := b1ProductInput(cur.Name)
	in.BuyPrice = cur.BuyPrice
	in.BulkPrice = cur.BulkPrice
	in.WholesalePrice = cur.WholesalePrice
	in.RetailPrice = newRetail
	in.Quantity = cur.Quantity
	in.MinQuantity = cur.MinQuantity
	in.Unit = cur.Unit
	in.ExpiryAlertDays = cur.ExpiryAlertDays
	in.ScaleBarcodeType = cur.ScaleBarcodeType
	in.IsActive = true
	if _, err := s.UpdateProduct(context.Background(), admin, p.ID, in); err != nil {
		t.Fatalf("UpdateProduct price drop: %v", err)
	}
}

// h2LinkedBuyer creates a customer-role ("User") login account linked to
// a new Customers row — the Python "previous buyer" (notifications.py
// _previous_buyer_ids: Users.CustomerID links the login account to the
// Customers row that bought the product). Returns the user + customer id.
func h2LinkedBuyer(t *testing.T, s *Store, username, customerName string) (*auth.User, int64) {
	t.Helper()
	custID := testCustomer(t, s, customerName)
	u := b2TestUser(t, s, username, auth.RoleCustomer)
	if _, err := s.DB.Exec(`UPDATE Users SET CustomerID=? WHERE UserID=?`, custID, u.ID); err != nil {
		t.Fatalf("link buyer user: %v", err)
	}
	return u, custID
}

// h2NamedCustomerSale sells qty of pid to the named customer (the
// cashier sells; an open shift for the cashier is the caller's job).
func h2NamedCustomerSale(t *testing.T, s *Store, ctx context.Context, cashier *auth.User, customerID, pid int64, qty money.Qty) {
	t.Helper()
	if _, err := s.CreateInvoice(ctx, cashier, CreateInvoiceInput{
		CustomerID: customerID, SaleType: "retail", PaymentMethod: "Cash",
		Lines: []SaleLineInput{{ProductID: pid, Qty: qty}},
	}); err != nil {
		t.Fatalf("named-customer sale: %v", err)
	}
}

// TestParityFixH2CashCustomerPriceDrop: cash-customer-only prior sale,
// then a 2000 -> 1500 price drop. M10 P-20: the cash customer
// (CustomerID=1) is EXCLUDED from the previous-buyer leg and has no
// login account, so the drop targets NOBODY — sent 0, no definition
// row (PR-L2), and the selling cashier gets nothing. The positive leg:
// a named customer WITH a linked login account buys, and the next drop
// reaches exactly that account.
func TestParityFixH2CashCustomerPriceDrop(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)
	cashier := b2TestUser(t, s, "h2cash", "cashier")
	p := b1MustProduct(t, s, admin, "سكر") // retail 2000, stock 10
	b1OpenShiftFor(t, s, cashier)

	// Cash-customer-only sale (CustomerID 1).
	b1CashCustomerSale(t, s, b1SaleEnv{ctx: ctx, admin: admin, cashier: cashier}, cashier, p.ID, 1000)
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread before drop = %d, want 0", n)
	}

	h2DropPrice(t, s, admin, p, 1500)
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread after cash-only drop = %d, want 0 (M10 P-20: sellers are not targets, cash customer is excluded)", n)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 0 {
		t.Fatalf("price_drop definition rows after cash-only drop = %d, want 0 (PR-L2: reached nobody)", n)
	}

	// Positive leg: the linked buyer buys, the next drop reaches them.
	// (Direct NotifyPriceDrop: UpdateProduct cannot drop retail below
	// the 1500 wholesale price — price-order validation.)
	buyer, custID := h2LinkedBuyer(t, s, "h2buyer", "مشتري h2")
	h2NamedCustomerSale(t, s, ctx, cashier, custID, p.ID, 1000)
	sent, err := s.NotifyPriceDrop(ctx, admin, p.ID, "سكر", 1500, 1200)
	if err != nil {
		t.Fatalf("NotifyPriceDrop: %v", err)
	}
	if sent != 1 {
		t.Fatalf("NotifyPriceDrop sent = %d, want 1", sent)
	}
	if n := inboxCount(t, s, buyer); n != 1 {
		t.Fatalf("buyer unread after drop = %d, want 1", n)
	}
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread after buyer drop = %d, want 0", n)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 1 {
		t.Fatalf("price_drop definition rows = %d, want 1", n)
	}
	if n := h2AdminDefCount(t, s, admin, NotifPriceDrop); n != 1 {
		t.Fatalf("admin list price_drop rows = %d, want 1", n)
	}
	// The inbox row is the price-drop alert for this product.
	inbox, err := s.ListInbox(ctx, buyer, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0].Type != NotifPriceDrop || inbox[0].LinkedProductID != p.ID {
		t.Fatalf("inbox = %+v, want 1 price_drop row for product %d", inbox, p.ID)
	}
}

// TestParityFixH2NamedCustomerPriceDrop: a named customer WITHOUT a
// linked login account is never a target (Python: "a linked Customers
// row with NO login account is never a target"); link the login and the
// next drop reaches it.
func TestParityFixH2NamedCustomerPriceDrop(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)
	cashier := b2TestUser(t, s, "h2cash2", "cashier")
	p := b1MustProduct(t, s, admin, "أرز")
	b1OpenShiftFor(t, s, cashier)

	namedID := testCustomer(t, s, "عميل مسجل")
	h2NamedCustomerSale(t, s, ctx, cashier, namedID, p.ID, 1000)

	h2DropPrice(t, s, admin, p, 1500)
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread after drop = %d, want 0", n)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 0 {
		t.Fatalf("price_drop definition rows = %d, want 0 (no login account to notify)", n)
	}

	// Link a login account to the same customer; the next drop fires.
	// (Direct NotifyPriceDrop: UpdateProduct cannot drop retail below
	// the 1500 wholesale price — price-order validation.)
	buyer := b2TestUser(t, s, "h2buyer2", auth.RoleCustomer)
	if _, err := s.DB.Exec(`UPDATE Users SET CustomerID=? WHERE UserID=?`, namedID, buyer.ID); err != nil {
		t.Fatalf("link buyer user: %v", err)
	}
	sent, err := s.NotifyPriceDrop(ctx, admin, p.ID, "أرز", 1500, 1200)
	if err != nil {
		t.Fatalf("NotifyPriceDrop: %v", err)
	}
	if sent != 1 {
		t.Fatalf("NotifyPriceDrop sent = %d, want 1", sent)
	}
	if n := inboxCount(t, s, buyer); n != 1 {
		t.Fatalf("buyer unread after drop = %d, want 1", n)
	}
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread after drop = %d, want 0", n)
	}
}

// TestParityFixH2CashCustomerOffer: a live offer targeting a product
// whose only sale was to the cash customer reaches nobody (M10 P-20);
// a linked buyer of the same product gets the next live offer.
func TestParityFixH2CashCustomerOffer(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)
	cashier := b2TestUser(t, s, "h2cash3", "cashier")
	p := b1MustProduct(t, s, admin, "زيت")
	b1OpenShiftFor(t, s, cashier)

	b1CashCustomerSale(t, s, b1SaleEnv{ctx: ctx, admin: admin, cashier: cashier}, cashier, p.ID, 1000)

	offer, err := s.CreateOffer(ctx, admin, OfferInput{
		Name: "عرض الزيت", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: p.ID}},
	})
	if err != nil {
		t.Fatalf("CreateOffer live: %v", err)
	}
	_ = offer
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread after cash-only live offer = %d, want 0 (M10 P-20)", n)
	}
	if n := inboxCount(t, s, admin); n != 0 {
		t.Fatalf("admin unread after cash-only live offer = %d, want 0", n)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 0 {
		t.Fatalf("offer definition rows after cash-only offer = %d, want 0 (PR-L2)", n)
	}

	// Positive leg: the linked buyer buys, the next live offer fires.
	buyer, custID := h2LinkedBuyer(t, s, "h2buyer3", "مشتري زيت")
	h2NamedCustomerSale(t, s, ctx, cashier, custID, p.ID, 1000)
	offer2, err := s.CreateOffer(ctx, admin, OfferInput{
		Name: "عرض الزيت 2", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: p.ID}},
	})
	if err != nil {
		t.Fatalf("CreateOffer live 2: %v", err)
	}
	_ = offer2
	if n := inboxCount(t, s, buyer); n != 1 {
		t.Fatalf("buyer unread after live offer = %d, want 1", n)
	}
	if n := inboxCount(t, s, cashier); n != 0 {
		t.Fatalf("cashier unread after live offer = %d, want 0", n)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 1 {
		t.Fatalf("offer definition rows = %d, want 1", n)
	}
}

// TestParityFixL2EmptyDefinitionSkipped covers the PR-L2 shape and
// re-verifies every dedupe case the fix could regress (M10 P-20: the
// "buyer" below is a customer-role account linked to the buying
// customer — staff sellers are never targets, and the cash customer
// (ID 1) is excluded):
//   - price drop with no cart holders / previous buyers: sent 0, no
//     definition row; the same drop after a cash-only sale: still
//     sent 0 (cash customer excluded); after a linked-buyer sale:
//     sent 1, exactly one definition row.
//   - same price drop repeated: deduped, sent 0, still exactly one
//     definition row (the first, real one) — no phantom second row.
//   - low-stock same product + same quantity: deduped, no new row;
//     fresh lower quantity: fires, new row.
//   - offer create-inactive: nothing; edit newly-live: fires once;
//     live -> live edit: nothing; re-activation: nothing (per-offer
//     dedupe), and no phantom definition row from the re-activation.
//   - live offer targeting a product nobody ever bought: sent 0,
//     no row.
func TestParityFixL2EmptyDefinitionSkipped(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	// Use the seeded admin (testAdmin) as the actor: b1Admin would insert
	// a second admin user and low-stock counts admin+manager only, so
	// the expected recipient count here is exactly 2.
	admin := testAdmin()
	cashier := b2TestUser(t, s, "h2cash4", "cashier")
	manager := b2TestUser(t, s, "h2mgr", "manager")
	p := b1MustProduct(t, s, admin, "سكر") // retail 2000
	b1OpenShiftFor(t, s, cashier)

	// 1. Price drop with no cart holders / previous buyers: sent 0,
	// no definition row.
	sent, err := s.NotifyPriceDrop(ctx, admin, p.ID, "سكر", 2000, 1500)
	if err != nil {
		t.Fatalf("NotifyPriceDrop (no targets): %v", err)
	}
	if sent != 0 {
		t.Fatalf("sent = %d, want 0 (no cart holders / previous buyers)", sent)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 0 {
		t.Fatalf("price_drop definition rows = %d, want 0 (PR-L2)", n)
	}
	if n := h2AdminDefCount(t, s, admin, NotifPriceDrop); n != 0 {
		t.Fatalf("admin list price_drop rows = %d, want 0 (PR-L2)", n)
	}

	// 2. Cash-customer sale, then the same drop: M10 P-20 — reaches
	// nobody (cash customer excluded, seller is not a target).
	b1CashCustomerSale(t, s, b1SaleEnv{ctx: ctx, admin: admin, cashier: cashier}, cashier, p.ID, 1000)
	sent, err = s.NotifyPriceDrop(ctx, admin, p.ID, "سكر", 2000, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 0 {
		t.Fatalf("sent = %d, want 0 after cash-only sale", sent)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 0 {
		t.Fatalf("price_drop definition rows = %d, want 0 (PR-L2)", n)
	}
	// The same drop after a linked-buyer sale: fires once to the buyer.
	buyer, custID := h2LinkedBuyer(t, s, "h2buyer4", "مشتري L2")
	h2NamedCustomerSale(t, s, ctx, cashier, custID, p.ID, 1000)
	sent, err = s.NotifyPriceDrop(ctx, admin, p.ID, "سكر", 2000, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 1 {
		t.Fatalf("sent = %d, want 1 after linked-buyer sale", sent)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 1 {
		t.Fatalf("price_drop definition rows = %d, want 1", n)
	}

	// 3. Same drop repeated: deduped — sent 0 and NO new definition row.
	sent, err = s.NotifyPriceDrop(ctx, admin, p.ID, "سكر", 2000, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 0 {
		t.Fatalf("repeat drop sent = %d, want 0 (dedupe)", sent)
	}
	if n := h2DefCount(t, s, NotifPriceDrop); n != 1 {
		t.Fatalf("price_drop definition rows after deduped repeat = %d, want 1 (PR-L2)", n)
	}
	if n := inboxCount(t, s, buyer); n != 1 {
		t.Fatalf("buyer unread after deduped repeat = %d, want 1", n)
	}

	// 4. Low stock: fires to admin+manager, same qty dedupes with no
	// new row, fresh lower qty fires again.
	sent, err = s.NotifyLowStock(ctx, admin, p.ID, "سكر", 1000, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 2 {
		t.Fatalf("low-stock sent = %d, want 2 (admin+manager)", sent)
	}
	if n := h2DefCount(t, s, NotifLowStock); n != 1 {
		t.Fatalf("low_stock definition rows = %d, want 1", n)
	}
	sent, err = s.NotifyLowStock(ctx, admin, p.ID, "سكر", 1000, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 0 {
		t.Fatalf("low-stock repeat sent = %d, want 0 (dedupe)", sent)
	}
	if n := h2DefCount(t, s, NotifLowStock); n != 1 {
		t.Fatalf("low_stock definition rows after deduped repeat = %d, want 1 (PR-L2)", n)
	}
	sent, err = s.NotifyLowStock(ctx, admin, p.ID, "سكر", 500, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 2 {
		t.Fatalf("low-stock lower-qty sent = %d, want 2", sent)
	}
	if n := h2DefCount(t, s, NotifLowStock); n != 2 {
		t.Fatalf("low_stock definition rows after fresh crossing = %d, want 2", n)
	}
	_ = manager

	// 5. Offer lifecycle: create-inactive fires nothing and leaves
	// no row.
	offer, err := s.CreateOffer(ctx, admin, OfferInput{
		Name: "عرض خامل", Type: OfferProductPct, Percent: 10, IsActive: false,
		Targets: []OfferTarget{{TargetType: "product", TargetID: p.ID}},
	})
	if err != nil {
		t.Fatalf("CreateOffer inactive: %v", err)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 0 {
		t.Fatalf("offer definition rows after inactive create = %d, want 0", n)
	}

	// 6. Edit newly-live: fires once — the linked buyer bought p
	// (step 2), so it fires to the buyer exactly once.
	if _, err := s.UpdateOffer(ctx, admin, offer.ID, OfferInput{
		Name: "عرض خامل", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: p.ID}},
	}); err != nil {
		t.Fatalf("UpdateOffer newly-live: %v", err)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 1 {
		t.Fatalf("offer definition rows after newly-live edit = %d, want 1", n)
	}
	// Buyer had 1 (price drop); the offer adds exactly one more.
	if n := inboxCount(t, s, buyer); n != 2 {
		t.Fatalf("buyer unread after newly-live offer = %d, want 2", n)
	}

	// 7. Live -> live edit: nothing new, no new row.
	if _, err := s.UpdateOffer(ctx, admin, offer.ID, OfferInput{
		Name: "عرض خامل معدل", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: p.ID}},
	}); err != nil {
		t.Fatalf("UpdateOffer live->live: %v", err)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 1 {
		t.Fatalf("offer definition rows after live->live edit = %d, want 1", n)
	}

	// 8. Re-activation (deactivate then re-activate): per-offer dedupe
	// sends nothing, and must leave NO phantom definition row.
	if _, err := s.SetOfferActive(ctx, admin, offer.ID, false); err != nil {
		t.Fatalf("SetOfferActive false: %v", err)
	}
	if _, err := s.SetOfferActive(ctx, admin, offer.ID, true); err != nil {
		t.Fatalf("SetOfferActive true: %v", err)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 1 {
		t.Fatalf("offer definition rows after re-activation = %d, want 1 (PR-L2)", n)
	}
	if n := inboxCount(t, s, buyer); n != 2 {
		t.Fatalf("buyer unread after re-activation = %d, want 2 (dedupe)", n)
	}

	// 9. Live offer targeting a product nobody ever bought: sent 0,
	// no definition row.
	unsold := b1MustProduct(t, s, admin, "شاي")
	if _, err := s.CreateOffer(ctx, admin, OfferInput{
		Name: "عرض الشاي", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: unsold.ID}},
	}); err != nil {
		t.Fatalf("CreateOffer unsold product: %v", err)
	}
	if n := h2DefCount(t, s, NotifOffer); n != 1 {
		t.Fatalf("offer definition rows after empty-audience offer = %d, want 1 (PR-L2)", n)
	}
	if n := inboxCount(t, s, buyer); n != 2 {
		t.Fatalf("buyer unread after empty-audience offer = %d, want 2", n)
	}
}

// TestParityFixL2ManualCreateToNobody: manual creation with a product
// audience nobody sold, and a duplicate custom event key, must both
// leave no extra definition row behind.
func TestParityFixL2ManualCreateToNobody(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)
	cashier := b2TestUser(t, s, "h2cash5", "cashier")
	_ = cashier

	// Product audience, no sellers at all.
	id, err := s.CreateNotification(ctx, admin, NotificationInput{
		Type: NotifCustom, Title: "لا أحد", Body: "x",
		Audience: "product:999999",
	})
	// Audience validation rejects unknown product ids only when the
	// format is bad; a well-formed but seller-less audience delivers
	// to nobody. Either an error or a 0 id with no row is acceptable —
	// what must NOT happen is a 'sent' row with zero recipients.
	if err == nil {
		if id != 0 {
			t.Fatalf("CreateNotification to nobody returned id %d, want 0 (PR-L2)", id)
		}
		if n := h2DefCount(t, s, NotifCustom); n != 0 {
			t.Fatalf("custom definition rows = %d, want 0 (PR-L2)", n)
		}
	}

	// Duplicate custom event key: first create delivers, second is
	// fully deduped and leaves no second definition row.
	if _, err := s.CreateNotification(ctx, admin, NotificationInput{
		Type: NotifCustom, Title: "أول", Body: "x", Audience: "all", EventKey: "h2-evt-1",
	}); err != nil {
		t.Fatalf("first custom create: %v", err)
	}
	if n := h2DefCount(t, s, NotifCustom); n != 1 {
		t.Fatalf("custom definition rows after first = %d, want 1", n)
	}
	id2, err := s.CreateNotification(ctx, admin, NotificationInput{
		Type: NotifCustom, Title: "مكرر", Body: "x", Audience: "all", EventKey: "h2-evt-1",
	})
	if err != nil {
		t.Fatalf("duplicate custom create: %v", err)
	}
	if id2 != 0 {
		t.Fatalf("duplicate custom create returned id %d, want 0 (PR-L2)", id2)
	}
	if n := h2DefCount(t, s, NotifCustom); n != 1 {
		t.Fatalf("custom definition rows after duplicate = %d, want 1 (PR-L2)", n)
	}
	if n := inboxCount(t, s, cashier); n != 1 {
		t.Fatalf("cashier unread after duplicate = %d, want 1 (dedupe)", n)
	}
}
