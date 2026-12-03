// Package store — M8: demo seed / demo clear (Python → Go parity, Phase 2).
//
// Python evidence: app/db.py:566-577 (DEMO_PRODUCTS / DEMO_CUSTOMERS),
// db.py:884 seed_demo, db.py:913 clear_demo; trigger + confirm in
// app/ui/settings.py:1753-1756 (buttons), :2246 load_demo, :2261 clear_demo.
//
// Mirrored exactly:
//   - 3 demo products, barcodes verbatim: 6220000000016 / 6220000000023 /
//     6220000000030, names with the "(تجريبي)" suffix verbatim, prices in
//     EGP converted to integer cents (x100), quantities in whole units
//     converted to milliunits (x1000 — Go stores Quantity as money.Qty).
//     Elprof Store conversion: the demo rows are phones/accessories
//     (iPhone 13 / Anker Bluetooth speaker / 25W fast charger), not
//     groceries; barcodes, counts and semantics are unchanged.
//   - 1 demo customer: "عميل تجريبي", "01000000001", "نجع حمادي".
//   - Marking is the IsDemo=1 flag on both tables (Python's marking),
//     NOT just the name suffix — ClearDemo deletes by the flag.
//   - Trigger is a manual Settings action only: seed() never
//     auto-seeds demo rows — demo rows come only from this call.
//     (Elprof: the real catalog is the seeded phone catalog in
//     seed(); the old Python "real catalog starts EMPTY" no longer
//     holds — see TestM8_SeedDemo_FreshCatalogIsPhoneShop.)
//   - Idempotent: re-running seed_demo inserts nothing new (Python
//     INSERT OR IGNORE on the UNIQUE barcode; customer checked by
//     name + IsDemo=1 first).
//   - Clear deletes IsDemo=1 rows only, never the cash customer
//     (CustomerID=1 guard, verbatim from Python), returns exact counts.
//   - Permission: Python gates the whole Settings screen on
//     PERM_ACCESS_SETTINGS (settings.py:1171 gate_perm); load_demo /
//     clear_demo have no per-action check of their own. Go mirrors
//     that: service layer requires PermAccessSettings (admin/manager —
//     Manager == Admin in ALL permissions), routes add the same gate.
//   - Confirm: Python clear_demo asks "سيتم حذف كل البيانات التجريبية
//     فقط. هل أنت متأكد؟" (settings.py:2262). Go web has no JS confirm
//     idiom; the Settings page already uses a typed-confirm input for
//     the reset action, so ClearDemo takes the same typed word here.
//   - Demo rows must NOT leak into production flows (parent constraint):
//     ListStoreProducts excludes IsDemo=1 and CreatePublicOnlineOrder
//     refuses a demo product even by direct product ID (see
//     domain_storefront.go). Staff lists show them marked via IsDemo.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

// demoProduct is one Python DEMO_PRODUCTS row, converted to Go units:
// prices EGP -> integer cents (x100), quantities whole units -> milliunits
// (x1000). Barcodes and names are verbatim from Python.
type demoProduct struct {
	Barcode        string
	Name           string
	BuyPrice       money.Cents
	RetailPrice    money.Cents
	WholesalePrice money.Cents
	BulkPrice      money.Cents
	Quantity       money.Qty
	MinQuantity    money.Qty
}

var demoProducts = []demoProduct{
	// Elprof: iPhone 13 (تجريبي) — buy 28000, retail 32000, wholesale 30500, bulk 29500; 15 units, min 3.
	{Barcode: "6220000000016", Name: "iPhone 13 (تجريبي)", BuyPrice: 2800000, RetailPrice: 3200000, WholesalePrice: 3050000, BulkPrice: 2950000, Quantity: 15000, MinQuantity: 3000},
	// Elprof: سماعة بلوتوث Anker (تجريبي) — buy 1200, retail 1600, wholesale 1400, bulk 1300; 30 units, min 5.
	{Barcode: "6220000000023", Name: "سماعة بلوتوث Anker (تجريبي)", BuyPrice: 120000, RetailPrice: 160000, WholesalePrice: 140000, BulkPrice: 130000, Quantity: 30000, MinQuantity: 5000},
	// Elprof: شاحن سريع 25W (تجريبي) — buy 350, retail 500, wholesale 420, bulk 380; 50 units, min 10.
	{Barcode: "6220000000030", Name: "شاحن سريع 25W (تجريبي)", BuyPrice: 35000, RetailPrice: 50000, WholesalePrice: 42000, BulkPrice: 38000, Quantity: 50000, MinQuantity: 10000},
}

// demoCustomers mirrors Python DEMO_CUSTOMERS verbatim:
// (name, phone, address).
var demoCustomers = [][3]string{
	{"عميل تجريبي", "01000000001", "نجع حمادي"},
}

// DemoClearConfirmation is the typed-confirm word the Settings clear form
// requires (mirrors the reset action's typed-confirm idiom on the same
// page; Python asks a yes/no confirm instead — see package doc).
const DemoClearConfirmation = "حذف تجريبي"

// DemoCounts is how many demo rows a seed inserted or a clear deleted.
type DemoCounts struct {
	Products  int64
	Customers int64
}

// DemoCounts returns how many demo rows currently exist.
func (s *Store) DemoCounts(ctx context.Context) (DemoCounts, error) {
	var c DemoCounts
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM Products WHERE IsDemo=1`).Scan(&c.Products); err != nil {
		return c, err
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM Customers WHERE IsDemo=1`).Scan(&c.Customers); err != nil {
		return c, err
	}
	return c, nil
}

// SeedDemo inserts the Python demo products + customers, idempotently.
// Returns how many rows were newly inserted (0/0 on a re-run). The
// cash customer is ensured first, exactly as Python seed_demo calls
// ensure_cash_customer() before inserting.
func (s *Store) SeedDemo(ctx context.Context, user *auth.User) (DemoCounts, error) {
	if user == nil {
		return DemoCounts{}, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return DemoCounts{}, err
	}
	var out DemoCounts
	// BEGIN IMMEDIATE (M1 Tx-helper pattern): two writers seeding at
	// once must not both insert the demo customer.
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		// Python ensure_cash_customer(): cash customer (ID 1) first.
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM Customers WHERE CustomerID=1`).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := tx.Exec(`INSERT INTO Customers(CustomerID,CustomerName,Phone,Address,Balance,CreditLimit,IsActive,CreatedDate)
				VALUES(1,'عميل نقدي','0000000000','',0,0,1,?)`, Today()); err != nil {
				return fmt.Errorf("seed cash customer: %w", err)
			}
		}
		for _, p := range demoProducts {
			// INSERT OR IGNORE: Barcode is UNIQUE — a re-run (or a
			// real product already holding the barcode) inserts
			// nothing. A real row keeps IsDemo=0, so ClearDemo
			// will never delete it.
			res, err := tx.Exec(`INSERT OR IGNORE INTO Products(Barcode,ProductName,BuyPrice,
				RetailPrice,WholesalePrice,BulkPrice,Quantity,MinQuantity,
				IsActive,IsDemo,CreatedDate) VALUES(?,?,?,?,?,?,?,?,1,1,?)`,
				p.Barcode, p.Name, int64(p.BuyPrice), int64(p.RetailPrice),
				int64(p.WholesalePrice), int64(p.BulkPrice),
				int64(p.Quantity), int64(p.MinQuantity), Today())
			if err != nil {
				return err
			}
			added, err := res.RowsAffected()
			if err != nil {
				return err
			}
			out.Products += added
		}
		for _, c := range demoCustomers {
			// Python checks existence by name + IsDemo=1 first.
			var exists int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM Customers WHERE CustomerName=? AND IsDemo=1`, c[0]).Scan(&exists); err != nil {
				return err
			}
			if exists > 0 {
				continue
			}
			res, err := tx.Exec(`INSERT INTO Customers(CustomerName,Phone,Address,Balance,
				CreditLimit,IsActive,IsDemo,CreatedDate)
				VALUES(?,?,?,'0','0',1,1,?)`,
				c[0], c[1], c[2], Today())
			if err != nil {
				return err
			}
			added, err := res.RowsAffected()
			if err != nil {
				return err
			}
			out.Customers += added
		}
		if out.Products+out.Customers == 0 {
			return nil // re-run: nothing new, no audit noise
		}
		return AuditTx(tx, user.ID, user.UserName, "تحميل بيانات تجريبية", "settings", nil, 0, 0, "",
			fmt.Sprintf("تحميل البيانات التجريبية — منتجات: %d، عملاء: %d", out.Products, out.Customers))
	})
	if err != nil {
		return DemoCounts{}, err
	}
	return out, nil
}

// ClearDemo deletes every DEMO-flagged product/customer in one action
// and returns exact counts. It NEVER touches real (IsDemo=0) rows or
// the cash customer (CustomerID=1 guard, verbatim from Python
// clear_demo). The typed confirmation word must match
// DemoClearConfirmation.
func (s *Store) ClearDemo(ctx context.Context, user *auth.User, confirmation string) (DemoCounts, error) {
	if user == nil {
		return DemoCounts{}, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return DemoCounts{}, err
	}
	if strings.TrimSpace(confirmation) != DemoClearConfirmation {
		return DemoCounts{}, fmt.Errorf("للتأكيد اكتب %q في حقل التأكيد", DemoClearConfirmation)
	}
	var out DemoCounts
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM Products WHERE IsDemo=1`)
		if err != nil {
			return err
		}
		out.Products, err = res.RowsAffected()
		if err != nil {
			return err
		}
		res, err = tx.Exec(`DELETE FROM Customers WHERE IsDemo=1 AND CustomerID <> 1`)
		if err != nil {
			return err
		}
		out.Customers, err = res.RowsAffected()
		if err != nil {
			return err
		}
		if out.Products+out.Customers == 0 {
			return nil // nothing to delete, no audit noise
		}
		return AuditTx(tx, user.ID, user.UserName, "حذف البيانات التجريبية", "settings", nil, 0, 0, "",
			fmt.Sprintf("حذف البيانات التجريبية — منتجات: %d، عملاء: %d", out.Products, out.Customers))
	})
	if err != nil {
		return DemoCounts{}, err
	}
	return out, nil
}
