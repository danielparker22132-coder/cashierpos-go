// Package store — M6: store.NormalizeEgyptianPhone gains the two Python
// normalisation cases the Lane B version lacked (Arabic-Indic digits and
// the bare 10-digit 1xxxxxxxxx form), keeping the Lane B error wording
// ("11 رقماً") pinned by the existing storefront test.
package store

import (
	"strings"
	"testing"
)

func TestM6PhoneNormalizationExtras(t *testing.T) {
	cases := []struct{ in, want string }{
		{"٠١٠١٢٣٤٥٦٧٨", "01012345678"},
		{"1012345678", "01012345678"},
		{"+201012345678", "01012345678"},
		{"(010) 1234-5678", "01012345678"},
	}
	for _, c := range cases {
		got, err := NormalizeEgyptianPhone(c.in)
		if err != nil || got != c.want {
			t.Fatalf("NormalizeEgyptianPhone(%q) = %q, %v, want %q", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"01912345678", "0101234567a", "12345"} {
		if _, err := NormalizeEgyptianPhone(in); err == nil {
			t.Fatalf("NormalizeEgyptianPhone(%q) should fail", in)
		} else if !strings.Contains(err.Error(), "11 رقماً") {
			t.Fatalf("NormalizeEgyptianPhone(%q) err = %v, want the 11-digit wording", in, err)
		}
	}
}
