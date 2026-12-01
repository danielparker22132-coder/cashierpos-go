// Package auth — M6: Egyptian mobile-phone normalisation, mirroring
// Python app/auth.py:338 normalize_phone verbatim in semantics:
//
//   - Arabic-Indic digits are translated first; every non-digit is stripped.
//   - A leading international prefix (+20 / 0020 / 20) is restored to 0.
//   - A bare 10-digit 1xxxxxxxxx gains its leading 0.
//   - The result must be 11 digits starting 010/011/012/015, else ValueError.
//
// Python's error text is "رقم الهاتف غير صحيح"; Go callers that already pin
// a longer wording (store.NormalizeEgyptianPhone, storefront Lane B test)
// keep their own wording and only reuse the normalisation here.
package auth

import (
	"errors"
	"strings"
)

// ErrInvalidPhone is Python normalize_phone's ValueError, verbatim.
var ErrInvalidPhone = errors.New("رقم الهاتف غير صحيح")

// NormalizePhone normalises an Egyptian mobile number to 01xxxxxxxxx.
func NormalizePhone(phone string) (string, error) {
	s := strings.TrimSpace(phone)
	// Arabic-Indic digits → ASCII (Python _ARABIC_DIGITS translation).
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '٠' && r <= '٩':
			b.WriteRune('0' + r - '٠')
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		}
		// Every other character (spaces, dashes, '+', parentheses, …)
		// is stripped, exactly like Python's digit filter.
	}
	digits := b.String()
	if strings.HasPrefix(digits, "0020") {
		digits = "0" + digits[4:]
	} else if strings.HasPrefix(digits, "20") && len(digits) == 12 {
		digits = "0" + digits[2:]
	} else if len(digits) == 10 && strings.HasPrefix(digits, "1") {
		digits = "0" + digits
	}
	if len(digits) != 11 || digits[:3] != "010" && digits[:3] != "011" && digits[:3] != "012" && digits[:3] != "015" {
		return "", ErrInvalidPhone
	}
	return digits, nil
}
