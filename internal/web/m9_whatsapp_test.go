// Package web_test — Lane M9 tests (Python→Go parity, Wave 3):
// receipt save-as-image data on the print page, WhatsApp share with
// the number asked FIRST (transient, never stored), and the
// later-payments record on print.
package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// m9Sale builds one fully-paid cash sale and returns its invoice ID
// and number.
func m9Sale(t *testing.T, e *e2eEnv) (int64, int64) {
	t.Helper()
	admin := e.adminClient()
	cash := e.cashierClient()
	pid := e.createProduct(admin, "m9001", "m9prod", "30.00", "10")
	e.openShift(cash, 10000)
	return e.cashSale(cash, pid, "1", 3000)
}

// TestM9PrintLaterPayments (M9-3): the print page carries no
// later-payments section while only the at-sale payment exists, and
// lists later payments (including a 'مرتجع' reversal row) once they
// exist — the at-sale row itself never appears in the section.
func TestM9PrintLaterPayments(t *testing.T) {
	e := readyEnv(t, false)
	cash := e.cashierClient()
	invID, invNum := m9Sale(t, e)

	printURL := fmt.Sprintf("/sales/%d/print", invID)
	code, body := e.get(cash, printURL)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", printURL, code)
	}
	if strings.Contains(body, "دفعات لاحقة على الفاتورة") {
		t.Fatal("print page shows a later-payments section for an invoice with only the at-sale payment")
	}
	// M9-1: the receipt-image canvas + its data ride on the print page.
	if !strings.Contains(body, `id="receiptCanvas"`) || !strings.Contains(body, "تنزيل صورة الفاتورة (PNG)") {
		t.Fatal("print page has no receipt-image canvas/download button")
	}
	if !strings.Contains(body, fmt.Sprintf(`"number":%d`, invNum)) {
		t.Fatalf("receipt-data JSON missing invoice number %d", invNum)
	}
	if !strings.Contains(body, `"store":"هايبر الأمانة"`) {
		t.Fatal("receipt-data JSON missing the seeded store name")
	}
	if !strings.Contains(body, fmt.Sprintf("/sales/%d/whatsapp", invID)) {
		t.Fatal("print page has no WhatsApp share link")
	}

	// A later instalment + a 'مرتجع' reversal row (negative Payments
	// row written by returns) — both are later events and must show.
	if _, err := e.store.DB.Exec(`INSERT INTO Payments(InvoiceID,CustomerID,Amount,PaymentDate,PaymentMethod,Notes,UserID)
		VALUES(?,?,500,'2026-12-01 09:00:00','Visa','قسط',?)`, invID, 1, e.userID["cashier"]); err != nil {
		t.Fatalf("insert later payment: %v", err)
	}
	if _, err := e.store.DB.Exec(`INSERT INTO Payments(InvoiceID,CustomerID,Amount,PaymentDate,PaymentMethod,Notes,UserID)
		VALUES(?,?,?,'2026-12-01 10:00:00','Cash','مرتجع',?)`, invID, 1, -200, e.userID["cashier"]); err != nil {
		t.Fatalf("insert reversal payment: %v", err)
	}
	code, body = e.get(cash, printURL)
	if code != http.StatusOK {
		t.Fatalf("GET %s after later payments = %d, want 200", printURL, code)
	}
	for _, want := range []string{
		"دفعات لاحقة على الفاتورة",
		"01/12/2026 09:00", // later-payment date, Python format_date_ar
		"5.00 ج.م", "قسط",
		"مرتجع", "-2.00 ج.م",
		`"laterPayments":[{"date":"01/12/2026 09:00","amount":"5.00 ج.م"}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("print page missing %q", want)
		}
	}
	// The at-sale payment (30.00) must not appear inside the
	// later-payments section: the section lists exactly the two later
	// rows — count the rows by their notes.
	section := body[strings.Index(body, "دفعات لاحقة على الفاتورة"):]
	if strings.Count(section, "<tr>") != 3 { // header + 2 rows
		t.Errorf("later-payments section has %d <tr> rows, want 3 (header + 2 later rows)", strings.Count(section, "<tr>"))
	}
}

// TestM9WhatsAppShare (M9-1/M9-2): the number is asked FIRST on a
// form (pre-filled with the stored phone), an empty/invalid number is
// refused with an Arabic message and builds nothing, a valid number
// builds the wa.me link with the receipt text — and the entered
// number leaves no trace in the DB.
func TestM9WhatsAppShare(t *testing.T) {
	e := readyEnv(t, false)
	admin := e.adminClient()
	cash := e.cashierClient()
	invID, invNum := m9Sale(t, e)
	_ = admin
	shareURL := fmt.Sprintf("/sales/%d/whatsapp", invID)

	// Cash customer phone is the seeded all-zero placeholder, so the
	// form pre-fills empty (Python FIX ROUND 6 K-3c).
	code, body := e.get(cash, shareURL)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", shareURL, code)
	}
	if !strings.Contains(body, "رقم هاتف العميل") || !strings.Contains(body, `name="phone"`) {
		t.Fatal("WhatsApp page has no number-first form field")
	}
	if strings.Contains(body, `value="0000000000"`) {
		t.Fatal("all-zero stored phone must pre-fill empty, not verbatim")
	}
	if !strings.Contains(body, "فاتورة مبيعات") || !strings.Contains(body, fmt.Sprintf("رقم الفاتورة: %d", invNum)) {
		t.Fatal("WhatsApp page shows no share-text preview")
	}

	// Stored phone pre-fills verbatim once it has a non-zero digit.
	if _, err := e.store.DB.Exec(`UPDATE Customers SET Phone='01123456789' WHERE CustomerID=1`); err != nil {
		t.Fatalf("set stored phone: %v", err)
	}
	_, body = e.get(cash, shareURL)
	if !strings.Contains(body, `value="01123456789"`) {
		t.Fatal("stored phone 01123456789 must pre-fill verbatim")
	}

	// Empty number: refused with an Arabic message, nothing built.
	code, body = e.postForm(cash, shareURL, url.Values{"phone": {""}})
	if code != http.StatusOK {
		t.Fatalf("POST empty phone = %d, want 200", code)
	}
	if !strings.Contains(body, "أدخل رقم هاتف العميل أولاً") {
		t.Fatal("empty phone must be refused with the Arabic message")
	}
	if strings.Contains(body, "wa.me/") {
		t.Fatal("empty phone must build no wa.me link")
	}

	// Invalid number: refused with Python's warning, entry kept for edit.
	code, body = e.postForm(cash, shareURL, url.Values{"phone": {"123"}})
	if !strings.Contains(body, "رقم الهاتف غير صحيح") {
		t.Fatal("invalid phone must be refused with the Arabic warning")
	}
	if strings.Contains(body, "wa.me/") {
		t.Fatal("invalid phone must build no wa.me link")
	}
	if !strings.Contains(body, `value="123"`) {
		t.Fatal("rejected entry must stay in the field for editing")
	}

	// Valid number: wa.me link with the normalized number + share text.
	code, body = e.postForm(cash, shareURL, url.Values{"phone": {"01123456789"}})
	if code != http.StatusOK {
		t.Fatalf("POST valid phone = %d, want 200", code)
	}
	if !strings.Contains(body, "https://wa.me/201123456789?text=") {
		t.Fatal("valid phone must build wa.me/201123456789")
	}
	if !strings.Contains(body, "فتح واتساب") || !strings.Contains(body, "الصافي: 30.00 ج.م") {
		t.Fatal("share result must show the open link and the receipt text")
	}

	// Arabic-Indic digits fold and open the same number.
	_, body = e.postForm(cash, shareURL, url.Values{"phone": {"٠١١٢٣٤٥٦٧٨٩"}})
	if !strings.Contains(body, "https://wa.me/201123456789?text=") {
		t.Fatal("Arabic-Indic digits must fold to wa.me/201123456789")
	}

	// TRANSIENT: a different entered number leaves no trace in the DB.
	_, body = e.postForm(cash, shareURL, url.Values{"phone": {"01098765432"}})
	if !strings.Contains(body, "https://wa.me/201098765432?text=") {
		t.Fatal("01098765432 must build wa.me/201098765432")
	}
	if n := e.queryInt(`SELECT COUNT(*) FROM Customers WHERE Phone=?`, "01098765432"); n != 0 {
		t.Fatalf("entered number was stored: %d customer rows carry it", n)
	}
	var storedPhone string
	if err := e.store.DB.QueryRow(`SELECT Phone FROM Customers WHERE CustomerID=1`).Scan(&storedPhone); err != nil {
		t.Fatalf("read stored phone: %v", err)
	}
	if storedPhone != "01123456789" {
		t.Fatalf("stored phone changed to %q, want 01123456789", storedPhone)
	}

	// Another cashier cannot share an invoice they cannot view.
	if _, err := e.store.DB.Exec(`INSERT INTO Users(UserName,Password,FullName,Role,IsActive,MustChangePassword,CreatedDate)
		VALUES(?,?,?,?,1,0,?)`, "cashier2", sha256Hex("Cash2Pass123"), "cashier2", "cashier", "2026-11-26"); err != nil {
		t.Fatalf("seed cashier2: %v", err)
	}
	cash2 := e.loginAs("cashier2", "Cash2Pass123")
	code, _ = e.get(cash2, shareURL)
	if code != http.StatusForbidden {
		t.Fatalf("other cashier GET %s = %d, want 403", shareURL, code)
	}
	code, _ = e.postForm(cash2, shareURL, url.Values{"phone": {"01123456789"}})
	if code != http.StatusForbidden {
		t.Fatalf("other cashier POST %s = %d, want 403", shareURL, code)
	}
}
