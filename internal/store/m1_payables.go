// M1-3 — Payables ↔ vendor-balance ONE TRUTH (Python payables-balance
// fix, ported — NOT live Python, where add_payable still never touches
// CurrentBalance).
//
// Invariant: Vendors.CurrentBalance == Σ(purchase remainings) +
// Σ(open vendor-payable remainings), maintained inside the SAME
// transaction as every Payables/VendorPayments write:
//   - CreatePayable (vendor) raises the balance by the amount.
//   - SettlePayable (vendor) lowers it by the settled amount.
//   - PayVendor general payment allocates to open purchase invoices
//     oldest-first, then spills any leftover onto open vendor payables
//     oldest-first (one PayablePayments row per allocation).
//   - CancelPayable (vendor, remaining > 0) reverses the balance by the
//     remaining. (Go keeps cancel-anytime — pinned by
//     TestFix12_H02_CancelPayable for couriers — so the reversal, not
//     Python's cancel-blocked-while-remaining rule, is what keeps the
//     invariant here.)
//   - Couriers never touch any vendor balance (no balance column).
//
// The vendor ledger's running balance ends EXACTLY at CurrentBalance
// (final value floored at 0, mirroring Python's D7 handling of the
// 1-piastre overpay tolerance). Ledger moves are built by
// vendorLedgerMoves, which counts every move source — purchases,
// payments, manual payables AND VendorBalanceAdjustments (M3-2, the
// one-truth identity: an adjustment is a debit move, so the running
// total still ends at CurrentBalance).

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"cashierpos-go/internal/money"
)

// adjustVendorBalanceTx moves a vendor's CurrentBalance by delta inside
// the caller's transaction and returns the amount the ≥ 0 clamp removed
// (0 when it did not bite). The balance NEVER goes negative (program-wide
// no-negative law): a delta that would take it below zero clamps it at
// zero and the caller names the clamped amount in its audit row when it
// exceeds the 1-piastre tolerance. The final balance passes through
// money.RequireNonNegative explicitly — every new money mutation calls
// a gate (B1), and this clamp + gate is the one for vendor balances.
func adjustVendorBalanceTx(tx *sql.Tx, vendorID int64, delta money.Cents) (money.Cents, error) {
	var balance int64
	if err := tx.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vendorID).Scan(&balance); err == sql.ErrNoRows {
		return 0, fmt.Errorf("المورد غير موجود")
	} else if err != nil {
		return 0, err
	}
	after, err := money.AddChecked(money.Cents(balance), delta)
	if err != nil {
		return 0, err
	}
	clamped := money.Cents(0)
	if after < 0 {
		clamped = -after
		after = 0
	}
	if err := money.RequireNonNegative(after, "رصيد المورد"); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, int64(after), vendorID); err != nil {
		return 0, err
	}
	return clamped, nil
}

// insertPayablePaymentTx records one settlement (or spillover allocation)
// of a manual payable. sourceVendorPaymentID is NULL for a genuine
// settle_payable settlement and the VendorPayments row id for a spillover
// allocation of a vendor payment.
func insertPayablePaymentTx(tx *sql.Tx, payableID int64, amount money.Cents, method, paidBy, paidAt string, shiftID int64, notes string, sourceVendorPaymentID any) error {
	_, err := tx.Exec(`INSERT INTO PayablePayments(PayableID,Amount,PaymentMethod,PaidBy,PaidAt,ShiftID,Notes,SourceVendorPaymentID)
		VALUES(?,?,?,?,?,?,?,?)`, payableID, int64(amount), method, paidBy, paidAt, nullableShift(shiftID), notes, sourceVendorPaymentID)
	return err
}

// ---------------------------------------------------------------- legacy repair

// repairMarkerKey holds the JSON repair marker in AppSettings:
// {"repaired":[<PayableID, ...> sorted], "dangling":<int>,
//  "negative_balance_skipped":[<PayableID, ...> sorted, omitted when empty]}.
// Payables created by fixed code are marked at creation (in the same
// transaction as the balance move), so the repair never double-adds
// them; a payable created before the fix is repaired once on the next
// open. Re-runnable by design: every open re-scans the open set.
const repairMarkerKey = "vendor_payables_balance_repaired"

type repairMarker struct {
	Repaired []int64 `json:"repaired"`
	Dangling int     `json:"dangling"`
	// NegativeBalanceSkipped lists the open, unmarked payables whose
	// vendor balance was NEGATIVE when this open's repair examined
	// them (FX-G / L1 observability). They were skipped like dangling
	// ones — never added, never marked — so the next open re-examines
	// them. The list is a PER-OPEN recount, rebuilt from scratch on
	// every open like Dangling (not accumulated): a payable still
	// skipped on the next open appears again, not twice, so the list
	// never grows unboundedly; a payable whose vendor balance is
	// fixed externally drops out of the list on the next open (and is
	// then repaired into Repaired). A list, not a bare count, because
	// the operator needs to know WHICH payables are stuck to fix the
	// corrupt vendor balance — the count is len() of the list.
	// omitempty: old markers (no field) read as nil/absent, and a
	// healthy open writes no field at all, so pre-fix marker JSON is
	// byte-identical.
	NegativeBalanceSkipped []int64 `json:"negative_balance_skipped,omitempty"`
}

func readRepairMarkerTx(tx *sql.Tx) repairMarker {
	raw := GetSettingTx(tx, repairMarkerKey)
	if strings.TrimSpace(raw) == "" {
		return repairMarker{}
	}
	var m repairMarker
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		// Unparseable marker carries zero evidence of a prior repair
		// — treat as absent and fresh-repair (Python SPEC decision 8).
		return repairMarker{}
	}
	return m
}

func writeRepairMarkerTx(tx *sql.Tx, m repairMarker) error {
	if m.Repaired == nil {
		m.Repaired = []int64{}
	}
	sort.Slice(m.Repaired, func(i, j int) bool { return m.Repaired[i] < m.Repaired[j] })
	sort.Slice(m.NegativeBalanceSkipped, func(i, j int) bool { return m.NegativeBalanceSkipped[i] < m.NegativeBalanceSkipped[j] })
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return SetSettingTx(tx, repairMarkerKey, string(b))
}

// markPayableBalanceRepairedTx records one payable id as balance-repaired
// in the same transaction as the balance move that just happened.
func markPayableBalanceRepairedTx(tx *sql.Tx, payableID int64) error {
	m := readRepairMarkerTx(tx)
	for _, id := range m.Repaired {
		if id == payableID {
			return writeRepairMarkerTx(tx, m)
		}
	}
	m.Repaired = append(m.Repaired, payableID)
	return writeRepairMarkerTx(tx, m)
}

// repairVendorPayableBalances is the M1-3 legacy repair, run from
// migrate() on every open: for each OPEN vendor payable not yet in the
// marker, add its RemainingAmount to the vendor's CurrentBalance once
// and mark it. Dangling payables (no vendor row — DeleteVendor already
// blocks while one is open, so this is defence only) are counted, never
// marked, and re-examined on the next open. A payable whose vendor's
// stored balance is NEGATIVE is skipped the same way (FX-D #2):
// corrupt state is never added and never marked, so the next open
// re-examines it — and the repair never fails the open because of a
// corrupt balance. Claim + repair + marker write are ONE TxImmediate
// transaction: a kill rolls everything back and the next open redoes
// the whole repair.
func (s *Store) repairVendorPayableBalances() error {
	return s.TxImmediate(context.Background(), func(tx *sql.Tx) error {
		m := readRepairMarkerTx(tx)
		done := map[int64]bool{}
		for _, id := range m.Repaired {
			done[id] = true
		}
		rows, err := tx.Query(`SELECT PayableID,PartyID,Remaining FROM Payables
			WHERE Kind='vendor' AND Status IN ('open','partial') ORDER BY PayableID`)
		if err != nil {
			return err
		}
		// Collect first, then write: the pool has MaxOpenConns(1),
		// so a write while these rows are open would deadlock.
		type openPayable struct{ id, partyID, remaining int64 }
		var open []openPayable
		for rows.Next() {
			var p openPayable
			if err := rows.Scan(&p.id, &p.partyID, &p.remaining); err != nil {
				rows.Close()
				return err
			}
			open = append(open, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		dangling := 0
		var negSkipped []int64
		for _, p := range open {
			if done[p.id] {
				continue
			}
			var balance int64
			if err := tx.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, p.partyID).Scan(&balance); err == sql.ErrNoRows {
				dangling++
				continue
			} else if err != nil {
				return err
			}
			// FX-D #2: a stored NEGATIVE balance is corrupt state —
			// skip this payable like a dangling one (never added,
			// never marked, re-examined on the next open) instead
			// of letting adjustVendorBalanceTx silently clamp it
			// to zero and mark the payable repaired. The repair
			// must never fail the open because of a corrupt balance.
			// FX-G (L1): the skip is recorded in the marker so an
			// operator can see which payables are stuck this way —
			// the skip itself is unchanged (bare continue).
			if balance < 0 {
				negSkipped = append(negSkipped, p.id)
				continue
			}
			if p.remaining > 0 {
				if _, err := adjustVendorBalanceTx(tx, p.partyID, money.Cents(p.remaining)); err != nil {
					return err
				}
			}
			m.Repaired = append(m.Repaired, p.id)
			done[p.id] = true
		}
		m.Dangling = dangling
		// Per-open recount (FX-G): rebuilt from scratch each open,
		// never accumulated — a payable still skipped next open
		// appears again, not twice.
		m.NegativeBalanceSkipped = negSkipped
		return writeRepairMarkerTx(tx, m)
	})
}

// ------------------------------------------------------- vendor-payment allocation

// allocateVendorPaymentTx allocates a GENERAL vendor payment (purchaseID
// == 0) oldest-first: first to open purchase invoices, then any leftover
// spills onto open VENDOR payables oldest-first (Python spillover).
// A bound payment never reaches here — it is fully absorbed by its own
// invoice (capped at its remaining by the caller). Returns the
// allocations for the payment's single audit row. A leftover beyond
// invoices AND payables (only the D7 +0.01 tolerance can produce one)
// stays unallocated — it still reduced the vendor balance.
func allocateVendorPaymentTx(tx *sql.Tx, userID int64, userName string, vendorID, paymentID int64, amount money.Cents, method string, shiftID int64) ([]string, error) {
	var allocs []string
	left := amount
	// Open purchase invoices, oldest first. Collect first — a write
	// while the rows are open would deadlock on MaxOpenConns(1).
	type openInvoice struct{ id, remaining int64 }
	var invoices []openInvoice
	invRows, err := tx.Query(`SELECT PurchaseID,RemainingAmount FROM PurchaseInvoices
		WHERE VendorID=? AND IsCanceled=0 AND RemainingAmount>0 ORDER BY PurchaseDate, PurchaseID`, vendorID)
	if err != nil {
		return nil, err
	}
	for invRows.Next() {
		var inv openInvoice
		if err := invRows.Scan(&inv.id, &inv.remaining); err != nil {
			invRows.Close()
			return nil, err
		}
		invoices = append(invoices, inv)
	}
	invRows.Close()
	if err := invRows.Err(); err != nil {
		return nil, err
	}
	for _, inv := range invoices {
		if left <= 0 {
			break
		}
		take := left
		if take > money.Cents(inv.remaining) {
			take = money.Cents(inv.remaining)
		}
		if _, err := tx.Exec(`UPDATE PurchaseInvoices SET RemainingAmount=RemainingAmount-?, PaidAmount=PaidAmount+? WHERE PurchaseID=?`,
			int64(take), int64(take), inv.id); err != nil {
			return nil, err
		}
		left -= take
	}
	// Spillover: open vendor payables, oldest first.
	if left > 0 {
		type openPayable struct{ id, remaining int64 }
		var payables []openPayable
		payRows, err := tx.Query(`SELECT PayableID,Remaining FROM Payables
			WHERE Kind='vendor' AND PartyID=? AND Status IN ('open','partial') AND Remaining>0
			ORDER BY CreatedAt, PayableID`, vendorID)
		if err != nil {
			return nil, err
		}
		for payRows.Next() {
			var p openPayable
			if err := payRows.Scan(&p.id, &p.remaining); err != nil {
				payRows.Close()
				return nil, err
			}
			payables = append(payables, p)
		}
		payRows.Close()
		if err := payRows.Err(); err != nil {
			return nil, err
		}
		for _, p := range payables {
			if left <= 0 {
				break
			}
			take := left
			if take > money.Cents(p.remaining) {
				take = money.Cents(p.remaining)
			}
			remainingAfter := money.Cents(p.remaining) - take
			status := "partial"
			paidAt := ""
			if remainingAfter == 0 {
				status = "paid"
				paidAt = Now()
			}
			if _, err := tx.Exec(`UPDATE Payables SET Remaining=?, Status=?, PaidAt=? WHERE PayableID=?`,
				int64(remainingAfter), status, nullableStr(paidAt), p.id); err != nil {
				return nil, err
			}
			if err := insertPayablePaymentTx(tx, p.id, take, method, userName, Now(), shiftID,
				"تخصيص من دفعة مورد", paymentID); err != nil {
				return nil, err
			}
			allocs = append(allocs, fmt.Sprintf("مستحق #%d: %s", p.id, money.FormatEGP(take)))
			left -= take
		}
	}
	return allocs, nil
}

// ------------------------------------------------------- vendor ledger moves

// vendorLedgerMoves builds the chronological running-balance moves for a
// vendor ledger. The running balance starts at 0 and ends EXACTLY at
// CurrentBalance (final value floored at 0 — the D7 +0.01 overpay ends
// the ledger at 0, not -0.01; the floor applies to the final value
// only, mirroring Python LOW-D1). FX-B #8: a payment credit that
// exceeds the running balance by at most 1 cent is capped at the
// running balance mid-ledger, so the tolerance holds for a
// later purchase too, not only at the final move. M3-2: VendorBalanceAdjustments are a
// fourth move source — each is a Debit of its amount (a pure book
// balance add, never tied to a purchase), so the identity holds with
// adjustments in the mix: Σ(debits) − Σ(credits) == CurrentBalance.
//
// Per purchase: Debit=Total, Credit=paid-at-purchase (the frozen
// PaidAtPurchase column — PaidAmount itself is cumulative, so deriving
// the at-purchase part from it double-counts general allocations).
// The purchase move's Date is CreatedAt — the creation timestamp,
// like every other move kind — NOT the business PurchaseDate: a
// future-dated purchase paid today would otherwise sort its debit
// AFTER the payment credit and dip the running balance negative
// mid-ledger (F1B-F11). The purchase detail page still shows
// PurchaseDate; only the ledger's chronological ordering uses
// CreatedAt. Backfilled rows carry CreatedAt=PurchaseDate (a
// date-only string sorts before same-day timestamps — debit-first,
// the safe direction).
// Every VendorPayments row is then its own Credit move.
// Per vendor payable: Debit=Amount at creation; Credits from its
// PayablePayments rows (genuine settles only — spillover allocations,
// SourceVendorPaymentID NOT NULL, are skipped: the VendorPayments row
// already carries that money); a derived credit covers pre-fix
// settlements that wrote no PayablePayments row
// ((Amount − Remaining) − recorded rows, when > 0) — where recorded
// sums ALL PayablePayments rows (genuine + spillover), so the
// derived credit is exactly the pre-fix part and never double-counts
// a spillover (FA-F1); a cancelled
// payable with CancelledAt set contributes a cancel credit of its
// remaining (the reversal CancelPayable wrote); a payable cancelled
// before this lane (CancelledAt empty — its balance was never touched)
// is skipped whole, contributing 0.
func vendorLedgerMoves(db *sql.DB, vendorID int64) ([]*VendorLedgerMove, error) {
	var moves []*VendorLedgerMove
	// Purchases (credit = frozen at-purchase paid). Ordered by
	// CreatedAt (F1B-F11): the creation timestamp, not the
	// user-chosen PurchaseDate — a future-dated purchase must not
	// sort after a payment made today.
	prows, err := db.Query(`SELECT PurchaseID,InvoiceNumber,CreatedAt,TotalAmount,PaidAtPurchase
		FROM PurchaseInvoices WHERE VendorID=? AND IsCanceled=0 ORDER BY CreatedAt, PurchaseID`, vendorID)
	if err != nil {
		return nil, err
	}
	for prows.Next() {
		var pid int64
		var invNo, date string
		var total, atPurchase int64
		if err := prows.Scan(&pid, &invNo, &date, &total, &atPurchase); err != nil {
			prows.Close()
			return nil, err
		}
		if atPurchase < 0 {
			atPurchase = 0
		}
		moves = append(moves, &VendorLedgerMove{Date: date, Kind: "purchase", Ref: invNo,
			Debit: money.Cents(total), Credit: money.Cents(atPurchase), Notes: "فاتورة شراء"})
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}
	// Vendor payments: every row is its own credit move.
	// FX-H: BalanceBefore (the payment-time balance, recorded
	// in-tx by PayVendor) is carried alongside each payment move
	// in payBB — it is the cap basis in the running loop below.
	// A map keyed by move pointer, so the chronological sort
	// below cannot desync it (VendorLedgerMove itself lives in
	// domain_vendors.go and is not touched by this lane).
	payBB := map[*VendorLedgerMove]money.Cents{}
	payRows, err := db.Query(`SELECT VendorPaymentID,PaymentDate,Amount,PaymentMethod,BalanceBefore,Notes
		FROM VendorPayments WHERE VendorID=? ORDER BY PaymentDate, VendorPaymentID`, vendorID)
	if err != nil {
		return nil, err
	}
	for payRows.Next() {
		var id int64
		var date, method, notes string
		var amt, before int64
		if err := payRows.Scan(&id, &date, &amt, &method, &before, &notes); err != nil {
			payRows.Close()
			return nil, err
		}
		mv := &VendorLedgerMove{Date: date, Kind: "payment",
			Ref: fmt.Sprintf("دفعة #%d", id), Debit: 0, Credit: money.Cents(amt),
			Notes: strings.TrimSpace(method + " " + notes)}
		payBB[mv] = money.Cents(before)
		moves = append(moves, mv)
	}
	payRows.Close()
	if err := payRows.Err(); err != nil {
		return nil, err
	}
	// M3-2: balance adjustments — each is a debit move (a pure book
	// add, no purchase, no cash), so the running total still ends
	// exactly at CurrentBalance.
	adjRows, err := db.Query(`SELECT AdjustmentID,CreatedAt,Amount,Reason
		FROM VendorBalanceAdjustments WHERE VendorID=? ORDER BY CreatedAt, AdjustmentID`, vendorID)
	if err != nil {
		return nil, err
	}
	for adjRows.Next() {
		var id int64
		var date, reason string
		var amt int64
		if err := adjRows.Scan(&id, &date, &amt, &reason); err != nil {
			adjRows.Close()
			return nil, err
		}
		moves = append(moves, &VendorLedgerMove{Date: date, Kind: "adjustment",
			Ref: fmt.Sprintf("إضافة #%d", id), Debit: money.Cents(amt), Credit: 0, Notes: reason})
	}
	adjRows.Close()
	if err := adjRows.Err(); err != nil {
		return nil, err
	}
	// Manual vendor payables.
	pbRows, err := db.Query(`SELECT PayableID,Amount,Remaining,Status,CreatedAt,PaidAt,CancelledAt
		FROM Payables WHERE Kind='vendor' AND PartyID=? ORDER BY PayableID`, vendorID)
	if err != nil {
		return nil, err
	}
	type payableRow struct {
		id, amount, remaining int64
		status, createdAt, paidAt, cancelledAt string
	}
	var payables []payableRow
	for pbRows.Next() {
		var p payableRow
		var paidAt, cancelledAt sql.NullString
		if err := pbRows.Scan(&p.id, &p.amount, &p.remaining, &p.status, &p.createdAt, &paidAt, &cancelledAt); err != nil {
			pbRows.Close()
			return nil, err
		}
		p.paidAt = paidAt.String
		p.cancelledAt = cancelledAt.String
		payables = append(payables, p)
	}
	pbRows.Close()
	if err := pbRows.Err(); err != nil {
		return nil, err
	}
	for _, p := range payables {
		// Legacy cancel (before this lane): the balance was never
		// touched by the add, the settle or the cancel — skip whole.
		if p.status == "cancelled" && p.cancelledAt == "" {
			continue
		}
		moves = append(moves, &VendorLedgerMove{Date: p.createdAt, Kind: "payable_add",
			Ref: fmt.Sprintf("مستحق #%d", p.id), Debit: money.Cents(p.amount), Credit: 0, Notes: "إضافة مستحق يدوي"})
		var recorded int64
		ppRows, err := db.Query(`SELECT Amount,PaidAt,SourceVendorPaymentID FROM PayablePayments
			WHERE PayableID=? ORDER BY PayablePaymentID`, p.id)
		if err != nil {
			return nil, err
		}
		for ppRows.Next() {
			var amt int64
			var paidAt string
			var src sql.NullInt64
			if err := ppRows.Scan(&amt, &paidAt, &src); err != nil {
				ppRows.Close()
				return nil, err
			}
			// FA-F1: recorded sums EVERY PayablePayments row — genuine
			// settles AND spillover allocations — because every row
			// reduced Remaining. Only genuine rows emit a ledger
			// move (a spillover's money is already credited once
			// via its VendorPayments row). Counting only genuine
			// rows made derived = (Amount − Remaining) − recorded
			// include the spillover, crediting it twice.
			// FX-L (fix round 7, L-B): checked — recorded
			// wrapped on absurd stored rows (two 5e18¢ settles
			// = 1e19¢), making derived positive when the true
			// derived is negative and rendering a phantom
			// "قبل الترحيل" credit row. The FX-J running-loop
			// check cannot catch it by construction: every
			// partial sum stays in range.
			rec, rerr := money.AddChecked(money.Cents(recorded), money.Cents(amt))
			if rerr != nil {
				ppRows.Close()
				return nil, rerr
			}
			recorded = int64(rec)
			if src.Valid {
				continue // spillover — VendorPayments leg carries it
			}
			moves = append(moves, &VendorLedgerMove{Date: paidAt, Kind: "payable_settle",
				Ref: fmt.Sprintf("مستحق #%d", p.id), Debit: 0, Credit: money.Cents(amt), Notes: "سداد مستحق يدوي"})
		}
		ppRows.Close()
		if err := ppRows.Err(); err != nil {
			return nil, err
		}
		// Derived credit for pre-fix settlements (no PayablePayments row).
		// FX-L (fix round 7, L-B): checked — BOTH subtractions
		// refuse with money.ErrOverflow instead of wrapping into
		// a phantom credit: (Amount − Remaining) can overflow
		// on its own (e.g. a corrupt Remaining far below Amount),
		// and so can the minus-recorded step.
		base, derr := money.SubChecked(money.Cents(p.amount), money.Cents(p.remaining))
		if derr != nil {
			return nil, derr
		}
		derived, derr := money.SubChecked(base, money.Cents(recorded))
		if derr != nil {
			return nil, derr
		}
		if derived > 0 {
			d := p.paidAt
			if d == "" {
				d = p.createdAt
			}
			moves = append(moves, &VendorLedgerMove{Date: d, Kind: "payable_settle",
				Ref: fmt.Sprintf("مستحق #%d", p.id), Debit: 0, Credit: money.Cents(derived), Notes: "سداد مستحق يدوي (قبل الترحيل)"})
		}
		// Cancel reversal (only cancels performed by the new code,
		// which reversed the balance — CancelledAt set).
		if p.status == "cancelled" && p.remaining > 0 && p.cancelledAt != "" {
			moves = append(moves, &VendorLedgerMove{Date: p.cancelledAt, Kind: "payable_cancel",
				Ref: fmt.Sprintf("مستحق #%d", p.id), Debit: 0, Credit: money.Cents(p.remaining), Notes: "إلغاء مستحق يدوي"})
		}
	}
	// Chronological order. Date strings are YYYY-MM-DD or
	// YYYY-MM-DD HH:MM:SS, so plain string order is chronological.
	// Same-timestamp ties break by move rank: debits before credits,
	// so a purchase and an adjustment made in the same second still
	// read purchase → adjustment → payment, never payment first.
	// Python's sort is only a 2-kind key (app/services.py
	// get_vendor_ledger: (move_date, 0 if move_type == "فاتورة شراء"
	// else 1) — purchase before everything else); ranks 1/2/4/5
	// (adjustment, payable_add, payable_settle, payable_cancel) are
	// a Go extension refining the same debit-before-credit order.
	// There is no _VENDOR_LEDGER_RANK in Python.
	// The sort is stable, so equal date + rank keeps collection
	// order.
	sort.SliceStable(moves, func(i, j int) bool {
		if moves[i].Date != moves[j].Date {
			return moves[i].Date < moves[j].Date
		}
		return vendorLedgerRank(moves[i].Kind) < vendorLedgerRank(moves[j].Kind)
	})
	running := money.Cents(0)
	// FX-H (fix round 5, M-A): BalanceBefore cap basis. The FX-B
	// #8 cap compared the payment against the running balance
	// (branch 1) or the group-start balance (branch 2, FX-B2), but
	// same-second moves sort by rank, not commit order, so neither
	// basis is the balance the payment was actually drawn against:
	// branch 2 falsely capped a legitimate payment when a later
	// purchase shared its second (mirror: purchases 5000 + 10000,
	// PayVendor 5001 — branch 2 capped the credit to the 5000
	// group-start, ending the ledger at 10000 instead of the
	// stored 9999). PayVendor records the payment-time balance
	// in-tx as VendorPayments.BalanceBefore, so the cap now gates
	// on that recorded value: a payment is capped only when it
	// exceeds its own BalanceBefore by exactly 1 cent, to
	// BalanceBefore. That is the whole FX-B #8 tolerance (a
	// genuine 1¢ overpay, BalanceAfter clamped to 0) and nothing
	// else:
	//   - legitimate payments (credit <= BalanceBefore) never
	//     cap (mirror / round / minimal pins);
	//   - the FX-B2 target still caps: its BalanceBefore is 400,
	//     the pre-same-second-purchase balance, so the 401¢
	//     payment caps to 400 and the final equals
	//     CurrentBalance;
	//   - TestM1_Fix1B still caps: BalanceBefore == running
	//     there (100000), so the 100001¢ payment caps to 100000;
	//   - an excess over 1 cent is never masked (FXB overlarge
	//     pin: 505 against BalanceBefore 500 stays 505);
	//   - legacy rows (BalanceBefore DEFAULT 0, never recorded)
	//     degrade safely: the gate reads the recorded value
	//     literally, so a legacy 401¢ payment shows an excess of
	//     401 and is left uncapped (documented 1-cent miss, final
	//     99 vs stored 100), while a genuine zero-balance 1¢
	//     overpay (BalanceBefore 0 recorded by PayVendor) caps to
	//     0. The two are distinguished by the excess, not by the
	//     zero — where the data cannot prove a 1¢ overpay, no cap
	//     is applied. A negative BalanceBefore is corrupt data
	//     (balances never go negative) and is never capped, so a
	//     real error stays visible.
	// The toward-stored alternative was rejected: it would cap
	// the legacy row too (99 -> 100 moves toward the stored 100),
	// contradicting the legacy pin, and it is circular — the
	// stored balance is the outcome the ledger must reconcile to,
	// not the criterion for muting a move. Sort order, ranks,
	// stored rows and the stored balance are untouched; only the
	// displayed Credit is capped.
	for _, m := range moves {
		if m.Kind == "payment" {
			if bb := payBB[m]; bb >= 0 && m.Credit > bb && m.Credit-bb <= 1 {
				m.Credit = bb
			}
		}
		// FX-J (fix round 6, L1-money): checked — the running
		// sum wrapped mid-ledger on absurd stored rows (two
		// 5e18¢ purchases in one second: 1e19¢ wrapped to a
		// negative BalanceAfter while the final stayed
		// modular-correct). Refuse with money.ErrOverflow
		// instead of rendering a wrapped balance; the
		// final-only floor below is unchanged. The delta
		// itself is checked too: Debit - Credit can overflow
		// on its own when the two have opposite signs.
		delta, err := money.SubChecked(m.Debit, m.Credit)
		if err != nil {
			return nil, err
		}
		running, err = money.AddChecked(running, delta)
		if err != nil {
			return nil, err
		}
		m.BalanceAfter = running
	}
	// Final-only floor at 0 (D7 tolerance; mirrors Python LOW-D1).
	if len(moves) > 0 && running < 0 {
		moves[len(moves)-1].BalanceAfter = 0
	}
	return moves, nil
}

// vendorLedgerRank is the tie-break rank for ledger moves sharing one
// timestamp: debits before credits. Ranks 1/2/4/5 (adjustment,
// payable_add, payable_settle, payable_cancel) are a Go extension —
// Python's sort (app/services.py get_vendor_ledger) is only a 2-kind
// key (move_date, 0 if move_type == "فاتورة شراء" else 1). A kind
// missing from this switch sorts last (99) — a new move kind must be
// added here, or same-second ties involving it read wrong.
func vendorLedgerRank(kind string) int {
	switch kind {
	case "purchase":
		return 0
	case "adjustment":
		return 1
	case "payable_add":
		return 2
	case "payment":
		return 3
	case "payable_settle":
		return 4
	case "payable_cancel":
		return 5
	default:
		return 99
	}
}

// vendorLedgerFinalBalance is the ledger's ending balance (0 with no moves).
func vendorLedgerFinalBalance(moves []*VendorLedgerMove) money.Cents {
	if len(moves) == 0 {
		return 0
	}
	return moves[len(moves)-1].BalanceAfter
}
