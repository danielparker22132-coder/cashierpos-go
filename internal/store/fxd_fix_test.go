// FX-D lane tests (Python → Go parity wave-1 close-out, R2 closing
// re-review money findings + seams comment finding).
//
// Pins, one per defect:
//  1. CreatePayable refuses a corrupt-negative vendor balance loudly,
//     creates no payable row and stores nothing.
//  2. The legacy repair at Open skips a negative-balance vendor's
//     payable (never added, never marked) and the open still succeeds.
//  3. CancelCashRefundPreview refuses on overflow, both the plain
//     variant and the tx variant (reached via CancelInvoice).
//  4. CancelInvoice on the same planted data returns clean Arabic
//     ErrOverflow (no raw driver string), leaves the invoice
//     un-canceled and stores nothing.
//  5. AddVendorBalance refuses a corrupt-negative stored balance
//     (negative *amounts* were already pinned by
//     TestM3_BadAmountsRefused; this pins the stored-balance path).
//
// Defect 5 (false _VENDOR_LEDGER_RANK citation) is comments-only and
// needs no test — the rank behaviour itself is unchanged and still
// covered by TestM3_LedgerRankOrdersMixedMoves.

package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"cashierpos-go/internal/money"
)

// fxdHugePayment is 6e18 cents: two rows of this size overflow int64
// when summed (2 × 6e18 = 1.2e19 > MaxInt64 9.22e18).
const fxdHugePayment = money.Cents(6000000000000000000)

func fxdVendor(t *testing.T, s *Store, ctx context.Context, name string) int64 {
	t.Helper()
	admin := b2TestUser(t, s, "fxdadmin-"+name, "admin")
	vid, err := s.CreateVendor(ctx, admin, VendorInput{Name: name})
	if err != nil {
		t.Fatalf("create vendor: %v", err)
	}
	return vid
}

func fxdPlantNegativeBalance(t *testing.T, s *Store, vendorID int64, bal money.Cents) {
	t.Helper()
	if _, err := s.DB.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, int64(bal), vendorID); err != nil {
		t.Fatalf("plant negative balance: %v", err)
	}
}

func fxdBalance(t *testing.T, s *Store, vendorID int64) money.Cents {
	t.Helper()
	var bal int64
	if err := s.DB.QueryRow(`SELECT CurrentBalance FROM Vendors WHERE VendorID=?`, vendorID).Scan(&bal); err != nil {
		t.Fatalf("vendor balance: %v", err)
	}
	return money.Cents(bal)
}

func TestFXD_CreatePayableRefusesNegativeBalance(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	admin := b2TestUser(t, s, "fxdadmin", "admin")
	vid := fxdVendor(t, s, ctx, "مورد سالب")
	fxdPlantNegativeBalance(t, s, vid, -10000)

	// Plant balance −100 (cents −10000), add payable 50 → refused.
	_, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid, Amount: 5000, Description: "مستحق اختبار"})
	if err == nil {
		t.Fatal("CreatePayable on a negative-balance vendor must be refused")
	}
	if !strings.Contains(err.Error(), "سالب") {
		t.Fatalf("error %q must name the negative balance in Arabic", err.Error())
	}
	if got := fxdBalance(t, s, vid); got != -10000 {
		t.Fatalf("balance = %v, want −10000 (unchanged)", got)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM Payables WHERE PartyID=?`, vid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("refused payable wrote %d payable rows", n)
	}
	if n := auditCount(t, s, "إضافة مستحق يدوي"); n != 0 {
		t.Fatalf("refused payable wrote %d audit rows", n)
	}

	// Healthy vendor still works (the guard must not break the path).
	vid2 := fxdVendor(t, s, ctx, "مورد سليم")
	id, err := s.CreatePayable(ctx, admin, PayableInput{Kind: "vendor", PartyID: vid2, Amount: 5000, Description: "مستحق سليم"})
	if err != nil {
		t.Fatalf("healthy CreatePayable: %v", err)
	}
	if id == 0 {
		t.Fatal("healthy CreatePayable returned id 0")
	}
	if got := fxdBalance(t, s, vid2); got != 5000 {
		t.Fatalf("healthy vendor balance = %v, want 5000", got)
	}
}

func TestFXD_RepairSkipsNegativeBalance(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "repair.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	admin := b2TestUser(t, s1, "fxdadmin", "admin")
	vid, err := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد سالب"})
	if err != nil {
		t.Fatalf("create vendor: %v", err)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Plant the pre-fix state directly: negative stored balance +
	// one open payable the repair has never seen.
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("raw open: %v", err)
	}
	if _, err := raw.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, -10000, vid); err != nil {
		t.Fatalf("plant balance: %v", err)
	}
	res, err := raw.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,Status,CreatedBy,CreatedAt)
		VALUES('vendor',?,?,5000,5000,'open','fxdadmin',?)`, vid, "مورد سالب", Now())
	if err != nil {
		t.Fatalf("plant payable: %v", err)
	}
	pid, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("payable id: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("raw close: %v", err)
	}

	// Reopen: the repair runs at Open and must succeed.
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("open with corrupt negative balance must succeed: %v", err)
	}
	if got := fxdBalance(t, s2, vid); got != -10000 {
		t.Fatalf("balance after open = %v, want −10000 (still negative)", got)
	}
	marked := false
	if err := s2.Tx(ctx, func(tx *sql.Tx) error {
		for _, id := range readRepairMarkerTx(tx).Repaired {
			if id == pid {
				marked = true
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if marked {
		t.Fatalf("payable %d must NOT be in the repair marker", pid)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// A second open re-examines it the same way: still unmarked,
	// still negative, still no crash.
	s3, err := Open(path)
	if err != nil {
		t.Fatalf("second open must succeed: %v", err)
	}
	defer s3.Close()
	if got := fxdBalance(t, s3, vid); got != -10000 {
		t.Fatalf("balance after second open = %v, want −10000", got)
	}
	marked = false
	if err := s3.Tx(ctx, func(tx *sql.Tx) error {
		for _, id := range readRepairMarkerTx(tx).Repaired {
			if id == pid {
				marked = true
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if marked {
		t.Fatalf("payable %d must still NOT be in the repair marker after the second open", pid)
	}
}

// FX-G lane test (R3 closing re-review, money finding L1 —
// observability only): a payable skipped for a NEGATIVE vendor
// balance is listed in the repair marker's
// negative_balance_skipped field, stays unmarked, and is re-examined
// on the next open — counted again (per-open recount: the list is
// rebuilt from scratch each open, so it never grows), never
// double-counted. Dangling still counts ONLY missing-vendor rows.
// Repair behaviour itself is unchanged (skip, never add, never mark,
// never fail the open); only its visibility changes. When the corrupt
// balance is fixed externally, the payable drops out of the skipped
// list on the next open and is repaired into Repaired instead.
func TestFXG_RepairMarkerNegativeBalanceSkips(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fxg.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	admin := b2TestUser(t, s1, "fxgadmin", "admin")
	vidGood, err := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد قديم"})
	if err != nil {
		t.Fatalf("create good vendor: %v", err)
	}
	vidBad, err := s1.CreateVendor(ctx, admin, VendorInput{Name: "مورد سالب"})
	if err != nil {
		t.Fatalf("create bad vendor: %v", err)
	}
	// Forge pre-fix rows directly (unmarked, balance never raised).
	if _, err := s1.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',?,?,3000,3000,'','open','قابل للإصلاح',?,?)`, vidGood, "مورد قديم", admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',9999,'مورد مفقود',7000,7000,'','open','معلّق',?,?)`, admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.DB.Exec(`INSERT INTO Payables(Kind,PartyID,PartyName,Amount,Remaining,DueDate,Status,Description,CreatedBy,CreatedAt)
		VALUES('vendor',?,?,5000,5000,'','open','رصيد سالب',?,?)`, vidBad, "مورد سالب", admin.UserName, Now()); err != nil {
		t.Fatal(err)
	}
	fxdPlantNegativeBalance(t, s1, vidBad, -10000)
	var repairableID, skippedID int64
	_ = s1.DB.QueryRow(`SELECT PayableID FROM Payables WHERE Description='قابل للإصلاح'`).Scan(&repairableID)
	_ = s1.DB.QueryRow(`SELECT PayableID FROM Payables WHERE Description='رصيد سالب'`).Scan(&skippedID)
	if err := s1.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	wantMarker := `{"repaired":[` + itoa64(repairableID) + `],"dangling":1,"negative_balance_skipped":[` + itoa64(skippedID) + `]}`
	// Open 2: the negative-balance payable is skipped (balance
	// untouched, unmarked) but now VISIBLE in the marker; the
	// dangling count is still exactly the missing-vendor row.
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("open with corrupt negative balance must succeed: %v", err)
	}
	if got := s2.GetSetting(repairMarkerKey); got != wantMarker {
		t.Fatalf("repair marker = %q, want %q", got, wantMarker)
	}
	if got := fxdBalance(t, s2, vidBad); got != -10000 {
		t.Fatalf("balance after open = %v, want −10000 (skip added nothing)", got)
	}
	if got := fxdBalance(t, s2, vidGood); got != money.Cents(3000) {
		t.Fatalf("good vendor balance = %v, want 3000 (repairable one still repaired)", got)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Open 3: per-open recount — the SAME marker, not a grown one.
	// The skipped payable appears again (once), not twice.
	s3, err := Open(path)
	if err != nil {
		t.Fatalf("second open must succeed: %v", err)
	}
	if got := s3.GetSetting(repairMarkerKey); got != wantMarker {
		t.Fatalf("second open: repair marker = %q, want %q (recount, not cumulative)", got, wantMarker)
	}
	if got := fxdBalance(t, s3, vidBad); got != -10000 {
		t.Fatalf("balance after second open = %v, want −10000", got)
	}
	if err := s3.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Fix the corrupt balance externally, then open 4: the payable
	// drops out of the skipped list and is repaired instead; the
	// field is omitted entirely (omitempty) when nothing is skipped.
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("raw open: %v", err)
	}
	if _, err := raw.Exec(`UPDATE Vendors SET CurrentBalance=? WHERE VendorID=?`, 0, vidBad); err != nil {
		t.Fatalf("fix balance: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("raw close: %v", err)
	}
	s4, err := Open(path)
	if err != nil {
		t.Fatalf("open after balance fix must succeed: %v", err)
	}
	defer s4.Close()
	wantFixed := `{"repaired":[` + itoa64(repairableID) + `,` + itoa64(skippedID) + `],"dangling":1}`
	if got := s4.GetSetting(repairMarkerKey); got != wantFixed {
		t.Fatalf("after balance fix: repair marker = %q, want %q (skipped list emptied, payable repaired)", got, wantFixed)
	}
	if got := fxdBalance(t, s4, vidBad); got != money.Cents(5000) {
		t.Fatalf("balance after fix+repair = %v, want 5000", got)
	}
}

// TestFXG_RepairMarkerOldFormatReadsAbsent pins backward
// compatibility: a pre-fix marker (no negative_balance_skipped
// field) reads as absent — nil list, not an error — per the existing
// Python SPEC decision 8 handling of unparseable/absent markers.
func TestFXG_RepairMarkerOldFormatReadsAbsent(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	defer s.Close()
	if err := s.Tx(ctx, func(tx *sql.Tx) error {
		if err := SetSettingTx(tx, repairMarkerKey, `{"repaired":[7],"dangling":1}`); err != nil {
			return err
		}
		m := readRepairMarkerTx(tx)
		if len(m.Repaired) != 1 || m.Repaired[0] != 7 {
			t.Fatalf("old marker repaired = %v, want [7]", m.Repaired)
		}
		if m.Dangling != 1 {
			t.Fatalf("old marker dangling = %d, want 1", m.Dangling)
		}
		if m.NegativeBalanceSkipped != nil {
			t.Fatalf("old marker negative_balance_skipped = %v, want nil (absent)", m.NegativeBalanceSkipped)
		}
		return nil
	}); err != nil {
		t.Fatalf("old-format marker read: %v", err)
	}
}

func fxdPoisonedSale(t *testing.T) (*Store, b1SaleEnv, *InvoiceResult, int64) {
	t.Helper()
	s := testStore(t)
	env := b1SaleEnvSetup(t, s)
	p := b1MustProduct(t, s, env.admin, "سكر")
	shiftID := b1OpenShiftFor(t, s, env.cashier)
	res := b1CashCustomerSale(t, s, env, env.cashier, p.ID, 1000)
	// Two 6e18¢ Cash rows: their int64 sum overflows.
	for i := 0; i < 2; i++ {
		if _, err := s.DB.Exec(`INSERT INTO Payments(InvoiceID,Amount,PaymentMethod,Notes,PaymentDate)
			VALUES(?,?,'Cash','',?)`, res.InvoiceID, int64(fxdHugePayment), Today()); err != nil {
			t.Fatalf("plant poison payment: %v", err)
		}
	}
	return s, env, res, shiftID
}

func TestFXD_CancelCashRefundPreviewOverflow(t *testing.T) {
	s, env, res, _ := fxdPoisonedSale(t)
	if _, err := s.CancelCashRefundPreview(env.ctx, res.InvoiceID); !errors.Is(err, money.ErrOverflow) {
		t.Fatalf("preview = %v, want ErrOverflow", err)
	}
}

func TestFXD_CancelInvoiceOverflowClean(t *testing.T) {
	s, env, res, shiftID := fxdPoisonedSale(t)
	// The tx variant (cancelCashRefundPreviewTx) must refuse too —
	// and the paidCollected SUM scan must not leak a raw driver string.
	_, err := s.CancelInvoice(env.ctx, env.admin, res.InvoiceID, "إلغاء اختبار")
	if !errors.Is(err, money.ErrOverflow) {
		t.Fatalf("cancel = %v, want clean Arabic ErrOverflow", err)
	}
	if strings.Contains(err.Error(), "SQL logic error") {
		t.Fatalf("raw driver string leaked: %q", err.Error())
	}
	// Invoice stays un-canceled, nothing stored.
	var canceled int
	if err := s.DB.QueryRow(`SELECT IsCanceled FROM Invoices WHERE InvoiceID=?`, res.InvoiceID).Scan(&canceled); err != nil {
		t.Fatal(err)
	}
	if canceled != 0 {
		t.Fatal("refused cancel must leave the invoice un-canceled")
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM CashBox WHERE ShiftID=? AND MovementType='out'`, shiftID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("refused cancel wrote %d CashBox 'out' rows", n)
	}
	if n := auditCount(t, s, "إلغاء فاتورة"); n != 0 {
		t.Fatalf("refused cancel wrote %d cancel audit rows", n)
	}
}

func TestFXD_AddVendorBalanceRefusesNegativeStoredBalance(t *testing.T) {
	s, ctx, admin, _, _, _ := m3Setup(t)
	defer s.Close()
	vid, err := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد سالب"})
	if err != nil {
		t.Fatalf("create vendor: %v", err)
	}
	fxdPlantNegativeBalance(t, s, vid, -10000)
	if _, err := s.AddVendorBalance(ctx, admin, vid, money.Cents(5000), "رصيد افتتاحي"); err == nil {
		t.Fatal("AddVendorBalance on a negative stored balance must be refused")
	}
	if got := m3Balance(t, s, vid); got != -10000 {
		t.Fatalf("balance = %v, want −10000 (unchanged)", got)
	}
	if n := m3AdjustmentCount(t, s, vid); n != 0 {
		t.Fatalf("refused add wrote %d adjustments", n)
	}
}
