// Package web_test — fix lane FX-D, re-review round 1 pins (HTTP level).
//
// Each test here is revert-proven: it FAILS on the base tree
// (assemble-s/final-tree) and PASSES with the FX-D fix.
//   - B-H1: guest checkout of 1 × seed iPhone 13 over POST /checkout.
//   - B-L4 (SUPERSEDED by R2-L2): the bestsellers section showed
//     ONLY ranked products — the old top-up-to-8 rule was reversed
//     by the R2 fix round; see TestFXD_BestsellersRankedOnly below.
package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"cashierpos-go/internal/store"
)

func TestFXD_SeedIPhone13SingleUnitCheckoutHTTP(t *testing.T) {
	// B-H1 (HTTP level): a guest buys exactly 1 × iPhone 13 from
	// the seeded catalog. On the base tree the seed MinQuantity is
	// 3 units, so POST /checkout qty 1 is refused; with the fix it
	// 303s to the order page with total 3,200,000c (1 × retail,
	// نجع حمادي fee 0, no promo live on a fresh DB).
	e := newEnv(t, false)
	var pid int64
	if err := e.store.DB.QueryRow(`SELECT ProductID FROM Products WHERE Barcode=?`,
		"6220000010002").Scan(&pid); err != nil {
		t.Fatalf("seed iPhone 13 id: %v", err)
	}
	st, loc := storefrontCheckout(t, e, url.Values{
		"name":     {"أحمد"},
		"phone":    {"01012345678"},
		"address":  {"شارع الجمهورية"},
		"zone":     {"نجع حمادي"},
		"item_id":  {strconv.FormatInt(pid, 10)},
		"item_qty": {"1"},
	})
	if st != http.StatusSeeOther {
		t.Fatalf("qty-1 iPhone 13 checkout: want 303, got %d (Location %q)", st, loc)
	}
	if got := storefrontOrderTotal(t, e, storefrontOrderID(t, loc)); got != 3200000 {
		t.Fatalf("qty-1 iPhone 13 order total = %d, want 3200000", got)
	}
}

// fxdSectionProductIDs returns the product ids of the cards in a home
// section, in render order. Each card carries data-product-id three
// times (article, image, stock line), so consecutive duplicates are
// collapsed to one id per card.
func fxdSectionProductIDs(t *testing.T, section string) []int64 {
	t.Helper()
	var ids []int64
	rest := section
	for {
		i := strings.Index(rest, `data-product-id="`)
		if i < 0 {
			return ids
		}
		rest = rest[i+len(`data-product-id="`):]
		j := strings.Index(rest, `"`)
		if j < 0 {
			t.Fatalf("unterminated data-product-id in section: %q", truncate(section, 300))
		}
		id, err := strconv.ParseInt(rest[:j], 10, 64)
		if err != nil {
			t.Fatalf("bad data-product-id %q: %v", rest[:j], err)
		}
		if len(ids) == 0 || ids[len(ids)-1] != id {
			ids = append(ids, id)
		}
		rest = rest[j+1:]
	}
}

func TestFXD_BestsellersRankedOnly(t *testing.T) {
	// R2-L2 (coordinator ruling — RULE CHANGE, reverses the
	// fix-round-1 B-L4 top-up rule): 2 ranked products in stock +
	// 12+ other in-stock products → the bestsellers section holds
	// exactly the 2 ranked products, in rank order, with NO top-up
	// fillers. On the old tree the ranked list was topped up to 8.
	// Out-of-stock products still never appear: the S1 smart watch
	// is set to stock 0 and must not be in the section.
	e := newEnv(t, false)
	ids := s1Seed(t, e)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.store.DB.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO Invoices(InvoiceNumber,IsCanceled,InvoiceDate) VALUES(1,0,?)`, store.Today())
	mustExec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(1,?, 'S1 iPhone 15 Pro',5000,6500000,5800000,32500000)`, ids["iphone"])
	mustExec(`INSERT INTO InvoiceDetails(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice)
		VALUES(1,?, 'S1 Samsung A55',2000,1900000,1650000,3800000)`, ids["samsung"])
	// A 4-unit return on the iPhone leaves it net 1, so Samsung
	// (net 2) ranks first — the ranked prefix is [samsung, iphone].
	mustExec(`INSERT INTO Returns(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,TotalRefund,ReturnDate)
		VALUES(1,?, 'S1 iPhone 15 Pro',4000,6500000,26000000,?)`, ids["iphone"], store.Today())
	// S1 Smart Watch X sells out: in stock it would be the newest
	// in-stock product; out of stock it must be skipped everywhere.
	mustExec(`UPDATE Products SET Quantity=0 WHERE ProductID=?`, ids["watch"])
	anon := newClient(t, true)
	_, body := e.get(anon, "/")
	bs := s1Section(body, "الأكثر مبيعاً")
	if bs == "" {
		t.Fatalf("bestsellers section not found")
	}
	got := fxdSectionProductIDs(t, bs)
	if len(got) != 2 {
		t.Fatalf("bestsellers section has %d products %v, want exactly 2 (ranked only, R2-L2)", len(got), got)
	}
	if got[0] != ids["samsung"] || got[1] != ids["iphone"] {
		t.Fatalf("bestsellers order = %v, want ranked [samsung %d, iphone %d]", got, ids["samsung"], ids["iphone"])
	}
	for _, id := range got {
		if id == ids["watch"] {
			t.Fatalf("out-of-stock watch in bestsellers: %v", got)
		}
	}
}
