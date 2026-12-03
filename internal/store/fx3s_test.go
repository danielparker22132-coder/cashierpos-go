// Package store — FX3-S pins (review round 3).
//
// R3B-L1: ResolveOrderEvidence must refuse a DECLARED transfer below
// the order total (underpaid stays AWAITING_VERIFICATION, no silent
// override); an exact amount verifies and overpayment stays allowed.
// EvidenceAmount 0 means no amount was declared at all (staff intake
// and pre-Lane-B rows never set it) and resolves as before — that is
// the contract the bell tests pin (orders_bell_test.go).
package store

import (
	"context"
	"strings"
	"testing"

	"cashierpos-go/internal/auth"
)

// fx3SAwaitingOrder intakes one AWAITING_VERIFICATION order (total
// 9000c) and stamps the given declared transfer amount on it.
func fx3SAwaitingOrder(t *testing.T, s *Store, admin *auth.User, evidenceAmount int64) int64 {
	t.Helper()
	ctx := context.Background()
	in := onlineOrderInput()
	in.CustomerName = "عميل دليل FX3-S"
	in.PaymentStatus = PayAwaitingVerification
	in.EvidenceRef = "pay-proof-fx3s.jpg"
	o, err := s.CreateOnlineOrder(ctx, admin, in)
	if err != nil {
		t.Fatalf("create awaiting order: %v", err)
	}
	if _, err := s.DB.Exec(`UPDATE OnlineOrders SET EvidenceAmount=? WHERE OrderID=?`,
		evidenceAmount, o.ID); err != nil {
		t.Fatalf("set EvidenceAmount: %v", err)
	}
	return o.ID
}

func TestFX3S_ResolveEvidenceUnderpaidRefused(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// Declared transfer 1c against a 9000c total — the R3-B live
	// proof (order total 2,880,000c, declared transfer 1c).
	id := fx3SAwaitingOrder(t, s, admin, 1)
	if _, err := s.ResolveOrderEvidence(ctx, admin, id); err == nil {
		t.Fatal("underpaid evidence resolve should be refused")
	} else if !strings.Contains(err.Error(), "أقل من إجمالي") {
		t.Fatalf("underpaid error = %q, want it to say the transfer is below the total", err.Error())
	}
	got, err := s.GetOnlineOrder(ctx, admin, id)
	if err != nil {
		t.Fatalf("get after refused resolve: %v", err)
	}
	if got.PaymentStatus != PayAwaitingVerification {
		t.Fatalf("status after refused resolve = %s, want AWAITING_VERIFICATION", got.PaymentStatus)
	}
}

func TestFX3S_ResolveEvidenceExactAmountVerifies(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	id := fx3SAwaitingOrder(t, s, admin, 9000)
	o, err := s.ResolveOrderEvidence(ctx, admin, id)
	if err != nil {
		t.Fatalf("exact-amount resolve: %v", err)
	}
	if o.PaymentStatus != PayVerified {
		t.Fatalf("exact-amount status = %s, want VERIFIED", o.PaymentStatus)
	}
}

func TestFX3S_ResolveEvidenceOverpaidVerifies(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// Overpayment stays allowed (ruling) — the customer paid more
	// than the total, the receipt is real.
	id := fx3SAwaitingOrder(t, s, admin, 9001)
	o, err := s.ResolveOrderEvidence(ctx, admin, id)
	if err != nil {
		t.Fatalf("overpaid resolve: %v", err)
	}
	if o.PaymentStatus != PayVerified {
		t.Fatalf("overpaid status = %s, want VERIFIED", o.PaymentStatus)
	}
}

func TestFX3S_ResolveEvidenceNoDeclaredAmountVerifies(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// EvidenceAmount 0 = no amount declared (staff intake /
	// pre-Lane-B rows). Resolves as before — the bell tests depend
	// on this and the verify step is the human reading the receipt.
	id := fx3SAwaitingOrder(t, s, admin, 0)
	o, err := s.ResolveOrderEvidence(ctx, admin, id)
	if err != nil {
		t.Fatalf("no-amount resolve: %v", err)
	}
	if o.PaymentStatus != PayVerified {
		t.Fatalf("no-amount status = %s, want VERIFIED", o.PaymentStatus)
	}
}
