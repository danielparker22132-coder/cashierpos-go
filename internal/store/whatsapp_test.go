// Package store — Lane M9 tests: later-payments filter, WhatsApp phone
// validation/normalisation, share URL, share text, receipt-image data,
// pre-fill default, date formatting. Cases are taken from the Python
// docstrings in app/ui/print_invoice.py (the spec), not invented.
package store

import (
	"encoding/json"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

func TestM9LaterPayments(t *testing.T) {
	pays := []*InvoicePayment{
		{ID: 1, Amount: 3000, Method: "Cash", Date: "2026-11-30 10:00:00", Notes: "دفعة عند البيع"},
		{ID: 2, Amount: 500, Method: "Cash", Date: "2026-12-01 09:00:00", Notes: "قسط"},
		{ID: 3, Amount: -200, Method: "Cash", Date: "2026-12-01 10:00:00", Notes: "مرتجع"},
		{ID: 4, Amount: 700, Method: "Visa", Date: "2026-12-01 11:00:00", Notes: ""},
	}
	got := LaterPayments(pays)
	if len(got) != 3 {
		t.Fatalf("LaterPayments = %d rows, want 3 (at-sale excluded)", len(got))
	}
	if got[0].ID != 2 || got[1].ID != 3 || got[2].ID != 4 {
		t.Fatalf("LaterPayments IDs = %v, want [2 3 4]", []int64{got[0].ID, got[1].ID, got[2].ID})
	}
	// 'مرتجع' reversal rows stay; a cash/fully-settled customer has
	// no later payment record to show.
	if got := LaterPayments(pays[:1]); len(got) != 0 {
		t.Fatalf("at-sale-only LaterPayments = %d rows, want 0", len(got))
	}
	if got := LaterPayments(nil); len(got) != 0 {
		t.Fatalf("nil LaterPayments = %d rows, want 0", len(got))
	}
}

func TestM9FormatDateAr(t *testing.T) {
	cases := []struct{ in, want string }{
		{"2026-11-30 10:05:00", "30/11/2026 10:05"},
		{"2026-11-30T10:05:00", "30/11/2026 10:05"},
		{"2026-11-30", "30/11/2026 00:00"},
		{"30/11/2026 10:05", "30/11/2026 10:05"},
		{"", ""},
		{"not-a-date", "not-a-date"},
	}
	for _, c := range cases {
		if got := FormatDateAr(c.in); got != c.want {
			t.Errorf("FormatDateAr(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestM9NormalizeWhatsAppPhone(t *testing.T) {
	cases := []struct{ in, want string }{
		{"01123456789", "201123456789"}, // 11-digit 0 -> 20
		{"201123456789", "201123456789"},
		{"+201123456789", "201123456789"},
		{"0112 345 6789", "201123456789"},
		{"123", ""}, // fewer than 10 digits
		{"", ""},
		{"٠١١٢٣٤٥٦٧٨٩", "201123456789"}, // Arabic-Indic folds, then 0 -> 20
	}
	for _, c := range cases {
		if got := NormalizeWhatsAppPhone(c.in); got != c.want {
			t.Errorf("NormalizeWhatsAppPhone(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestM9UsableWhatsAppNumber(t *testing.T) {
	// (input, want) — want "" means refused.
	cases := []struct{ in, want string }{
		// Egyptian mobile, national and international forms.
		{"01123456789", "201123456789"},
		{"201123456789", "201123456789"},
		{"+201123456789", "201123456789"},
		{"00966123456789", "966123456789"},
		// Dropped-zero Egyptian mobile repair (10 digits, 1x prefix).
		{"1123456789", "201123456789"},
		{"1234567890", "201234567890"},
		// Arabic-Indic digits fold and repair.
		{"٠١١٢٣٤٥٦٧٨٩", "201123456789"},
		// Full-width digits fold.
		{"０１１２３４５６７８９", "201123456789"},
		// All-zero / empty / no digits.
		{"00000000000", ""},
		{"0000000000", ""},
		{"", ""},
		{"abc", ""},
		{"٠١١٢٣٤٥٦٧٨٩", "201123456789"},
		{"٠٠٠٠٠٠٠٠٠٠٠", ""}, // all-zero Arabic-Indic folds to all zeros
		// Marked 10-digit 1... warns (plus contradicts the repair).
		{"+1123456789", ""},
		{"+1234567890", ""},
		{"➕1234567890", ""},
		{"﹢1234567890", ""},
		// Bare 10-digit with no valid E.164 parse.
		{"1999999999", ""},
		// Too short even for the floor.
		{"6837012", ""},
		// Subscriber starting with 0 after a listed country code.
		{"200123456789", ""},
		{"966012345678", ""},
		// NANP: valid opens, area starting with 1 warns, exchange
		// starting with 0/1 warns, N11 area/exchange warns.
		{"12015551234", "12015551234"},
		{"12125551234", "12125551234"},
		{"11234567890", ""},
		{"12011551234", ""},
		{"12115551234", ""},
		{"12012111234", ""},
		// 10-digit E.164 totals open (Iceland, Alexandria landline).
		{"3546111234", "3546111234"},
		{"2031234567", "2031234567"},
		// Documented residuals (accepted, needs a numbering table).
		{"99123456789", "99123456789"},
		{"9123456789", "9123456789"},
		{"20100000000", "20100000000"},
	}
	for _, c := range cases {
		if got := UsableWhatsAppNumber(c.in); got != c.want {
			t.Errorf("UsableWhatsAppNumber(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestM9WhatsAppShareURL(t *testing.T) {
	u := WhatsAppShareURL("01123456789", "فاتورة 5")
	if !strings.HasPrefix(u, "https://wa.me/201123456789?text=") {
		t.Fatalf("WhatsAppShareURL = %q, want wa.me/201123456789 prefix", u)
	}
	if got := WhatsAppShareURL("123", "x"); got != "" {
		t.Fatalf("WhatsAppShareURL(invalid) = %q, want empty", got)
	}
	if got := WhatsAppShareURL("", "x"); got != "" {
		t.Fatalf("WhatsAppShareURL(empty) = %q, want empty", got)
	}
}

func TestM9DefaultWhatsAppPhone(t *testing.T) {
	cases := []struct{ in, want string }{
		{"01123456789", "01123456789"}, // verbatim, even if it would fail validation
		{"01x", "01x"},                 // has a non-zero digit: pre-filled verbatim
		{"00000000000", ""},            // seeded cash-customer placeholder
		{"", ""},
		{"abc", ""}, // no digits at all
		{"٠١١٢٣٤٥٦٧٨٩", "٠١١٢٣٤٥٦٧٨٩"}, // valid Devanagari/Arabic-Indic: verbatim
		{"٠٠٠٠٠٠٠٠٠٠٠", ""},            // all-zero Arabic-Indic folds to all zeros
	}
	for _, c := range cases {
		if got := DefaultWhatsAppPhone(c.in); got != c.want {
			t.Errorf("DefaultWhatsAppPhone(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func m9TestInvoice() *InvoiceDetail {
	return &InvoiceDetail{
		Summary: InvoiceSummary{
			Number: 42, CustomerName: "عميل تجريبي", Date: "2026-11-30 10:05:00",
			Total: money.Cents(3000), Discount: money.Cents(0),
			PromoDiscount: money.Cents(0), Net: money.Cents(3000),
			Paid: money.Cents(3000), Remaining: money.Cents(0),
			PaymentMethod: "Cash", UserName: "cashier",
		},
		Lines: []*InvoiceLine{
			{ProductName: "abcdefghijklmnopqrstuvwxyz0123456789", Qty: 2 * 1000, UnitPrice: money.Cents(1500), TotalPrice: money.Cents(3000)},
		},
		Payments: []*InvoicePayment{
			{ID: 1, Amount: 3000, Method: "Cash", Date: "2026-11-30 10:05:00", Notes: "دفعة عند البيع"},
			{ID: 2, Amount: 500, Method: "Visa", Date: "2026-12-01 09:00:00", Notes: "قسط"},
		},
	}
}

func TestM9InvoiceShareText(t *testing.T) {
	inv := m9TestInvoice()
	got := InvoiceShareText("Elprof Store", inv)
	// Long name truncates to 22 chars + "…" (Python _trunc22).
	wantLines := []string{
		"Elprof Store",
		"فاتورة مبيعات",
		"رقم الفاتورة: 42",
		"التاريخ: 30/11/2026 10:05",
		"العميل: عميل تجريبي",
		"الصافي: 30.00 ج.م",
		"المدفوع: 30.00 ج.م",
		"المتبقي: 0.00 ج.م",
		"طريقة الدفع: كاش",
		"شكرًا لتعاملكم معنا",
	}
	for _, w := range wantLines {
		if !strings.Contains(got, w) {
			t.Errorf("InvoiceShareText missing %q\nfull text:\n%s", w, got)
		}
	}
	if !strings.Contains(got, "- abcdefghijklmnopqrstuv… × 2 = 30.00 ج.م") {
		t.Errorf("InvoiceShareText line row wrong:\n%s", got)
	}
	// Later payments are NOT in the share text (Python
	// invoice_share_text has no later-payments section).
	if strings.Contains(got, "قسط") || strings.Contains(got, "5.00 ج.م") {
		t.Errorf("InvoiceShareText must not carry later payments:\n%s", got)
	}
	// Empty store name falls back to the default.
	if got := InvoiceShareText("", inv); !strings.HasPrefix(got, "Elprof Store\n") {
		t.Errorf("InvoiceShareText empty store name = %q, want Elprof Store fallback", got)
	}
}

func TestM9ReceiptImageData(t *testing.T) {
	inv := m9TestInvoice()
	d := ReceiptImageDataFor("Elprof Store", inv)
	if d.Store != "Elprof Store" || d.Number != 42 || d.Date != "30/11/2026 10:05" {
		t.Fatalf("receipt header = %+v", d)
	}
	if len(d.Lines) != 1 || d.Lines[0].Qty != "2" || d.Lines[0].Total != "30.00 ج.م" {
		t.Fatalf("receipt lines = %+v", d.Lines)
	}
	if d.HasDiscount {
		t.Fatal("HasDiscount must be false when discount is 0 (Python shows gross+discount only when discount > 0)")
	}
	if d.Net != "30.00 ج.م" || d.Paid != "30.00 ج.م" {
		t.Fatalf("receipt totals net=%q paid=%q", d.Net, d.Paid)
	}
	if d.HasRemaining {
		t.Fatal("HasRemaining must be false when remaining is 0")
	}
	// Later payments: at-sale excluded, the قسط row present.
	if len(d.LaterPayments) != 1 {
		t.Fatalf("receipt later payments = %d, want 1", len(d.LaterPayments))
	}
	if d.LaterPayments[0].Date != "01/12/2026 09:00" || d.LaterPayments[0].Amount != "5.00 ج.م" {
		t.Fatalf("receipt later payment = %+v", d.LaterPayments[0])
	}
}

// Empty invoice: the canvas data must marshal slices as [] (never
// null) — the canvas JS calls forEach on them.
func TestM9ReceiptImageDataEmpty(t *testing.T) {
	inv := &InvoiceDetail{Summary: InvoiceSummary{Number: 1}}
	d := ReceiptImageDataFor("", inv)
	if d.Store != DefaultStoreName {
		t.Fatalf("empty receipt store = %q, want default", d.Store)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"lines":[]`, `"offers":[]`, `"laterPayments":[]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("receipt JSON missing %s (got %s)", want, b)
		}
	}
}
