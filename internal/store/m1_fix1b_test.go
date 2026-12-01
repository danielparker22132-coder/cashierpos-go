// F1B fix round (F11) tests — PurchaseInvoices.CreatedAt.
//
// F11: a purchase with a user-chosen FUTURE PurchaseDate paid TODAY
// made the vendor ledger's running balance dip negative mid-ledger:
// the payment credit (today's timestamp) sorted BEFORE the purchase
// debit (future date-only string). The fix stamps CreatedAt (Now())
// on every purchase and sorts purchase moves by it, like every other
// move kind; pre-fix rows backfill CreatedAt=PurchaseDate on open.

package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"cashierpos-go/internal/money"
)

// (a) Future-dated purchase + same-day payment: the F11 probe shape
// (purchase 1000 EGP dated +10 days, paid in full today). The
// running balance must never dip negative, the final must be exact,
// and the purchase move must read its creation timestamp (today),
// not the future business date — debit first.
func TestM1_Fix1B_FutureDatedPurchaseNoMidLedgerNegative(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد المستقبل"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(100000))
	future := time.Now().In(cairoLoc()).AddDate(0, 0, 10).Format("2006-01-02")
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid, PurchaseDate: future,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(100000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(100000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	if bal := m1VendorBalance(t, s, vid); bal != 0 {
		t.Fatalf("stored balance = %v, want 0", bal)
	}
	moves, err := vendorLedgerMoves(s.DB, vid)
	if err != nil {
		t.Fatal(err)
	}
	if len(moves) != 2 {
		t.Fatalf("moves = %d, want 2 (purchase + payment)", len(moves))
	}
	if moves[0].Kind != "purchase" || moves[1].Kind != "payment" {
		t.Fatalf("move order = %q then %q, want purchase then payment", moves[0].Kind, moves[1].Kind)
	}
	// The purchase move reads its creation timestamp, not the
	// future business date.
	if len(moves[0].Date) != 19 || moves[0].Date[:10] != Today() {
		t.Fatalf("purchase move date = %q, want a creation timestamp today (%s)", moves[0].Date, Today())
	}
	if moves[0].Date[:10] == future {
		t.Fatalf("purchase move still dated by the future PurchaseDate: %q", moves[0].Date)
	}
	for _, m := range moves {
		if m.BalanceAfter < 0 {
			t.Fatalf("mid-ledger negative running balance: %+v", m)
		}
	}
	if got := vendorLedgerFinalBalance(moves); got != 0 {
		t.Fatalf("ledger final = %v, want 0", got)
	}
	// The purchase detail page still shows the chosen business date.
	var createdAt string
	_ = s.DB.QueryRow(`SELECT CreatedAt FROM PurchaseInvoices WHERE VendorID=?`, vid).Scan(&createdAt)
	if len(createdAt) != 19 || createdAt[:10] != Today() {
		t.Fatalf("stored CreatedAt = %q, want a creation timestamp today", createdAt)
	}
}

// (b) Hand-built pre-fix DB (no CreatedAt column, no FK — the
// pre-FIX-2 shape, one-truth-consistent: vendor balance 5000 ==
// purchase remaining 5000; PaidAmount 5000 − bound payment 2000 ==
// PaidAtPurchase 3000). Opening must backfill CreatedAt from
// PurchaseDate, keep the value through the FK rebuild, and leave
// the ledger exact; a second open must change nothing.
func m1Fix1BBuildPreFixDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl := `
CREATE TABLE Vendors (
	VendorID INTEGER PRIMARY KEY AUTOINCREMENT,
	VendorName TEXT NOT NULL,
	Phone TEXT DEFAULT '',
	Address TEXT DEFAULT '',
	Notes TEXT DEFAULT '',
	CreditLimit INTEGER NOT NULL DEFAULT 0,
	CurrentBalance INTEGER NOT NULL DEFAULT 0,
	IsActive INTEGER DEFAULT 1,
	CreatedDate TEXT
);
CREATE TABLE PurchaseInvoices (
	PurchaseID INTEGER PRIMARY KEY AUTOINCREMENT,
	InvoiceNumber TEXT,
	VendorID INTEGER,
	PurchaseDate TEXT,
	TotalAmount INTEGER NOT NULL DEFAULT 0,
	PaidAmount INTEGER NOT NULL DEFAULT 0,
	RemainingAmount INTEGER NOT NULL DEFAULT 0,
	DueDate TEXT,
	PaymentMethod TEXT DEFAULT 'Cash',
	UserID INTEGER,
	UserName TEXT DEFAULT '',
	ShiftID INTEGER,
	Notes TEXT DEFAULT '',
	IsCanceled INTEGER DEFAULT 0
);
CREATE TABLE VendorPayments (
	VendorPaymentID INTEGER PRIMARY KEY AUTOINCREMENT,
	VendorID INTEGER NOT NULL,
	PurchaseID INTEGER,
	Amount INTEGER NOT NULL,
	PaymentMethod TEXT DEFAULT 'Cash',
	PaymentDate TEXT,
	UserID INTEGER,
	UserName TEXT DEFAULT '',
	ShiftID INTEGER,
	BalanceBefore INTEGER DEFAULT 0,
	BalanceAfter INTEGER DEFAULT 0,
	Notes TEXT DEFAULT '',
	FOREIGN KEY(VendorID) REFERENCES Vendors(VendorID),
	FOREIGN KEY(PurchaseID) REFERENCES PurchaseInvoices(PurchaseID)
);
CREATE TABLE AppSettings (Key TEXT PRIMARY KEY, Value TEXT);
`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("build pre-fix DDL: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO Vendors(VendorID,VendorName,CurrentBalance,CreatedDate)
		VALUES(1,'مورد قديم',5000,'2026-06-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO PurchaseInvoices(PurchaseID,InvoiceNumber,VendorID,PurchaseDate,
		TotalAmount,PaidAmount,RemainingAmount,PaymentMethod,UserName)
		VALUES(1,'PI-000001',1,'2026-06-15',10000,5000,5000,'Visa','m1admin')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO VendorPayments(VendorPaymentID,VendorID,PurchaseID,Amount,
		PaymentMethod,PaymentDate,UserName,BalanceBefore,BalanceAfter)
		VALUES(1,1,1,2000,'Visa','2026-06-15','m1admin',10000,8000)`); err != nil {
		t.Fatal(err)
	}
}

func TestM1_Fix1B_PreFixDBBackfillsCreatedAt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefix.db")
	m1Fix1BBuildPreFixDB(t, path)
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open pre-fix DB: %v", err)
	}
	var createdAt string
	if err := s.DB.QueryRow(`SELECT CreatedAt FROM PurchaseInvoices WHERE PurchaseID=1`).Scan(&createdAt); err != nil {
		t.Fatalf("CreatedAt unreadable after open: %v", err)
	}
	if createdAt != "2026-06-15" {
		t.Fatalf("CreatedAt = %q, want PurchaseDate 2026-06-15 (backfill value)", createdAt)
	}
	// The PaidAtPurchase backfill still runs on the same open.
	var pap int64
	_ = s.DB.QueryRow(`SELECT PaidAtPurchase FROM PurchaseInvoices WHERE PurchaseID=1`).Scan(&pap)
	if pap != 3000 {
		t.Fatalf("PaidAtPurchase = %d, want 3000", pap)
	}
	// The FK rebuild kept the backfilled column AND its value.
	var fk int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list('PurchaseInvoices') WHERE "table"='Vendors' AND "from"='VendorID'`).Scan(&fk)
	if fk != 1 {
		t.Fatalf("FK not added by rebuild (count=%d)", fk)
	}
	// Ledger on the backfilled row: purchase move reads the
	// date-only CreatedAt (debit-first, safe direction) — final
	// exact, no mid-ledger negative.
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	led, err := s.VendorLedger(ctx, admin, 1)
	if err != nil {
		t.Fatal(err)
	}
	if led.FinalBalance != money.Cents(5000) {
		t.Fatalf("ledger final = %v, want CurrentBalance 5000", led.FinalBalance)
	}
	for _, m := range led.Moves {
		if m.BalanceAfter < 0 {
			t.Fatalf("mid-ledger negative on backfilled row: %+v", m)
		}
	}
	// CreatePurchase works on the rebuilt table and stamps CreatedAt.
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(10000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: 1,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(1000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatalf("CreatePurchase after rebuild: %v", err)
	}
	_ = s.DB.QueryRow(`SELECT CreatedAt FROM PurchaseInvoices WHERE PurchaseID=2`).Scan(&createdAt)
	if len(createdAt) != 19 || createdAt[:10] != Today() {
		t.Fatalf("new purchase CreatedAt = %q, want a creation timestamp today", createdAt)
	}
	s.Close()
	// Second open: backfill is idempotent, values unchanged.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	_ = s2.DB.QueryRow(`SELECT CreatedAt FROM PurchaseInvoices WHERE PurchaseID=1`).Scan(&createdAt)
	if createdAt != "2026-06-15" {
		t.Fatalf("second open: CreatedAt = %q, want 2026-06-15 (backfill idempotent)", createdAt)
	}
	_ = s2.DB.QueryRow(`SELECT PaidAtPurchase FROM PurchaseInvoices WHERE PurchaseID=1`).Scan(&pap)
	if pap != 3000 {
		t.Fatalf("second open: PaidAtPurchase = %d, want 3000", pap)
	}
}

// (c) D7 +0.01 overpay: purchase 1000 EGP, general payment 1000 EGP +
// 1 piastre → stored balance clamps at 0. FX-B #8 SUPERSEDES the old
// raw −1: the displayed payment credit is capped at the running
// balance (100000), so the raw sum is exactly 0 and the final reads 0
// without the floor engaging. The final-only floor stays in the code
// for larger excesses — its load-bearing case is now pinned by
// TestFXB_LedgerOverpayBeyondOneCentNotMasked (raw −5, final 0).
func TestM1_Fix1B_OverpayOnePiastreCappedAtRunning(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد التسامح"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(100000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(100000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(100001), "Visa", ""); err != nil {
		t.Fatalf("overpay by 1 piastre: %v", err)
	}
	if bal := m1VendorBalance(t, s, vid); bal != 0 {
		t.Fatalf("stored balance = %v, want 0 (clamped)", bal)
	}
	moves, err := vendorLedgerMoves(s.DB, vid)
	if err != nil {
		t.Fatal(err)
	}
	if len(moves) != 2 {
		t.Fatalf("moves = %d, want 2", len(moves))
	}
	// FX-B #8: the displayed credit is the capped effective value,
	// so the raw sum is exactly 0 — the 1-piastre excess no longer
	// reaches the running balance at all.
	var raw money.Cents
	for _, m := range moves {
		raw += m.Debit - m.Credit
	}
	if raw != money.Cents(0) {
		t.Fatalf("ledger raw sum = %v, want 0 (FX-B #8 caps the 1-piastre excess)", raw)
	}
	if moves[1].Credit != money.Cents(100000) {
		t.Fatalf("payment move Credit = %v, want 100000 (capped from 100001)", moves[1].Credit)
	}
	if moves[0].BalanceAfter != money.Cents(100000) {
		t.Fatalf("purchase move BalanceAfter = %v, want 100000", moves[0].BalanceAfter)
	}
	if moves[1].BalanceAfter != 0 {
		t.Fatalf("last move BalanceAfter = %v, want 0 (FX-B #8 cap, not the floor)", moves[1].BalanceAfter)
	}
	if got := vendorLedgerFinalBalance(moves); got != 0 {
		t.Fatalf("ledger final = %v, want 0", got)
	}
}

// (d) Same-day purchase + payment: debit-first. Both moves carry
// today's timestamp (purchase CreatedAt, payment PaymentDate);
// same-second ties break by rank (purchase 0 < payment 3), so
// the purchase always precedes its payment and the running
// balance never dips negative.
func TestM1_Fix1B_SameDayPurchasePaymentDebitFirst(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testUser(t, s, "m1admin", "admin")
	vid, _ := s.CreateVendor(ctx, admin, VendorInput{Name: "مورد اليوم"})
	prod := testProduct(t, s, "زيت", money.Cents(1000), money.Cents(2000), money.Qty(100000))
	if _, _, err := s.CreatePurchase(ctx, admin, PurchaseInput{
		VendorID: vid,
		Lines:    []PurchaseLineInput{{ProductID: prod, Qty: money.Qty(100000), PurchasePrice: money.Cents(1000)}},
		Paid:     0, PaymentMethod: "Visa",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PayVendor(ctx, admin, vid, 0, money.Cents(100000), "Visa", ""); err != nil {
		t.Fatal(err)
	}
	moves, err := vendorLedgerMoves(s.DB, vid)
	if err != nil {
		t.Fatal(err)
	}
	if len(moves) != 2 {
		t.Fatalf("moves = %d, want 2", len(moves))
	}
	if moves[0].Kind != "purchase" || moves[1].Kind != "payment" {
		t.Fatalf("move order = %q then %q, want purchase then payment (debit-first)", moves[0].Kind, moves[1].Kind)
	}
	if len(moves[0].Date) != 19 || moves[0].Date[:10] != Today() {
		t.Fatalf("purchase move date = %q, want a creation timestamp today", moves[0].Date)
	}
	for _, m := range moves {
		if m.BalanceAfter < 0 {
			t.Fatalf("mid-ledger negative running balance: %+v", m)
		}
	}
	if got := vendorLedgerFinalBalance(moves); got != 0 {
		t.Fatalf("ledger final = %v, want 0", got)
	}
}
