// Package store — R4-B pins (review round 4, money/domain lane).
//
// R4B-M1: an e-payment order whose proof is still AWAITING_VERIFICATION
// with a DECLARED transfer below the total must not be fulfillable
// through SetOnlineOrderStatus. FX3-S gated only the verify button
// (ResolveOrderEvidence); the status machine still advances such an
// order CREATED -> PREPARED -> READY -> DELIVERED -> COMPLETED, books
// the full total as courier debt on DELIVERED, and lands in the
// terminal contradiction COMPLETED + AWAITING_VERIFICATION (live
// proof: order #6, 1c declared vs 2,880,000c total, probeFX3b.log H8).
// The pin asserts the desired gate: forward transitions refuse while
// the proof is awaiting; CANCELED stays allowed and a PENDING (COD)
// order still advances.
package store

import (
	"context"
	"strings"
	"testing"
)

func TestR4B_StatusAdvanceBlockedWhileAwaitingEvidence(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// Underpaid e-payment order: declared 1c vs 9000c total.
	id := fx3SAwaitingOrder(t, s, admin, 1)

	if _, err := s.SetOnlineOrderStatus(ctx, admin, id, OrderPrepared); err == nil {
		t.Fatal("advancing an underpaid AWAITING_VERIFICATION order to PREPARED should be refused")
	} else if !strings.Contains(err.Error(), "دليل الدفع") && !strings.Contains(err.Error(), "التحقق") {
		t.Fatalf("advance error = %q, want an Arabic payment-verification refusal", err.Error())
	}
	got, err := s.GetOnlineOrder(ctx, admin, id)
	if err != nil {
		t.Fatalf("get after refused advance: %v", err)
	}
	if got.Status != OrderCreated || got.PaymentStatus != PayAwaitingVerification {
		t.Fatalf("order after refused advance = %s/%s, want CREATED/AWAITING_VERIFICATION", got.Status, got.PaymentStatus)
	}

	// The DELIVERED step must refuse too — it is the step that books
	// the full total as courier debt.
	if _, err := s.SetOnlineOrderStatus(ctx, admin, id, OrderDelivered); err == nil {
		t.Fatal("advancing an underpaid AWAITING_VERIFICATION order to DELIVERED should be refused")
	}
}

func TestR4B_StatusAdvanceAllowedAfterVerifyAndForCOD(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// Exact-amount order: verify first, then PREPARED must succeed.
	verified := fx3SAwaitingOrder(t, s, admin, 9000)
	if _, err := s.ResolveOrderEvidence(ctx, admin, verified); err != nil {
		t.Fatalf("verify exact-amount order: %v", err)
	}
	if _, err := s.SetOnlineOrderStatus(ctx, admin, verified, OrderPrepared); err != nil {
		t.Fatalf("advance after verify: %v", err)
	}

	// COD order (PaymentStatus PENDING, no declared amount) must
	// still advance — cash is collected on delivery.
	in := onlineOrderInput()
	in.CustomerName = "عميل كاش R4B"
	in.PaymentStatus = PayPending
	in.PaymentMethod = "Cash"
	cod, err := s.CreateOnlineOrder(ctx, admin, in)
	if err != nil {
		t.Fatalf("create COD order: %v", err)
	}
	if _, err := s.SetOnlineOrderStatus(ctx, admin, cod.ID, OrderPrepared); err != nil {
		t.Fatalf("advance COD order: %v", err)
	}
}
