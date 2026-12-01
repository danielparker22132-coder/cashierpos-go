// Lane M7 — Python→Go parity, Wave 2 (purchase tooltips / inactive
// products / stocktake sign / cash-customer hide / name ordering).
package store

import (
	"context"
	"testing"

	"cashierpos-go/internal/money"
)

// TestM7_PurchaseRefusesInactiveProduct (M7-2, Python services.py
// create_purchase_invoice L5): buying an INACTIVE product refuses the
// WHOLE submission with "المنتج غير موجود" and saves nothing — no
// invoice, no stock change, no vendor-balance change. An active product
// still purchases fine.
func TestM7_PurchaseRefusesInactiveProduct(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد"})
	prod := testProduct(t, s, "شاي", money.Cents(500), money.Cents(1000), money.Qty(10000))
	if _, err := s.DB.Exec(`UPDATE Products SET IsActive=0 WHERE ProductID=?`, prod); err != nil {
		t.Fatal(err)
	}
	in := PurchaseInput{VendorID: vid, PaymentMethod: "Visa",
		Lines: []PurchaseLineInput{{ProductID: prod, Qty: 1000, PurchasePrice: 500}}}
	if _, _, err := s.CreatePurchase(ctx, admin, in); err == nil || err.Error() != "المنتج غير موجود" {
		t.Fatalf("inactive purchase: err = %v, want \"المنتج غير موجود\"", err)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM PurchaseInvoices`).Scan(&n)
	if n != 0 {
		t.Fatalf("refused purchase wrote %d invoices", n)
	}
	var qty int64
	_ = s.DB.QueryRow(`SELECT Quantity FROM Products WHERE ProductID=?`, prod).Scan(&qty)
	if qty != 10000 {
		t.Fatalf("refused purchase changed stock: qty = %d, want 10000", qty)
	}
	// Reactivated, the same purchase goes through.
	if _, err := s.DB.Exec(`UPDATE Products SET IsActive=1 WHERE ProductID=?`, prod); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreatePurchase(ctx, admin, in); err != nil {
		t.Fatalf("active purchase after reactivate: %v", err)
	}
}

// TestM7_ListCustomersHidesCashCustomerAndOrdersByName (M7-4/M7-5,
// Python services.py list_customers): the management list
// (includeCash=false) never contains CustomerID 1, in either branch,
// and is ordered by name; includeCash=true still returns row 1. Counts
// and totals read off the management list exclude the cash customer too.
func TestM7_ListCustomersHidesCashCustomerAndOrdersByName(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	// Inserted out of name order on purpose: "مصطفى" before "أحمد".
	mostafa, _ := s.CreateCustomer(ctx, admin, CustomerInput{Name: "مصطفى"})
	ahmed, _ := s.CreateCustomer(ctx, admin, CustomerInput{Name: "أحمد"})
	// Cash customer owes 50.00, أحمد owes 150.00 (open remainings).
	b3Invoice(t, s, 1, 1, 5000, 0, 5000, Today())
	b3Invoice(t, s, ahmed, 2, 15000, 0, 15000, Today())

	mgmt, err := s.ListCustomers(ctx, admin, "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range mgmt {
		if c.ID == 1 {
			t.Fatalf("management list contains cash customer (ID 1)")
		}
	}
	if len(mgmt) != 2 {
		t.Fatalf("management list = %d customers, want 2", len(mgmt))
	}
	if mgmt[0].ID != ahmed || mgmt[1].ID != mostafa {
		t.Fatalf("management list order = %q, %q — want أحمد then مصطفى (ORDER BY name)",
			mgmt[0].Name, mgmt[1].Name)
	}
	var total money.Cents
	for _, c := range mgmt {
		total += c.Balance
	}
	if total != money.Cents(15000) {
		t.Fatalf("management-list total balance = %v, want 150.00 EGP (cash 50.00 excluded)", total)
	}

	// Search branch: "عميل" matches the cash customer's name only.
	found, err := s.ListCustomers(ctx, admin, "عميل", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 0 {
		t.Fatalf("management search for cash customer = %d rows, want 0", len(found))
	}

	// includeCash=true (Python default): row 1 is back.
	all, err := s.ListCustomers(ctx, admin, "", true)
	if err != nil {
		t.Fatal(err)
	}
	var sawCash bool
	for _, c := range all {
		if c.ID == 1 {
			sawCash = true
		}
	}
	if !sawCash || len(all) != 3 {
		t.Fatalf("includeCash list = %d rows, sawCash=%v — want 3 rows incl. ID 1", len(all), sawCash)
	}
	found, err = s.ListCustomers(ctx, admin, "عميل", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != 1 {
		t.Fatalf("includeCash search = %d rows, want the cash customer", len(found))
	}
}

// TestM7_DebtorsExcludeCashCustomer (M7-4, Python ui/customers.py
// load_debtors): the walk-in cash customer never lists as a debtor —
// even with a partially-paid walk-in invoice left open.
func TestM7_DebtorsExcludeCashCustomer(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	id, _ := s.CreateCustomer(ctx, admin, CustomerInput{Name: "مدين"})
	b3Invoice(t, s, id, 1, 10000, 0, 10000, Today())
	b3Invoice(t, s, 1, 2, 5000, 0, 5000, Today()) // cash customer, open
	debtors, err := s.ListDebtors(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(debtors) != 1 || debtors[0].Customer.ID != id {
		t.Fatalf("debtors = %d rows, want only the registered debtor", len(debtors))
	}
}

// TestM7_DebtsReportExcludesCashCustomer (M7-4, same Python evidence):
// the debts report list AND its total exclude the cash customer.
func TestM7_DebtsReportExcludesCashCustomer(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "admin1", "admin")
	id, _ := s.CreateCustomer(ctx, admin, CustomerInput{Name: "مدين"})
	b3Invoice(t, s, id, 1, 10000, 0, 10000, Today())
	b3Invoice(t, s, 1, 2, 5000, 0, 5000, Today()) // cash customer, open
	rows, total, err := s.DebtsReportFor(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].CustomerID != id {
		t.Fatalf("debts report = %d rows, want only the registered debtor", len(rows))
	}
	if total != money.Cents(10000) {
		t.Fatalf("debts report total = %v, want 100.00 EGP (cash 50.00 excluded)", total)
	}
}
