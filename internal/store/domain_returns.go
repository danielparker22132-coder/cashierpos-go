package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
)

// ---------------------------------------------------------------- returns (R-01..R-08)

// M2 (Python returns SMART, jony 2026-11-30): return condition —
// 'good' (سليم, restocked as sellable) or 'damaged' (تالف, never
// added to sellable stock; the StockMovements 'return_damaged' row
// is the damaged-stock record).
const (
	ReturnConditionGood    = "good"
	ReturnConditionDamaged = "damaged"
)

// ReturnDebtOffsetNotes is the Notes value of the structured
// debt-offset trace rows ProcessReturn writes (one Payments row per
// debt allocation, M2-2 / Python Fix Round 1 M1). TRACE ONLY — the
// row records that part of a refund settled an invoice's debt
// instead of being paid out; it is NOT money received, so every
// generic money reader that sums Payments rows must exclude this
// Notes value (CancelCashRefundPreview, CancelInvoice's
// paidCollected, shiftSummaryTx / daily-close hasAnyPayment).
// Listing readers (GetInvoice payments, the customer statement)
// DO show it — that visibility is the point.
const ReturnDebtOffsetNotes = "خصم مرتجع من مديونية"

// ValidateReturnCondition validates a return condition value.
func ValidateReturnCondition(condition string) (string, error) {
	value := strings.TrimSpace(strings.ToLower(condition))
	if value == "" {
		return ReturnConditionGood, nil
	}
	if value == ReturnConditionGood || value == ReturnConditionDamaged {
		return value, nil
	}
	return "", errors.New("حالة المرتجع غير صحيحة")
}

// DebtAllocation is one FIFO debt-offset allocation of a return
// refund: the refund cleared Amount of this invoice's remaining.
type DebtAllocation struct {
	InvoiceID     int64
	InvoiceNumber int64
	Amount        money.Cents
	// remainingBefore is the invoice's remaining before the
	// allocation (internal: the write loop needs it).
	remainingBefore money.Cents
}

// DamagedLine is one line of a damaged return (never restocked).
type DamagedLine struct {
	ProductID   int64
	ProductName string
	Qty         money.Qty
	VoidedFree  bool
}

// ReturnLineInput is one line of a return request.
type ReturnLineInput struct {
	ProductID int64
	Qty       money.Qty // milliunits, > 0
}

// VoidedFreeLine is one bxgy free-units line voided by a return.
type VoidedFreeLine struct {
	ProductID   int64
	ProductName string
	OfferName   string
	Qty         money.Qty // milliunits
	VoidedCost  money.Cents
	// BuyPrice is the line's ORIGINAL buy price (M2-7): a voided
	// free unit restocks at the price the sale recorded, never at
	// today's Products.BuyPrice.
	BuyPrice money.Cents
}

// ReturnResult is the outcome of ProcessReturn.
type ReturnResult struct {
	TotalRefund   money.Cents
	DebtReduction money.Cents
	CashRefund    money.Cents
	NonCashRefund money.Cents
	ReturnIDs     []int64
	InvoiceID     int64
	InvoiceNumber int64
	VoidedFree    []VoidedFreeLine
	// M2: profit this return reverses (Σ refund − qty×buy), the
	// FIFO debt allocations, the return condition, and the lines
	// that came back damaged (never restocked).
	ProfitImpact    money.Cents
	DebtAllocations []DebtAllocation
	Condition       string
	DamagedLines    []DamagedLine
}

// ReturnPreview is the read-only preview of a return (M2-4): the
// exact refund, debt offset, cash-out and profit impact
// ProcessReturn would produce, computed by the SAME code — no
// writes, no shift needed.
type ReturnPreview struct {
	TotalRefund     money.Cents
	DebtReduction   money.Cents
	CashRefund      money.Cents
	NonCashRefund   money.Cents
	PaidOut         money.Cents // CashRefund + NonCashRefund: the part actually paid out to the customer
	ProfitImpact    money.Cents
	DebtAllocations []DebtAllocation
	VoidedFree      []VoidedFreeLine
	// ShiftOpen says whether a shift is open to take a paid-out
	// refund; when false and the paid-out part is > 0 the return
	// would be refused (M2-8).
	ShiftOpen     bool
	InvoiceID     int64
	InvoiceNumber int64
}

// planDebtOffsetTx plans the customer-wide FIFO debt offset (M2-2,
// Python _plan_debt_offset): the refund first clears the RETURNED
// invoice's remaining, then the customer's other open invoices
// oldest-first (InvoiceDate, InvoiceID); only the leftover after
// all their debt is cleared is paid out. Read-only: returns
// (allocations, debtReduction). The cash customer (id 1) carries
// no debt, so the offset applies only for registered customers
// (id > 1). Canceled invoices are skipped as debt targets. ANY
// positive remaining is allocated — integer cents are exact, so
// there is no sub-piastre dust to forgive.
func planDebtOffsetTx(tx *sql.Tx, invoiceID, customerID int64, totalRefund money.Cents) ([]DebtAllocation, money.Cents, error) {
	if totalRefund <= 0 || customerID <= 1 {
		return nil, 0, nil
	}
	var allocations []DebtAllocation
	leftover := totalRefund
	var invNumber, remaining int64
	if err := tx.QueryRow(`SELECT InvoiceNumber, RemainingAmount FROM Invoices WHERE InvoiceID=?`,
		invoiceID).Scan(&invNumber, &remaining); err == nil && remaining > 0 {
		take := leftover
		if take > money.Cents(remaining) {
			take = money.Cents(remaining)
		}
		if take > 0 {
			allocations = append(allocations, DebtAllocation{
				InvoiceID: invoiceID, InvoiceNumber: invNumber,
				Amount: take, remainingBefore: money.Cents(remaining),
			})
			leftover -= take
		}
	} else if err != nil && err != sql.ErrNoRows {
		return nil, 0, err
	}
	if leftover > 0 {
		rows, err := tx.Query(`SELECT InvoiceID, InvoiceNumber, RemainingAmount
			FROM Invoices WHERE CustomerID=? AND IsCanceled=0
			AND RemainingAmount > 0 AND InvoiceID != ?
			ORDER BY InvoiceDate, InvoiceID`, customerID, invoiceID)
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, num, rem int64
			if err := rows.Scan(&id, &num, &rem); err != nil {
				rows.Close()
				return nil, 0, err
			}
			take := leftover
			if take > money.Cents(rem) {
				take = money.Cents(rem)
			}
			if take <= 0 {
				continue
			}
			allocations = append(allocations, DebtAllocation{
				InvoiceID: id, InvoiceNumber: num,
				Amount: take, remainingBefore: money.Cents(rem),
			})
			leftover -= take
			if leftover <= 0 {
				break
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, 0, err
		}
	}
	debtReduction, err := money.SubChecked(totalRefund, leftover)
	if err != nil {
		return nil, 0, err
	}
	return allocations, debtReduction, nil
}

// alreadyReturnedQtyTx sums quantities already returned for one
// invoice+product.
func alreadyReturnedQtyTx(tx *sql.Tx, invoiceID, productID int64) (money.Qty, error) {
	var q sql.NullInt64
	// FX-H (L-A): wrap the SUM scan with sumScanErr, as the
	// sibling alreadyRefunded does — an integer overflow must
	// surface as clean Arabic ErrOverflow, never the raw driver
	// string.
	err := sumScanErr(tx.QueryRow(`SELECT COALESCE(SUM(Quantity),0) FROM Returns WHERE InvoiceID=? AND ProductID=?`,
		invoiceID, productID).Scan(&q))
	return money.Qty(q.Int64), err
}

type returnDetail struct {
	DetailID      int64
	ProductID     int64
	ProductName   string
	Quantity      money.Qty
	UnitPrice     money.Cents
	BuyPrice      money.Cents
	TotalPrice    money.Cents
	ItemDiscount  money.Cents
	PromoDiscount money.Cents
	// effective total for the whole line after promo + invoice discount share
	effTotal money.Cents
}

type preparedReturn struct {
	ProductID   int64
	ProductName string
	Qty         money.Qty
	UnitPrice   money.Cents // effective unit price (refund/qty)
	BuyPrice    money.Cents
	Refund      money.Cents
	VoidedQty   money.Qty
	VoidedCost  money.Cents
}

// mergeReturnLines merges duplicate lines for the same product (FIX-1 M3:
// two rows for one product in a single return must not each pass the
// sold-minus-returned check against the DB state before either is posted).
func mergeReturnLines(lines []ReturnLineInput) ([]ReturnLineInput, error) {
	merged := map[int64]money.Qty{}
	var order []int64
	for _, ln := range lines {
		if _, ok := merged[ln.ProductID]; !ok {
			order = append(order, ln.ProductID)
		}
		// R21-C-F1/F2: checked — duplicate request lines for one
		// product must refuse instead of wrapping the merged qty.
		total, err := money.AddQtyChecked(merged[ln.ProductID], ln.Qty)
		if err != nil {
			return nil, err
		}
		merged[ln.ProductID] = total
	}
	out := make([]ReturnLineInput, 0, len(order))
	for _, pid := range order {
		out = append(out, ReturnLineInput{ProductID: pid, Qty: merged[pid]})
	}
	return out, nil
}

// returnComputation is the read-only computation behind ProcessReturn
// (refund walk, cap, voided free units, customer-wide debt offset,
// profit impact) — shared by ProcessReturn and PreviewReturn, so the
// form's preview and the executed return can never drift apart
// (Python _compute_return, returns SMART). It writes nothing; the
// shift resolution is included so the preview can say whether a
// shift is open.
type returnComputation struct {
	invoiceID, invoiceNumber, customerID int64
	method                               string
	details                              []*returnDetail
	prepared                             []*preparedReturn
	totalRefund                          money.Cents
	voidedLines                          []VoidedFreeLine
	voidedByProduct                      map[int64]VoidedFreeLine
	allocations                          []DebtAllocation
	debtReduction                        money.Cents
	paidOut                              money.Cents
	cashRefund                           money.Cents
	nonCashRefund                        money.Cents
	profitImpact                         money.Cents
	shiftID                              int64
	shiftOpen                            bool
}

// computeReturnTx runs the read-only return computation inside tx.
func computeReturnTx(tx *sql.Tx, user *auth.User, invoiceID int64, lines []ReturnLineInput, method string) (*returnComputation, error) {
	// Invoice: must exist and not be canceled (R-01/R-02).
	var invNumber, customerID, remaining, netAmount int64
	var invShiftID int64
	var isCanceled int
	err := tx.QueryRow(`SELECT InvoiceNumber,CustomerID,RemainingAmount,NetAmount,IsCanceled,
		COALESCE(ShiftID,0)
		FROM Invoices WHERE InvoiceID=?`, invoiceID).
		Scan(&invNumber, &customerID, &remaining, &netAmount, &isCanceled, &invShiftID)
	if err == sql.ErrNoRows {
		return nil, errors.New("الفاتورة غير موجودة")
	}
	if err != nil {
		return nil, err
	}
	if isCanceled != 0 {
		return nil, errors.New("هذه الفاتورة ملغاة، ولا يمكن تنفيذ مرتجع عليها")
	}
	// Invoice discount + lines total (for pro-rata allocation).
	// FIX-17 SW2-H01: the allocation must subtract each discount
	// exactly once, so its base is the invoice-level discount
	// ONLY. Invoices.Discount already includes per-line item
	// discounts (domain_sales.go: Discount = totalItemDisc +
	// effInvDiscount) and InvoiceDetails.TotalPrice is already net
	// of the item discount, so adding Discount + PromoDiscount
	// subtracted every line discount twice (item discounts once
	// in TotalPrice and again inside alloc; promo discounts once
	// as d.PromoDiscount and again inside alloc). The
	// invoice-level discount is not stored separately anywhere,
	// so it is derived below as Discount − Σ(ItemDiscount).
	var storedDiscount int64
	_ = tx.QueryRow(`SELECT COALESCE(Discount,0) FROM Invoices WHERE InvoiceID=?`,
		invoiceID).Scan(&storedDiscount)
	detailRows, err := tx.Query(`SELECT DetailID,ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalPrice,ItemDiscount,PromoDiscount
		FROM InvoiceDetails WHERE InvoiceID=? ORDER BY DetailID`, invoiceID)
	if err != nil {
		return nil, err
	}
	var details []*returnDetail
	itemDiscTotal := money.Cents(0)
	for detailRows.Next() {
		var d returnDetail
		var qty, unit, buy, total, itemDisc, promo int64
		if err := detailRows.Scan(&d.DetailID, &d.ProductID, &d.ProductName, &qty, &unit, &buy, &total, &itemDisc, &promo); err != nil {
			detailRows.Close()
			return nil, err
		}
		d.Quantity = money.Qty(qty)
		d.UnitPrice = money.Cents(unit)
		d.BuyPrice = money.Cents(buy)
		d.TotalPrice = money.Cents(total)
		d.ItemDiscount = money.Cents(itemDisc)
		d.PromoDiscount = money.Cents(promo)
		itemDiscTotal += d.ItemDiscount
		details = append(details, &d)
	}
	detailRows.Close()
	if len(details) == 0 {
		return nil, errors.New("الفاتورة غير موجودة")
	}
	invDiscount := storedDiscount - int64(itemDiscTotal)
	if invDiscount < 0 {
		invDiscount = 0
	}
	// FIX-18 R18-A-M01: the invoice discount must be allocated on
	// the SAME bases the sale used — the post-line-promo line
	// totals (domain_sales.go:540-548: bases[i] = lineTotal −
	// LinePromos[i]). The old code allocated on TotalPrice
	// (gross of the line promo), so a promo line took too large
	// a share of the invoice discount and a promo-free line too
	// small a share, and partial returns under/over-refunded by
	// up to tens of cents. The stored TotalPrice is the line
	// total gross of promo and the stored PromoDiscount is the
	// line promo (+ any invoice-promo share), so base =
	// TotalPrice − PromoDiscount (floored at 0) reproduces the
	// sale base exactly when there is no invoice-level promo.
	// The shares use AllocProRata, like the sale, so the rounding
	// remainder lands on the last line with a positive base and
	// the per-line nets match the sale exactly.
	bases := make([]money.Cents, len(details))
	for i, d := range details {
		b := d.TotalPrice - d.PromoDiscount
		if b < 0 {
			b = 0
		}
		bases[i] = b
	}
	shares, err := AllocProRata(money.Cents(invDiscount), bases)
	if err != nil {
		return nil, err
	}
	for i, d := range details {
		d.effTotal = bases[i] - shares[i]
		if d.effTotal < 0 {
			d.effTotal = 0
		}
	}
	// FIX-12 SW-M05: the refund is attributed to the invoice's own
	// shift when it is still open — the drawer that actually holds
	// the sale's cash — exactly like cancel does. Only when the
	// invoice's shift is closed (or absent) do we fall back to the
	// returner's open shift. The drawer-balance gate, the CashBox
	// leg, the Returns rows and the negative-drawer alert below all
	// use this shift, so the gate checks the drawer that holds the
	// cash instead of the returner's possibly thin drawer.
	var shiftID int64
	var shiftOpen bool
	if invShiftID > 0 {
		if err := tx.QueryRow(`SELECT ShiftID FROM Shifts WHERE ShiftID=? AND IsOpen=1`,
			invShiftID).Scan(&shiftID); err == nil {
			shiftOpen = true
		}
	}
	if !shiftOpen {
		if sid, err := OpenShiftID(tx, user.ID); err == nil {
			shiftID, shiftOpen = sid, true
		}
	}
	// Already-refunded total (refund cap). FIX-24 lane F: the SUM
	// scan used to be swallowed (`_ =`), so on overflow the cap
	// inflated to the full net and a debt-absorbed refund posted
	// against absurd prior Returns rows. Check it via sumScanErr
	// (as the shift summary does) and refuse before any posting.
	var alreadyRefunded int64
	if err := sumScanErr(tx.QueryRow(`SELECT COALESCE(SUM(TotalRefund),0) FROM Returns WHERE InvoiceID=?`, invoiceID).Scan(&alreadyRefunded)); err != nil {
		return nil, err
	}
	refundCap := money.Cents(netAmount) - money.Cents(alreadyRefunded)
	if refundCap < 0 {
		refundCap = 0
	}
	// Prepare each requested line (cheapest effective unit first).
	var prepared []*preparedReturn
	totalRefund := money.Cents(0)
	returnedByProduct := map[int64]money.Qty{}
	for _, line := range lines {
		if line.Qty <= 0 {
			return nil, errors.New("كمية غير صحيحة")
		}
		var sold money.Qty
		var prodName string
		var firstBuy money.Cents
		var prodDetails []*returnDetail
		for _, d := range details {
			if d.ProductID == line.ProductID {
				prodDetails = append(prodDetails, d)
				// R21-C-F1/F2: checked — a stored absurd detail
				// qty must refuse the return instead of
				// wrapping the sold total.
				total, aerr := money.AddQtyChecked(sold, d.Quantity)
				if aerr != nil {
					return nil, aerr
				}
				sold = total
				if prodName == "" {
					prodName = d.ProductName
					firstBuy = d.BuyPrice
				}
			}
		}
		if len(prodDetails) == 0 {
			return nil, errors.New("الصنف غير موجود في الفاتورة")
		}
		already, err := alreadyReturnedQtyTx(tx, invoiceID, line.ProductID)
		if err != nil {
			return nil, err
		}
		available := sold - already
		if line.Qty > available {
			return nil, fmt.Errorf("لا يمكن إرجاع كمية أكبر من %s", money.FormatQty(available))
		}
		// Cheapest-first walk over the product's lines.
		sorted := append([]*returnDetail(nil), prodDetails...)
		sort.Slice(sorted, func(i, j int) bool {
			ei, ej := money.Cents(0), money.Cents(0)
			if sorted[i].Quantity > 0 {
				// R19-B-F2: checked; an overflowing unit price is
				// genuinely the largest, so it sorts last.
				if v, merr := money.MulDiv(int64(sorted[i].effTotal), 1000, int64(sorted[i].Quantity)); merr == nil {
					ei = money.Cents(v)
				} else {
					ei = money.Cents(math.MaxInt64)
				}
			}
			if sorted[j].Quantity > 0 {
				if v, merr := money.MulDiv(int64(sorted[j].effTotal), 1000, int64(sorted[j].Quantity)); merr == nil {
					ej = money.Cents(v)
				} else {
					ej = money.Cents(math.MaxInt64)
				}
			}
			return ei < ej
		})
		refund := money.Cents(0)
		consumed := already
		remainingQty := line.Qty
		for _, d := range sorted {
			eaten := consumed
			if eaten > d.Quantity {
				eaten = d.Quantity
			}
			consumed -= eaten
			rowAvail := d.Quantity - eaten
			if rowAvail <= 0 || remainingQty <= 0 {
				continue
			}
			take := remainingQty
			if take > rowAvail {
				take = rowAvail
			}
			// refund += effTotal * take / rowQty
			part, perr := money.MulDiv(int64(d.effTotal), int64(take), int64(d.Quantity))
			if perr != nil {
				return nil, perr
			}
			refund, perr = money.AddChecked(refund, money.Cents(part))
			if perr != nil {
				return nil, perr
			}
			remainingQty -= take
			if remainingQty <= 0 {
				break
			}
		}
		unitPrice := money.Cents(0)
		if line.Qty > 0 {
			uv, uerr := money.MulDiv(int64(refund), 1000, int64(line.Qty))
			if uerr != nil {
				return nil, uerr
			}
			unitPrice = money.Cents(uv)
		}
		prepared = append(prepared, &preparedReturn{
			ProductID: line.ProductID, ProductName: prodName, Qty: line.Qty,
			UnitPrice: unitPrice, BuyPrice: firstBuy, Refund: refund,
		})
		// R22-E-F1: checked — three stored absurd line refunds
		// used to wrap the total (3 x 6.1e18 -> 2), and the cap
		// check below compared the wrapped total, so it could
		// not catch the wrap. Refuse with the Arabic overflow
		// message instead of storing the wrapped total.
		total, terr := money.AddChecked(totalRefund, refund)
		if terr != nil {
			return nil, terr
		}
		totalRefund = total
		returnedByProduct[line.ProductID] += line.Qty
	}
	// Cap the refund at the goods value still refundable.
	if totalRefund > refundCap {
		excess := totalRefund - refundCap
		for i := len(prepared) - 1; i >= 0 && excess > 0; i-- {
			cut := prepared[i].Refund
			if cut > excess {
				cut = excess
			}
			prepared[i].Refund -= cut
			if prepared[i].Qty > 0 {
				uv, uerr := money.MulDiv(int64(prepared[i].Refund), 1000, int64(prepared[i].Qty))
				if uerr != nil {
					return nil, uerr
				}
				prepared[i].UnitPrice = money.Cents(uv)
			}
			excess -= cut
		}
		totalRefund = refundCap
	}
	if totalRefund <= 0 {
		// FIX-18 R18-A-L02: the quantities ARE available here —
		// the refund itself is zero (a net-0 invoice, or an
		// invoice whose refundable value is already exhausted).
		// Say so instead of claiming there is no quantity to
		// return. The "لا توجد كمية متاحة للمرتجع" message stays
		// for the genuinely out-of-quantity cases (no lines
		// requested / ProcessReturnAll with nothing left).
		if netAmount <= 0 {
			return nil, errors.New("لا يوجد مبلغ قابل للاسترداد — صافي الفاتورة صفر")
		}
		return nil, errors.New("لا يوجد مبلغ قابل للاسترداد")
	}
	// bxgy: recompute earned free units per product; the voided
	// free qty goes back to stock and is named in the result.
	var voidedLines []VoidedFreeLine
	for pid, retQty := range returnedByProduct {
		var buyQty, freeQty sql.NullInt64
		var offerName string
		err := tx.QueryRow(`SELECT BuyQty,FreeQty,OfferName FROM InvoiceOffers
			WHERE InvoiceID=? AND ProductID=? ORDER BY OfferID LIMIT 1`,
			invoiceID, pid).Scan(&buyQty, &freeQty, &offerName)
		if err != nil {
			continue // no bxgy offer on this product
		}
		if !buyQty.Valid || !freeQty.Valid || buyQty.Int64 <= 0 || freeQty.Int64 <= 0 {
			continue
		}
		var sold money.Qty
		for _, d := range details {
			if d.ProductID == pid {
				// R21-C-F1/F2: checked — same stored-qty wrap
				// as the prepare loop above.
				total, aerr := money.AddQtyChecked(sold, d.Quantity)
				if aerr != nil {
					return nil, aerr
				}
				sold = total
			}
		}
		already, err := alreadyReturnedQtyTx(tx, invoiceID, pid)
		if err != nil {
			return nil, err
		}
		keptBefore := sold - already
		keptAfter := keptBefore - retQty
		// R20-B-F2b: checked — a stored absurd X/Y must refuse
		// the return instead of voiding a wrapped free qty.
		earnedBefore, eerr := EarnedFreeUnitsChecked(keptBefore, money.Qty(buyQty.Int64), money.Qty(freeQty.Int64))
		if eerr != nil {
			return nil, eerr
		}
		earnedAfter, eerr := EarnedFreeUnitsChecked(keptAfter, money.Qty(buyQty.Int64), money.Qty(freeQty.Int64))
		if eerr != nil {
			return nil, eerr
		}
		voided := earnedBefore - earnedAfter
		if voided <= 0 {
			continue
		}
		var prodName string
		var buy money.Cents
		for _, d := range details {
			if d.ProductID == pid {
				prodName = d.ProductName
				buy = d.BuyPrice
				break
			}
		}
		voidedCost, verr := money.MulQty(buy, voided)
		if verr != nil {
			return nil, verr
		}
		voidedLines = append(voidedLines, VoidedFreeLine{
			ProductID: pid, ProductName: prodName, OfferName: offerName,
			Qty: voided, VoidedCost: voidedCost, BuyPrice: buy,
		})
	}
	voidedByProduct := map[int64]VoidedFreeLine{}
	for _, v := range voidedLines {
		voidedByProduct[v.ProductID] = v
	}

	// M2-2 (Python returns SMART): customer-wide FIFO debt offset —
	// the refund first clears the RETURNED invoice's remaining, then
	// the customer's other open invoices oldest-first; only the
	// leftover is paid out. planDebtOffsetTx reads the targets; the
	// write loop in ProcessReturn applies them. Integer cents are
	// exact, so Python's 0.01-dust forgiveness has no equivalent
	// here: every allocation is exact to the piastre.
	allocations, debtReduction, err := planDebtOffsetTx(tx, invoiceID, customerID, totalRefund)
	if err != nil {
		return nil, err
	}
	paidOut, err := money.SubChecked(totalRefund, debtReduction)
	if err != nil {
		return nil, err
	}
	cashRefund := money.Cents(0)
	nonCashRefund := money.Cents(0)
	if paidOut > 0 {
		if method == "Cash" {
			cashRefund = paidOut
		} else {
			nonCashRefund = paidOut
		}
	}
	// M2-4: profit impact — the profit this return reverses:
	// Σ(refund − qty×buy) per line, at the line's ORIGINAL buy
	// price. The voided free units' cost is NOT subtracted here
	// (Python form definition): the profit report's reversed profit
	// subtracts it separately, so the form impact and the report
	// agree once the voided recovery is accounted for there.
	profitImpact := money.Cents(0)
	for _, p := range prepared {
		cost, cerr := money.MulQty(p.BuyPrice, p.Qty)
		if cerr != nil {
			return nil, cerr
		}
		lineImpact, cerr := money.SubChecked(p.Refund, cost)
		if cerr != nil {
			return nil, cerr
		}
		profitImpact, cerr = money.AddChecked(profitImpact, lineImpact)
		if cerr != nil {
			return nil, cerr
		}
	}
	return &returnComputation{
		invoiceID: invoiceID, invoiceNumber: invNumber, customerID: customerID,
		method: method, details: details, prepared: prepared,
		totalRefund: totalRefund, voidedLines: voidedLines,
		voidedByProduct: voidedByProduct, allocations: allocations,
		debtReduction: debtReduction, paidOut: paidOut,
		cashRefund: cashRefund, nonCashRefund: nonCashRefund,
		profitImpact: profitImpact, shiftID: shiftID, shiftOpen: shiftOpen,
	}, nil
}

// ProcessReturn posts a partial or full return (R-03/R-05) with
// condition "good" (restocked as sellable). See
// ProcessReturnWithCondition.
func (s *Store) ProcessReturn(ctx context.Context, user *auth.User, invoiceID int64, lines []ReturnLineInput, reason, paymentMethod string) (*ReturnResult, error) {
	return s.ProcessReturnWithCondition(ctx, user, invoiceID, lines, reason, paymentMethod, ReturnConditionGood)
}

// ProcessReturnWithCondition posts a partial or full return (R-03/R-05), atomically:
// Returns rows + stock restock + StockMovements 'return' + debt
// reduction first (customer-wide FIFO, M2-2) + the leftover paid out
// (CashBox 'out' when the refund method is Cash and a shift is open).
// FIX-1 H6: the cash leg IS gated by the drawer balance (coordinator
// ruling — this deliberately departs from PyQt, which exempts automatic
// returns): a cash refund above the expected drawer balance is refused,
// and a paid-out refund with no open shift is refused outright (M2-8,
// any method — no unrecorded money leaves). A refund fully absorbed by
// debt (no paid-out leg) needs no shift and is allowed.
// M2-3: condition "damaged" never returns qty to sellable stock —
// the lines are recorded as StockMovements 'return_damaged' instead
// (see GetDamagedStock).
func (s *Store) ProcessReturnWithCondition(ctx context.Context, user *auth.User, invoiceID int64, lines []ReturnLineInput, reason, paymentMethod, condition string) (*ReturnResult, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermDoReturn); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, errors.New("يجب كتابة سبب المرتجع")
	}
	condition, err := ValidateReturnCondition(condition)
	if err != nil {
		return nil, err
	}
	lines, err = mergeReturnLines(lines)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errors.New("لا توجد كمية متاحة للمرتجع")
	}
	method, err := NormalizePaymentMethod(paymentMethod)
	if err != nil {
		return nil, err
	}
	var result *ReturnResult
	// M1-2: BEGIN IMMEDIATE — a return is a money mutation.
	err = s.TxImmediate(ctx, func(tx *sql.Tx) error {
		c, err := computeReturnTx(tx, user, invoiceID, lines, method)
		if err != nil {
			return err
		}
		prepared := c.prepared
		totalRefund := c.totalRefund
		voidedLines := c.voidedLines
		voidedByProduct := c.voidedByProduct
		allocations := c.allocations
		debtReduction := c.debtReduction
		paidOut := c.paidOut
		cashRefund := c.cashRefund
		nonCashRefund := c.nonCashRefund
		profitImpact := c.profitImpact
		shiftID := c.shiftID
		shiftOpen := c.shiftOpen
		details := c.details
		invNumber := c.invoiceNumber
		customerID := c.customerID
		// M2-8 (Python M10): a refund PAID OUT with no open shift is
		// refused LOUDLY, for ANY method — not Cash only. The money
		// leg cannot be posted to any shift, so refusing is safer
		// than completing a return whose money never left any
		// shift. A refund fully absorbed by debt (paidOut == 0)
		// moves no money, so it is not refused.
		if paidOut > 0 && !shiftOpen {
			return errors.New("لا يمكن تنفيذ مرتجع مدفوع بدون شيفت مفتوح — افتح شيفت أولًا")
		}
		// FIX-1 H6: gate the cash leg BEFORE posting anything (the
		// transaction rolls back on error, so no partial return lands).
		// A cash refund with no open shift is refused — cash must never
		// leave unrecorded. A refund fully absorbed by debt (cashRefund
		// == 0) needs no shift and proceeds.
		if cashRefund > 0 {
			if err := RequireDrawerBalance(tx, shiftID, cashRefund, "مرتجع"); err != nil {
				return err
			}
		}
		now := Now()
		// FIX-17 SW2-L02: stock levels before the restock, for the
		// audit detail lines below (QuantityBefore/After per returned
		// line), plus the first sale unit price per product (the
		// price actually charged before the return).
		stockBeforeReturn := map[int64]money.Qty{}
		firstUnitPrice := map[int64]money.Cents{}
		for _, d := range details {
			if _, ok := firstUnitPrice[d.ProductID]; !ok {
				firstUnitPrice[d.ProductID] = d.UnitPrice
			}
		}
		for _, p := range prepared {
			if _, ok := stockBeforeReturn[p.ProductID]; !ok {
				var q int64
				if err := tx.QueryRow(`SELECT Quantity FROM Products WHERE ProductID=?`, p.ProductID).Scan(&q); err != nil {
					return err
				}
				stockBeforeReturn[p.ProductID] = money.Qty(q)
			}
		}
		// Posting (atomic).
		result = &ReturnResult{
			TotalRefund: totalRefund, DebtReduction: debtReduction,
			CashRefund: cashRefund, NonCashRefund: nonCashRefund,
			InvoiceID: invoiceID, InvoiceNumber: invNumber,
			VoidedFree: voidedLines, ProfitImpact: profitImpact,
			DebtAllocations: allocations, Condition: condition,
		}
		damaged := condition == ReturnConditionDamaged
		movType := "return"
		if damaged {
			movType = "return_damaged"
		}
		attachedVoided := map[int64]bool{}
		// R21-C-F1/F2: post-restock stock per product, computed with
		// the same checked addition as the UPDATE above — the audit
		// QuantityAfter must never re-add the returned qty unchecked.
		restockedAfter := map[int64]money.Qty{}
		for _, p := range prepared {
			vq, vc := money.Qty(0), money.Cents(0)
			if v, ok := voidedByProduct[p.ProductID]; ok && !attachedVoided[p.ProductID] {
				vq, vc = v.Qty, v.VoidedCost
				attachedVoided[p.ProductID] = true
				p.VoidedQty, p.VoidedCost = vq, vc
			}
			shiftArg := sql.NullInt64{Valid: shiftOpen}
			if shiftOpen {
				shiftArg.Int64 = shiftID
			}
			res, err := tx.Exec(`INSERT INTO Returns(InvoiceID,ProductID,ProductName,Quantity,UnitPrice,
				BuyPrice,TotalRefund,VoidedFreeQty,VoidedFreeCost,Reason,UserID,UserName,
				ReturnDate,ReturnPaymentMethod,ShiftID,Condition,IsProcessed)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`,
				invoiceID, p.ProductID, p.ProductName, int64(p.Qty), int64(p.UnitPrice),
				int64(p.BuyPrice), int64(p.Refund), int64(vq), int64(vc),
				strings.TrimSpace(reason), user.ID, user.UserName, now, method, shiftArg, condition)
			if err != nil {
				return err
			}
			rid, err := res.LastInsertId()
			if err != nil {
				return err
			}
			result.ReturnIDs = append(result.ReturnIDs, rid)
			// Restock + movement. M2-3: a damaged line NEVER returns
			// to sellable stock — it is recorded as a
			// 'return_damaged' movement instead (the damaged-stock
			// record); the audit QuantityAfter stays at the
			// pre-return stock.
			var stockQty int64
			if err := tx.QueryRow(`SELECT Quantity FROM Products WHERE ProductID=?`, p.ProductID).Scan(&stockQty); err != nil {
				return err
			}
			if damaged {
				restockedAfter[p.ProductID] = money.Qty(stockQty)
				result.DamagedLines = append(result.DamagedLines, DamagedLine{
					ProductID: p.ProductID, ProductName: p.ProductName, Qty: p.Qty,
				})
			} else {
				// R21-C-F1/F2: checked — a stored absurd sold qty can
				// make the returned qty itself sit in the top int64
				// band, and stockQty+qty would wrap to a negative
				// stock. Refuse the whole return (tx rolls back) instead.
				newQty, aerr := money.AddQtyChecked(money.Qty(stockQty), p.Qty)
				if aerr != nil {
					return aerr
				}
				restockedAfter[p.ProductID] = newQty
				if _, err := tx.Exec(`UPDATE Products SET Quantity=? WHERE ProductID=?`,
					int64(newQty), p.ProductID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`INSERT INTO StockMovements(ProductID,MovementType,Quantity,BuyPrice,Notes,UserID,MovementDate)
				VALUES(?, ?, ?, ?, ?, ?, ?)`,
				p.ProductID, movType, int64(p.Qty), int64(p.BuyPrice),
				fmt.Sprintf("مرتجع فاتورة %d", invNumber), user.ID, now); err != nil {
				return err
			}
		}
		// PR10-L1: stamp the event id (the first Returns row's ID)
		// on every row of the event. One cash leg covers the whole
		// event and is stamped with the first row's ID, so the leg
		// names the event — but without this, later rows have no
		// leg naming them: the leg's own-row read could only see
		// row [0], and row [1]'s reverse lookup found no leg at
		// all, so a multi-line event still misdated in both
		// directions in a midnight shift when either was mangled.
		// All rows of one event share ReturnDate/ShiftID/InvoiceID
		// (same `now` above), so the first row's ID identifies the
		// event exactly; rows written before fix-10 keep
		// ReturnEventID 0 and keep the legacy fallback.
		if len(result.ReturnIDs) > 0 {
			eventID := result.ReturnIDs[0]
			args := make([]any, 0, len(result.ReturnIDs)+1)
			args = append(args, eventID)
			ph := make([]string, 0, len(result.ReturnIDs))
			for _, rid := range result.ReturnIDs {
				ph = append(ph, "?")
				args = append(args, rid)
			}
			if _, err := tx.Exec(`UPDATE Returns SET ReturnEventID=? WHERE ReturnID IN (`+strings.Join(ph, ",")+`)`, args...); err != nil {
				return err
			}
		}
		// Voided free units go back to stock with their own movement —
		// unless damaged, in which case they follow the same
		// condition (no stock back, a 'return_damaged' row instead).
		for _, v := range voidedLines {
			var stockQty int64
			if err := tx.QueryRow(`SELECT Quantity FROM Products WHERE ProductID=?`, v.ProductID).Scan(&stockQty); err != nil {
				return err
			}
			if damaged {
				result.DamagedLines = append(result.DamagedLines, DamagedLine{
					ProductID: v.ProductID, ProductName: v.ProductName,
					Qty: v.Qty, VoidedFree: true,
				})
			} else {
				// R21-C-F1/F2: checked — this is the second named site
				// of the finding: a voided free qty in the top int64
				// band (1 group x Y = 9223372036854775000) wrapped
				// stock 97000 to -9223372036854677616. The stored-grant
				// cap in EarnedFreeUnitsChecked refuses it first; this
				// checked addition is the second layer, so no path can
				// store a wrapped voided restore.
				newQty, aerr := money.AddQtyChecked(money.Qty(stockQty), v.Qty)
				if aerr != nil {
					return aerr
				}
				if _, err := tx.Exec(`UPDATE Products SET Quantity=? WHERE ProductID=?`,
					int64(newQty), v.ProductID); err != nil {
					return err
				}
			}
			// M2-7: the voided units restock at the line's ORIGINAL
			// buy price (v.BuyPrice, recorded at sale) — never at
			// today's Products.BuyPrice.
			if _, err := tx.Exec(`INSERT INTO StockMovements(ProductID,MovementType,Quantity,BuyPrice,Notes,UserID,MovementDate)
				VALUES(?, ?, ?, ?, ?, ?, ?)`,
				v.ProductID, movType, int64(v.Qty), int64(v.BuyPrice),
				fmt.Sprintf("وحدات مجانية مستردة — عرض %s - %d", v.OfferName, invNumber), user.ID, now); err != nil {
				return err
			}
		}
		// Debt reduction (M2-2): apply every FIFO allocation, then
		// write one Payments TRACE row per allocation — the row
		// records that the refund settled that invoice's debt; it
		// is NOT money received (see ReturnDebtOffsetNotes).
		if debtReduction > 0 {
			for _, a := range allocations {
				newRemaining := a.remainingBefore - a.Amount
				if newRemaining < 0 {
					newRemaining = 0
				}
				if _, err := tx.Exec(`UPDATE Invoices SET RemainingAmount=? WHERE InvoiceID=?`,
					int64(newRemaining), a.InvoiceID); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO Payments(InvoiceID,CustomerID,Amount,PaymentDate,PaymentMethod,Notes,UserID)
					VALUES(?,?,?,?,?,?,?)`,
					a.InvoiceID, customerID, int64(a.Amount), now, method, ReturnDebtOffsetNotes, user.ID); err != nil {
					return err
				}
			}
			if err := SyncCustomerBalance(tx, customerID); err != nil {
				return err
			}
		}
		// Paid-out leg: negative Payments row (the refund ledger).
		if paidOut > 0 {
			if _, err := tx.Exec(`INSERT INTO Payments(InvoiceID,CustomerID,Amount,PaymentDate,PaymentMethod,Notes,UserID)
				VALUES(?,?,?,?,?,'مرتجع',?)`,
				invoiceID, customerID, int64(-paidOut), now, method, user.ID); err != nil {
				return err
			}
		}
		// Cash leg: CashBox 'out'. Reached only when a shift is open
		// and the drawer gate above passed (FIX-1 H6).
		// PR9-L1/PR10-L1: the leg is stamped with the event's first
		// Returns row (ReturnID). One leg covers the whole return
		// event and every row of the event shares ReturnDate, ShiftID
		// and InvoiceID (same `now` above), so the first row's ID
		// identifies the event — and every row now carries it as
		// ReturnEventID, so returnLegDay can read the event's day
		// through any of its rows and returnsRowDay can read its own
		// leg's date back. A leg with no Returns rows (cannot happen
		// when cashRefund > 0) keeps ReturnID 0 and keeps the legacy
		// fallback.
		if cashRefund > 0 {
			firstReturnID := int64(0)
			if len(result.ReturnIDs) > 0 {
				firstReturnID = result.ReturnIDs[0]
			}
			if _, err := tx.Exec(`INSERT INTO CashBox(UserID,UserName,ShiftID,MovementType,Amount,Reason,MovementDate,AutoKind,RefInvoiceID,ReturnID)
				VALUES(?,?,?, 'out', ?, ?, ?,'return',?,?)`,
				user.ID, user.UserName, shiftID, int64(cashRefund),
				fmt.Sprintf("مرتجع فاتورة %d - %s", invNumber, PaymentMethodArabic(method)), now, invoiceID, firstReturnID); err != nil {
				return err
			}
		}
		// Drawer-negative alert: an automatic return never silently
		// drives the drawer below zero.
		if shiftOpen && cashRefund > 0 {
			sum, err := shiftSummaryTx(tx, shiftID)
			if err != nil {
				return err
			}
			if sum.ExpectedBalance < 0 {
				msg := fmt.Sprintf("تنبيه: رصيد الدرج أصبح سالباً (%s) بعد مرتجع فاتورة %d — المرتجع أعاد نقداً أكثر مما في الدرج",
					money.FormatEGP(sum.ExpectedBalance), invNumber)
				if _, err := tx.Exec(`INSERT INTO AuditAlerts(UserName,AlertType,AlertMessage,AlertValue,AlertDate)
					VALUES(?, 'تحذير', ?, ?, ?)`,
					user.UserName, msg, int64(sum.ExpectedBalance), now); err != nil {
					return err
				}
			}
		}
		// Audit.
		detail := fmt.Sprintf("مرتجع فاتورة %d: قيمة المرتجع %s", invNumber, money.FormatEGP(totalRefund))
		if len(voidedLines) > 0 {
			parts := make([]string, 0, len(voidedLines))
			for _, v := range voidedLines {
				parts = append(parts, fmt.Sprintf("%s ×%s (عرض %s)", v.ProductName, money.FormatQty(v.Qty), v.OfferName))
			}
			detail += " — وحدات مجانية مستردة (تُسلَّم للكاشير): " + strings.Join(parts, "، ")
		}
		if len(allocations) > 0 {
			parts := make([]string, 0, len(allocations))
			for _, a := range allocations {
				parts = append(parts, fmt.Sprintf("فاتورة %d: %s", a.InvoiceNumber, money.FormatEGP(a.Amount)))
			}
			detail += " — خُصم من مديونية العميل: " + money.FormatEGP(debtReduction) + " (" + strings.Join(parts, "، ") + ")"
		}
		if damaged {
			var damagedQty money.Qty
			for _, d := range result.DamagedLines {
				damagedQty += d.Qty
			}
			detail += fmt.Sprintf(" — الحالة: تالف — الكمية التالفة: %s", money.FormatQty(damagedQty))
		}
		detail += fmt.Sprintf(" — تأثير المرتجع على الربح: %s", money.FormatEGP(profitImpact))
		invNum := invNumber
		if err := AuditTx(tx, user.ID, user.UserName, "مرتجع", "مبيعات", &invNum, invoiceID, customerID, "", detail); err != nil {
			return err
		}
		// FIX-17 SW2-L02 (return half): per-line audit detail rows,
		// mirroring the sale path (domain_sales.go FIX-12 SW-M09), so
		// the audit detail page shows qty/price before-after per
		// returned line instead of "لا توجد بنود تفصيلية لهذا السجل".
		// QuantityBefore is the pre-return stock, QuantityAfter is
		// before + returned qty on this line (voided free units, if
		// any, are a separate restock and are named in the audit
		// note above); PriceBefore is the unit price charged at sale,
		// PriceAfter the effective refund unit price, LineTotal the
		// refund for the line.
		var returnLogID int64
		if err := tx.QueryRow(`SELECT LogID FROM AuditLog WHERE ActionType='مرتجع' AND InvoiceID=? ORDER BY LogID DESC LIMIT 1`, invoiceID).Scan(&returnLogID); err == nil {
			for _, p := range prepared {
				before := stockBeforeReturn[p.ProductID]
				if err := insertAuditDetailTx(tx, returnLogID, AuditDetail{
					ProductID: p.ProductID, ProductName: p.ProductName,
					QuantityBefore: before, QuantityAfter: restockedAfter[p.ProductID], QuantityChange: p.Qty,
					PriceBefore: firstUnitPrice[p.ProductID], PriceAfter: p.UnitPrice,
					LineTotal: p.Refund,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ProcessReturnAll returns every line with available qty (R-04),
// with condition "good". See ProcessReturnAllWithCondition.
func (s *Store) ProcessReturnAll(ctx context.Context, user *auth.User, invoiceID int64, reason, paymentMethod string) (*ReturnResult, error) {
	return s.ProcessReturnAllWithCondition(ctx, user, invoiceID, reason, paymentMethod, ReturnConditionGood)
}

// ProcessReturnAllWithCondition returns every line with available qty
// (R-04) under the given condition (M2-3: "damaged" never restocks).
func (s *Store) ProcessReturnAllWithCondition(ctx context.Context, user *auth.User, invoiceID int64, reason, paymentMethod, condition string) (*ReturnResult, error) {
	var lines []ReturnLineInput
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT ProductID, Quantity FROM InvoiceDetails WHERE InvoiceID=?`, invoiceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		seen := map[int64]money.Qty{}
		var order []int64
		for rows.Next() {
			var pid int64
			var qty int64
			if err := rows.Scan(&pid, &qty); err != nil {
				return err
			}
			if _, ok := seen[pid]; !ok {
				order = append(order, pid)
			}
			// R21-C-F1/F2: checked — a stored absurd detail qty
			// must refuse the return-all instead of wrapping the
			// sold total it derives the available qty from.
			total, aerr := money.AddQtyChecked(seen[pid], money.Qty(qty))
			if aerr != nil {
				return aerr
			}
			seen[pid] = total
		}
		for _, pid := range order {
			already, err := alreadyReturnedQtyTx(tx, invoiceID, pid)
			if err != nil {
				return err
			}
			if avail := seen[pid] - already; avail > 0 {
				lines = append(lines, ReturnLineInput{ProductID: pid, Qty: avail})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errors.New("لا توجد كمية متاحة للمرتجع")
	}
	return s.ProcessReturnWithCondition(ctx, user, invoiceID, lines, reason, paymentMethod, condition)
}

// PreviewReturn returns the read-only preview of a return (M2-4):
// the exact refund, debt offset, cash-out and profit impact
// ProcessReturn would produce, computed by the SAME code — no
// writes, no shift needed. Permission: do_return, like the return
// itself (a preview that could never post must not show a net).
func (s *Store) PreviewReturn(ctx context.Context, user *auth.User, invoiceID int64, lines []ReturnLineInput, paymentMethod string) (*ReturnPreview, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermDoReturn); err != nil {
		return nil, err
	}
	var err error
	lines, err = mergeReturnLines(lines)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errors.New("لا توجد كمية متاحة للمرتجع")
	}
	method, err := NormalizePaymentMethod(paymentMethod)
	if err != nil {
		return nil, err
	}
	var preview *ReturnPreview
	// A plain (deferred) tx: the computation only reads.
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		c, err := computeReturnTx(tx, user, invoiceID, lines, method)
		if err != nil {
			return err
		}
		preview = &ReturnPreview{
			TotalRefund: c.totalRefund, DebtReduction: c.debtReduction,
			CashRefund: c.cashRefund, NonCashRefund: c.nonCashRefund,
			PaidOut: c.paidOut, ProfitImpact: c.profitImpact,
			DebtAllocations: c.allocations,
			VoidedFree:      c.voidedLines, ShiftOpen: c.shiftOpen,
			InvoiceID: invoiceID, InvoiceNumber: c.invoiceNumber,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return preview, nil
}

// ---------------------------------------------------------------- return analytics (R-07)

// ReturnByProduct is one row of the by-product breakdown.
type ReturnByProduct struct {
	ProductID   int64
	ProductName string
	Count       int
	Qty         money.Qty
	TotalValue  money.Cents
	LostProfit  money.Cents
	// DamagedQty is the qty of this product returned damaged in
	// the period (M2-5: the "تالف" column of the by-product tab).
	DamagedQty money.Qty
}

// ReturnByUser is one row of the by-user breakdown.
type ReturnByUser struct {
	UserName   string
	Count      int
	TotalValue money.Cents
	LostProfit money.Cents
}

// ReturnByReason is one row of the by-reason breakdown (M2-5,
// Python _load_by_reason): the recorded reason is REQUIRED at
// return time, so every row has one; the most common reason
// surfaces first.
type ReturnByReason struct {
	Reason     string
	Count      int
	Qty        money.Qty
	TotalValue money.Cents
}

// ReturnsAnalytics is the returns analytics report (Admin/Manager).
type ReturnsAnalytics struct {
	From       string
	To         string
	Count      int
	TotalValue money.Cents
	LostProfit money.Cents
	ByProduct  []*ReturnByProduct
	ByUser     []*ReturnByUser
	ByReason   []*ReturnByReason
}

// R19-B-F2: checked — a wrapped buy cost used to corrupt the analytics.
func lostProfitOf(refund money.Cents, qty money.Qty, buy money.Cents) (money.Cents, error) {
	cost, err := money.MulQty(buy, qty)
	if err != nil {
		return 0, err
	}
	// FX-J (fix round 6, L1-seams): checked — refund - cost
	// wrapped on a MaxInt64-quantity row with a negative buy
	// price (LostProfit -9214148664817921033). SubChecked
	// refuses only on true int64 overflow: a legitimate
	// negative lost profit (refund < cost) still returns
	// normally.
	return money.SubChecked(refund, cost)
}

// GetReturnsAnalytics builds the returns analytics (counts, value,
// lost profit, by product and by user). Permission:
// view_return_analysis (Admin/Manager).
func (s *Store) GetReturnsAnalytics(ctx context.Context, user *auth.User, from, to string) (*ReturnsAnalytics, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermViewReturnAnalysis); err != nil {
		return nil, err
	}
	if strings.TrimSpace(from) == "" {
		from = Today()
	}
	if strings.TrimSpace(to) == "" {
		to = Today()
	}
	rep := &ReturnsAnalytics{From: from, To: to}
	rows, err := s.DB.Query(`SELECT ProductID,ProductName,Quantity,UnitPrice,BuyPrice,TotalRefund,UserName,COALESCE(Condition,'good')
		FROM Returns WHERE substr(ReturnDate,1,10) BETWEEN ? AND ?`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byProd := map[int64]*ReturnByProduct{}
	var prodOrder []int64
	byUser := map[string]*ReturnByUser{}
	var userOrder []string
	for rows.Next() {
		var pid int64
		var name, userName, condition string
		var qty, unit, buy, refund int64
		if err := rows.Scan(&pid, &name, &qty, &unit, &buy, &refund, &userName, &condition); err != nil {
			return nil, err
		}
		lost, lerr := lostProfitOf(money.Cents(refund), money.Qty(qty), money.Cents(buy))
		if lerr != nil {
			return nil, lerr
		}
		rep.Count++
		// R22-E-F1: checked — the Go-side sums wrap silently on
		// legacy-poison rows (and, in theory, on enough absurd-value
		// app-stored rows: no price cap bounds a multi-line invoice
		// net). Refuse with the Arabic overflow message instead of
		// reporting incoherent wrapped totals. Qty was a plain
		// accumulation (FX-H2: "wrapping it needs ~9.2e10
		// rows") — wrong on absurd stored rows, where two
		// rows suffice; it is checked the same way since
		// FX-J (see the ByProduct accumulation below).
		total, terr := money.AddChecked(rep.TotalValue, money.Cents(refund))
		if terr != nil {
			return nil, terr
		}
		rep.TotalValue = total
		lostTotal, terr := money.AddChecked(rep.LostProfit, lost)
		if terr != nil {
			return nil, terr
		}
		rep.LostProfit = lostTotal
		p, ok := byProd[pid]
		if !ok {
			p = &ReturnByProduct{ProductID: pid, ProductName: name}
			byProd[pid] = p
			prodOrder = append(prodOrder, pid)
		}
		p.Count++
		// FX-J (fix round 6, L1-seams): checked — the
		// Go-side Qty accumulation wrapped on two
		// 5e18-quantity rows in different reasons (the
		// FX-H2 by-reason SUMs stay correct there; this
		// was the wrapping site). This corrects the FX-H2
		// note that the first query "needs nothing".
		// DamagedQty is checked the same way, though it
		// cannot overflow on its own: it accumulates a
		// subset of the same rows, so the Qty check on
		// the same row always refuses first.
		q, qerr := money.AddQtyChecked(p.Qty, money.Qty(qty))
		if qerr != nil {
			return nil, qerr
		}
		p.Qty = q
		if condition == ReturnConditionDamaged {
			dq, qerr := money.AddQtyChecked(p.DamagedQty, money.Qty(qty))
			if qerr != nil {
				return nil, qerr
			}
			p.DamagedQty = dq
		}
		total, terr = money.AddChecked(p.TotalValue, money.Cents(refund))
		if terr != nil {
			return nil, terr
		}
		p.TotalValue = total
		lostTotal, terr = money.AddChecked(p.LostProfit, lost)
		if terr != nil {
			return nil, terr
		}
		p.LostProfit = lostTotal
		u, ok := byUser[userName]
		if !ok {
			u = &ReturnByUser{UserName: userName}
			byUser[userName] = u
			userOrder = append(userOrder, userName)
		}
		u.Count++
		total, terr = money.AddChecked(u.TotalValue, money.Cents(refund))
		if terr != nil {
			return nil, terr
		}
		u.TotalValue = total
		lostTotal, terr = money.AddChecked(u.LostProfit, lost)
		if terr != nil {
			return nil, terr
		}
		u.LostProfit = lostTotal
	}
	for _, pid := range prodOrder {
		rep.ByProduct = append(rep.ByProduct, byProd[pid])
	}
	for _, name := range userOrder {
		rep.ByUser = append(rep.ByUser, byUser[name])
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// MaxOpenConns(1): close the first rows before the second query.
	rows.Close()
	// M2-5: by reason (Python _load_by_reason) — most common first.
	// FX-H2: wrap all three error returns with sumScanErr — under
	// modernc a multi-row SUM overflow surfaces at Query time, not
	// Scan (FX-H's retRows finding), so the Query error is the
	// operative wrap; Scan + rows.Err() cover drivers that report
	// it there. An overflow must surface as clean Arabic
	// ErrOverflow, never the raw driver string.
	rrows, err := s.DB.Query(`SELECT COALESCE(NULLIF(Reason,''),'(بدون سبب)'),
		COUNT(*), COALESCE(SUM(Quantity),0), COALESCE(SUM(TotalRefund),0)
		FROM Returns WHERE substr(ReturnDate,1,10) BETWEEN ? AND ?
		GROUP BY Reason ORDER BY COUNT(*) DESC, SUM(TotalRefund) DESC`, from, to)
	if err := sumScanErr(err); err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		var r ReturnByReason
		var qty, refund int64
		if err := sumScanErr(rrows.Scan(&r.Reason, &r.Count, &qty, &refund)); err != nil {
			return nil, err
		}
		r.Qty = money.Qty(qty)
		r.TotalValue = money.Cents(refund)
		rep.ByReason = append(rep.ByReason, &r)
	}
	if err := sumScanErr(rrows.Err()); err != nil {
		return nil, err
	}
	return rep, nil
}

// ReturnAnalysisCSV renders the returns analytics as CSV (Arabic
// headers). The name matches what B4's dashboard calls (reports.go).
func (s *Store) ReturnAnalysisCSV(ctx context.Context, user *auth.User, from, to string) (string, error) {
	rep, err := s.GetReturnsAnalytics(ctx, user, from, to)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("المنتج,عدد المرتجعات,الكمية,تالف,قيمة المرتجعات (قرش),الربح المفقود (قرش)\n")
	for _, p := range rep.ByProduct {
		fmt.Fprintf(&b, "%s,%d,%d,%d,%d,%d\n", strings.ReplaceAll(p.ProductName, ",", "،"),
			p.Count, int64(p.Qty), int64(p.DamagedQty), int64(p.TotalValue), int64(p.LostProfit))
	}
	b.WriteString("الكاشير,عدد المرتجعات,قيمة المرتجعات (قرش),الربح المفقود (قرش)\n")
	for _, u := range rep.ByUser {
		fmt.Fprintf(&b, "%s,%d,%d,%d\n", strings.ReplaceAll(u.UserName, ",", "،"),
			u.Count, int64(u.TotalValue), int64(u.LostProfit))
	}
	b.WriteString("السبب,عدد المرتجعات,الكمية,قيمة المرتجعات (قرش)\n")
	for _, r := range rep.ByReason {
		fmt.Fprintf(&b, "%s,%d,%d,%d\n", strings.ReplaceAll(r.Reason, ",", "،"),
			r.Count, int64(r.Qty), int64(r.TotalValue))
	}
	fmt.Fprintf(&b, "الإجمالي,%d,,%d,%d\n", rep.Count, int64(rep.TotalValue), int64(rep.LostProfit))
	return b.String(), nil
}

// ReturnRow is one row of the returns list.
type ReturnRow struct {
	ReturnID            int64
	InvoiceID           int64
	InvoiceNumber       int64
	ProductID           int64
	ProductName         string
	Qty                 money.Qty
	UnitPrice           money.Cents
	TotalRefund         money.Cents
	VoidedFreeQty       money.Qty
	VoidedFreeCost      money.Cents
	Reason              string
	UserName            string
	ReturnDate          string
	ReturnPaymentMethod string
	Condition           string
}

// ListReturns lists returns in a date range (newest first).
// FIX-2 M-4: reading the list requires do_return, the same permission
// the /returns page and /api/returns demand — the service layer and the
// HTTP layer no longer disagree about who may read returns.
func (s *Store) ListReturns(ctx context.Context, user *auth.User, from, to string) ([]*ReturnRow, error) {
	if err := requireUser(user, rbac.PermDoReturn); err != nil {
		return nil, err
	}
	if strings.TrimSpace(from) == "" {
		from = Today()
	}
	if strings.TrimSpace(to) == "" {
		to = Today()
	}
	rows, err := s.DB.Query(`SELECT r.ReturnID, r.InvoiceID, COALESCE(i.InvoiceNumber,0),
		r.ProductID, r.ProductName, r.Quantity, r.UnitPrice, r.TotalRefund,
		r.VoidedFreeQty, r.VoidedFreeCost, r.Reason, r.UserName, r.ReturnDate, r.ReturnPaymentMethod,
		COALESCE(r.Condition,'good')
		FROM Returns r LEFT JOIN Invoices i ON i.InvoiceID=r.InvoiceID
		WHERE substr(r.ReturnDate,1,10) BETWEEN ? AND ? ORDER BY r.ReturnDate DESC, r.ReturnID DESC`,
		from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ReturnRow
	for rows.Next() {
		var r ReturnRow
		var qty, unit, refund, vq, vc int64
		if err := rows.Scan(&r.ReturnID, &r.InvoiceID, &r.InvoiceNumber, &r.ProductID,
			&r.ProductName, &qty, &unit, &refund, &vq, &vc, &r.Reason, &r.UserName,
			&r.ReturnDate, &r.ReturnPaymentMethod, &r.Condition); err != nil {
			return nil, err
		}
		r.Qty = money.Qty(qty)
		r.UnitPrice = money.Cents(unit)
		r.TotalRefund = money.Cents(refund)
		r.VoidedFreeQty = money.Qty(vq)
		r.VoidedFreeCost = money.Cents(vc)
		out = append(out, &r)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- damaged stock (M2-6)

// DamagedStockRow is one product's damaged stock on hand.
type DamagedStockRow struct {
	ProductID   int64
	ProductName string
	Qty         money.Qty   // milliunits on hand
	Value       money.Cents // at the recorded (original) buy prices
}

// GetDamagedStock lists damaged returns on hand (M2-6, Python
// get_damaged_stock): the 'return_damaged' StockMovements rows —
// goods that came back damaged and are NOT in sellable
// Products.Quantity — MINUS the 'damaged_disposal' rows written
// off via DisposeDamagedStock. Per product: qty + value at the
// recorded (original) buy price, integer cents only (no floats).
// productID 0 = all products. Only products with qty > 0 on hand
// are listed. Permission: do_return (same readers as the returns
// list).
func (s *Store) GetDamagedStock(ctx context.Context, user *auth.User, productID int64) ([]*DamagedStockRow, error) {
	if err := requireUser(user, rbac.PermDoReturn); err != nil {
		return nil, err
	}
	query := `SELECT m.ProductID, COALESCE(p.ProductName,''), m.MovementType, m.Quantity, m.BuyPrice
		FROM StockMovements m LEFT JOIN Products p ON p.ProductID=m.ProductID
		WHERE m.MovementType IN ('return_damaged','damaged_disposal')`
	var args []any
	if productID > 0 {
		query += ` AND m.ProductID=?`
		args = append(args, productID)
	}
	query += ` ORDER BY m.ProductID, m.MovementID`
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byProd := map[int64]*DamagedStockRow{}
	var order []int64
	for rows.Next() {
		var pid int64
		var name, movType string
		var qty, buy int64
		if err := rows.Scan(&pid, &name, &movType, &qty, &buy); err != nil {
			return nil, err
		}
		r, ok := byProd[pid]
		if !ok {
			r = &DamagedStockRow{ProductID: pid, ProductName: name}
			byProd[pid] = r
			order = append(order, pid)
		}
		sign := money.Qty(1)
		if movType == "damaged_disposal" {
			sign = -1
		}
		r.Qty += sign * money.Qty(qty)
		v, verr := money.MulQty(money.Cents(buy), money.Qty(qty))
		if verr != nil {
			return nil, verr
		}
		if sign < 0 {
			v = -v
		}
		total, terr := money.AddChecked(r.Value, v)
		if terr != nil {
			return nil, terr
		}
		r.Value = total
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []*DamagedStockRow
	for _, pid := range order {
		if r := byProd[pid]; r.Qty > 0 {
			out = append(out, r)
		}
	}
	return out, nil
}

// DamagedDisposalResult is the outcome of DisposeDamagedStock.
type DamagedDisposalResult struct {
	ProductID      int64
	ProductName    string
	Qty            money.Qty
	UnitValue      money.Cents
	Value          money.Cents
	RemainingQty   money.Qty
	RemainingValue money.Cents
}

// DisposeDamagedStock writes off damaged stock (M2-6, Python Fix
// Round 1 L5-A): damaged goods are a dead end — they never go back
// to sellable stock, and until now GetDamagedStock only ever grew.
// This records the disposal as a 'damaged_disposal' StockMovements
// row (shown as "إتلاف تالف" in the stock ledger) so
// GetDamagedStock reports what is still physically on hand. The
// disposed value is the on-hand average unit value (damaged value /
// damaged qty, money-rounded), so the remaining value stays
// proportional. Requires the stock-adjustment permission
// (adjust_stock: Admin/Manager/Warehouse) and a reason; the qty
// must not exceed the damaged qty on hand. Never touches
// Products.Quantity (damaged goods were never in it).
func (s *Store) DisposeDamagedStock(ctx context.Context, user *auth.User, productID int64, qty money.Qty, reason string) (*DamagedDisposalResult, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	if err := rbac.Require(user.Role, rbac.PermAdjustStock); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("سبب الإتلاف مطلوب")
	}
	if qty <= 0 {
		return nil, errors.New("كمية الإتلاف يجب أن تكون أكبر من صفر")
	}
	var result *DamagedDisposalResult
	// M1-2: BEGIN IMMEDIATE — a stock write is a money mutation.
	err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
		var productName string
		if err := tx.QueryRow(`SELECT ProductName FROM Products WHERE ProductID=?`, productID).Scan(&productName); err == sql.ErrNoRows {
			return errors.New("الصنف غير موجود")
		} else if err != nil {
			return err
		}
		onHand, err := s.damagedStockTx(tx, productID)
		if err != nil {
			return err
		}
		if qty > onHand.Qty {
			return errors.New("كمية الإتلاف أكبر من التالف الموجود")
		}
		unitValue := money.Cents(0)
		if onHand.Qty > 0 {
			uv, uerr := money.MulDivRound(int64(onHand.Value), 1000, int64(onHand.Qty))
			if uerr != nil {
				return uerr
			}
			unitValue = money.Cents(uv)
		}
		value, verr := money.MulQty(unitValue, qty)
		if verr != nil {
			return verr
		}
		now := Now()
		if _, err := tx.Exec(`INSERT INTO StockMovements(ProductID,MovementType,Quantity,BuyPrice,Notes,UserID,MovementDate)
			VALUES(?, 'damaged_disposal', ?, ?, ?, ?, ?)`,
			productID, int64(qty), int64(unitValue),
			"إتلاف تالف — "+reason, user.ID, now); err != nil {
			return err
		}
		remValue, rerr := money.SubChecked(onHand.Value, value)
		if rerr != nil {
			return rerr
		}
		if remValue < 0 {
			remValue = 0
		}
		detail := fmt.Sprintf("إتلاف %s من %s (تالف) — السبب: %s — القيمة: %s",
			money.FormatQty(qty), productName, reason, money.FormatEGP(value))
		if err := AuditTx(tx, user.ID, user.UserName, "إتلاف تالف", "مخزون", nil, 0, 0, "", detail); err != nil {
			return err
		}
		result = &DamagedDisposalResult{
			ProductID: productID, ProductName: productName, Qty: qty,
			UnitValue: unitValue, Value: value,
			RemainingQty: onHand.Qty - qty, RemainingValue: remValue,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// damagedStockTx is the transactional read behind GetDamagedStock
// for one product (shared by DisposeDamagedStock).
func (s *Store) damagedStockTx(tx *sql.Tx, productID int64) (*DamagedStockRow, error) {
	rows, err := tx.Query(`SELECT MovementType, Quantity, BuyPrice FROM StockMovements
		WHERE ProductID=? AND MovementType IN ('return_damaged','damaged_disposal')
		ORDER BY MovementID`, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	r := &DamagedStockRow{ProductID: productID}
	for rows.Next() {
		var movType string
		var qty, buy int64
		if err := rows.Scan(&movType, &qty, &buy); err != nil {
			return nil, err
		}
		sign := money.Qty(1)
		if movType == "damaged_disposal" {
			sign = -1
		}
		r.Qty += sign * money.Qty(qty)
		v, verr := money.MulQty(money.Cents(buy), money.Qty(qty))
		if verr != nil {
			return nil, verr
		}
		if sign < 0 {
			v = -v
		}
		total, terr := money.AddChecked(r.Value, v)
		if terr != nil {
			return nil, terr
		}
		r.Value = total
	}
	return r, rows.Err()
}
