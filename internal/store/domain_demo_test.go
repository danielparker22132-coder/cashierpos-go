// M8 lane tests — demo seed / demo clear (Python → Go parity, Phase 2).
//
// Python evidence: app/db.py:566-577 (DEMO_PRODUCTS / DEMO_CUSTOMERS),
// db.py:884 seed_demo, db.py:913 clear_demo; app/ui/settings.py:2246
// load_demo, :2261 clear_demo.
package store

import (
	"context"
	"crypto/md5"
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"cashierpos-go/internal/money"
)

// m8DemoDump returns an md5 of every demo row (products + customers),
// ordered — used to prove a second seed changes nothing.
func m8DemoDump(t *testing.T, s *Store) string {
	t.Helper()
	h := md5.New()
	rows, err := s.DB.Query(`SELECT Barcode,ProductName,BuyPrice,RetailPrice,WholesalePrice,BulkPrice,Quantity,MinQuantity,IsActive,IsDemo,CreatedDate
		FROM Products WHERE IsDemo=1 ORDER BY Barcode`)
	if err != nil {
		t.Fatalf("dump demo products: %v", err)
	}
	for rows.Next() {
		var barcode, name, created string
		var buy, retail, wholesale, bulk int64
		var qty, minQty int64
		var active, isDemo int
		if err := rows.Scan(&barcode, &name, &buy, &retail, &wholesale, &bulk, &qty, &minQty, &active, &isDemo, &created); err != nil {
			rows.Close()
			t.Fatalf("dump scan: %v", err)
		}
		fmt.Fprintf(h, "P|%s|%s|%d|%d|%d|%d|%d|%d|%d|%d|%s\n", barcode, name, buy, retail, wholesale, bulk, qty, minQty, active, isDemo, created)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("dump rows: %v", err)
	}
	rows, err = s.DB.Query(`SELECT CustomerID,CustomerName,Phone,Address,Balance,CreditLimit,IsActive,IsDemo,CreatedDate
		FROM Customers WHERE IsDemo=1 ORDER BY CustomerID`)
	if err != nil {
		t.Fatalf("dump demo customers: %v", err)
	}
	for rows.Next() {
		var id int64
		var name, phone, addr, created string
		var bal, limit int64
		var active, isDemo int
		if err := rows.Scan(&id, &name, &phone, &addr, &bal, &limit, &active, &isDemo, &created); err != nil {
			rows.Close()
			t.Fatalf("dump scan: %v", err)
		}
		fmt.Fprintf(h, "C|%d|%s|%s|%s|%d|%d|%d|%d|%s\n", id, name, phone, addr, bal, limit, active, isDemo, created)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("dump rows: %v", err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func m8Count(t *testing.T, s *Store, q string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

// ---------------------------------------------------------- M8-1 seed

func TestM8_SeedDemo_ExactRows(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m8admin", "admin")

	c, err := s.SeedDemo(ctx, admin)
	if err != nil {
		t.Fatalf("SeedDemo: %v", err)
	}
	if c.Products != 3 || c.Customers != 1 {
		t.Fatalf("seed counts = %+v, want {3 1}", c)
	}

	// Exact products: barcodes verbatim, names verbatim, prices in
	// cents (EGP x100), quantities in milliunits (units x1000).
	// Elprof: demo rows are phones/accessories; the seeded phone
	// catalog (len(seedCatalogProducts)) is present alongside them.
	want := []struct {
		barcode              string
		name                 string
		buy, retail, ws, blk money.Cents
		qty, minQty          money.Qty
	}{
		{"6220000000016", "iPhone 13 (تجريبي)", 2800000, 3200000, 3050000, 2950000, 15000, 3000},
		{"6220000000023", "سماعة بلوتوث Anker (تجريبي)", 120000, 160000, 140000, 130000, 30000, 5000},
		{"6220000000030", "شاحن سريع 25W (تجريبي)", 35000, 50000, 42000, 38000, 50000, 10000},
	}
	prods, err := s.ListProducts(ctx, admin, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(prods) != len(seedCatalogProducts)+3 {
		t.Fatalf("ListProducts = %d rows, want %d (seeded catalog + 3 demo)", len(prods), len(seedCatalogProducts)+3)
	}
	byBarcode := map[string]*Product{}
	for _, p := range prods {
		byBarcode[p.Barcode] = p
	}
	for _, w := range want {
		p, ok := byBarcode[w.barcode]
		if !ok {
			t.Fatalf("missing demo product %s", w.barcode)
		}
		if p.Name != w.name || p.BuyPrice != w.buy || p.RetailPrice != w.retail ||
			p.WholesalePrice != w.ws || p.BulkPrice != w.blk ||
			p.Quantity != w.qty || p.MinQuantity != w.minQty {
			t.Fatalf("product %s = %+v, want name=%q prices %d/%d/%d/%d qty %d min %d",
				w.barcode, p, w.name, w.buy, w.retail, w.ws, w.blk, w.qty, w.minQty)
		}
		if !p.IsDemo || !p.IsActive {
			t.Fatalf("product %s: IsDemo=%v IsActive=%v, want true/true", w.barcode, p.IsDemo, p.IsActive)
		}
	}

	// Exact customer, flagged demo; cash customer untouched.
	// includeCash=true: this test asserts the cash customer (ID 1)
	// is present and untouched alongside the demo customer (M7's
	// ListCustomers gained the includeCash parameter; the management
	// list passes false, the generic list keeps true).
	custs, err := s.ListCustomers(ctx, admin, "", true)
	if err != nil {
		t.Fatal(err)
	}
	var demo *Customer
	var cash *Customer
	for _, c := range custs {
		if c.ID == 1 {
			cash = c
		}
		if c.Name == "عميل تجريبي" {
			demo = c
		}
	}
	if cash == nil || cash.Name != "عميل نقدي" || cash.IsDemo {
		t.Fatalf("cash customer wrong: %+v", cash)
	}
	if demo == nil {
		t.Fatal("demo customer missing")
	}
	if demo.Phone != "01000000001" || demo.Address != "نجع حمادي" || !demo.IsDemo || !demo.IsActive {
		t.Fatalf("demo customer = %+v", demo)
	}
	if demo.Balance != 0 || demo.StoredBalance != 0 || demo.CreditLimit != 0 {
		t.Fatalf("demo customer balances wrong: %+v", demo)
	}
}

func TestM8_SeedDemo_Idempotent(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m8admin", "admin")

	c1, err := s.SeedDemo(ctx, admin)
	if err != nil {
		t.Fatalf("seed 1: %v", err)
	}
	if c1.Products != 3 || c1.Customers != 1 {
		t.Fatalf("seed 1 counts = %+v, want {3 1}", c1)
	}
	dump1 := m8DemoDump(t, s)
	nProd1 := m8Count(t, s, `SELECT COUNT(*) FROM Products`)
	nCust1 := m8Count(t, s, `SELECT COUNT(*) FROM Customers`)

	c2, err := s.SeedDemo(ctx, admin)
	if err != nil {
		t.Fatalf("seed 2: %v", err)
	}
	if c2.Products != 0 || c2.Customers != 0 {
		t.Fatalf("seed 2 counts = %+v, want {0 0} (no-op)", c2)
	}
	if dump := m8DemoDump(t, s); dump != dump1 {
		t.Fatalf("second seed changed demo rows: %s -> %s", dump1, dump)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products`); n != nProd1 {
		t.Fatalf("second seed changed product count: %d -> %d", nProd1, n)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Customers`); n != nCust1 {
		t.Fatalf("second seed changed customer count: %d -> %d", nCust1, n)
	}
}

// The fresh catalog is the seeded Elprof phone shop (Elprof Store
// conversion): seed() auto-seeds the phone catalog, never demo rows.
// The old Python "real catalog starts EMPTY" (db.py:887-888) no longer
// holds — a fresh DB opens as a phone shop.
func TestM8_SeedDemo_FreshCatalogIsPhoneShop(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m8admin", "admin")
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products`); n != len(seedCatalogProducts) {
		t.Fatalf("fresh DB has %d products, want %d (seeded phone catalog)", n, len(seedCatalogProducts))
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products WHERE IsDemo=1`); n != 0 {
		t.Fatalf("fresh DB has %d demo products, want 0", n)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products WHERE Category='موبايلات'`); n == 0 {
		t.Fatal("fresh DB has no موبايلات category rows — catalog is not a phone shop")
	}
	if _, err := s.SeedDemo(ctx, admin); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products`); n != len(seedCatalogProducts)+3 {
		t.Fatalf("after seed: %d products, want %d (catalog + 3 demo)", n, len(seedCatalogProducts)+3)
	}
}

// ------------------------------------------------- M8-1 storefront leak

func TestM8_SeedDemo_NotInStorefront(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := testUser(t, s, "m8admin", "admin")
	if _, err := s.SeedDemo(ctx, admin); err != nil {
		t.Fatalf("seed: %v", err)
	}
	cat, err := s.ListStoreProducts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range cat {
		if p.Barcode == "6220000000016" || p.Barcode == "6220000000023" || p.Barcode == "6220000000030" {
			t.Fatalf("demo product %s leaked into public catalog", p.Barcode)
		}
	}
	// Direct product-ID checkout of a demo product is refused too.
	var demoID int64
	if err := s.DB.QueryRow(`SELECT ProductID FROM Products WHERE Barcode='6220000000016'`).Scan(&demoID); err != nil {
		t.Fatalf("demo id: %v", err)
	}
	storefrontZones(t, s)
	if _, err := s.CreatePublicOnlineOrder(ctx, storefrontOrderInput(demoID, 1000)); err == nil {
		t.Fatal("public checkout of a demo product must be refused")
	}
}

// ---------------------------------------------------------- M8-2 clear

func TestM8_ClearDemo_OnlyDemoRows(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m8admin", "admin")

	// Real rows first, with data captured byte-for-byte.
	realPID := testProduct(t, s, "منتج حقيقي", money.Cents(1000), money.Cents(1500), money.Qty(10000))
	realCID, err := s.CreateCustomer(ctx, admin, CustomerInput{Name: "عميل حقيقي", Phone: "01111111111", Address: "شارع حقيقي", CreditLimit: 5000, IsActive: true})
	if err != nil {
		t.Fatalf("create real customer: %v", err)
	}
	type realProd struct {
		barcode, name        sql.NullString
		buy, retail, ws, blk int64
		qty, minQty          int64
		active, isDemo       int
		created              sql.NullString
	}
	var rpBefore realProd
	if err := s.DB.QueryRow(`SELECT Barcode,ProductName,BuyPrice,RetailPrice,WholesalePrice,BulkPrice,Quantity,MinQuantity,IsActive,IsDemo,CreatedDate
		FROM Products WHERE ProductID=?`, realPID).Scan(
		&rpBefore.barcode, &rpBefore.name, &rpBefore.buy, &rpBefore.retail, &rpBefore.ws, &rpBefore.blk,
		&rpBefore.qty, &rpBefore.minQty, &rpBefore.active, &rpBefore.isDemo, &rpBefore.created); err != nil {
		t.Fatalf("capture real product: %v", err)
	}
	type realCust struct {
		name, phone, addr string
		bal, limit        int64
		active, isDemo    int
		created           string
	}
	var rcBefore realCust
	if err := s.DB.QueryRow(`SELECT CustomerName,Phone,Address,Balance,CreditLimit,IsActive,IsDemo,CreatedDate
		FROM Customers WHERE CustomerID=?`, realCID).Scan(
		&rcBefore.name, &rcBefore.phone, &rcBefore.addr, &rcBefore.bal, &rcBefore.limit,
		&rcBefore.active, &rcBefore.isDemo, &rcBefore.created); err != nil {
		t.Fatalf("capture real customer: %v", err)
	}

	if _, err := s.SeedDemo(ctx, admin); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products`); n != len(seedCatalogProducts)+4 {
		t.Fatalf("before clear: %d products, want %d (catalog + 1 real + 3 demo)", n, len(seedCatalogProducts)+4)
	}

	c, err := s.ClearDemo(ctx, admin, DemoClearConfirmation)
	if err != nil {
		t.Fatalf("ClearDemo: %v", err)
	}
	if c.Products != 3 || c.Customers != 1 {
		t.Fatalf("clear counts = %+v, want {3 1}", c)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products WHERE IsDemo=1`); n != 0 {
		t.Fatalf("demo products remain: %d", n)
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Customers WHERE IsDemo=1`); n != 0 {
		t.Fatalf("demo customers remain: %d", n)
	}
	// Real rows survive with identical data.
	var rpAfter realProd
	if err := s.DB.QueryRow(`SELECT Barcode,ProductName,BuyPrice,RetailPrice,WholesalePrice,BulkPrice,Quantity,MinQuantity,IsActive,IsDemo,CreatedDate
		FROM Products WHERE ProductID=?`, realPID).Scan(
		&rpAfter.barcode, &rpAfter.name, &rpAfter.buy, &rpAfter.retail, &rpAfter.ws, &rpAfter.blk,
		&rpAfter.qty, &rpAfter.minQty, &rpAfter.active, &rpAfter.isDemo, &rpAfter.created); err != nil {
		t.Fatalf("real product gone after clear: %v", err)
	}
	if !reflect.DeepEqual(rpBefore, rpAfter) {
		t.Fatalf("real product changed by clear:\nbefore %+v\nafter  %+v", rpBefore, rpAfter)
	}
	var rcAfter realCust
	if err := s.DB.QueryRow(`SELECT CustomerName,Phone,Address,Balance,CreditLimit,IsActive,IsDemo,CreatedDate
		FROM Customers WHERE CustomerID=?`, realCID).Scan(
		&rcAfter.name, &rcAfter.phone, &rcAfter.addr, &rcAfter.bal, &rcAfter.limit,
		&rcAfter.active, &rcAfter.isDemo, &rcAfter.created); err != nil {
		t.Fatalf("real customer gone after clear: %v", err)
	}
	if !reflect.DeepEqual(rcBefore, rcAfter) {
		t.Fatalf("real customer changed by clear:\nbefore %+v\nafter  %+v", rcBefore, rcAfter)
	}
	// Cash customer (ID 1) survives too.
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Customers WHERE CustomerID=1`); n != 1 {
		t.Fatalf("cash customer deleted by clear")
	}

	// Second clear is a no-op with exact 0 counts.
	c2, err := s.ClearDemo(ctx, admin, DemoClearConfirmation)
	if err != nil {
		t.Fatalf("clear 2: %v", err)
	}
	if c2.Products != 0 || c2.Customers != 0 {
		t.Fatalf("clear 2 counts = %+v, want {0 0}", c2)
	}
}

// Wrong confirmation word refuses and deletes nothing.
func TestM8_ClearDemo_WrongConfirmation(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m8admin", "admin")
	if _, err := s.SeedDemo(ctx, admin); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := s.ClearDemo(ctx, admin, "خطأ"); err == nil {
		t.Fatal("wrong confirmation word must refuse")
	}
	if _, err := s.ClearDemo(ctx, admin, ""); err == nil {
		t.Fatal("empty confirmation must refuse")
	}
	if n := m8Count(t, s, `SELECT COUNT(*) FROM Products WHERE IsDemo=1`); n != 3 {
		t.Fatalf("refused clear deleted demo rows: %d remain, want 3", n)
	}
}

// ------------------------------------------------------- M8 permissions

func TestM8_Demo_NonAdminDenied_ManagerAllowed(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	cashier := testUser(t, s, "m8cash", "cashier")
	manager := testUser(t, s, "m8mgr", "manager")

	if _, err := s.SeedDemo(ctx, cashier); err == nil {
		t.Fatal("cashier must not seed demo data")
	}
	if _, err := s.ClearDemo(ctx, cashier, DemoClearConfirmation); err == nil {
		t.Fatal("cashier must not clear demo data")
	}
	// Manager == Admin in ALL permissions: allowed.
	c, err := s.SeedDemo(ctx, manager)
	if err != nil {
		t.Fatalf("manager seed: %v", err)
	}
	if c.Products != 3 || c.Customers != 1 {
		t.Fatalf("manager seed counts = %+v, want {3 1}", c)
	}
	c2, err := s.ClearDemo(ctx, manager, DemoClearConfirmation)
	if err != nil {
		t.Fatalf("manager clear: %v", err)
	}
	if c2.Products != 3 || c2.Customers != 1 {
		t.Fatalf("manager clear counts = %+v, want {3 1}", c2)
	}
}
