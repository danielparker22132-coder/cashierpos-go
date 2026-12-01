// Package web — FX-B close-out lane (review-m1 fix2): pinned tests for
// #3 (ledger dates render with no seconds, both stored shapes).
package web

import "testing"

func TestFXB_FormatLedgerTime(t *testing.T) {
	cases := []struct{ in, want string }{
		// Timestamp shape: seconds dropped, "hh:mm | yyyy-MM-dd".
		{"2026-12-01 14:30:45", "14:30 | 2026-12-01"},
		{"2026-12-01 09:05:07", "09:05 | 2026-12-01"},
		{"2026-12-01 23:59:59", "23:59 | 2026-12-01"},
		// Date-only shape: renders at midnight, same law.
		{"2026-12-01", "00:00 | 2026-12-01"},
		// Surrounding whitespace is trimmed, not rendered.
		{" 2026-12-01 14:30:45 ", "14:30 | 2026-12-01"},
		// Empty / unparsable pass through unchanged — the display
		// never invents or drops a date.
		{"", ""},
		{"not-a-date", "not-a-date"},
	}
	for _, c := range cases {
		if got := formatLedgerTime(c.in); got != c.want {
			t.Errorf("formatLedgerTime(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
