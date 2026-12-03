// Package web — FX3-S internal pin (review round 3).
//
// R3C-L2: parseStoreFAQ must trim Q/A exactly like store.GetFAQ —
// the two parsers of the same store_faq setting must agree.
package web

import "testing"

func TestFX3S_ParseStoreFAQTrims(t *testing.T) {
	items := parseStoreFAQ(`[
		{"q":"  سؤال؟  ","a":"  إجابة.  "},
		{"q":"   ","a":"لها سؤال فارغ"},
		{"q":"سؤال بلا إجابة","a":"   "},
		{"q":"سؤال ثانٍ","a":"إجابة ثانية"}
	]`)
	if len(items) != 2 {
		t.Fatalf("parseStoreFAQ returned %d items, want 2 (whitespace-only Q/A dropped)", len(items))
	}
	if items[0].Q != "سؤال؟" || items[0].A != "إجابة." {
		t.Fatalf("item 0 = %+v, want trimmed Q/A", items[0])
	}
	if items[1].Q != "سؤال ثانٍ" || items[1].A != "إجابة ثانية" {
		t.Fatalf("item 1 = %+v, want trimmed Q/A", items[1])
	}
}
