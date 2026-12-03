// Package store — public storefront tests (Lane B).
package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// storefrontProduct inserts a product row directly (bypassing the
// create validation) so tests can set expiry / weighted / inactive /
// zero-stock states exactly.
func storefrontProduct(t *testing.T, s *Store, name, category string, buy, retail money.Cents, qty money.Qty, expiry string, weighted, active bool) int64 {
	t.Helper()
	w, a := 0, 0
	if weighted {
		w = 1
	}
	if active {
		a = 1
	}
	res, err := s.DB.Exec(`INSERT INTO Products(ProductName,Category,BuyPrice,RetailPrice,
		WholesalePrice,BulkPrice,Quantity,MinQuantity,Unit,ExpiryDate,IsWeighted,IsActive,CreatedDate)
		VALUES(?,?,?,?,?,?,?,5,'قطعة',?,?,?,?)`,
		name, category, int64(buy), int64(retail), int64(retail), int64(retail),
		int64(qty), expiry, w, a, Today())
	if err != nil {
		t.Fatalf("insert storefront product %s: %v", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("product id: %v", err)
	}
	return id
}

func storefrontZones(t *testing.T, s *Store) {
	t.Helper()
	// Nag Hammadi free (seeded) + a paid zone + an inactive zone.
	if err := s.SetSetting("delivery_zones",
		`[{"name":"نجع حمادي","fee":0,"active":true},{"name":"قنا","fee":1500,"active":true},{"name":"الأقصر","fee":2000,"active":false}]`); err != nil {
		t.Fatalf("set zones: %v", err)
	}
}

func storefrontOrderInput(pid int64, qty money.Qty) PublicOnlineOrderInput {
	return PublicOnlineOrderInput{
		CustomerName: "عميل المتجر", CustomerPhone: "01012345678",
		DeliveryAddress: "شارع الجمهورية، نجع حمادي", DeliveryZone: NagHammadiZone,
		Items:         []OnlineOrderItem{{ProductID: pid, Qty: qty}},
		PaymentMethod: "Cash", Notes: "اتصل قبل الوصول",
	}
}

func TestStorefront_ListStoreProducts_Filters(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	yesterday := addDays(Today(), -1)
	tomorrow := addDays(Today(), 1)

	visible := storefrontProduct(t, s, "سكر ظاهر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	todayExp := storefrontProduct(t, s, "ينتهي اليوم", "مواد غذائية", 1000, 2000, 10000, Today(), false, true)
	futureExp := storefrontProduct(t, s, "ينتهي غداً", "مواد غذائية", 1000, 2000, 10000, tomorrow, false, true)
	expired := storefrontProduct(t, s, "منتهي", "مواد غذائية", 1000, 2000, 10000, yesterday, false, true)
	// F11 (fix lane FA): a stock-0 product IS listed — it renders
	// «نفذت الكمية» + a disabled Add button; checkout still refuses it.
	oos := storefrontProduct(t, s, "نفد", "مواد غذائية", 1000, 2000, 0, "", false, true)
	disabled := storefrontProduct(t, s, "معطّل", "مواد غذائية", 1000, 2000, 10000, "", false, false)
	weighted := storefrontProduct(t, s, "موزون", "مواد غذائية", 1000, 2000, 10000, "", true, true)

	got, err := s.ListStoreProducts(ctx)
	if err != nil {
		t.Fatalf("ListStoreProducts: %v", err)
	}
	want := map[int64]bool{visible: true, todayExp: true, futureExp: true, oos: true}
	// Elprof: the seeded phone catalog is listed alongside the 4
	// fixtures; the 3 excluded fixtures must still be absent.
	if len(got) != len(seedCatalogProducts)+len(want) {
		t.Fatalf("listed %d products, want %d (seeded catalog + 4 fixtures): %+v", len(got), len(seedCatalogProducts)+len(want), got)
	}
	seen := map[int64]bool{}
	for _, p := range got {
		seen[p.ID] = true
		if !want[p.ID] {
			continue // seeded catalog row — a valid listing, not a fixture
		}
		if p.RetailPrice != 2000 || p.DisplayPrice != 2000 || p.OriginalPrice != 2000 {
			t.Fatalf("product %d prices wrong: %+v", p.ID, p)
		}
		if p.IsOffer || p.OfferName != "" {
			t.Fatalf("product %d should have no offer: %+v", p.ID, p)
		}
	}
	for id := range want {
		if !seen[id] {
			t.Fatalf("expected product %d not listed", id)
		}
	}
	for _, id := range []int64{expired, disabled, weighted} {
		if seen[id] {
			t.Fatalf("excluded product %d listed", id)
		}
	}

	// No-leak fields: the returned struct must not even HAVE a cost /
	// supplier / stock field to leak through.
	typ := reflect.TypeOf(StoreProduct{})
	for _, leaked := range []string{"BuyPrice", "WholesalePrice", "BulkPrice", "Supplier", "Quantity", "PricePerKg"} {
		if _, ok := typ.FieldByName(leaked); ok {
			t.Fatalf("StoreProduct exposes %s — must never leak to customers", leaked)
		}
	}
}

func TestStorefront_DisplayPrice(t *testing.T) {
	ctx := context.Background()

	// One fresh store per case so offers never interfere with each other.
	newEnv := func(t *testing.T) (*Store, int64) {
		t.Helper()
		s := testStore(t)
		admin := b1Admin(t, s)
		in := b1ProductInput("سكر")
		in.Category = "مواد غذائية"
		p, err := s.CreateProduct(ctx, admin, in)
		if err != nil {
			t.Fatalf("create product: %v", err)
		}
		return s, p.ID
	}
	mustProduct := func(t *testing.T, s *Store, id int64) *Product {
		t.Helper()
		p, err := loadProductDB(s.DB, id)
		if err != nil {
			t.Fatalf("load product: %v", err)
		}
		return p
	}

	// No offer: display == original, no winning offer.
	s, pid := newEnv(t)
	d, o, offer, err := s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 2000 || o != 2000 || offer != nil {
		t.Fatalf("no offer: d=%d o=%d offer=%v err=%v", d, o, offer, err)
	}

	// product_pct 10% on 2000 -> 1800.
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "خصم سكر", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	d, o, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 1800 || o != 2000 || offer == nil || offer.Name != "خصم سكر" {
		t.Fatalf("product_pct: d=%d o=%d offer=%v err=%v", d, o, offer, err)
	}

	// category_pct 20% beats product_pct 10% (best single, no stacking).
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "خصم سكر", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	b1CreateOffer(t, s, OfferInput{Name: "خصم فئة", Type: OfferCategoryPct, Percent: 20, IsActive: true,
		Targets: []OfferTarget{{TargetType: "category", TargetName: "مواد غذائية"}}})
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 1600 || offer == nil || offer.Name != "خصم فئة" {
		t.Fatalf("category_pct beats product_pct: d=%d offer=%v err=%v", d, offer, err)
	}

	// product_fixed 500 -> 1500.
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "ثابت سكر", Type: OfferProductFixed, Amount: 500, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 1500 || offer == nil || offer.Name != "ثابت سكر" {
		t.Fatalf("product_fixed: d=%d offer=%v err=%v", d, offer, err)
	}

	// product_price 1500 -> display 1500.
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "سعر ترويجي", Type: OfferProductPrice, Amount: 1500, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 1500 || offer == nil || offer.Name != "سعر ترويجي" {
		t.Fatalf("product_price: d=%d offer=%v err=%v", d, offer, err)
	}

	// Cap: product_pct 100% -> display 0, never negative.
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "مجاني", Type: OfferProductPct, Percent: 100, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 0 || offer == nil {
		t.Fatalf("pct 100 cap: d=%d offer=%v err=%v", d, offer, err)
	}

	// Expired offer ignored (ended yesterday).
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "منتهي", Type: OfferProductPct, Percent: 50, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	if _, err := s.DB.Exec(`UPDATE Offers SET EndAt=? WHERE Name='منتهي'`, addDays(Today(), -1)); err != nil {
		t.Fatalf("expire offer: %v", err)
	}
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 2000 || offer != nil {
		t.Fatalf("expired offer ignored: d=%d offer=%v err=%v", d, offer, err)
	}

	// Inactive offer ignored.
	s, pid = newEnv(t)
	b1CreateOffer(t, s, OfferInput{Name: "معطّل", Type: OfferProductPct, Percent: 50, IsActive: false,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 2000 || offer != nil {
		t.Fatalf("inactive offer ignored: d=%d offer=%v err=%v", d, offer, err)
	}

	// Checkout-only offers are NOT reflected in the display price:
	// bundle, buy_x_get_y, threshold_pct, invoice_fixed.
	s, pid = newEnv(t)
	admin := b1Admin(t, s)
	in2 := b1ProductInput("زيت")
	p2, err := s.CreateProduct(ctx, admin, in2)
	if err != nil {
		t.Fatalf("create second product: %v", err)
	}
	b1CreateOffer(t, s, OfferInput{Name: "حزمة", Type: OfferBundleFixed, Amount: 3000, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid, Qty: 1000}, {TargetType: "product", TargetID: p2.ID, Qty: 1000}}})
	b1CreateOffer(t, s, OfferInput{Name: "اشترِ 2 واحصل على 1", Type: OfferBuyXGetY, BuyX: 2, FreeY: 1, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	b1CreateOffer(t, s, OfferInput{Name: "حد أدنى", Type: OfferThresholdPct, Percent: 25, Threshold: 3000, IsActive: true})
	b1CreateOffer(t, s, OfferInput{Name: "ثابت فاتورة", Type: OfferInvoiceFixed, Amount: 500, IsActive: true})
	d, _, offer, err = s.DisplayPriceForProduct(ctx, mustProduct(t, s, pid))
	if err != nil || d != 2000 || offer != nil {
		t.Fatalf("checkout-only offers must not change display: d=%d offer=%v err=%v", d, offer, err)
	}

	// Nil product refused.
	if _, _, _, err := s.DisplayPriceForProduct(ctx, nil); err == nil {
		t.Fatal("nil product should error")
	}
}

func TestStorefront_CreatePublicOnlineOrder_HappyPath(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)

	// Nag Hammadi: 2 units x 2000 = 4000 items, fee 0, grand 4000.
	o, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if o.Total != 4000 || o.DeliveryFee != 0 || o.DeliveryZone != NagHammadiZone {
		t.Fatalf("Nag Hammadi order wrong: %+v", o)
	}
	if o.Status != OrderCreated || o.PaymentStatus != PayPending || o.PaymentMethod != "Cash" || o.CreatedBy != StorefrontCreatedBy {
		t.Fatalf("order state wrong: %+v", o)
	}
	if o.DeliveryAddress != "شارع الجمهورية، نجع حمادي" || o.Notes != "اتصل قبل الوصول" {
		t.Fatalf("address/notes wrong: %+v", o)
	}
	if len(o.Items) != 1 || o.Items[0].Name != "سكر" || o.Items[0].UnitPrice != 2000 || o.Items[0].Qty != 2000 {
		t.Fatalf("items wrong: %+v", o.Items)
	}
	// Staff read-back sees the same order + the audit row exists.
	got, err := s.GetPublicOrder(ctx, o.ID, "01012345678")
	if err != nil || got.ID != o.ID || got.Total != 4000 {
		t.Fatalf("public read-back: %+v %v", got, err)
	}
	var auditN int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إنشاء طلب أونلاين' AND UserName='storefront'`).Scan(&auditN); err != nil || auditN != 1 {
		t.Fatalf("audit rows = %d, err = %v, want 1", auditN, err)
	}

	// Paid zone قنا: same cart, fee 1500 -> grand 5500.
	in := storefrontOrderInput(pid, 2000)
	in.DeliveryZone = "قنا"
	in.DeliveryAddress = "شارع آخر، قنا"
	o2, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("qena create: %v", err)
	}
	if o2.Total != 5500 || o2.DeliveryFee != 1500 || o2.DeliveryZone != "قنا" {
		t.Fatalf("Qena order wrong: %+v", o2)
	}

	// Tampered client price/name ignored: server reprices from the DB.
	in3 := storefrontOrderInput(pid, 2000)
	in3.Items = []OnlineOrderItem{{ProductID: pid, Qty: 2000, Name: "مخترق", UnitPrice: 1}}
	o3, err := s.CreatePublicOnlineOrder(ctx, in3)
	if err != nil {
		t.Fatalf("tampered create: %v", err)
	}
	if o3.Total != 4000 || o3.Items[0].UnitPrice != 2000 || o3.Items[0].Name != "سكر" {
		t.Fatalf("tampered price was trusted: %+v", o3)
	}

	// Duplicate lines merge into one line (FIX-3 rule): 2 + 2 units.
	in4 := storefrontOrderInput(pid, 2000)
	in4.Items = []OnlineOrderItem{{ProductID: pid, Qty: 2000}, {ProductID: pid, Qty: 2000}}
	o4, err := s.CreatePublicOnlineOrder(ctx, in4)
	if err != nil {
		t.Fatalf("merged create: %v", err)
	}
	if len(o4.Items) != 1 || o4.Items[0].Qty != 4000 || o4.Total != 8000 {
		t.Fatalf("merged lines wrong: %+v", o4)
	}
}

func TestStorefront_CreatePublicOnlineOrder_Promos(t *testing.T) {
	ctx := context.Background()

	// product_pct 10%: 2 x 2000 = 4000 gross -> 3600 after promo.
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	b1CreateOffer(t, s, OfferInput{Name: "خصم سكر", Type: OfferProductPct, Percent: 10, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	o, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("promo create: %v", err)
	}
	if o.Total != 3600 {
		t.Fatalf("product_pct checkout total = %d, want 3600", o.Total)
	}

	// invoice_fixed 500 (checkout-only): 4000 -> 3500.
	s = testStore(t)
	storefrontZones(t, s)
	pid = storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	b1CreateOffer(t, s, OfferInput{Name: "ثابت فاتورة", Type: OfferInvoiceFixed, Amount: 500, IsActive: true})
	o, err = s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("invoice_fixed create: %v", err)
	}
	if o.Total != 3500 {
		t.Fatalf("invoice_fixed checkout total = %d, want 3500", o.Total)
	}

	// threshold_pct 25% over 3000: 4000 -> 3000.
	s = testStore(t)
	storefrontZones(t, s)
	pid = storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	b1CreateOffer(t, s, OfferInput{Name: "حد أدنى", Type: OfferThresholdPct, Percent: 25, Threshold: 3000, IsActive: true})
	o, err = s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("threshold create: %v", err)
	}
	if o.Total != 3000 {
		t.Fatalf("threshold checkout total = %d, want 3000", o.Total)
	}
}

func TestStorefront_CreatePublicOnlineOrder_Refusals(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	yesterday := addDays(Today(), -1)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	expired := storefrontProduct(t, s, "منتهي", "مواد غذائية", 1000, 2000, 10000, yesterday, false, true)
	empty := storefrontProduct(t, s, "نفد", "مواد غذائية", 1000, 2000, 0, "", false, true)
	inactive := storefrontProduct(t, s, "معطّل", "مواد غذائية", 1000, 2000, 10000, "", false, false)
	weighted := storefrontProduct(t, s, "موزون", "مواد غذائية", 1000, 2000, 10000, "", true, true)

	base := storefrontOrderInput(pid, 2000)
	cases := []struct {
		name string
		mut  func(*PublicOnlineOrderInput)
		want string
	}{
		{"empty phone", func(in *PublicOnlineOrderInput) { in.CustomerPhone = "" }, "رقم هاتف"},
		// Lane B (D4): the customer name is OPTIONAL now — the
		// old "empty name" refusal case is gone; acceptance is
		// covered by TestStorefrontLaneB_NameOptional.
		// Lane B (D5): an empty payment method defaults to Cash —
		// the old "empty method" refusal case is gone; acceptance
		// is covered by TestStorefrontLaneB_PaymentMethods.
		{"empty address", func(in *PublicOnlineOrderInput) { in.DeliveryAddress = "" }, "عنوان التوصيل"},
		{"empty zone", func(in *PublicOnlineOrderInput) { in.DeliveryZone = "" }, "منطقة التوصيل"},
		{"unknown zone", func(in *PublicOnlineOrderInput) { in.DeliveryZone = "المنوفية" }, "غير متاحة"},
		{"inactive zone", func(in *PublicOnlineOrderInput) { in.DeliveryZone = "الأقصر" }, "غير متاحة"},
		{"visa method", func(in *PublicOnlineOrderInput) { in.PaymentMethod = "Visa" }, "كاش"},
		{"no items", func(in *PublicOnlineOrderInput) { in.Items = nil }, "صنفاً واحداً"},
		{"unknown product", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: 99999, Qty: 1000}} }, "غير موجود"},
		{"zero qty", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: pid, Qty: 0}} }, "كمية غير صحيحة"},
		{"expired product", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: expired, Qty: 1000}} }, "منتهي الصلاحية"},
		{"out of stock", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: empty, Qty: 1000}} }, "نفد من المخزون"},
		{"over qty", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: pid, Qty: 11000}} }, "الكمية المطلوبة غير متاحة"},
		{"merged over qty", func(in *PublicOnlineOrderInput) {
			in.Items = []OnlineOrderItem{{ProductID: pid, Qty: 6000}, {ProductID: pid, Qty: 6000}}
		}, "الكمية المطلوبة غير متاحة"},
		{"inactive product", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: inactive, Qty: 1000}} }, "غير موجود"},
		{"weighted product", func(in *PublicOnlineOrderInput) { in.Items = []OnlineOrderItem{{ProductID: weighted, Qty: 1000}} }, "غير متاح في المتجر"},
	}
	var before int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&before); err != nil {
		t.Fatalf("count before: %v", err)
	}
	for _, c := range cases {
		in := base
		in.Items = append([]OnlineOrderItem(nil), base.Items...)
		c.mut(&in)
		if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("case %q: err = %v, want containing %q", c.name, err, c.want)
		}
	}
	var after int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&after); err != nil {
		t.Fatalf("count after: %v", err)
	}
	if after != before {
		t.Fatalf("refused orders stored %d rows, want %d (nothing stored)", after, before)
	}
}

func TestStorefront_StockBelowMinQty_NeverOrderable(t *testing.T) {
	// E-L7: a product whose stock (3 units) is below its minimum order
	// quantity (5 units) can never be ordered at any quantity. The
	// storefront renders it unavailable (template + store.js); the
	// checkout must agree — and the over-stock refusal stays the
	// generic "الكمية المطلوبة غير متاحة" (F2, review-1: it must never
	// leak the stock quantity).
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "زيت", "مواد غذائية", 4000, 6000, 3000, "", false, true)
	if _, err := s.DB.Exec(`UPDATE Products SET MinQuantity=5000 WHERE ProductID=?`, pid); err != nil {
		t.Fatalf("set min qty: %v", err)
	}
	// qty 3 (== stock, < min): the minimum-quantity refusal.
	if _, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 3000)); err == nil || !strings.Contains(err.Error(), "الحد الأدنى") {
		t.Fatalf("qty 3 < min 5: err=%v, want الحد الأدنى refusal", err)
	}
	// qty 4 and 5 (> stock): the generic over-stock refusal.
	for _, q := range []money.Qty{4000, 5000} {
		_, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, q))
		if err == nil || !strings.Contains(err.Error(), "الكمية المطلوبة غير متاحة") {
			t.Fatalf("qty %v > stock 3: err=%v, want generic over-stock refusal", q, err)
		}
		if strings.Contains(err.Error(), "3") {
			t.Fatalf("qty %v: over-stock error leaks a quantity: %v", q, err)
		}
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("refused orders stored %d rows, want 0", n)
	}
}

func TestStorefront_CreatePublicOnlineOrder_ZeroTotalRefused(t *testing.T) {
	ctx := context.Background()

	// F1 (review-1, R1-L1): a public order whose grand total is zero
	// is refused and nothing is stored — no free-order intent on the
	// anonymous path. The three live-proven shapes:
	// (1) 100% product_pct on a free-delivery zone;
	// (2) fractional qty whose gross is fully eaten by an invoice
	//     promo (0.5 x 800 = 400, invoice-fixed 500 capped to 400);
	// (3) the same 100%-off cart on a PAID zone still pays the
	//     delivery fee, so its grand total is > 0 and it IS a real
	//     paid order.
	countOrders := func(s *Store) int {
		t.Helper()
		var n int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&n); err != nil {
			t.Fatalf("order count: %v", err)
		}
		return n
	}

	// (1) 100% off, Nag Hammadi (fee 0) -> refused.
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	b1CreateOffer(t, s, OfferInput{Name: "مجاني", Type: OfferProductPct, Percent: 100, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	if _, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 1000)); err == nil || !strings.Contains(err.Error(), "أكبر من صفر") {
		t.Fatalf("100%%-off order: err = %v, want containing \"أكبر من صفر\"", err)
	}
	if n := countOrders(s); n != 0 {
		t.Fatalf("100%%-off order stored %d rows, want 0", n)
	}

	// (2) 0.5 x tea 800 with invoice-fixed 500 -> grand total 0 -> refused.
	s = testStore(t)
	storefrontZones(t, s)
	tea := storefrontProduct(t, s, "شاي", "مشروبات", 500, 800, 10000, "", false, true)
	b1CreateOffer(t, s, OfferInput{Name: "ثابت فاتورة", Type: OfferInvoiceFixed, Amount: 500, IsActive: true})
	in := storefrontOrderInput(tea, 500) // 0.5 unit
	if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || !strings.Contains(err.Error(), "أكبر من صفر") {
		t.Fatalf("fractional zero-total order: err = %v, want containing \"أكبر من صفر\"", err)
	}
	if n := countOrders(s); n != 0 {
		t.Fatalf("fractional zero-total order stored %d rows, want 0", n)
	}

	// (3) 100% off on the PAID zone قنا (fee 1500) -> accepted,
	// total is the delivery fee only.
	s = testStore(t)
	storefrontZones(t, s)
	pid = storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	b1CreateOffer(t, s, OfferInput{Name: "مجاني", Type: OfferProductPct, Percent: 100, IsActive: true,
		Targets: []OfferTarget{{TargetType: "product", TargetID: pid}}})
	in = storefrontOrderInput(pid, 1000)
	in.DeliveryZone = "قنا"
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("100%%-off paid-zone order should be accepted (fee only): %v", err)
	}
	if o.Total != 1500 || o.DeliveryFee != 1500 {
		t.Fatalf("100%%-off paid-zone order total = %d fee = %d, want 1500/1500", o.Total, o.DeliveryFee)
	}

	// Fractional qty with a NONZERO total is still accepted at the
	// store layer (same as the POS engine) — the whole-unit rule is
	// a checkout-handler rule only (parent decision, F1 leg b), so
	// 0.5 x sugar 2000 = 1000 here is a real order.
	s = testStore(t)
	storefrontZones(t, s)
	pid = storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	o, err = s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 500))
	if err != nil {
		t.Fatalf("fractional nonzero-total order at store layer: %v", err)
	}
	if o.Total != 1000 {
		t.Fatalf("fractional nonzero-total order total = %d, want 1000", o.Total)
	}
}

func TestStorefront_CreatePublicOnlineOrder_Overflow(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	// 1e17 cents retail: raw product price*qty = 1e20 overflows int64,
	// so MulQty must refuse with ErrOverflow and store nothing.
	huge := money.Cents(100000000000000000)
	pid := storefrontProduct(t, s, "غالي", "مواد غذائية", huge, huge, 10000, "", false, true)
	_, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 1000))
	if !errors.Is(err, money.ErrOverflow) {
		t.Fatalf("overflow err = %v, want money.ErrOverflow", err)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("overflow stored %d orders, want 0", n)
	}
}

func TestStorefront_GetPublicOrder(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	o, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Exact phone: found, with delivery fields.
	got, err := s.GetPublicOrder(ctx, o.ID, "01012345678")
	if err != nil || got.ID != o.ID || got.DeliveryFee != 0 || got.DeliveryZone != NagHammadiZone {
		t.Fatalf("correct phone: got=%+v err=%v", got, err)
	}
	// Phone with surrounding spaces still matches (trimmed).
	if _, err := s.GetPublicOrder(ctx, o.ID, "  01012345678  "); err != nil {
		t.Fatalf("trimmed phone should match: %v", err)
	}
	// Wrong phone, empty phone, unknown id: all the same generic error.
	for _, tc := range []struct {
		name  string
		id    int64
		phone string
	}{
		{"wrong phone", o.ID, "01099999999"},
		{"empty phone", o.ID, "   "},
		{"unknown id", 99999, "01012345678"},
	} {
		if _, err := s.GetPublicOrder(ctx, tc.id, tc.phone); err == nil || err.Error() != "الطلب غير موجود" {
			t.Fatalf("case %q: err = %v, want exactly \"الطلب غير موجود\"", tc.name, err)
		}
	}
}

func TestStorefront_Migration_OldSchema(t *testing.T) {
	// Build a database at the PRE-migration schema: OnlineOrders without
	// the three new columns, holding one old order. Then open it with
	// this code and confirm the columns exist and the old order reads.
	dir := t.TempDir()
	path := filepath.Join(dir, "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	// Modernc sqlite driver registration: the store package already
	// imports it, so "sqlite" is registered in this test binary.
	if _, err := db.Exec(`CREATE TABLE OnlineOrders (
		OrderID INTEGER PRIMARY KEY AUTOINCREMENT,
		CustomerName TEXT NOT NULL DEFAULT '',
		CustomerPhone TEXT DEFAULT '',
		ItemsJSON TEXT NOT NULL DEFAULT '[]',
		TotalAmount INTEGER NOT NULL DEFAULT 0,
		Status TEXT NOT NULL DEFAULT 'CREATED',
		PaymentStatus TEXT NOT NULL DEFAULT 'PENDING',
		PaymentMethod TEXT DEFAULT '',
		EvidenceRef TEXT DEFAULT '',
		Notes TEXT DEFAULT '',
		CreatedBy TEXT DEFAULT '',
		CreatedAt TEXT, UpdatedAt TEXT
	)`); err != nil {
		t.Fatalf("create old table: %v", err)
	}
	res, err := db.Exec(`INSERT INTO OnlineOrders(CustomerName,CustomerPhone,ItemsJSON,
		TotalAmount,Status,PaymentStatus,PaymentMethod,Notes,CreatedBy,CreatedAt,UpdatedAt)
		VALUES('عميل قديم','01000000001','[{"product_id":1,"name":"سكر","qty":1000,"unit_price":2000}]',
		2000,'CREATED','PENDING','Cash','ملاحظة قديمة','admin','2026-11-20 10:00:00','2026-11-20 10:00:00')`)
	if err != nil {
		t.Fatalf("insert old order: %v", err)
	}
	oldID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("old id: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open old-schema db: %v", err)
	}
	defer func() { _ = s.Close() }()

	// The three columns exist now.
	rows, err := s.DB.Query(`PRAGMA table_info(OnlineOrders)`)
	if err != nil {
		t.Fatalf("pragma: %v", err)
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			t.Fatalf("pragma scan: %v", err)
		}
		cols[name] = true
	}
	rows.Close()
	for _, c := range []string{"DeliveryAddress", "DeliveryZone", "DeliveryFee"} {
		if !cols[c] {
			t.Fatalf("column %s missing after migration", c)
		}
	}

	// The old order still reads, with the new fields at their defaults.
	ctx := context.Background()
	got, err := s.GetPublicOrder(ctx, oldID, "01000000001")
	if err != nil {
		t.Fatalf("old order read: %v", err)
	}
	if got.CustomerName != "عميل قديم" || got.Total != 2000 || len(got.Items) != 1 || got.Items[0].Name != "سكر" {
		t.Fatalf("old order wrong: %+v", got)
	}
	if got.DeliveryAddress != "" || got.DeliveryZone != "" || got.DeliveryFee != 0 {
		t.Fatalf("old order new fields not default: %+v", got)
	}
	// Staff list path reads it too (same scan).
	admin := b1Admin(t, s)
	listed, err := s.ListOnlineOrders(ctx, admin, "")
	if err != nil || len(listed) != 1 || listed[0].ID != oldID {
		t.Fatalf("staff list old order: %v %+v", err, listed)
	}
	// Opening the migrated DB a second time is a no-op (ALTERs ignored).
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen migrated db: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if _, err := s2.GetPublicOrder(ctx, oldID, "01000000001"); err != nil {
		t.Fatalf("old order after reopen: %v", err)
	}
}
