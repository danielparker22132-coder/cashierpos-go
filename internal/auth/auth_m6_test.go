// Package auth_test — M6-1 phone normalisation pins (Python
// app/auth.py:338 normalize_phone).
package auth_test

import (
	"testing"

	"cashierpos-go/internal/auth"
)

func TestM6NormalizePhone(t *testing.T) {
	cases := []struct{ in, want string }{
		{"01012345678", "01012345678"},
		{"+201012345678", "01012345678"},
		{"00201012345678", "01012345678"},
		{"201012345678", "01012345678"},
		{"0101 234 5678", "01012345678"},
		{"010-1234-5678", "01012345678"},
		{"(010) 1234-5678", "01012345678"},
		{"  01012345678  ", "01012345678"},
		// Bare 10-digit 1xxxxxxxxx gains its leading 0 (Python).
		{"1012345678", "01012345678"},
		{"+201012345678", "01012345678"},
		// Arabic-Indic digits translate first (Python _ARABIC_DIGITS).
		{"٠١٠١٢٣٤٥٦٧٨", "01012345678"},
		{"+٢٠١٠١٢٣٤٥٦٧٨", "01012345678"},
		{"01123456789", "01123456789"},
		{"01234567890", "01234567890"},
		{"01512345678", "01512345678"},
	}
	for _, c := range cases {
		got, err := auth.NormalizePhone(c.in)
		if err != nil || got != c.want {
			t.Fatalf("NormalizePhone(%q) = %q, %v, want %q", c.in, got, err, c.want)
		}
	}
	bad := []string{"", "0101234567", "010123456789", "01912345678", "01312345678",
		"0101234567a", "+2011123456789", "12345", "20101234567", "001012345678"}
	for _, in := range bad {
		if got, err := auth.NormalizePhone(in); err == nil {
			t.Fatalf("NormalizePhone(%q) = %q, want error", in, got)
		} else if err != auth.ErrInvalidPhone {
			t.Fatalf("NormalizePhone(%q) err = %v, want ErrInvalidPhone", in, err)
		}
	}
}

func TestM6AuthenticateByPhoneValidation(t *testing.T) {
	if _, err := auth.AuthenticateByPhone(nil, "", "x"); err == nil || err.Error() != "برجاء إدخال رقم الهاتف" {
		t.Fatalf("empty phone err = %v", err)
	}
	if _, err := auth.AuthenticateByPhone(nil, "01012345678", ""); err == nil || err.Error() != "برجاء إدخال كلمة المرور" {
		t.Fatalf("empty password err = %v", err)
	}
	if _, err := auth.AuthenticateByPhone(nil, "01912345678", "x"); err != auth.ErrInvalidPhone {
		t.Fatalf("malformed phone err = %v, want ErrInvalidPhone", err)
	}
}
