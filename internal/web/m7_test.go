// Lane M7 — Python→Go parity, Wave 2 (internal web tests: tooltips,
// signedQty). Template source is read from the embedded FS, the same
// bytes the server renders.
package web

import (
	"regexp"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// TestM7_PurchaseFormTooltips (M7-1, Python ui/vendors.py:188-325):
// EVERY input/select/button on the purchase form carries a title=
// tooltip translated from Python's 19 setToolTip calls. Python controls
// with no Go equivalent (expiry checkbox, add/remove-item buttons,
// lines table interactions) are documented in REPORT.md, not faked.
//
// Count note (FX-E merge): the source holds 49 controls, not 42 —
// the purchase form renders its lines via {{range .Data.Lines}} with
// a 5-blank-row {{else}}, so the row template exists twice in source
// (1 range row + 5 else rows = 6 row instances). A rendered page
// still shows exactly 42 controls (5 rows); every one of the 49
// source tags must still carry its title.
func TestM7_PurchaseFormTooltips(t *testing.T) {
	src, err := templatesFS.ReadFile("templates/vendors/vendors_purchase_form.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(src)
	if got := strings.Count(html, "title="); got != 49 {
		t.Fatalf("purchase form title= count = %d, want 49", got)
	}
	if strings.Contains(html, `title=""`) {
		t.Fatal("purchase form has an empty title=\"\"")
	}
	tagRe := regexp.MustCompile(`(?s)<(input|select|button)\b[^>]*>`)
	tags := tagRe.FindAllString(html, -1)
	if len(tags) != 49 {
		t.Fatalf("purchase form controls = %d, want 49 (40 input + 8 select + 1 button)", len(tags))
	}
	for _, tag := range tags {
		if !strings.Contains(tag, "title=") {
			t.Fatalf("control without title=: %.80s", tag)
		}
	}
	// Spot-check the faithful translations (Python vendors.py).
	for _, want := range []string{
		"اختر المورد الذي جاءت منه البضاعة.",
		"تاريخ فاتورة الشراء.",
		"تاريخ استحقاق المبلغ — الموعد النهائي لسداد الفاتورة.",
		"اختر الصنف الذي تشتريه.",
		"كمية هذا الصنف التي تشتريها.",
		"سعر شراء الوحدة لهذا الصنف.",
		"رقم تشغيلة الدفعة — اختياري، لتتبع البضاعة.",
		"مدة الصلاحية — اختيارها يحسب تاريخ الانتهاء من تاريخ «من» أو من اليوم.",
		"المبلغ المدفوع الآن من هذه الفاتورة.",
		"طريقة دفع المبلغ المدفوع.",
		"ملاحظات اختيارية على الفاتورة.",
		"يحفظ فاتورة الشراء ويزيد المخزون.",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("purchase form missing tooltip %q", want)
		}
	}
}

// TestM7_SignedQty (M7-3, Python stocktake.py:533-536): "+5" surplus,
// "-5" shortage, plain "0".
func TestM7_SignedQty(t *testing.T) {
	cases := []struct {
		q    money.Qty
		want string
	}{
		{5000, "+5"},
		{-5000, "-5"},
		{0, "0"},
		{1500, "+1.5"},
		{-2500, "-2.5"},
	}
	for _, c := range cases {
		if got := string(signedQty(c.q)); got != c.want {
			t.Fatalf("signedQty(%d) = %q, want %q", int64(c.q), got, c.want)
		}
	}
}
