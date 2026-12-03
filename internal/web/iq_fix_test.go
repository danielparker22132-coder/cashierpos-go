// Package web_test — IQ fix-round pins (re-review CONSOLIDATION-IQ.md).
//
//	TestIQFix_Sub1PctOfferBadgeAndStruckPrice — IQ-L5: a sub-1% fixed
//	  offer (1 cent off) shows a struck price AND a badge; the badge
//	  reads "عرض خاص" (not "خصم 0%") when the percent truncates to 0,
//	  and the detail page shows the struck price with the offer's
//	  name. This is the pin P3-RECORD.md's IQ-L5 correction names.
//	  (The sibling pin TestIQFix_L5_Sub1PctOfferBadgeAndStruckPrice in
//	  iqfix_test.go covers the card badge/struck-price pair; this one
//	  adds the exact badge text and the detail page.)
package web_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestIQFix_Sub1PctOfferBadgeAndStruckPrice: a 1-cent fixed offer on
// the iPhone (6,500,000 cents retail) truncates discountPct to 0, so
// the pre-fix card showed a struck price with NO badge. After IQ-L5
// the card shows the struck price AND a badge reading "عرض خاص"
// (never "خصم 0%"), and the detail page shows the struck price with
// the offer's name.
func TestIQFix_Sub1PctOfferBadgeAndStruckPrice(t *testing.T) {
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	storefrontOffer(t, e, "خصم سنت واحد", "product_fixed", "1", ids["iphone"])
	anon := newClient(t, true)

	_, body := e.get(anon, "/")
	if !strings.Contains(body, `<span class="store-discount-badge">عرض خاص</span>`) {
		t.Fatalf("IQ-L5: sub-1%% offer card lacks the عرض خاص badge: %q", truncate(body, 600))
	}
	if strings.Contains(body, "خصم 0%") {
		t.Fatalf("IQ-L5: card renders a خصم 0%% badge")
	}
	if !strings.Contains(body, "store-old-price") {
		t.Fatalf("IQ-L5: sub-1%% offer card lacks the struck old price")
	}

	// Detail page: struck price + the offer NAME (not generic text).
	_, body = e.get(anon, fmt.Sprintf("/store/product/%d", ids["iphone"]))
	if !strings.Contains(body, "store-old-price") {
		t.Fatalf("IQ-L5: detail page lacks the struck old price")
	}
	if !strings.Contains(body, "خصم سنت واحد") {
		t.Fatalf("IQ-L5: detail page lacks the offer name: %q", truncate(body, 400))
	}
}
