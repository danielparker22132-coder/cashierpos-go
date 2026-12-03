// Package store — WhatsApp share + receipt-image data + later-payments
// (Lane M9, Python→Go parity, Wave 3).
//
// Python spec: app/ui/print_invoice.py — later_payments (:61),
// receipt_image (:786), share_invoice_whatsapp (:827),
// whatsapp_share_url (:819), invoice_share_text (:755),
// _usable_whatsapp_number (:539), normalize_whatsapp_phone (:507);
// app/ui/dialogs.py:150 ask_phone_number (transient number rule).
//
// Web shape: there is no Qt in Go, so there is no QImage and no
// clipboard. The receipt PNG is rendered client-side on a <canvas>
// (sale_print.html) from the same receipt data this package builds
// (ReceiptImageData), and the WhatsApp share is a wa.me link carrying
// the plain-text share text (InvoiceShareText). No paid API, no new
// dependency, no server-side PNG renderer.
package store

import (
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
	"unicode"

	"cashierpos-go/internal/money"
)

// AtSalePaymentNote is the Payments.Notes value services.create_invoice
// writes for the amount paid AT the sale (Python
// print_invoice.py:AT_SALE_PAYMENT_NOTE). LaterPayments excludes it.
const AtSalePaymentNote = "دفعة عند البيع"

// DefaultStoreName is the store-name fallback when no store_name
// setting exists (Python app/ui/display.py:36 STORE_NAME_DEFAULT).
const DefaultStoreName = "Elprof Store"

// LaterPayments returns the payments made AFTER the sale, for the
// printed invoice only (Python print_invoice.py:61 later_payments).
// The at-sale payment (Notes='دفعة عند البيع') is NOT a later payment
// and is excluded, so the section hides when nothing remains; 'مرتجع'
// reversal rows (negative Payments rows written by returns) ARE later
// events and stay. The filter lives here, at render time, so no other
// reader (totals, statements, reports) changes.
func LaterPayments(payments []*InvoicePayment) []*InvoicePayment {
	var out []*InvoicePayment
	for _, p := range payments {
		if p == nil {
			continue
		}
		if strings.TrimSpace(p.Notes) == AtSalePaymentNote {
			continue
		}
		out = append(out, p)
	}
	return out
}

// FormatDateAr renders a stored date/datetime as "dd/MM/yyyy HH:mm"
// (Python print_invoice.py:138 format_date_ar, FrmPrintInvoice.vb
// :237-246). An unparseable value is returned unchanged; empty stays
// empty. A date-only value renders with 00:00, exactly like Python's
// format_date_ar (use a date-only renderer when no fake midnight is
// wanted).
func FormatDateAr(s string) string {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return raw
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04",
		"2006-01-02",
		"02/01/2006 15:04",
		"02/01/2006",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("02/01/2006 15:04")
		}
	}
	return raw
}

// --- WhatsApp phone normalisation (Python print_invoice.py:507-753) ---

// ndRanges are the contiguous Unicode decimal-digit (category Nd)
// blocks the ASCII fold covers. Go's stdlib has no digit-value table,
// so the fold is an explicit range table: every rune in a listed
// range folds to its ASCII value (range start = '0'). INVARIANT: every
// range is EXACTLY 10 code points, one per digit — the fold computes
// '0' + r - rg[0], so a wider range mis-folds past its first 10
// (R3 SERVER-M1: the five mathematical digit styles are five separate
// 10-digit blocks U+1D7CE–U+1D7D7 / U+1D7D8–U+1D7E1 / U+1D7E2–U+1D7EB /
// U+1D7EC–U+1D7F5 / U+1D7F6–U+1D7FF, never one 50-point range).
// It covers the blocks Python names (Arabic-Indic, Extended
// Arabic-Indic, full-width, Devanagari, Bengali, Thai, mathematical
// bold) plus the other contiguous Nd ranges. A decimal digit outside
// the table is dropped, never folded — the documented residual.
var ndRanges = [][2]rune{
	{'0', '9'},                   // ASCII
	{'\u0660', '\u0669'},         // Arabic-Indic
	{'\u06F0', '\u06F9'},         // Extended Arabic-Indic
	{'\u07C0', '\u07C9'},         // Nko
	{'\u0966', '\u096F'},         // Devanagari
	{'\u09E6', '\u09EF'},         // Bengali
	{'\u0A66', '\u0A6F'},         // Gurmukhi
	{'\u0AE6', '\u0AEF'},         // Gujarati
	{'\u0B66', '\u0B6F'},         // Oriya
	{'\u0BE6', '\u0BEF'},         // Tamil
	{'\u0C66', '\u0C6F'},         // Telugu
	{'\u0CE6', '\u0CEF'},         // Kannada
	{'\u0D66', '\u0D6F'},         // Malayalam
	{'\u0DE6', '\u0DEF'},         // Sinhala Lith
	{'\u0E50', '\u0E59'},         // Thai
	{'\u0ED0', '\u0ED9'},         // Lao
	{'\u0F20', '\u0F29'},         // Tibetan
	{'\u1040', '\u1049'},         // Myanmar
	{'\u1090', '\u1099'},         // Myanmar Shan
	{'\u17E0', '\u17E9'},         // Khmer
	{'\u1810', '\u1819'},         // Mongolian
	{'\u1946', '\u194F'},         // Limbu
	{'\u19D0', '\u19D9'},         // New Tai Lue
	{'\u1A80', '\u1A89'},         // Tai Tham Hora
	{'\u1A90', '\u1A99'},         // Tai Tham Tham
	{'\u1B50', '\u1B59'},         // Balinese
	{'\u1BB0', '\u1BB9'},         // Sundanese
	{'\u1C40', '\u1C49'},         // Lepcha
	{'\u1C50', '\u1C59'},         // Ol Chiki
	{'\uA620', '\uA629'},         // Vai
	{'\uA8D0', '\uA8D9'},         // Saurashtra
	{'\uA900', '\uA909'},         // Kayah Li
	{'\uA9D0', '\uA9D9'},         // Javanese
	{'\uA9F0', '\uA9F9'},         // Myanmar Tai Laing
	{'\uAA50', '\uAA59'},         // Cham
	{'\uAAE0', '\uAAE9'},         // Meetei Mayek
	{'\uABF0', '\uABF9'},         // Meetei Mayek Extensions
	{'\uFF10', '\uFF19'},         // Fullwidth
	{'\U000104A0', '\U000104A9'}, // Osmanya
	{'\U00010D30', '\U00010D39'}, // Hanifi Rohingya
	{'\U00011066', '\U0001106F'}, // Brahmi
	{'\U000110F0', '\U000110F9'}, // Sora Sompeng
	{'\U00011136', '\U0001113F'}, // Chakma
	{'\U000111D0', '\U000111D9'}, // Sharada
	{'\U000112F0', '\U000112F9'}, // Kawi
	{'\U00011450', '\U00011459'}, // Newa
	{'\U000114D0', '\U000114D9'}, // Tirhuta
	{'\U00011650', '\U00011659'}, // Modi
	{'\U000116C0', '\U000116C9'}, // Takri
	{'\U00011730', '\U00011739'}, // Ahom
	{'\U000118E0', '\U000118E9'}, // Dogra
	{'\U00011950', '\U00011959'}, // Dives Akuru
	{'\U00011C50', '\U00011C59'}, // Bhaiksuki
	{'\U00011D50', '\U00011D59'}, // Masaram Gondi
	{'\U00011DA0', '\U00011DA9'}, // Masaram Gondi (second block)
	{'\U00016A60', '\U00016A69'}, // Mro
	{'\U00016AC0', '\U00016AC9'}, // Tangsa
	{'\U00016B50', '\U00016B59'}, // Pahawh Hmong
	{'\U0001D7CE', '\U0001D7D7'}, // Mathematical bold digits
	{'\U0001D7D8', '\U0001D7E1'}, // Mathematical double-struck digits
	{'\U0001D7E2', '\U0001D7EB'}, // Mathematical sans-serif bold digits
	{'\U0001D7EC', '\U0001D7F5'}, // Mathematical sans-serif digits
	{'\U0001D7F6', '\U0001D7FF'}, // Mathematical monospace digits
	{'\U0001E140', '\U0001E149'}, // Nyiakeng Puachue Hmong
	{'\U0001E2F0', '\U0001E2F9'}, // Wancho
	{'\U0001FBF0', '\U0001FBF9'}, // Segmented digits
}

// asciiDigits returns the ASCII digits of s: only decimal-digit
// characters (Unicode category Nd) are kept, each folded to its ASCII
// value (Python print_invoice.py:_ascii_digits). Non-decimals
// (letters, punctuation, '²', plus signs, …) are dropped.
func asciiDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsDigit(r) {
			continue
		}
		for _, rg := range ndRanges {
			if r >= rg[0] && r <= rg[1] {
				b.WriteByte(byte('0' + r - rg[0]))
				break
			}
		}
	}
	return b.String()
}

// plusLikeRunes are the plus-like glyphs that mark a number as
// explicitly international (Python print_invoice.py:_usable_whatsapp_number,
// FIX ROUND 6 K-1 / ROUND 7 N-3). Python checks the Unicode NAME for
// "PLUS" plus the Dingbats cross block U+2719–U+2720; Go's stdlib has
// no name table, so the set is enumerated here — the same glyphs
// Python's docstring lists. A PLUS-named character outside this
// enumeration would not count as marked (documented residual).
var plusLikeRunes = map[rune]bool{
	'+': true, // ASCII plus
	'＋': true, // full-width U+FF0B
	'﹢': true, // small U+FE62
	'⁺': true, // superscript U+207A
	'₊': true, // subscript U+208A
	'﬩': true, // Hebrew alternative plus U+FB29
	'➕': true, // heavy U+2795
	'⊕': true, // circled U+2295
	'⊞': true, // squared U+229E
	'⧺': true, // double U+29FA
	'±': true, // plus-minus U+00B1
	'∔': true, // dot plus U+2214
}

// hasPlusLikeMarker reports whether s carries an international marker:
// a plus-like glyph anywhere, or a Dingbats cross U+2719–U+2720.
func hasPlusLikeMarker(s string) bool {
	for _, r := range s {
		if plusLikeRunes[r] || (r >= '\u2719' && r <= '\u2720') {
			return true
		}
	}
	return false
}

// NormalizeWhatsAppPhone mirrors Python
// print_invoice.py:normalize_whatsapp_phone
// (InvoiceShareModule.NormalizeWhatsappPhone): digits only; an
// 11-digit number starting with 0 becomes 20 + the rest; fewer than
// 10 digits is invalid (returns ”). Non-ASCII decimal digits are
// folded to ASCII first (the share path always folds before calling
// this, so the fold here only makes direct calls behave the same).
func NormalizeWhatsAppPhone(phone string) string {
	digits := asciiDigits(phone)
	if strings.HasPrefix(digits, "0") && len(digits) == 11 {
		digits = "20" + digits[1:]
	}
	if len(digits) < 10 {
		return ""
	}
	return digits
}

// UsableWhatsAppNumber is the share-path-only WhatsApp validation
// (Python print_invoice.py:_usable_whatsapp_number, FIX ROUND 1 B-1
// through ROUND 8 O-1/P-1). It returns the normalized international
// digits, or ” when the number is unusable:
//
//   - non-ASCII decimal digits fold to ASCII before any check;
//   - all-zero is rejected on the folded digits, before normalize's
//     11-digit 0 -> 20 rewrite;
//   - a leading "00" international prefix is stripped first;
//   - a 10-digit number starting with 10/11/12/15 is an Egyptian
//     mobile typed without its leading 0, so "20" is prepended —
//     but ONLY for unmarked input (a plus-like glyph anywhere or a
//     leading "00" contradicts the repair's premise);
//   - any other 10-digit number starting with "1" has no valid
//     E.164 parse and is rejected;
//   - the normalized result must be digits, 10-15 long, must NOT
//     start with "0" and must not be all zeros;
//   - after normalizing, if the number starts with a listed country
//     code (longest match first: 966, 354, 20, 44, 1) and the
//     remainder starts with "0", it is rejected; for NANP ("1")
//     only, a remainder starting with "1" is also rejected, and
//     when the remainder is exactly 10 digits the exchange code's
//     first digit must be 2-9 and neither the area code nor the
//     exchange code may be an N11 service code.
//
// Known residuals, deliberate as in Python: numbers whose country
// code is outside the explicit list (e.g. 99123456789), bare
// 10-digit numbers with no valid country-code parse (e.g.
// 9123456789), and 20100000000 (11 digits, no Egyptian NSN type
// matches) are still accepted; catching them needs a numbering-plan
// table. Real E.164 numbers shorter than 10 digits are refused by
// the 10-digit floor in NormalizeWhatsAppPhone.
func UsableWhatsAppNumber(phone string) string {
	raw := phone
	digits := asciiDigits(raw)
	if digits == "" || strings.Trim(digits, "0") == "" {
		return ""
	}
	marked := hasPlusLikeMarker(raw) || strings.HasPrefix(digits, "00")
	if strings.HasPrefix(digits, "00") {
		digits = digits[2:]
	}
	if len(digits) == 10 && !marked {
		switch digits[:2] {
		case "10", "11", "12", "15":
			digits = "20" + digits
		}
	}
	if len(digits) == 10 && strings.HasPrefix(digits, "1") {
		// No valid E.164 parse (NANP needs 11 digits; no other
		// country code starts with 1 at this length).
		return ""
	}
	normalized := NormalizeWhatsAppPhone(digits)
	if normalized == "" {
		return ""
	}
	if len(normalized) < 10 || len(normalized) > 15 {
		return ""
	}
	if strings.HasPrefix(normalized, "0") || strings.Trim(normalized, "0") == "" {
		return ""
	}
	for _, cc := range []string{"966", "354", "20", "44", "1"} {
		if strings.HasPrefix(normalized, cc) {
			remainder := normalized[len(cc):]
			if remainder[0] == '0' || (cc == "1" && (remainder[0] == '1' ||
				(len(remainder) == 10 && (remainder[3] == '0' || remainder[3] == '1' ||
					remainder[1:3] == "11" || remainder[4:6] == "11")))) {
				return ""
			}
			break
		}
	}
	return normalized
}

// WhatsAppShareURL builds the wa.me link for a normalised phone +
// message text (Python print_invoice.py:whatsapp_share_url). It
// returns ” when the phone is invalid.
func WhatsAppShareURL(phone, text string) string {
	phone = NormalizeWhatsAppPhone(phone)
	if phone == "" {
		return ""
	}
	return "https://wa.me/" + phone + "?text=" + url.QueryEscape(text)
}

// DefaultWhatsAppPhone is the pre-filled default for the
// prompt-first number field (Python
// print_invoice.py:share_invoice_whatsapp, FIX ROUND 5 J-3 / ROUND
// 6 K-3c / ROUND 7 M-1/N-1): the stored phone verbatim whenever it
// has any non-zero digit; empty ONLY when the stored phone has no
// non-zero digit (empty, all zeros, or no digits at all). A stored
// number that fails validation is still pre-filled verbatim —
// validation happens on accept.
func DefaultWhatsAppPhone(stored string) string {
	digits := asciiDigits(stored)
	if digits == "" || strings.Trim(digits, "0") == "" {
		return ""
	}
	return stored
}

// ErrWhatsAppPhoneEmpty is the refusal when the share is attempted
// with no number (M9-2: the number is asked FIRST; nothing is built
// without one).
const ErrWhatsAppPhoneEmpty = "أدخل رقم هاتف العميل أولاً لإرسال الفاتورة واتساب."

// ErrWhatsAppPhoneInvalid is the refusal when the entered number
// fails validation (Python print_invoice.py:share_invoice_whatsapp
// warning, verbatim).
const ErrWhatsAppPhoneInvalid = "رقم الهاتف غير صحيح — أدخل رقم هاتف صحيح لإرسال الفاتورة واتساب."

// trunc22 truncates a product name to 22 chars (Python
// print_invoice.py:THERMAL_NAME_MAX, FrmPrintInvoice.vb details loop).
func trunc22(name string) string {
	r := []rune(name)
	if len(r) > 22 {
		return string(r[:22]) + "…"
	}
	return name
}

// payMethodAr renders a stored payment method in Arabic (same map as
// Python invoice_share_text / receipt rows).
func payMethodAr(method string) string {
	switch method {
	case "Cash":
		return "كاش"
	case "Visa":
		return "فيزا"
	case "Vodafone Cash":
		return "فودافون كاش"
	}
	return method
}

// InvoiceShareText builds the plain-text invoice for WhatsApp (Python
// print_invoice.py:755 invoice_share_text — same figures as the
// receipt). storeName falls back to DefaultStoreName when empty.
// Money renders via money.FormatEGP ("12.50 ج.م"); Python's
// format_money adds a thousands separator ("1,234.56 ج.م") — the
// figures are identical, only the separator differs, matching every
// other Go receipt/print surface.
func InvoiceShareText(storeName string, inv *InvoiceDetail) string {
	if storeName == "" {
		storeName = DefaultStoreName
	}
	number := inv.Summary.Number
	invDate := FormatDateAr(inv.Summary.Date)
	customer := inv.Summary.CustomerName
	if customer == "" {
		customer = "عميل نقدي"
	}
	parts := []string{
		storeName,
		"فاتورة مبيعات",
		fmt.Sprintf("رقم الفاتورة: %d", number),
		fmt.Sprintf("التاريخ: %s", invDate),
		fmt.Sprintf("العميل: %s", customer),
	}
	for _, ln := range inv.Lines {
		if ln == nil {
			continue
		}
		var qtyText string
		if ln.IsWeighted {
			qtyText = fmt.Sprintf("%.3f كجم", float64(ln.Qty)/1000)
		} else {
			qtyText = money.FormatQty(ln.Qty)
		}
		parts = append(parts, fmt.Sprintf("- %s × %s = %s",
			trunc22(ln.ProductName), qtyText, money.FormatEGP(ln.TotalPrice)))
	}
	parts = append(parts,
		fmt.Sprintf("الصافي: %s", money.FormatEGP(inv.Summary.Net)),
		fmt.Sprintf("المدفوع: %s", money.FormatEGP(inv.Summary.Paid)),
		fmt.Sprintf("المتبقي: %s", money.FormatEGP(inv.Summary.Remaining)),
		fmt.Sprintf("طريقة الدفع: %s", payMethodAr(inv.Summary.PaymentMethod)),
		"شكرًا لتعاملكم معنا",
	)
	return strings.Join(parts, "\n")
}

// --- Receipt-image (canvas) data ---

// ReceiptLine is one receipt row for the canvas renderer: display
// strings only, so the JS lays out lines and Go owns all formatting.
type ReceiptLine struct {
	Name  string `json:"name"`
	Qty   string `json:"qty"`
	Price string `json:"price"`
	Total string `json:"total"`
}

// ReceiptOffer is one applied offer on the receipt.
type ReceiptOffer struct {
	Name  string `json:"name"`
	Saved string `json:"saved"`
}

// ReceiptLaterPayment is one later payment on the receipt.
type ReceiptLaterPayment struct {
	Date   string `json:"date"`
	Amount string `json:"amount"`
}

// ReceiptImageData is the 80mm thermal receipt (Python
// print_invoice.py:334 receipt_html, rendered to PNG at width 380 by
// receipt_image :786) as display strings for the client-side canvas
// renderer on sale_print.html. Field order and content mirror the
// thermal layout: store header, invoice number, date, cashier,
// customer (cash customer omitted), lines, totals (gross + discount
// only when discount > 0), offers, net / paid / remaining (only when
// > 0), later-payments record, thank-you footer.
type ReceiptImageData struct {
	Store         string                `json:"store"`
	Number        int64                 `json:"number"`
	Date          string                `json:"date"`
	Cashier       string                `json:"cashier"`
	Customer      string                `json:"customer"`
	Canceled      bool                  `json:"canceled"`
	Lines         []ReceiptLine         `json:"lines"`
	Total         string                `json:"total"`
	Discount      string                `json:"discount"`
	HasDiscount   bool                  `json:"hasDiscount"`
	Offers        []ReceiptOffer        `json:"offers"`
	Net           string                `json:"net"`
	Paid          string                `json:"paid"`
	Remaining     string                `json:"remaining"`
	HasRemaining  bool                  `json:"hasRemaining"`
	LaterPayments []ReceiptLaterPayment `json:"laterPayments"`
}

// unitPriceText ports Python _unit_price_text (print_invoice.py:82-110):
// the stored unit price is the 2-decimal AVERAGE of a merged line, which
// does not always multiply back to the stored total (2 x 10.01 = 20.02
// next to a 20.01 total) — show the 3-decimal average ((total+disc)/qty)
// exactly when the stored numbers do not multiply out, marked ≈ when the
// DISPLAYED value still does not multiply back (a terminating average
// stays unmarked, e.g. 10.005 for 2 x 10.01 over 20.01). The line total
// stays the exact stored value either way. R3 MONEY-L1: the canvas
// receipt used to print the plain stored 2-decimal price with no
// marker. The 3-decimal display omits Python's thousands separator,
// like every other Go receipt surface (FormatEGP has none by design);
// the ≈ rule itself is exact. A non-positive gross or an overflowing
// product falls back to the stored price marked ≈ (unverifiable).
func unitPriceText(price money.Cents, qty money.Qty, disc, total money.Cents) string {
	if qty <= 0 {
		return money.FormatEGP(price)
	}
	prod, err := money.MulQty(price, qty)
	if err != nil {
		return "≈" + money.FormatEGP(price)
	}
	gross, err := money.AddChecked(total, disc)
	if err != nil || gross < 0 {
		return "≈" + money.FormatEGP(price)
	}
	if prod == gross {
		return money.FormatEGP(price)
	}
	// Average in milli-EGP: gross(cents)/100 EGP over qty/1000 units,
	// x1000 = gross*10000/qty. Python formats the Decimal average with
	// ROUND_HALF_EVEN, so the rounding below is ties-to-even, not
	// MulDivRound's half-away-from-zero.
	num := new(big.Int).Mul(big.NewInt(int64(gross)), big.NewInt(10000))
	avg, rem := new(big.Int).QuoRem(num, big.NewInt(int64(qty)), new(big.Int))
	twiceRem := new(big.Int).Mul(rem, big.NewInt(2))
	switch twiceRem.Cmp(big.NewInt(int64(qty))) {
	case 1:
		avg.Add(avg, big.NewInt(1))
	case 0:
		if avg.Bit(0) == 1 {
			avg.Add(avg, big.NewInt(1))
		}
	}
	if !avg.IsInt64() {
		return "≈" + money.FormatEGP(price)
	}
	avgMilli := avg.Int64()
	displayed := fmt.Sprintf("%d.%03d ج.م", avgMilli/1000, avgMilli%1000)
	// ≈ exactly when the DISPLAYED value does not multiply back:
	// displayed(milli-EGP) * qty(milliunits) == gross(cents) * 10000.
	lhs := new(big.Int).Mul(big.NewInt(avgMilli), big.NewInt(int64(qty)))
	rhs := new(big.Int).Mul(big.NewInt(int64(gross)), big.NewInt(10000))
	if lhs.Cmp(rhs) != 0 {
		return "≈" + displayed
	}
	return displayed
}

// ReceiptImageDataFor builds the canvas data for an invoice. storeName
// falls back to DefaultStoreName when empty.
func ReceiptImageDataFor(storeName string, inv *InvoiceDetail) ReceiptImageData {
	if storeName == "" {
		storeName = DefaultStoreName
	}
	d := ReceiptImageData{
		Store:         storeName,
		Number:        inv.Summary.Number,
		Date:          FormatDateAr(inv.Summary.Date),
		Cashier:       inv.Summary.UserName,
		Customer:      inv.Summary.CustomerName,
		Canceled:      inv.Summary.IsCanceled,
		Lines:         []ReceiptLine{},
		Offers:        []ReceiptOffer{},
		LaterPayments: []ReceiptLaterPayment{},
		Total:         money.FormatEGP(inv.Summary.Total),
		Discount:      money.FormatEGP(inv.Summary.Discount),
		HasDiscount:   inv.Summary.Discount > 0,
		Net:           money.FormatEGP(inv.Summary.Net),
		Paid:          money.FormatEGP(inv.Summary.Paid),
		Remaining:     money.FormatEGP(inv.Summary.Remaining),
		HasRemaining:  inv.Summary.Remaining > 0,
	}
	for _, ln := range inv.Lines {
		if ln == nil {
			continue
		}
		var qtyText string
		if ln.IsWeighted {
			qtyText = fmt.Sprintf("%.3f كجم", float64(ln.Qty)/1000)
		} else {
			qtyText = money.FormatQty(ln.Qty)
		}
		d.Lines = append(d.Lines, ReceiptLine{
			Name:  trunc22(ln.ProductName),
			Qty:   qtyText,
			Price: unitPriceText(ln.UnitPrice, ln.Qty, ln.ItemDiscount, ln.TotalPrice),
			Total: money.FormatEGP(ln.TotalPrice),
		})
	}
	for _, o := range inv.Offers {
		d.Offers = append(d.Offers, ReceiptOffer{Name: o.Name, Saved: money.FormatEGP(o.Saved)})
	}
	for _, p := range LaterPayments(inv.Payments) {
		if p == nil {
			continue
		}
		d.LaterPayments = append(d.LaterPayments, ReceiptLaterPayment{
			Date:   FormatDateAr(p.Date),
			Amount: money.FormatEGP(p.Amount),
		})
	}
	return d
}
