// M1 re-review fix round 1, lane FB.
//
// F4 — CancelInvoice double-cancel race: two concurrent cancels of one
// invoice must not both succeed. The in-tx guard (WHERE IsCanceled=0 +
// RowsAffected) makes the loser fail and roll back, so stock is restored
// once and exactly one cash refund is posted.

package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cashierpos-go/internal/money"
)

func m1Fix1RefundRows(t *testing.T, s *Store, invoiceID int64) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM CashBox WHERE RefInvoiceID=? AND AutoKind='cancel_refund'`,
		invoiceID).Scan(&n); err != nil {
		t.Fatalf("refund rows: %v", err)
	}
	return n
}

// TestM1Fix1_CancelInvoiceDoubleCancel reproduces F4: a cash sale of 10
// units (stock 100000 → 90000 milli) cancelled concurrently from two
// Store handles on one file DB. Exactly one cancel must succeed; the
// loser must leave stock at 100000 and post no second refund row.
func TestM1Fix1_CancelInvoiceDoubleCancel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m1fix1.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	ctx := context.Background()
	admin := testUser(t, s1, "m1f1admin", "admin")
	cashier := testUser(t, s1, "m1f1cash", "cashier")
	testOpenShift(t, s1, cashier, money.Cents(100000))
	for round := 0; round < 3; round++ {
		prod := testProduct(t, s1, fmt.Sprintf("زيت-%d", round),
			money.Cents(1000), money.Cents(2000), money.Qty(100000))
		res, err := s1.CreateInvoice(ctx, cashier, CreateInvoiceInput{
			CustomerID: 1, SaleType: "retail", PaymentMethod: "Cash",
			Lines: []SaleLineInput{{ProductID: prod, Qty: money.Qty(10000)}},
		})
		if err != nil {
			t.Fatalf("round %d sale: %v", round, err)
		}
		if got := m1ProductQty(t, s1, prod); got != money.Qty(90000) {
			t.Fatalf("round %d stock after sale = %v, want 90000", round, got)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, st := range []*Store{s1, s2} {
			wg.Add(1)
			go func(i int, st *Store) {
				defer wg.Done()
				<-start
				_, errs[i] = st.CancelInvoice(ctx, admin, res.InvoiceID, "إلغاء مزدوج")
			}(i, st)
		}
		close(start)
		wg.Wait()
		successes := 0
		for _, err := range errs {
			if err == nil {
				successes++
			}
		}
		if successes != 1 {
			t.Fatalf("round %d: %d cancels succeeded, want exactly 1 (errs=%v)", round, successes, errs)
		}
		if got := m1ProductQty(t, s1, prod); got != money.Qty(100000) {
			t.Fatalf("round %d stock after double-cancel = %v, want 100000 (restored once)", round, got)
		}
		if n := m1Fix1RefundRows(t, s1, res.InvoiceID); n != 1 {
			t.Fatalf("round %d refund rows = %d, want 1", round, n)
		}
		var canceled int
		_ = s1.DB.QueryRow(`SELECT IsCanceled FROM Invoices WHERE InvoiceID=?`, res.InvoiceID).Scan(&canceled)
		if canceled != 1 {
			t.Fatalf("round %d invoice not canceled", round)
		}
	}
}

// TestM1Fix1_CancelInvoiceDoubleCancelSequential pins the loser's error:
// a second cancel of an already-canceled invoice is refused with the
// same "ملغاة مسبقاً" message, and moves nothing.
func TestM1Fix1_CancelInvoiceDoubleCancelSequential(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := testUser(t, s, "m1f1admin2", "admin")
	cashier := testUser(t, s, "m1f1cash2", "cashier")
	prod := testProduct(t, s, "زيت-متسلسل", money.Cents(1000), money.Cents(2000), money.Qty(100000))
	testOpenShift(t, s, cashier, money.Cents(100000))
	res, err := s.CreateInvoice(ctx, cashier, CreateInvoiceInput{
		CustomerID: 1, SaleType: "retail", PaymentMethod: "Cash",
		Lines: []SaleLineInput{{ProductID: prod, Qty: money.Qty(10000)}},
	})
	if err != nil {
		t.Fatalf("sale: %v", err)
	}
	if _, err := s.CancelInvoice(ctx, admin, res.InvoiceID, "إلغاء أول"); err != nil {
		t.Fatalf("first cancel: %v", err)
	}
	if _, err := s.CancelInvoice(ctx, admin, res.InvoiceID, "إلغاء ثانٍ"); err == nil {
		t.Fatal("second cancel: expected refusal, got nil")
	} else if !strings.Contains(err.Error(), "ملغاة مسبقاً") {
		t.Fatalf("second cancel error = %q, want the already-canceled message", err.Error())
	}
	if got := m1ProductQty(t, s, prod); got != money.Qty(100000) {
		t.Fatalf("stock after second cancel = %v, want 100000", got)
	}
	if n := m1Fix1RefundRows(t, s, res.InvoiceID); n != 1 {
		t.Fatalf("refund rows after second cancel = %d, want 1", n)
	}
}
