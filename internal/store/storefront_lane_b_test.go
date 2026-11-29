// Package store — Lane B (storefront rebuild) tests: Egyptian phone
// normalisation, optional name, e-payment methods, minQuantity,
// free delivery, guest token, image_url, evidence attach, migration.
package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorefrontLaneB_PhoneNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"01012345678", "01012345678"},
		{"+201012345678", "01012345678"},
		{"00201012345678", "01012345678"},
		{"201012345678", "01012345678"},
		{"01123456789", "01123456789"},
		{"01234567890", "01234567890"},
		{"01512345678", "01512345678"},
		{"0101 234 5678", "01012345678"},
		{"010-1234-5678", "01012345678"},
		{"  01012345678  ", "01012345678"},
	}
	for _, c := range cases {
		got, err := NormalizeEgyptianPhone(c.in)
		if err != nil || got != c.want {
			t.Fatalf("NormalizeEgyptianPhone(%q) = %q, %v, want %q", c.in, got, err, c.want)
		}
	}
	bad := []string{"", "0101234567", "010123456789", "01912345678", "01312345678", "0101234567a", "+2011123456789", "12345"}
	for _, in := range bad {
		if got, err := NormalizeEgyptianPhone(in); err == nil {
			t.Fatalf("NormalizeEgyptianPhone(%q) = %q, want error", in, got)
		} else if !strings.Contains(err.Error(), "11 رقماً") {
			t.Fatalf("NormalizeEgyptianPhone(%q) err = %v, want the reference wording", in, err)
		}
	}
}

func TestStorefrontLaneB_NameOptional(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	in := storefrontOrderInput(pid, 2000)
	in.CustomerName = "   "
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("empty-name create: %v", err)
	}
	if o.CustomerName != "" {
		t.Fatalf("empty name stored as %q, want \"\"", o.CustomerName)
	}
	// Staff read-back tolerates the empty name.
	got, err := s.GetPublicOrder(ctx, o.ID, "01012345678")
	if err != nil || got.CustomerName != "" {
		t.Fatalf("read-back empty-name order: %+v %v", got, err)
	}
}

func TestStorefrontLaneB_PaymentMethods(t *testing.T) {
	ctx := context.Background()
	newOrder := func(t *testing.T) (*Store, int64) {
		t.Helper()
		s := testStore(t)
		storefrontZones(t, s)
		pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
		return s, pid
	}
	// Empty method defaults to Cash.
	s, pid := newOrder(t)
	o, err := s.CreatePublicOnlineOrder(ctx, func() PublicOnlineOrderInput {
		in := storefrontOrderInput(pid, 2000)
		in.PaymentMethod = ""
		return in
	}())
	if err != nil || o.PaymentMethod != "Cash" || o.PaymentStatus != PayPending {
		t.Fatalf("empty method: o=%+v err=%v, want Cash/PENDING", o, err)
	}
	// InstaPay without amount/reference is refused; with them (and a
	// stored receipt path) it lands AWAITING_VERIFICATION.
	s, pid = newOrder(t)
	in := storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "InstaPay"
	if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || !strings.Contains(err.Error(), "إيصال") {
		t.Fatalf("e-payment without amount/ref: err=%v, want receipt refusal", err)
	}
	in.TransferAmount = 4000
	in.ReferenceNumber = "REF123"
	in.EvidenceRef = "PrivateUploads/store_evidence/1_ab12.jpg"
	o, err = s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("e-payment with receipt: %v", err)
	}
	if o.PaymentMethod != "InstaPay" || o.PaymentStatus != PayAwaitingVerification {
		t.Fatalf("e-payment order: %+v, want InstaPay/AWAITING_VERIFICATION", o)
	}
	if o.EvidenceAmount != 4000 || o.EvidenceReference != "REF123" {
		t.Fatalf("e-payment evidence fields: %+v", o)
	}
	// VodafoneCash: same rule — amount+ref without a stored receipt
	// is accepted as PENDING (the receipt file is enforced by the
	// checkout handler and attached afterwards; the order is never
	// refused over a file the handler has not stored yet).
	s, pid = newOrder(t)
	in = storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "VodafoneCash"
	in.TransferAmount = 4000
	in.ReferenceNumber = "VC999"
	o, err = s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("vodafone without receipt path: %v", err)
	}
	if o.PaymentMethod != "VodafoneCash" || o.PaymentStatus != PayPending || o.EvidenceRef != "" {
		t.Fatalf("vodafone pending order: %+v", o)
	}
	// Unknown method still refused (message keeps "كاش" for the old test).
	s, pid = newOrder(t)
	in = storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "Visa"
	if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || !strings.Contains(err.Error(), "كاش") {
		t.Fatalf("visa: err=%v, want refusal mentioning كاش", err)
	}
}

func TestStorefrontLaneB_MinQuantity(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	// Live-style minimum: 5 whole units.
	if _, err := s.DB.Exec(`UPDATE Products SET MinQuantity=5000 WHERE ProductID=?`, pid); err != nil {
		t.Fatalf("set min qty: %v", err)
	}
	// Below the minimum: refused with the minimum named.
	in := storefrontOrderInput(pid, 4000)
	if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || !strings.Contains(err.Error(), "الحد الأدنى") {
		t.Fatalf("qty 4 < min 5: err=%v, want الحد الأدنى refusal", err)
	}
	// Split lines cannot dodge the floor: 2+2 = 4 < 5.
	in = storefrontOrderInput(pid, 2000)
	in.Items = []OnlineOrderItem{{ProductID: pid, Qty: 2000}, {ProductID: pid, Qty: 2000}}
	if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || !strings.Contains(err.Error(), "الحد الأدنى") {
		t.Fatalf("split 2+2 < min 5: err=%v, want الحد الأدنى refusal", err)
	}
	// At the minimum: accepted (5 x 2000 = 10000, Nag Hammadi fee 0).
	o, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 5000))
	if err != nil {
		t.Fatalf("qty 5 = min 5: %v", err)
	}
	if o.Total != 10000 {
		t.Fatalf("min-qty order total = %d, want 10000", o.Total)
	}
	// A product with no stored minimum (0) accepts 1 unit.
	pid2 := storefrontProduct(t, s, "ملح", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	if _, err := s.DB.Exec(`UPDATE Products SET MinQuantity=0 WHERE ProductID=?`, pid2); err != nil {
		t.Fatalf("clear min qty: %v", err)
	}
	if _, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid2, 1000)); err != nil {
		t.Fatalf("no-minimum qty 1: %v", err)
	}
}

func TestStorefrontLaneB_FreeDelivery(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	if FreeDeliveryThreshold != 20000 {
		t.Fatalf("FreeDeliveryThreshold = %d, want 20000 (200 EGP)", FreeDeliveryThreshold)
	}
	// Below the threshold on the paid zone قنا (fee 1500): fee stays.
	in := storefrontOrderInput(pid, 9000) // 9 x 2000 = 18000
	in.DeliveryZone = "قنا"
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("below threshold: %v", err)
	}
	if o.DeliveryFee != 1500 || o.Total != 19500 {
		t.Fatalf("below threshold: fee=%d total=%d, want 1500/19500", o.DeliveryFee, o.Total)
	}
	// At the threshold (10 x 2000 = 20000): fee waived on قنا.
	in = storefrontOrderInput(pid, 10000)
	in.DeliveryZone = "قنا"
	o, err = s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("at threshold: %v", err)
	}
	if o.DeliveryFee != 0 || o.Total != 20000 {
		t.Fatalf("at threshold: fee=%d total=%d, want 0/20000", o.DeliveryFee, o.Total)
	}
	// نجع حمادي stays fee 0 regardless of the subtotal.
	in = storefrontOrderInput(pid, 10000)
	o, err = s.CreatePublicOnlineOrder(ctx, in)
	if err != nil || o.DeliveryFee != 0 || o.Total != 20000 {
		t.Fatalf("nag hammadi: o=%+v err=%v, want fee 0 total 20000", o, err)
	}
}

func TestStorefrontLaneB_GuestToken(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	o, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(o.GuestToken) != 32 {
		t.Fatalf("token = %q, want 32 hex chars", o.GuestToken)
	}
	// Token lookup round-trips.
	got, err := s.GetPublicOrderByToken(ctx, o.ID, o.GuestToken)
	if err != nil || got.ID != o.ID {
		t.Fatalf("token lookup: %+v %v", got, err)
	}
	// Wrong token / empty token / unknown id.
	if _, err := s.GetPublicOrderByToken(ctx, o.ID, "00000000000000000000000000000000"); err == nil || !strings.Contains(err.Error(), "رمز التتبع") {
		t.Fatalf("wrong token: err=%v, want token error", err)
	}
	if _, err := s.GetPublicOrderByToken(ctx, o.ID, ""); err == nil {
		t.Fatalf("empty token should error")
	}
	if _, err := s.GetPublicOrderByToken(ctx, 99999, o.GuestToken); err == nil || err.Error() != "الطلب غير موجود" {
		t.Fatalf("unknown id token lookup: err=%v", err)
	}
	// Phone lookup accepts the +20 form of the stored number.
	if _, err := s.GetPublicOrder(ctx, o.ID, "+201012345678"); err != nil {
		t.Fatalf("+20 phone lookup: %v", err)
	}
	if _, err := s.GetPublicOrder(ctx, o.ID, "01099999999"); err == nil {
		t.Fatalf("wrong phone should error")
	}
}

func TestStorefrontLaneB_ImageURL(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	admin := b1Admin(t, s)
	in := b1ProductInput("عصير جهينة")
	in.ImageURL = "https://images.unsplash.com/photo-1613478223719-2ab802602423?auto=format&fit=crop&w=500&q=80"
	p, err := s.CreateProduct(ctx, admin, in)
	if err != nil {
		t.Fatalf("create with image: %v", err)
	}
	if p.ImageURL != in.ImageURL {
		t.Fatalf("stored image = %q, want %q", p.ImageURL, in.ImageURL)
	}
	got, err := s.ListStoreProducts(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, sp := range got {
		if sp.ID == p.ID {
			found = true
			if sp.ImageURL != in.ImageURL {
				t.Fatalf("listed image = %q, want %q", sp.ImageURL, in.ImageURL)
			}
		}
	}
	if !found {
		t.Fatalf("product %d not listed", p.ID)
	}
	// Invalid URL refused; empty stays empty (no fallback).
	bad := b1ProductInput("سيئ")
	bad.ImageURL = "not-a-url"
	if _, err := s.CreateProduct(ctx, admin, bad); err == nil {
		t.Fatalf("non-URL image should be refused")
	}
	empty := b1ProductInput("بلا صورة")
	p2, err := s.CreateProduct(ctx, admin, empty)
	if err != nil || p2.ImageURL != "" {
		t.Fatalf("empty image: p=%+v err=%v", p2, err)
	}
	// Update sets / clears it.
	upd := b1ProductInput("عصير جهينة")
	upd.ImageURL = ""
	if _, err := s.UpdateProduct(ctx, admin, p.ID, upd); err != nil {
		t.Fatalf("clear image: %v", err)
	}
	after, err := s.GetProduct(ctx, admin, p.ID)
	if err != nil || after.ImageURL != "" {
		t.Fatalf("cleared image: %+v %v", after, err)
	}
}

func TestStorefrontLaneB_AttachPaymentEvidence(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	storefrontZones(t, s)
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	in := storefrontOrderInput(pid, 2000)
	in.PaymentMethod = "InstaPay"
	in.TransferAmount = 4000
	in.ReferenceNumber = "REF1"
	o, err := s.CreatePublicOnlineOrder(ctx, in)
	if err != nil {
		t.Fatalf("create e-payment: %v", err)
	}
	if o.PaymentStatus != PayPending || o.EvidenceRef != "" {
		t.Fatalf("e-payment without receipt: %+v, want PENDING + no evidence", o)
	}
	// Wrong token refuses and stores nothing.
	if _, err := s.AttachPaymentEvidence(ctx, o.ID, "bad-token", "", "PrivateUploads/store_evidence/x.jpg", 4000, "REF1"); err == nil {
		t.Fatalf("wrong token attach should fail")
	}
	// Right token attaches and flips to AWAITING_VERIFICATION.
	attached, err := s.AttachPaymentEvidence(ctx, o.ID, o.GuestToken, "", "PrivateUploads/store_evidence/1_ab12.jpg", 4000, "REF1")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if attached.PaymentStatus != PayAwaitingVerification || attached.EvidenceRef == "" || attached.EvidenceAmount != 4000 || attached.EvidenceReference != "REF1" {
		t.Fatalf("attached order wrong: %+v", attached)
	}
	// Staff pending-evidence count picks it up.
	admin := b1Admin(t, s)
	n, err := s.PendingEvidenceCount(ctx, admin)
	if err != nil || n != 1 {
		t.Fatalf("PendingEvidenceCount = %d, %v, want 1", n, err)
	}
	// A Cash order never accepts evidence.
	o2, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(pid, 2000))
	if err != nil {
		t.Fatalf("create cash: %v", err)
	}
	if _, err := s.AttachPaymentEvidence(ctx, o2.ID, o2.GuestToken, "", "PrivateUploads/store_evidence/2_cd34.jpg", 4000, "REF2"); err == nil {
		t.Fatalf("cash order attach should fail")
	}
}

func TestStorefrontLaneB_Migration_OldSchema(t *testing.T) {
	// Old DB: Products without ImageURL, OnlineOrders without the
	// Lane B columns. Open must add all four, and old rows must
	// still read with the new fields at their defaults.
	dir := t.TempDir()
	path := filepath.Join(dir, "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE Products (
		ProductID INTEGER PRIMARY KEY AUTOINCREMENT,
		Barcode TEXT UNIQUE, ProductName TEXT NOT NULL, Category TEXT DEFAULT '',
		Supplier TEXT DEFAULT '', BuyPrice INTEGER NOT NULL DEFAULT 0,
		RetailPrice INTEGER NOT NULL DEFAULT 0, WholesalePrice INTEGER NOT NULL DEFAULT 0,
		BulkPrice INTEGER NOT NULL DEFAULT 0, Quantity INTEGER NOT NULL DEFAULT 0,
		MinQuantity INTEGER NOT NULL DEFAULT 5, Unit TEXT DEFAULT 'قطعة',
		ExpiryDate TEXT, BatchNumber TEXT DEFAULT '', ExpiryAlertDays INTEGER DEFAULT 30,
		IsExpiryTracked INTEGER DEFAULT 0, IsWeighted INTEGER DEFAULT 0,
		ScalePLU TEXT, PricePerKg INTEGER DEFAULT 0,
		ScaleBarcodeType TEXT DEFAULT 'WeightEmbedded', ScaleEnabled INTEGER DEFAULT 0,
		ScalePrefixOverride TEXT, IsActive INTEGER DEFAULT 1, CreatedDate TEXT
	)`); err != nil {
		t.Fatalf("create old products: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE OnlineOrders (
		OrderID INTEGER PRIMARY KEY AUTOINCREMENT,
		CustomerName TEXT NOT NULL DEFAULT '', CustomerPhone TEXT DEFAULT '',
		ItemsJSON TEXT NOT NULL DEFAULT '[]', TotalAmount INTEGER NOT NULL DEFAULT 0,
		Status TEXT NOT NULL DEFAULT 'CREATED', PaymentStatus TEXT NOT NULL DEFAULT 'PENDING',
		PaymentMethod TEXT DEFAULT '', EvidenceRef TEXT DEFAULT '', Notes TEXT DEFAULT '',
		CreatedBy TEXT DEFAULT '', CreatedAt TEXT, UpdatedAt TEXT
	)`); err != nil {
		t.Fatalf("create old orders: %v", err)
	}
	res, err := db.Exec(`INSERT INTO OnlineOrders(CustomerName,CustomerPhone,ItemsJSON,
		TotalAmount,Status,PaymentStatus,PaymentMethod,Notes,CreatedBy,CreatedAt,UpdatedAt)
		VALUES('عميل قديم','01000000001','[]',2000,'CREATED','PENDING','Cash','ملاحظة قديمة','admin','2026-11-20 10:00:00','2026-11-20 10:00:00')`)
	if err != nil {
		t.Fatalf("insert old order: %v", err)
	}
	oldID, _ := res.LastInsertId()
	if err := db.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open old-schema db: %v", err)
	}
	defer func() { _ = s.Close() }()
	cols := func(table string) map[string]bool {
		t.Helper()
		rows, err := s.DB.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatalf("pragma %s: %v", table, err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var cid int
			var name, typ string
			var notnull int
			var dflt sql.NullString
			var pk int
			if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
				t.Fatalf("pragma scan: %v", err)
			}
			out[name] = true
		}
		return out
	}
	for _, c := range []string{"GuestToken", "EvidenceAmount", "EvidenceReference"} {
		if !cols("OnlineOrders")[c] {
			t.Fatalf("OnlineOrders column %s missing after migration", c)
		}
	}
	if !cols("Products")["ImageURL"] {
		t.Fatalf("Products column ImageURL missing after migration")
	}
	ctx := context.Background()
	got, err := s.GetPublicOrder(ctx, oldID, "01000000001")
	if err != nil {
		t.Fatalf("old order read: %v", err)
	}
	if got.GuestToken != "" || got.EvidenceAmount != 0 || got.EvidenceReference != "" {
		t.Fatalf("old order new fields not default: %+v", got)
	}
	// Evidence dir for a file DB lives next to it.
	if got, want := s.EvidenceDir(), filepath.Join(dir, "PrivateUploads", "store_evidence"); got != want {
		t.Fatalf("EvidenceDir = %q, want %q", got, want)
	}
}

func TestStorefrontLaneB_NoZoneBlocked(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	// No zones at all (raw setting — bypasses the نجع حمادي forcing).
	if err := s.SetSetting("delivery_zones", `[]`); err != nil {
		t.Fatalf("clear zones: %v", err)
	}
	pid := storefrontProduct(t, s, "سكر", "مواد غذائية", 1000, 2000, 10000, "", false, true)
	in := storefrontOrderInput(pid, 2000)
	in.DeliveryZone = ""
	if _, err := s.CreatePublicOnlineOrder(ctx, in); err == nil || err.Error() != NoZoneActiveMsg {
		t.Fatalf("no-zone create: err=%v, want exactly the reference wording", err)
	}
	if n := func() int {
		var c int
		_ = s.DB.QueryRow(`SELECT COUNT(*) FROM OnlineOrders`).Scan(&c)
		return c
	}(); n != 0 {
		t.Fatalf("no-zone create stored %d orders, want 0", n)
	}
}
