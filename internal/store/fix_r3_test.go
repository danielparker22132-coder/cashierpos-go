// Package store — R3 fix-round pins (wave-3 re-review round 3).
//
// Each test here fails if its fix is reverted (mutation-checked by the
// lane — see review-m3/fix-r3/REPORT.md). The fixes live in whatsapp.go
// (SERVER-M1 digit fold, MONEY-L1 unit-price text), domain_reports.go
// (SERVER-M2 canceled-invoice CSV), domain_shifts.go (MONEY-L2
// close-day JSON formats) and domain_notifications.go (SERVER-L1
// offer product order).
package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// R3 SERVER-M1: the five mathematical digit styles must all fold to
// ASCII digits (Python folds every Nd via unicodedata.digit). The old
// code lumped U+1D7CE–U+1D7FF into one range, so only the bold style
// folded right — double-struck 0 became ':' and mono digits became
// punctuation. Mutation: re-merge the five ranges into one and this
// test fails on styles 2–5.
func TestR3_MathDigitFold(t *testing.T) {
	styles := []struct {
		name string
		in   string
	}{
		{"bold", "\U0001D7CE\U0001D7CF\U0001D7D0\U0001D7D1\U0001D7D2\U0001D7D3\U0001D7D4\U0001D7D5\U0001D7D6\U0001D7D7"},
		{"double-struck", "\U0001D7D8\U0001D7D9\U0001D7DA\U0001D7DB\U0001D7DC\U0001D7DD\U0001D7DE\U0001D7DF\U0001D7E0\U0001D7E1"},
		{"sans bold", "\U0001D7E2\U0001D7E3\U0001D7E4\U0001D7E5\U0001D7E6\U0001D7E7\U0001D7E8\U0001D7E9\U0001D7EA\U0001D7EB"},
		{"sans", "\U0001D7EC\U0001D7ED\U0001D7EE\U0001D7EF\U0001D7F0\U0001D7F1\U0001D7F2\U0001D7F3\U0001D7F4\U0001D7F5"},
		{"mono", "\U0001D7F6\U0001D7F7\U0001D7F8\U0001D7F9\U0001D7FA\U0001D7FB\U0001D7FC\U0001D7FD\U0001D7FE\U0001D7FF"},
	}
	for _, st := range styles {
		if got := asciiDigits(st.in); got != "0123456789" {
			t.Errorf("asciiDigits(%s) = %q, want 0123456789", st.name, got)
		}
	}
	// A full Egyptian number in double-struck digits normalises like
	// its ASCII twin (11 digits, leading 0 -> country code 20).
	if got := NormalizeWhatsAppPhone("\U0001D7D8\U0001D7D9\U0001D7D9\U0001D7DA\U0001D7DB\U0001D7DC\U0001D7DD\U0001D7DE\U0001D7DF\U0001D7E0\U0001D7E1"); got != "201123456789" {
		t.Errorf("NormalizeWhatsAppPhone(double-struck 01123456789) = %q, want 201123456789", got)
	}
	// ... and builds a clean wa.me link (the old fold produced
	// https://wa.me/:;;<=>?@ABC?text=...).
	if u := WhatsAppShareURL("\U0001D7D8\U0001D7D9\U0001D7D9\U0001D7DA\U0001D7DB\U0001D7DC\U0001D7DD\U0001D7DE\U0001D7DF\U0001D7E0\U0001D7E1", "x"); !strings.HasPrefix(u, "https://wa.me/201123456789?text=") {
		t.Errorf("WhatsAppShareURL(double-struck) = %q, want wa.me/201123456789 prefix", u)
	}
	// All-zero in a mathematical style is all-zero, not a number.
	if got := DefaultWhatsAppPhone("\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8\U0001D7D8"); got != "" {
		t.Errorf("DefaultWhatsAppPhone(all-zero double-struck) = %q, want empty", got)
	}
}

// R3 SERVER-M2: a customer with ONLY a canceled invoice exports a
// header-only CSV (Python filters i.IsCanceled=0, customers.py:1625) —
// while the on-screen report KEEPS the canceled row with its ملغاة
// marker (the shared CustomerReportFor is not filtered). Mutation:
// drop the `if inv.Canceled { continue }` in ExportCustomerReportCSV
// and the CSV gains the canceled row.
func TestR3_CustomerCSVSkipsCanceled(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	if _, err := s.DB.Exec(`INSERT INTO Customers(CustomerID,CustomerName,Phone,Balance,CreditLimit,IsActive)
		VALUES(5,'عميل ملغى فقط','01000000000',0,0,1)`); err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	if _, err := s.DB.Exec(`INSERT INTO Invoices(InvoiceNumber,CustomerID,SaleType,TotalAmount,Discount,NetAmount,PaidAmount,RemainingAmount,PaymentMethod,UserName,InvoiceDate,IsCanceled)
		VALUES(9,5,'retail',3000,0,3000,3000,0,'Cash','admin','2026-11-25 12:00:00',1)`); err != nil {
		t.Fatalf("seed canceled invoice: %v", err)
	}
	from, to := "2026-11-25", "2026-11-25"
	// The screen still shows the canceled row (with its marker).
	rep, err := s.CustomerReportFor(ctx, admin, 5, from, to)
	if err != nil {
		t.Fatalf("CustomerReportFor: %v", err)
	}
	if len(rep.Invoices) != 1 || !rep.Invoices[0].Canceled || rep.InvoiceCount != 0 {
		t.Fatalf("on-screen report = %+v, want the 1 canceled row listed, count 0", rep)
	}
	// The export drops it: header only.
	b, _, err := s.ExportCustomerReportCSV(ctx, admin, 5, from, to)
	if err != nil {
		t.Fatalf("ExportCustomerReportCSV: %v", err)
	}
	lines := strings.Split(strings.TrimRight(strings.TrimPrefix(string(b), "\ufeff"), "\n"), "\n")
	if len(lines) != 1 || lines[0] != "رقم الفاتورة,التاريخ,الصافي,المدفوع,المتبقي" {
		t.Fatalf("canceled-only CSV = %d lines %q, want header only", len(lines), string(b))
	}
}

// R3 MONEY-L1: _unit_price_text port — the 3-decimal average with ≈
// exactly when the displayed value does not multiply back (Python
// print_invoice.py:82-110). Mutation: revert ReceiptImageDataFor to
// money.FormatEGP(ln.UnitPrice) and the merged-line cases fail.
func TestR3_UnitPriceText(t *testing.T) {
	cases := []struct {
		price, disc, total money.Cents
		qtyMilli              int64 // money.Qty (milliunits)
		want                  string
	}{
		// Exact: 2 x 10.01 = 20.02 multiplies back — plain 2-dec price.
		{1001, 0, 2002, 2000, "10.01 ج.م"},
		// Merged mixed price: 2 x 10.01 against a 20.01 total — the
		// 3-decimal average 10.005 terminates (x2 = 20.01), unmarked.
		{1001, 0, 2001, 2000, "10.005 ج.م"},
		// Non-terminating: 3 x 3.33 against 10.00 — 3.333 x 3 = 9.999.
		{333, 0, 1000, 3000, "≈3.333 ج.م"},
		// Item discount, exact: 2 x 10.00 - 1.00 = 19.00.
		{1000, 100, 1900, 2000, "10.00 ج.م"},
		// Item discount, terminating average: (19.01+1.00)/2 = 10.005.
		{1001, 100, 1901, 2000, "10.005 ج.م"},
		// Discount, non-terminating: (9.50+0.50)/3 = 3.333.
		{333, 50, 950, 3000, "≈3.333 ج.م"},
		// Ties-to-even (R4 MONEY-L1): the average hits an exact .5 tie in
		// the third decimal, so Python's HALF_EVEN decides — 0.0025 -> 0.002
		// (even, stays), 0.0075 -> 0.008 (odd, rounds up), 0.0125 -> 0.012,
		// 0.0175 -> 0.018. Verified against Python format(Decimal, ".3f").
		// Mutation: always round the tie up (half-up) and the even cases fail.
		{1, 0, 1, 4000, "≈0.002 ج.م"},
		{1, 0, 3, 4000, "≈0.008 ج.م"},
		{3, 0, 5, 4000, "≈0.012 ج.م"},
		{5, 0, 7, 4000, "≈0.018 ج.م"},
		// Zero qty: no average possible — stored price.
		{1500, 0, 0, 0, "15.00 ج.م"},
	}
	for _, c := range cases {
		got := unitPriceText(c.price, money.Qty(c.qtyMilli), c.disc, c.total)
		if got != c.want {
			t.Errorf("unitPriceText(price=%d qty=%d disc=%d total=%d) = %q, want %q",
				c.price, c.qtyMilli, c.disc, c.total, got, c.want)
		}
	}
	// The canvas receipt data carries the ≈ price while the line total
	// stays the exact stored value.
	inv := &InvoiceDetail{
		Summary: InvoiceSummary{Number: 7, Date: "2026-12-01 10:00:00"},
		Lines: []*InvoiceLine{
			{ProductName: "سكر", Qty: 2000, UnitPrice: money.Cents(1001), TotalPrice: money.Cents(2001)},
		},
	}
	d := ReceiptImageDataFor("Elprof Store", inv)
	if len(d.Lines) != 1 || d.Lines[0].Price != "10.005 ج.م" || d.Lines[0].Total != "20.01 ج.م" {
		t.Fatalf("receipt merged line = %+v, want price 10.005 ج.م total 20.01 ج.م", d.Lines)
	}
}

// R3 MONEY-L2: the close-day record is written as Python 2dp strings
// and read back from BOTH formats (old Go int-cents records + Python
// 2dp strings). Mutation: drop the custom MarshalJSON and the stored
// record goes back to {"actual":14000,...}; drop the UnmarshalJSON
// and the Python-format fixture reads as nil.
func TestR3_DailyCloseJSONFormats(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "r3admin", "admin")
	shiftID := testOpenShift(t, s, admin, 10000)
	pid := testProductB2(t, s, "سكر", 1000, 2000, 10000)
	_ = testSaleInvoice(t, s, admin, shiftID, 1, pid, 2000, 2000, 1000, 4000, 0, "Cash", 1)
	day := Today()

	// Writer emits Python-compatible 2dp strings, and reads back.
	if _, err := s.RecordDailyClose(ctx, admin, day, 14000); err != nil {
		t.Fatalf("RecordDailyClose: %v", err)
	}
	raw := s.GetSetting("last_daily_close")
	for _, want := range []string{`"actual":"140.00"`, `"expected":"140.00"`, `"difference":"0.00"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("stored close = %s, want it to contain %s (Python 2dp strings, not int cents)", raw, want)
		}
	}
	got, err := s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 14000 || got.Expected != 14000 || got.Difference != 0 {
		t.Fatalf("round-trip read-back = %+v err %v, want 14000/14000/0", got, err)
	}

	// Reader accepts a Python-written record (2dp strings, negative diff).
	r3SetClose(t, s, `{"date":"`+day+`","actual":"145.00","expected":"100.00","difference":"45.00","status":"زيادة","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 14500 || got.Expected != 10000 || got.Difference != 4500 || got.Status != "زيادة" {
		t.Fatalf("Python-format read-back = %+v err %v, want 14500/10000/4500 زيادة", got, err)
	}
	r3SetClose(t, s, `{"date":"`+day+`","actual":"0.00","expected":"100.00","difference":"-100.00","status":"عجز","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Difference != -10000 || got.Status != "عجز" {
		t.Fatalf("Python negative-diff read-back = %+v err %v, want diff -10000 عجز", got, err)
	}
	// R4 MONEY-L2: Python's writer does not quantize, so a typed "145.500"
	// is stored verbatim — it is exactly representable in cents and must
	// read back as 14550, not vanish. Same for a negative 3dp difference.
	r3SetClose(t, s, `{"date":"`+day+`","actual":"145.500","expected":"100.00","difference":"45.500","status":"زيادة","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 14550 || got.Expected != 10000 || got.Difference != 4550 || got.Status != "زيادة" {
		t.Fatalf("Python 3dp read-back = %+v err %v, want 14550/10000/4550 زيادة", got, err)
	}
	r3SetClose(t, s, `{"date":"`+day+`","actual":"100.500","expected":"150.00","difference":"-49.500","status":"عجز","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 10050 || got.Expected != 15000 || got.Difference != -4950 || got.Status != "عجز" {
		t.Fatalf("Python negative 3dp read-back = %+v err %v, want 10050/15000/-4950 عجز", got, err)
	}
	// R4 MONEY-L3: a huge Python-written amount reads back exactly —
	// 1234567890123456.78 EGP is 123456789012345678 cents, not the
	// float64-rounded 123456789012345680 the old ParseMoney path gave.
	// Mutation: route the string branch back through ParseMoney and this fails.
	r3SetClose(t, s, `{"date":"`+day+`","actual":"1234567890123456.78","expected":"1234567890123456.78","difference":"0.00","status":"متوازن","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 123456789012345678 || got.Expected != 123456789012345678 || got.Difference != 0 {
		t.Fatalf("huge-amount read-back = %+v err %v, want 123456789012345678/123456789012345678/0", got, err)
	}
	// A 3dp string that is NOT exactly representable in cents still reads
	// as no close, like malformed money — the boundary of the L2 fix.
	r3SetClose(t, s, `{"date":"`+day+`","actual":"145.555","expected":"100.00","difference":"45.55","status":"زيادة","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got != nil {
		t.Fatalf("non-representable 3dp read-back = %+v err %v, want nil", got, err)
	}
	// R5 MONEY-L1: Python's writer can emit scientific notation
	// (str(Decimal("1e2")) == "1E+2", common.py:180 + close.py:592), so
	// the reader must expand it exactly — no float anywhere.
	// Mutation: drop the expandCloseExponent call in parseCloseCents
	// and the "1E+2" pin fails (record reads as absent).
	for _, tc := range []struct {
		actual string
		want   money.Cents // -1 means the record must read as absent
	}{
		{"1E+2", 10000},
		{"1e2", 10000},
		{"1.5E+2", 15000},
		{"1E-2", 1},
		{"1.005E+2", 10050},
		// R6 MONEY-L1: negative scientific closes read back signed — the
		// sign strip (domain_shifts.go:2416-2418) runs BEFORE the helper
		// call (:2420), so "-1E+2" expands as "1E+2" and negates to
		// -10000. Mutation: reorder the strip after the helper call and
		// this pin fails (record reads as absent).
		{"-1E+2", -10000},
		// R6 MONEY-L1: exponent-form >2dp is refused — "1E-3" expands to
		// "0.001", still refused by ParseMoneyExact's 2dp rule, so the
		// record reads as absent. Mutation: truncate the expansion to
		// 2dp ("0.001" -> "0.00") and this pin fails (record reads back
		// as 0). Dropping the expansion alone does NOT fail it — the
		// unexpanded "1E-3" is refused by the digit check too — so this
		// pin guards the refusal of the expanded value, not the
		// expansion itself.
		{"1E-3", -1},
		{"1E+25", -1}, // overflow: refused, never wraps or zeroes
		{"1E", -1},
		{"E2", -1},
	} {
		r3SetClose(t, s, `{"date":"`+day+`","actual":"`+tc.actual+`","expected":"100.00","difference":"0.00","status":"متوازن","username":"boss"}`)
		got, err = s.LastDailyClose(ctx, admin, day)
		// -1 is the absent sentinel (a real negative want, e.g. -10000
		// for "-1E+2", must NOT be treated as absent — R6 MONEY-L1).
		if tc.want == -1 {
			if err != nil || got != nil {
				t.Fatalf("scientific %q read-back = %+v err %v, want nil (refused)", tc.actual, got, err)
			}
			continue
		}
		if err != nil || got == nil || got.Actual != tc.want {
			t.Fatalf("scientific %q read-back = %+v err %v, want actual %d", tc.actual, got, err, tc.want)
		}
	}
	// Reader still accepts the old Go int-cents format.
	r3SetClose(t, s, `{"date":"`+day+`","actual":13500,"expected":10000,"difference":3500,"status":"زيادة","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got == nil || got.Actual != 13500 || got.Expected != 10000 || got.Difference != 3500 {
		t.Fatalf("old int-cents read-back = %+v err %v, want 13500/10000/3500", got, err)
	}
	// A malformed money string reads as no close (never an error).
	r3SetClose(t, s, `{"date":"`+day+`","actual":"abc","expected":"100.00","difference":"0.00","status":"متوازن","username":"boss"}`)
	got, err = s.LastDailyClose(ctx, admin, day)
	if err != nil || got != nil {
		t.Fatalf("bad-money read-back = %+v err %v, want nil", got, err)
	}
}

func r3SetClose(t *testing.T, s *Store, raw string) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO AppSettings(Key,Value) VALUES('last_daily_close',?)
		ON CONFLICT(Key) DO UPDATE SET Value=excluded.Value`, raw); err != nil {
		t.Fatalf("seed last_daily_close: %v", err)
	}
}

// R3 SERVER-L1: NotifyOffer renders product names in sorted(product_ids)
// order (Python notifications.py:753), not insertion order. The three
// targets are inserted z-a by id (3,1,2) and the body must read the
// id-sorted names سكر, أرز, زيت. Mutation: drop the sort in NotifyOffer
// and the body reads زيت, سكر, أرز.
func TestR3_NotifyOfferSortsProducts(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	pid, _, cart, _ := m10Targets(t, s) // pid 1 = سكر, cart1 holds it
	var pid2, pid3 int64
	for _, name := range []string{"أرز", "زيت"} {
		res, err := s.DB.Exec(`INSERT INTO Products(ProductName,RetailPrice,Quantity,MinQuantity,IsActive)
			VALUES(?,5000,100,5,1)`, name)
		if err != nil {
			t.Fatalf("seed product %s: %v", name, err)
		}
		id, _ := res.LastInsertId()
		if name == "أرز" {
			pid2 = id
		} else {
			pid3 = id
		}
	}
	// Inserted in scrambled order: 3, 1, 2.
	for _, id := range []int64{pid3, pid, pid2} {
		if _, err := s.DB.Exec(`INSERT INTO OfferTargets(OfferID,TargetType,TargetID) VALUES(9,'product',?)`, id); err != nil {
			t.Fatalf("seed offer target %d: %v", id, err)
		}
	}
	if sent, err := s.NotifyOffer(ctx, admin, 9, "عرض الفرز"); err != nil || sent < 1 {
		t.Fatalf("NotifyOffer: sent=%d err=%v, want >= 1", sent, err)
	}
	inbox, err := s.ListInbox(ctx, cart, 50)
	if err != nil {
		t.Fatalf("ListInbox: %v", err)
	}
	for _, n := range inbox {
		if strings.Contains(n.Body, "سكر, أرز, زيت") {
			return
		}
	}
	bodies := make([]string, 0, len(inbox))
	for _, n := range inbox {
		bodies = append(bodies, n.Body)
	}
	t.Fatalf("no offer body with sorted names سكر, أرز, زيت; inbox bodies = %q", bodies)
}
