// Package store — Egyptian mobile-phone normalisation (Lane B,
// storefront rebuild D4).
//
// The reference checkout accepts an Egyptian mobile number in any of
// these shapes and stores the canonical 11-digit form:
//   - 01012345678 (already canonical)
//   - +201012345678 / 00201012345678 / 201012345678 (+20 / 0020 prefix)
// Spaces and dashes inside the number are ignored. Anything else is
// refused with the reference's error wording.
package store

import (
	"errors"
	"regexp"
	"strings"
)

// egyptianPhoneRe is the reference validation: exactly 11 digits,
// starting 010 / 011 / 012 / 015 (R1 §6).
var egyptianPhoneRe = regexp.MustCompile(`^01[0125][0-9]{8}$`)

// ErrEgyptianPhone is the reference's phone error, verbatim.
const ErrEgyptianPhone = "رقم الهاتف غير صحيح — يجب أن يتكون من 11 رقماً ويبدأ بـ 010 أو 011 أو 012 أو 015"

// NormalizeEgyptianPhone normalises s to the canonical 11-digit form
// or returns an error carrying ErrEgyptianPhone.
func NormalizeEgyptianPhone(s string) (string, error) {
	t := strings.TrimSpace(s)
	t = strings.ReplaceAll(t, " ", "")
	t = strings.ReplaceAll(t, "-", "")
	t = strings.TrimPrefix(t, "+")
	if strings.HasPrefix(t, "0020") {
		t = "0" + t[4:]
	} else if strings.HasPrefix(t, "20") && len(t) == 12 {
		t = "0" + t[2:]
	}
	if !egyptianPhoneRe.MatchString(t) {
		return "", errors.New(ErrEgyptianPhone)
	}
	return t, nil
}
