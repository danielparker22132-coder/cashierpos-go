// FX-A (wave-1 close-out, fix2) — sales/returns lane.
//
// R2-1: CancelInvoice vs ProcessReturn TOCTOU. CancelInvoice used to
// read everything it acts on (cash preview, already-returned qtys,
// refund shift) on s.DB BEFORE its deferred transaction, so a
// concurrent ProcessReturn landing between the reads and the tx left
// the cancel working from stale inputs: cash over-refund + stock
// over-restore. The fix moves every read inside a TxImmediate, so the
// loser re-reads the winner's committed state. This probe pins it:
// a cash sale of 10 units, then a 5-unit return racing a cancel from
// a common start barrier — every iteration must end at exactly the
// pre-sale stock with exactly one cancel refund leg.

package store

import (
	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func r2FixCancelRefund(t *testing.T, s *Store, invoiceID int64) (rows int, amount money.Cents) {
	t.Helper()
	var n int
	var amt int64
	if err := s.DB.QueryRow(`SELECT COUNT(*),COALESCE(SUM(Amount),0) FROM CashBox WHERE RefInvoiceID=? AND AutoKind='cancel_refund'`,
		invoiceID).Scan(&n, &amt); err != nil {
		t.Fatalf("cancel refund rows: %v", err)
	}
	return n, money.Cents(amt)
}

func TestR2Fix_CancelVsReturnRace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "r2fix-race.db")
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
	admin := testUser(t, s1, "r2fxadmin", "admin")
	cashier := testUser(t, s1, "r2fxcash", "cashier")
	testOpenShift(t, s1, cashier, money.Cents(1000000))

	const (
		preSaleStock = money.Qty(100000) // 100 units
		saleQty      = money.Qty(10000)  // 10 units
		returnQty    = money.Qty(5000)   // 5 units
		unitPrice    = money.Cents(2000) // 20.00 EGP
	)
	failures := 0
	for iter := 0; iter < 30; iter++ {
		prod := testProduct(t, s1, fmt.Sprintf("زيت-سباق-%d", iter),
			money.Cents(1000), unitPrice, preSaleStock)
		res, err := s1.CreateInvoice(ctx, cashier, CreateInvoiceInput{
			CustomerID: 1, SaleType: "retail", PaymentMethod: "Cash",
			Lines: []SaleLineInput{{ProductID: prod, Qty: saleQty}},
		})
		if err != nil {
			t.Fatalf("iter %d sale: %v", iter, err)
		}
		if got := m1ProductQty(t, s1, prod); got != preSaleStock-saleQty {
			t.Fatalf("iter %d stock after sale = %v, want %v", iter, got, preSaleStock-saleQty)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var retErr, cancelErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, retErr = s2.ProcessReturn(ctx, cashier, res.InvoiceID,
				[]ReturnLineInput{{ProductID: prod, Qty: returnQty}}, "مرتجع جزئي", "Cash")
		}()
		go func() {
			defer wg.Done()
			<-start
			_, cancelErr = s1.CancelInvoice(ctx, admin, res.InvoiceID, "إلغاء متزامن مع مرتجع")
		}()
		close(start)
		wg.Wait()

		// Invariants, whichever side won the race:
		// - the cancel always succeeds (a return landing first only
		//   shrinks its net refund; a cancel landing first refuses
		//   the return as "invoice canceled");
		// - stock ends exactly at pre-sale;
		// - exactly one cancel refund leg, for the net cash still
		//   held: full sale price when the return lost, half when it
		//   won.
		iterFail := ""
		if cancelErr != nil {
			iterFail = fmt.Sprintf("cancel err = %v (retErr=%v)", cancelErr, retErr)
		} else if got := m1ProductQty(t, s1, prod); got != preSaleStock {
			iterFail = fmt.Sprintf("stock = %v, want pre-sale %v (retErr=%v)", got, preSaleStock, retErr)
		} else if n, amt := r2FixCancelRefund(t, s1, res.InvoiceID); n != 1 {
			iterFail = fmt.Sprintf("cancel refund rows = %d, want 1 (retErr=%v)", n, retErr)
		} else {
			var wantRefund money.Cents
			if retErr == nil {
				wantRefund = money.Cents((saleQty-returnQty)/1000) * unitPrice
			} else {
				wantRefund = money.Cents(saleQty/1000) * unitPrice
			}
			if amt != wantRefund {
				iterFail = fmt.Sprintf("cancel refund = %v, want %v (retErr=%v)", amt, wantRefund, retErr)
			}
		}
		if iterFail != "" {
			failures++
			t.Logf("iter %d FAIL: %s", iter, iterFail)
		}
	}
	if failures > 0 {
		t.Fatalf("cancel-vs-return race: %d/30 iterations violated the invariants (see log)", failures)
	}
}

// ---- FX-C shift/sweep tests (merged from FX-C lane; FX-A tests above) ----
// r2fixInsertStale inserts one open stale shift for u by raw SQL
// (OpenShift cannot create a second open shift for the same user).
func r2fixInsertStale(t *testing.T, s *Store, u *auth.User, opening money.Cents) int64 {
	t.Helper()
	res, err := s.DB.Exec(`INSERT INTO Shifts(UserID,UserName,ShiftDate,OpenTime,Status,OpeningBalance,IsOpen,SessionCount)
		VALUES(?,?,?,?, 'Open',?,1,1)`, u.ID, u.UserName, yesterday(), Now(), int64(opening))
	if err != nil {
		t.Fatalf("insert stale shift: %v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("stale shift id: %v", err)
	}
	return id
}

// r2fixPoisonShift inserts one stale shift poisoned with a legacy
// absurd opening plus a manual CashBox 'in' row, so the checked
// AddChecked chain in shiftSummaryTx overflows on close.
func r2fixPoisonShift(t *testing.T, s *Store, u *auth.User) int64 {
	t.Helper()
	poisoned := r2fixInsertStale(t, s, u, money.Cents(math.MaxInt64-1000))
	if _, err := s.DB.Exec(`INSERT INTO CashBox(UserID,UserName,ShiftID,MovementType,Amount,Reason,MovementDate,AutoKind)
		VALUES(?,?,?,'in',5000,'manual in',?,'')`, u.ID, u.UserName, poisoned, Now()); err != nil {
		t.Fatalf("poison cashbox: %v", err)
	}
	return poisoned
}

// #7: two stale shifts, one poisoned. Correct behaviour: no error
// return, good shift closed, poisoned reported as failed (audited),
// OpenShift afterwards succeeds.
func TestR2Fix7_PoisonedShiftDoesNotBlockRollover(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := b2TestUser(t, s, "r2cash", "cashier")
	good := r2fixInsertStale(t, s, u, money.Cents(5000))
	poisoned := r2fixPoisonShift(t, s, u)
	closed, err := s.AutoCloseStaleShifts(ctx, u.ID)
	if err != nil {
		t.Fatalf("#7: rollover returned error %v (good shift must still close)", err)
	}
	if len(closed) != 1 || closed[0] != good {
		t.Fatalf("#7: closed=%v want [%d]", closed, good)
	}
	if m4ShiftIsOpen(t, s, good) {
		t.Fatal("#7: good shift must be closed")
	}
	if !m4ShiftIsOpen(t, s, poisoned) {
		t.Fatal("#7: poisoned shift must stay open (it cannot close until the data is repaired)")
	}
	// The failure is audited in the global sweep's row shape.
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM AuditLog WHERE ActionType='إغلاق شيفت' AND Notes LIKE '%فشل إغلاق الشيفت رقم ' || ? || '%'`, poisoned).Scan(&n); err != nil {
		t.Fatalf("#7: failure audit count: %v", err)
	}
	if n != 1 {
		t.Fatalf("#7: want 1 failure audit row for shift %d, got %d", poisoned, n)
	}
	// The detailed report carries the failure too.
	rep, err := s.AutoCloseStaleShiftsReport(ctx, u.ID)
	if err != nil {
		t.Fatalf("#7: report: %v", err)
	}
	if len(rep.Closed) != 0 || len(rep.Failed) != 1 || rep.Failed[0].ShiftID != poisoned {
		t.Fatalf("#7: second rollover report = %+v, want 0 closed 1 failed [%d]", rep, poisoned)
	}
	// OpenShift afterwards must succeed despite the poisoned shift.
	if _, err := s.OpenShift(ctx, u, money.Cents(1000), false); err != nil {
		t.Fatalf("#7: OpenShift after poisoned rollover: %v", err)
	}
	// The global sweep remains the backstop: it still attempts the
	// poisoned shift (nothing marks it skipped).
	rep2, err := s.CloseAllStaleShifts(ctx, false, nil)
	if err != nil {
		t.Fatalf("#7: global sweep: %v", err)
	}
	if len(rep2.Failed) != 1 || rep2.Failed[0].ShiftID != poisoned {
		t.Fatalf("#7: global sweep report = %+v, want 1 failed [%d]", rep2, poisoned)
	}
	if !m4ShiftIsOpen(t, s, poisoned) {
		t.Fatal("#7: poisoned shift must still be open after the sweep attempt")
	}
}

// #7a: the orphan guard still fires for a stale shift the rollover
// never attempted (toggle OFF) — the OpenShift exemption covers ONLY
// shifts this call's rollover tried and failed on.
func TestR2Fix7_OrphanGuardStillFiresWhenToggleOff(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "r2admin7", "admin")
	u := b2TestUser(t, s, "r2cash7", "cashier")
	if err := s.SetAutoCloseStaleShifts(ctx, admin, false); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	stale := r2fixInsertStale(t, s, u, money.Cents(5000))
	if _, err := s.OpenShift(ctx, u, money.Cents(1000), false); err == nil {
		t.Fatal("#7a: toggle OFF must still refuse to open over a stale shift")
	}
	if !m4ShiftIsOpen(t, s, stale) {
		t.Fatal("#7a: stale shift must stay open while the toggle is OFF")
	}
}

// #7: GetShiftStatus must render (not error) when the rollover hits a
// poisoned shift.
func TestR2Fix7_GetShiftStatusSurvivesPoisonedRollover(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	u := b2TestUser(t, s, "r2cash7s", "cashier")
	good := r2fixInsertStale(t, s, u, money.Cents(5000))
	_ = r2fixPoisonShift(t, s, u)
	st, err := s.GetShiftStatus(ctx, u.ID)
	if err != nil {
		t.Fatalf("#7: GetShiftStatus: %v", err)
	}
	if st == nil {
		t.Fatal("#7: GetShiftStatus returned nil status")
	}
	if m4ShiftIsOpen(t, s, good) {
		t.Fatal("#7: good shift must be closed by the status consult")
	}
}

// #9 (sweep path): a cash movement committed while the sweep is
// running must be reflected in the closed shift's stored snapshot —
// the sweep must read the summary AFTER acquiring its write lock,
// not before.
func TestR2Fix9_SweepCloseSeesCommittedCashIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r2fxc9.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open file DB: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	u := b2TestUser(t, s, "r2cash9", "cashier")
	stale, err := s.OpenShift(ctx, u, money.Cents(10000), false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m4BackdateShift(t, s, stale, yesterday())

	// Locker holds the RESERVED lock and stages a manual CashBox
	// 'in' of 5000 on the stale shift, uncommitted. The locker gets a
	// busy timeout (unlike a bare sql.Open): the sweep's TxImmediate
	// BEGIN holds SHARED while waiting for RESERVED, and a COMMIT
	// with the default zero timeout would fail SQLITE_BUSY on it
	// instead of waiting it out.
	locker, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatalf("open locker DB: %v", err)
	}
	defer locker.Close()
	locker.SetMaxOpenConns(1)
	if _, err := locker.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("BEGIN IMMEDIATE on locker: %v", err)
	}
	if _, err := locker.Exec(`INSERT INTO CashBox(UserID,UserName,ShiftID,MovementType,Amount,Reason,MovementDate,AutoKind)
		VALUES(?,?,?,'in',5000,'late cash-in',?,'')`, u.ID, u.UserName, stale, Now()); err != nil {
		t.Fatalf("locker insert: %v", err)
	}
	// Start the sweep in the background: under the pre-fix deferred
	// tx it reads the pre-commit summary (10000) then blocks on its
	// first write; under TxImmediate it blocks at BEGIN and reads
	// after the commit.
	done := make(chan *StaleShiftReport, 1)
	go func() {
		rep, err := s.CloseAllStaleShifts(ctx, false, nil)
		if err != nil {
			t.Errorf("sweep: %v", err)
		}
		done <- rep
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("sweep returned before the locker committed — the interleaving was not staged")
	default:
	}
	if _, err := locker.Exec(`COMMIT`); err != nil {
		t.Fatalf("locker COMMIT: %v", err)
	}
	select {
	case rep := <-done:
		if len(rep.Closed) != 1 || rep.Closed[0] != stale {
			t.Fatalf("sweep report = %+v, want 1 closed [%d]", rep, stale)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sweep did not return within 10s of the locker commit")
	}
	sh, err := s.GetShift(ctx, stale)
	if err != nil {
		t.Fatalf("get shift: %v", err)
	}
	if sh.IsOpen {
		t.Fatal("stale shift must be closed by the sweep")
	}
	if sh.ExpectedBalance != money.Cents(15000) {
		t.Fatalf("stored ExpectedBalance = %d, want 15000 (opening 10000 + committed CashIn 5000)", sh.ExpectedBalance)
	}
	// Shift has no CashInTotal field — read the stored column directly.
	var storedCashIn int64
	if err := s.DB.QueryRow(`SELECT CashInTotal FROM Shifts WHERE ShiftID=?`, stale).Scan(&storedCashIn); err != nil {
		t.Fatalf("stored CashInTotal: %v", err)
	}
	if storedCashIn != 5000 {
		t.Fatalf("stored CashInTotal = %d, want 5000", storedCashIn)
	}
}

// #9 (per-user rollover path): the rollover shares the sweep's window
// — its per-shift closes run under TxImmediate too, so the same
// committed-mid-rollover cash movement lands in the stored snapshot.
func TestR2Fix9_RolloverCloseSeesCommittedCashIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r2fxc9r.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open file DB: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	u := b2TestUser(t, s, "r2cash9r", "cashier")
	stale, err := s.OpenShift(ctx, u, money.Cents(10000), false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m4BackdateShift(t, s, stale, yesterday())

	// Locker: same staging as the sweep test (busy timeout included —
	// the rollover's TxImmediate BEGIN holds SHARED while waiting for
	// RESERVED, and a zero-timeout COMMIT would fail SQLITE_BUSY).
	locker, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatalf("open locker DB: %v", err)
	}
	defer locker.Close()
	locker.SetMaxOpenConns(1)
	if _, err := locker.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("BEGIN IMMEDIATE on locker: %v", err)
	}
	if _, err := locker.Exec(`INSERT INTO CashBox(UserID,UserName,ShiftID,MovementType,Amount,Reason,MovementDate,AutoKind)
		VALUES(?,?,?,'in',5000,'late cash-in',?,'')`, u.ID, u.UserName, stale, Now()); err != nil {
		t.Fatalf("locker insert: %v", err)
	}
	done := make(chan *StaleShiftReport, 1)
	go func() {
		rep, err := s.AutoCloseStaleShiftsReport(ctx, u.ID)
		if err != nil {
			t.Errorf("rollover: %v", err)
		}
		done <- rep
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("rollover returned before the locker committed — the interleaving was not staged")
	default:
	}
	if _, err := locker.Exec(`COMMIT`); err != nil {
		t.Fatalf("locker COMMIT: %v", err)
	}
	select {
	case rep := <-done:
		if len(rep.Closed) != 1 || rep.Closed[0] != stale {
			t.Fatalf("rollover report = %+v, want 1 closed [%d]", rep, stale)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("rollover did not return within 10s of the locker commit")
	}
	sh, err := s.GetShift(ctx, stale)
	if err != nil {
		t.Fatalf("get shift: %v", err)
	}
	if sh.IsOpen {
		t.Fatal("stale shift must be closed by the rollover")
	}
	if sh.ExpectedBalance != money.Cents(15000) {
		t.Fatalf("stored ExpectedBalance = %d, want 15000 (opening 10000 + committed CashIn 5000)", sh.ExpectedBalance)
	}
	// Shift has no CashInTotal field — read the stored column directly.
	var storedCashIn int64
	if err := s.DB.QueryRow(`SELECT CashInTotal FROM Shifts WHERE ShiftID=?`, stale).Scan(&storedCashIn); err != nil {
		t.Fatalf("stored CashInTotal: %v", err)
	}
	if storedCashIn != 5000 {
		t.Fatalf("stored CashInTotal = %d, want 5000", storedCashIn)
	}
}

// #10: a busy sweep reports Busy (never "no stale shifts"); the
// permission check runs before the TryLock return, so a cashier on a
// busy sweep still gets 403.
func TestR2Fix10_BusySweep(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "r2admin10", "admin")
	cash := b2TestUser(t, s, "r2cash10", "cashier")
	closeAllStaleMu.Lock()
	func() {
		defer closeAllStaleMu.Unlock()
		// Admin on a busy sweep: Busy report, nil error, nothing attempted.
		rep, err := s.CloseAllStaleShifts(ctx, true, admin)
		if err != nil {
			t.Fatalf("#10: busy manual sweep (admin): %v", err)
		}
		if !rep.Busy {
			t.Fatal("#10: busy sweep must report Busy=true")
		}
		if len(rep.Closed) != 0 || len(rep.Failed) != 0 {
			t.Fatalf("#10: busy sweep must attempt nothing, got %+v", rep)
		}
		// Cashier on a busy sweep: 403, not a Busy report.
		if _, err := s.CloseAllStaleShifts(ctx, true, cash); err == nil {
			t.Fatal("#10: cashier on a busy sweep must get 403, got nil error (empty report)")
		}
		// Auto sweep on a busy sweep: Busy too.
		rep, err = s.CloseAllStaleShifts(ctx, false, nil)
		if err != nil {
			t.Fatalf("#10: busy auto sweep: %v", err)
		}
		if !rep.Busy {
			t.Fatal("#10: busy auto sweep must report Busy=true")
		}
	}()
	// After unlock, a normal sweep works (no stale shifts → empty, not busy).
	rep, err := s.CloseAllStaleShifts(ctx, true, admin)
	if err != nil {
		t.Fatalf("#10: sweep after unlock: %v", err)
	}
	if rep.Busy {
		t.Fatal("#10: sweep after unlock must not report Busy")
	}
	if len(rep.Closed) != 0 || len(rep.Failed) != 0 {
		t.Fatalf("#10: sweep after unlock must be a no-op, got %+v", rep)
	}
}

// B-M1/B-M3: a manual sweep writes per-shift rows labelled يدوي (not
// تلقائي) with ShiftID + ShiftDate parseable, exactly one history row
// per closed shift (the summary row is not a close row), and curated
// Details (B-M2) with no raw "شيفت رقم" text.
func TestR2FixB_ManualHistoryRows(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "r2admin", "admin")
	u := b2TestUser(t, s, "r2cashB", "cashier")
	stale, _ := s.OpenShift(ctx, u, money.Cents(5000), false)
	m4BackdateShift(t, s, stale, yesterday())
	if _, err := s.CloseAllStaleShifts(ctx, true, admin); err != nil {
		t.Fatalf("manual sweep: %v", err)
	}
	entries, err := s.ListAutoCloseHistory(ctx, admin, 100)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("B: want exactly 1 history row for 1 manual close, got %d: %+v", len(entries), entries)
	}
	e := entries[0]
	if e.ShiftID != stale {
		t.Fatalf("B: row ShiftID = %d, want %d", e.ShiftID, stale)
	}
	if e.Rule != "يدوي" {
		t.Fatalf("B: per-shift row rule = %q, want يدوي", e.Rule)
	}
	if e.ShiftDate != yesterday() {
		t.Fatalf("B: per-shift row date = %q, want %s", e.ShiftDate, yesterday())
	}
	if e.UserName != u.UserName {
		t.Fatalf("B: row user = %q, want %q (shift owner)", e.UserName, u.UserName)
	}
	if strings.Contains(e.Details, "شيفت رقم") {
		t.Fatalf("B-M2: Details must not contain raw audit text, got %q", e.Details)
	}
	if !strings.Contains(e.Details, "المتوقع") || !strings.Contains(e.Details, "الفعلي") {
		t.Fatalf("B-M2: Details must preserve the money summary, got %q", e.Details)
	}
	// The manual per-shift close keeps rollover semantics: no CashBox
	// 'close' row, actual = expected, متوازن.
	if m4CashBoxCloseRows(t, s, stale) != 0 {
		t.Fatal("B-M3: manual-sweep close must post NO CashBox 'close' row")
	}
	sh, _ := s.GetShift(ctx, stale)
	if sh.ActualBalance != sh.ExpectedBalance || sh.Difference != 0 {
		t.Fatalf("B-M3: manual-sweep close must use expected as actual: %+v", sh)
	}
	if !strings.Contains(sh.Notes, "إغلاق يدوي") {
		t.Fatalf("B-M3: shift Notes must carry the يدوي flag, got %q", sh.Notes)
	}
}

// B-M1/B-M2/B-M3: a genuine auto-close still renders تلقائي with a
// curated Details column (no raw "شيفت رقم" text).
func TestR2FixB_AutoHistoryStillLabelled(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "r2adminB2", "admin")
	u := b2TestUser(t, s, "r2cashB2", "cashier")
	stale, _ := s.OpenShift(ctx, u, money.Cents(5000), false)
	m4BackdateShift(t, s, stale, yesterday())
	if _, err := s.CloseAllStaleShifts(ctx, false, nil); err != nil {
		t.Fatalf("auto sweep: %v", err)
	}
	entries, err := s.ListAutoCloseHistory(ctx, admin, 100)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("B: want 1 history row, got %+v", entries)
	}
	e := entries[0]
	if e.Rule != "تلقائي — يوم جديد" || e.ShiftID != stale || e.ShiftDate != yesterday() {
		t.Fatalf("B: auto row wrong: %+v", e)
	}
	if strings.Contains(e.Details, "شيفت رقم") {
		t.Fatalf("B-M2: Details must not contain raw audit text, got %q", e.Details)
	}
	if !strings.Contains(e.Details, "المتوقع") {
		t.Fatalf("B-M2: Details must preserve the money summary, got %q", e.Details)
	}
}
