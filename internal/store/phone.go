// Package store — Egyptian mobile-phone normalisation (Lane B,
// storefront rebuild D4).
//
// The canonical normalisation lives in internal/auth (NormalizePhone,
// mirroring Python app/auth.py:338 normalize_phone exactly, including
// Arabic-Indic digits and the bare 10-digit 1xxxxxxxxx form added by
// M6). This wrapper keeps the Lane B error wording — the storefront
// test pins the "11 رقماً" text — so only the error is translated here.
package store

import (
	"errors"

	"cashierpos-go/internal/auth"
)

// ErrEgyptianPhone is the reference's phone error, verbatim.
const ErrEgyptianPhone = "رقم الهاتف غير صحيح — يجب أن يتكون من 11 رقماً ويبدأ بـ 010 أو 011 أو 012 أو 015"

// NormalizeEgyptianPhone normalises s to the canonical 11-digit form
// or returns an error carrying ErrEgyptianPhone.
func NormalizeEgyptianPhone(s string) (string, error) {
	n, err := auth.NormalizePhone(s)
	if err != nil {
		return "", errors.New(ErrEgyptianPhone)
	}
	return n, nil
}
