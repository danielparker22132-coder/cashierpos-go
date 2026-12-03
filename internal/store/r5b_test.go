// Package store — R5-B pins (review round 5, money/domain lane).
//
// R5B-1: the FX4-S gate must block DELIVERED itself, not just the
// CREATED->DELIVERED transition. The R4B pin's DELIVERED call started
// from CREATED, where the transition table refuses first — the gate
// was never the deciding check on that step. This pin seeds
// READY + AWAITING_VERIFICATION directly (the state a pre-fix order
// could reach) and requires the DELIVERED step to refuse with the
// payment-verification error and book no courier debt.
//
// R5B-2: re-attaching payment evidence after VERIFIED must be refused.
// AttachPaymentEvidence currently flips ANY non-canceled order back to
// AWAITING_VERIFICATION — including a VERIFIED order already in
// fulfilment (PREPARED) or terminal (COMPLETED). A customer can stall
// fulfilment and re-open the pending-evidence queue on an order whose
// money is already verified (and, for DELIVERED, whose courier debt is
// already booked). Desired: evidence upload is accepted only while the
// order is still awaiting verification (or never verified).
//
// R5B-3: staff intake must not create orders past the gates.
// CreateOnlineOrder accepts caller-supplied Status/PaymentStatus, so
// the staff API can create an order directly in DELIVERED+VERIFIED
// (no courier name, no courier debt booked — breaks the FIX-12/FIX-13
// invariants) or in the terminal contradiction
// COMPLETED+AWAITING_VERIFICATION that FX4-S was built to prevent.
// Desired: intake creates CREATED orders only, and never VERIFIED/PAID
// at intake (verification happens via ResolveOrderEvidence;
// AWAITING_VERIFICATION intake stays allowed — the FX3-S path).
package store

import (
	"context"
	"strings"
	"testing"
)

func TestR5B_DeliveredGateFromReadyWhileAwaiting(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	id := fx3SAwaitingOrder(t, s, admin, 1)
	// Seed the pre-fix reachable state: READY + still awaiting.
	if _, err := s.DB.Exec(`UPDATE OnlineOrders SET Status='READY' WHERE OrderID=?`, id); err != nil {
		t.Fatalf("seed READY: %v", err)
	}
	if _, err := s.SetOnlineOrderStatus(ctx, admin, id, OrderDelivered); err == nil {
		t.Fatal("READY+AWAITING_VERIFICATION order advancing to DELIVERED should be refused")
	} else if !strings.Contains(err.Error(), "دليل الدفع") && !strings.Contains(err.Error(), "التحقق") {
		t.Fatalf("DELIVERED advance error = %q, want an Arabic payment-verification refusal (not a transition error)", err.Error())
	}
	got, err := s.GetOnlineOrder(ctx, admin, id)
	if err != nil {
		t.Fatalf("get after refused DELIVERED: %v", err)
	}
	if got.Status != OrderReady || got.PaymentStatus != PayAwaitingVerification {
		t.Fatalf("order after refused DELIVERED = %s/%s, want READY/AWAITING_VERIFICATION", got.Status, got.PaymentStatus)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM CourierDebts WHERE OrderRef=?`, "ONLINE-"+itoa(int(id))).Scan(&n); err != nil {
		t.Fatalf("count courier debts: %v", err)
	}
	if n != 0 {
		t.Fatalf("courier debts booked for refused DELIVERED = %d, want 0", n)
	}
}

func TestR5B_ReattachEvidenceAfterVerifyRefused(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// Exact-amount order: verify, then advance to PREPARED.
	id := fx3SAwaitingOrder(t, s, admin, 9000)
	if _, err := s.ResolveOrderEvidence(ctx, admin, id); err != nil {
		t.Fatalf("verify exact-amount order: %v", err)
	}
	if _, err := s.SetOnlineOrderStatus(ctx, admin, id, OrderPrepared); err != nil {
		t.Fatalf("advance after verify: %v", err)
	}
	// Pre-Lane-B order (no guest token): phone auth.
	if _, err := s.AttachPaymentEvidence(ctx, id, "", "01000000000", "PrivateUploads/store_evidence/re.jpg", 9000, "REF-R5B"); err == nil {
		got, _ := s.GetOnlineOrder(ctx, admin, id)
		t.Fatalf("re-attaching evidence to a VERIFIED+PREPARED order should be refused; payment status now %s", got.PaymentStatus)
	}
	got, err := s.GetOnlineOrder(ctx, admin, id)
	if err != nil {
		t.Fatalf("get after refused re-attach: %v", err)
	}
	if got.PaymentStatus != PayVerified || got.Status != OrderPrepared {
		t.Fatalf("order after refused re-attach = %s/%s, want PREPARED/VERIFIED", got.Status, got.PaymentStatus)
	}

	// Terminal case: a COMPLETED+VERIFIED order must not flip back
	// to AWAITING_VERIFICATION either.
	id2 := fx3SAwaitingOrder(t, s, admin, 9000)
	if _, err := s.ResolveOrderEvidence(ctx, admin, id2); err != nil {
		t.Fatalf("verify order 2: %v", err)
	}
	for _, st := range []string{OrderPrepared, OrderReady, OrderDelivered, OrderCompleted} {
		if _, err := s.SetOnlineOrderStatus(ctx, admin, id2, st); err != nil {
			t.Fatalf("advance order 2 to %s: %v", st, err)
		}
	}
	if _, err := s.AttachPaymentEvidence(ctx, id2, "", "01000000000", "PrivateUploads/store_evidence/re2.jpg", 9000, "REF-R5B2"); err == nil {
		got2, _ := s.GetOnlineOrder(ctx, admin, id2)
		t.Fatalf("re-attaching evidence to a COMPLETED+VERIFIED order should be refused; payment status now %s", got2.PaymentStatus)
	}
}

func TestR5B_StaffIntakeCannotCreatePastTheGates(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b1Admin(t, s)

	// DELIVERED at intake: no courier name, no courier debt.
	in := onlineOrderInput()
	in.Status = OrderDelivered
	in.PaymentStatus = PayVerified
	if _, err := s.CreateOnlineOrder(ctx, admin, in); err == nil {
		t.Fatal("staff intake creating a DELIVERED+VERIFIED order should be refused")
	}
	// COMPLETED + AWAITING_VERIFICATION: the terminal contradiction.
	in2 := onlineOrderInput()
	in2.Status = OrderCompleted
	in2.PaymentStatus = PayAwaitingVerification
	if _, err := s.CreateOnlineOrder(ctx, admin, in2); err == nil {
		t.Fatal("staff intake creating a COMPLETED+AWAITING_VERIFICATION order should be refused")
	}
	// VERIFIED at intake without any evidence review.
	in3 := onlineOrderInput()
	in3.PaymentStatus = PayVerified
	if _, err := s.CreateOnlineOrder(ctx, admin, in3); err == nil {
		t.Fatal("staff intake creating a VERIFIED order should be refused")
	}
	// AWAITING_VERIFICATION intake stays allowed (FX3-S path).
	in4 := onlineOrderInput()
	in4.PaymentStatus = PayAwaitingVerification
	if _, err := s.CreateOnlineOrder(ctx, admin, in4); err != nil {
		t.Fatalf("AWAITING_VERIFICATION intake should stay allowed: %v", err)
	}
}
