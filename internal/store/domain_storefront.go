// domain_storefront.go — public customer storefront (store layer only).
//
// Architecture rule (§0/§9): the store reads LIVE from the SAME tables
// as the dashboard — no duplicated catalog, no cache. Every function
// below issues a fresh DB read per call, so a dashboard product add /
// price change / stock change / promo create / deactivate shows in the
// store on the next request with no restart and no invalidation step.
//
// Public callers have no *auth.User, so none of these functions takes
// one. They never return cost/stock internals: ListStoreProducts
// returns only the fields a customer may see (no BuyPrice /
// WholesalePrice / BulkPrice / Supplier / stock quantities).
//
// Money: integer cents everywhere (money.Cents); quantities are
// milliunits (money.Qty). No float on any money path. A client-supplied
// price or total is NEVER trusted — checkout reprices every line from
// the live retail price and computes the total server-side.
package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// StorefrontCreatedBy marks orders placed by a public storefront
// customer (DECISIONS Q3).
const StorefrontCreatedBy = "storefront"

// FreeDeliveryThreshold is the reference's free-delivery threshold
// (R1 §5): a cart whose post-promo items total reaches 200 EGP pays
// no delivery fee on any zone. The fee-0 نجع حمادي zone stays 0
// regardless — the rule only ever zeroes a positive fee.
const FreeDeliveryThreshold money.Cents = 20000

// NoZoneActiveMsg is the reference's wording when the admin has
// activated no delivery zone at all (R1 §6, D4): checkout is blocked.
const NoZoneActiveMsg = "التوصيل غير متاح حالياً — لم يفعّل المدير أي منطقة توصيل بعد، فلا يمكن تأكيد الطلب."

// Store payment methods (Lane B, D5): Cash plus the two e-payment
// methods. Anything else is refused server-side.
const (
	PayMethodCash         = "Cash"
	PayMethodInstaPay     = "InstaPay"
	PayMethodVodafoneCash = "VodafoneCash"
)

func validStorePaymentMethod(m string) bool {
	switch m {
	case PayMethodCash, PayMethodInstaPay, PayMethodVodafoneCash:
		return true
	}
	return false
}

func isStoreEPayment(m string) bool {
	return m == PayMethodInstaPay || m == PayMethodVodafoneCash
}

// StoreProduct is one catalog row as a customer may see it. It carries
// no cost price, no supplier and no wholesale/bulk price — only the
// display fields the store template / public JSON need.
//
// Lane B (D1/D2/D9): the reference shows exact stock counts and the
// per-product minimum quantity, so StockQty and MinQuantity are
// exposed here on purpose (D1 overrides the earlier stock-leak
// caution for the store). StockQty is the live stock in milliunits;
// ImageURL is "" when the admin set no photo (no fallback image).
type StoreProduct struct {
	ID            int64
	Name          string
	Category      string
	Unit          string
	RetailPrice   money.Cents // live retail price (قطاعي)
	DisplayPrice  money.Cents // price after the best per-product promo (== RetailPrice when none)
	OriginalPrice money.Cents // == RetailPrice; kept so templates need no arithmetic
	OfferName     string      // "" when no per-product promo applies
	IsOffer       bool
	ImageURL      string
	Barcode       string
	StockQty      money.Qty // live stock, milliunits (D1: shown exactly)
	MinQuantity   money.Qty // per-product minimum order qty, milliunits (D9); 0 = unset
	MinQtyUnits   int64      // MinQuantity in whole units (0 when < 1 unit — the store sells whole units only)
}

// ListStoreProducts returns the public catalog: fresh DB read per call
// (no cache). Filters: active only, not expired (ExpiryDate == "" or
// >= Today()), weighted (scale) products excluded (DECISIONS Q6 — v1
// has no kg pricing). M8: demo rows (IsDemo=1) are test data and are
// NEVER in the public catalog. Stock-0 products ARE included (F11, fix lane
// FA): they render «نفذت الكمية» + a disabled Add button; checkout
// still refuses them (CreatePublicOnlineOrder). Ordered by name, as
// ListProducts is.
func (s *Store) ListStoreProducts(ctx context.Context) ([]*StoreProduct, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT ProductID,ProductName,Category,Unit,RetailPrice,
		ImageURL,Barcode,Quantity,MinQuantity
		FROM Products
		WHERE IsActive=1 AND IsWeighted=0 AND IsDemo=0
			AND (ExpiryDate IS NULL OR ExpiryDate='' OR substr(ExpiryDate,1,10)>=?)
		ORDER BY ProductName`, Today())
	if err != nil {
		return nil, err
	}
	type rawProduct struct {
		id       int64
		name     string
		category string
		unit     string
		retail   money.Cents
		imageURL string
		barcode  string
		stock    money.Qty
		minQty   money.Qty
	}
	var raw []rawProduct
	for rows.Next() {
		var r rawProduct
		var name, category, unit, imageURL, barcode sql.NullString
		var retail, stock, minQty int64
		if err := rows.Scan(&r.id, &name, &category, &unit, &retail, &imageURL, &barcode, &stock, &minQty); err != nil {
			rows.Close()
			return nil, err
		}
		r.name = name.String
		r.category = category.String
		r.unit = unit.String
		r.retail = money.Cents(retail)
		r.imageURL = imageURL.String
		r.barcode = barcode.String
		r.stock = money.Qty(stock)
		r.minQty = money.Qty(minQty)
		raw = append(raw, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	// One fresh offer load for the whole catalog — not a cache: the
	// offers are read from the DB on every call and discarded after.
	offers, err := s.liveStoreOffers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*StoreProduct, 0, len(raw))
	for _, r := range raw {
		p := &Product{ID: r.id, Name: r.name, Category: r.category, RetailPrice: r.retail}
		display, _, offer, err := displayPriceForOffers(p, offers)
		if err != nil {
			return nil, err
		}
		sp := &StoreProduct{ID: r.id, Name: r.name, Category: r.category, Unit: r.unit,
			RetailPrice: r.retail, DisplayPrice: display, OriginalPrice: r.retail,
			ImageURL: r.imageURL, Barcode: r.barcode, StockQty: r.stock, MinQuantity: r.minQty,
			MinQtyUnits: int64(r.minQty / money.OneUnit)}
		if offer != nil {
			sp.OfferName = offer.Name
			sp.IsOffer = true
		}
		out = append(out, sp)
	}
	return out, nil
}

// BestsellerProductIDs ranks products by NET units sold — units sold on
// non-canceled invoices minus units returned on non-canceled invoices
// (B-M3: returns on a canceled invoice do not subtract) — most-sold
// first, capped at limit. Ties break by ProductID desc, so the order
// is deterministic across calls (B-L3). It is the public home page's "الأكثر مبيعاً"
// ranking (lane S1). Unlike TopProducts it takes no *auth.User: the
// public storefront has none, and it returns only product IDs (a public
// aggregate — no revenue, profit, customer or invoice data leaks). An
// empty slice means no sales exist yet; the caller falls back to the
// newest in-stock products.
func (s *Store) BestsellerProductIDs(ctx context.Context, limit int) []int64 {
	if limit <= 0 {
		limit = 8
	}
	sold := map[int64]int64{}
	rows, err := s.DB.QueryContext(ctx, `SELECT d.ProductID, COALESCE(SUM(d.Quantity),0)
		FROM InvoiceDetails d JOIN Invoices i ON i.InvoiceID=d.InvoiceID
		WHERE i.IsCanceled=0 GROUP BY d.ProductID`)
	if err != nil {
		return nil
	}
	for rows.Next() {
		var pid, qty int64
		if err := rows.Scan(&pid, &qty); err != nil {
			rows.Close()
			return nil
		}
		sold[pid] = qty
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil
	}
	if len(sold) == 0 {
		return nil
	}
	// Fix round 1, B-M3: subtract only returns whose invoice is NOT
	// canceled — join Returns to Invoices on IsCanceled=0, the same
	// rule as the sold side above. CancelInvoice keeps the Returns
	// rows, so summing ALL Returns over-subtracted: a return on an
	// invoice later canceled still counted against the kept sales.
	ret, err := s.DB.QueryContext(ctx, `SELECT r.ProductID, COALESCE(SUM(r.Quantity),0)
		FROM Returns r JOIN Invoices i ON i.InvoiceID=r.InvoiceID
		WHERE i.IsCanceled=0 GROUP BY r.ProductID`)
	if err == nil {
		for ret.Next() {
			var pid, qty int64
			if err := ret.Scan(&pid, &qty); err != nil {
				break
			}
			if _, ok := sold[pid]; ok {
				sold[pid] -= qty
			}
		}
		ret.Close()
	}
	type ranked struct {
		id  int64
		net int64
	}
	rank := make([]ranked, 0, len(sold))
	for pid, net := range sold {
		if net > 0 {
			rank = append(rank, ranked{pid, net})
		}
	}
	// Fix round 1, B-L3: deterministic tie-break — net desc, then
	// ProductID desc. Sorting by net only over a map-built slice
	// flipped the order of tied products between calls.
	sort.Slice(rank, func(i, j int) bool {
		if rank[i].net != rank[j].net {
			return rank[i].net > rank[j].net
		}
		return rank[i].id > rank[j].id
	})
	if len(rank) > limit {
		rank = rank[:limit]
	}
	out := make([]int64, 0, len(rank))
	for _, r := range rank {
		out = append(out, r.id)
	}
	return out
}

// DisplayPriceForProduct returns the per-product display price for one
// product: (display, original, winning offer). It loads live offers
// fresh (ListOffers + IsOfferLive against Now()) and considers ONLY the
// offer types with a well-defined single-product meaning — product_pct,
// product_fixed, product_price and category_pct (via the product's
// category). The best single promo wins (same per-line rule as
// EvaluateOffers: saving capped at the line total; product_price saving
// = (RetailPrice − promoPrice) × qty with qty = 1 unit).
//
// Bundle / buy_x_get_y / threshold / invoice offers are NOT reflected
// here — they are cart-scoped and apply only at checkout, via
// EvaluateOffers on the real cart. The checkout total must always be
// computed by EvaluateOffers on the final cart, never by summing
// display prices, or the store total will diverge from the staff sale
// total for the same cart.
func (s *Store) DisplayPriceForProduct(ctx context.Context, p *Product) (display, original money.Cents, offer *Offer, err error) {
	if p == nil {
		return 0, 0, nil, errors.New("المنتج غير موجود")
	}
	offers, err := s.liveStoreOffers(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	return displayPriceForOffers(p, offers)
}

// liveStoreOffers loads all offers fresh and keeps only the live ones
// (IsActive and Now() inside [StartAt, EndAt]). Same internal caller
// shape as EvaluateOffers (a fixed admin user — public callers have no
// user, and offers are public data, not a permission-gated read).
func (s *Store) liveStoreOffers(ctx context.Context) ([]*Offer, error) {
	all, err := s.ListOffers(ctx, &auth.User{Role: "admin"}, "all")
	if err != nil {
		return nil, err
	}
	now := Now()
	var live []*Offer
	for _, o := range all {
		if IsOfferLive(o, now) {
			live = append(live, o)
		}
	}
	return live, nil
}

// ActiveStoreOffers is the exported form of liveStoreOffers for the
// public storefront JSON API (G1: GET /api/store/offers). It is the
// SAME live-offers data the catalog display price and the staff
// GET /api/offers list derive from — the public endpoint only drops
// the staff login gate, it never changes which offers count as live.
// The staff gate on GET /api/offers itself is untouched.
func (s *Store) ActiveStoreOffers(ctx context.Context) ([]*Offer, error) {
	return s.liveStoreOffers(ctx)
}

// displayPriceForOffers is the pure per-product promo computation shared
// by DisplayPriceForProduct and ListStoreProducts: best single saving
// among the four per-product offer types, capped at the one-unit line
// total (the retail price). A malformed stored offer value is skipped,
// exactly as EvaluateOffers skips it.
func displayPriceForOffers(p *Product, offers []*Offer) (display, original money.Cents, best *Offer, err error) {
	original = p.RetailPrice
	// One-unit line total, checked (qty = 1 unit = 1000 milliunits).
	lineTotal, err := money.MulQty(p.RetailPrice, money.OneUnit)
	if err != nil {
		return 0, 0, nil, err
	}
	var bestSaved money.Cents
	for _, o := range offers {
		var saved money.Cents
		switch o.Type {
		case OfferProductPct:
			if !offerTargetsProduct(o, p.ID) {
				continue
			}
			pct, _, _, err := o.offerValue()
			if err != nil {
				continue
			}
			v, perr := pctOf(lineTotal, pct)
			if perr != nil {
				return 0, 0, nil, perr
			}
			saved = v
		case OfferCategoryPct:
			if p.Category == "" || !offerTargetsCategory(o, p.Category) {
				continue
			}
			pct, _, _, err := o.offerValue()
			if err != nil {
				continue
			}
			v, perr := pctOf(lineTotal, pct)
			if perr != nil {
				return 0, 0, nil, perr
			}
			saved = v
		case OfferProductFixed:
			if !offerTargetsProduct(o, p.ID) {
				continue
			}
			_, amount, _, err := o.offerValue()
			if err != nil {
				continue
			}
			v, serr := money.MulQty(amount, money.OneUnit)
			if serr != nil {
				return 0, 0, nil, serr
			}
			saved = v
		case OfferProductPrice:
			if !offerTargetsProduct(o, p.ID) {
				continue
			}
			_, promoPrice, _, err := o.offerValue()
			if err != nil {
				continue
			}
			unitSaved := p.RetailPrice - promoPrice
			if unitSaved < 0 {
				unitSaved = 0
			}
			v, serr := money.MulQty(unitSaved, money.OneUnit)
			if serr != nil {
				return 0, 0, nil, serr
			}
			saved = v
		default:
			continue // bundle / bxgy / threshold / invoice: checkout-only
		}
		if saved > lineTotal {
			saved = lineTotal
		}
		if saved > bestSaved {
			bestSaved, best = saved, o
		}
	}
	if best == nil || bestSaved <= 0 {
		return original, original, nil, nil
	}
	display, err = money.SubChecked(lineTotal, bestSaved)
	if err != nil {
		return 0, 0, nil, err
	}
	return display, original, best, nil
}

// StoreStockSufficient is the store-side stock check for the public
// cart preview (F2, review-1): it loads the product internally and
// reports whether qty is in stock. It returns only a bool — never the
// stock quantity — so a caller cannot leak it into a public response.
// An unknown product id is an error (the preview treats it the same
// generic way as a missing product).
func (s *Store) StoreStockSufficient(ctx context.Context, id int64, qty money.Qty) (bool, error) {
	p, err := loadProductDB(s.DB, id)
	if err != nil {
		return false, err
	}
	return qty <= p.Quantity, nil
}

// isExpiredStorefront mirrors the prepareSaleLines expiry rule
// (domain_sales.go): any non-empty ExpiryDate (first 10 chars) strictly
// before Today() blocks the sale. It does NOT check IsExpiryTracked —
// the sale flow does not either. An expiry date equal to today is fine.
func isExpiredStorefront(expiry string) bool {
	if expiry == "" {
		return false
	}
	exp := expiry
	if len(exp) > 10 {
		exp = exp[:10]
	}
	return exp < Today()
}

// PublicOnlineOrderInput is the public checkout payload. The caller
// supplies NO prices and NO totals: Items carry ProductID + Qty only
// (any Name/UnitPrice on an item is ignored) and the server reprices
// every line from the live retail price.
//
// Lane B (D4/D5): CustomerName is OPTIONAL (empty is stored as "") and
// CustomerPhone is normalised to the canonical 11-digit Egyptian form
// by NormalizeEgyptianPhone. PaymentMethod is Cash (default), InstaPay
// or VodafoneCash; for the e-payment methods TransferAmount (> 0) and
// ReferenceNumber (non-empty) are required, and EvidenceRef carries the
// stored receipt file path when the receipt was already stored ("" =
// receipt still missing — see AttachPaymentEvidence).
type PublicOnlineOrderInput struct {
	CustomerName    string
	CustomerPhone   string
	DeliveryAddress string
	DeliveryZone    string // must match an ActiveDeliveryZones() name (case-insensitive)
	Items           []OnlineOrderItem
	PaymentMethod   string
	TransferAmount  money.Cents // e-payments only: amount on the receipt
	ReferenceNumber string     // e-payments only: transfer reference number
	EvidenceRef     string     // e-payments only: stored receipt file path, "" when not yet stored
	Notes           string
}

// CreatePublicOnlineOrder records a guest storefront order. It:
//   - validates phone (Egyptian, normalised — D4), address non-empty
//     and the zone against ActiveDeliveryZones() read fresh; the name
//     is OPTIONAL (D4) and is stored as "" when empty;
//   - accepts Cash (default), InstaPay or VodafoneCash (D5) and, for
//     e-payments, requires a transfer amount + reference number;
//   - loads each product fresh (loadProductDB — no user arg, NOT
//     ListProducts), merges duplicate product lines (FIX-3 rule), and
//     refuses inactive / expired / out-of-stock / over-qty /
//     below-min-quantity (D9) lines;
//   - prices each line at the live retail price via money.MulQty
//     (checked), sums with money.AddChecked, then applies the cart
//     promo via EvaluateOffers on the final lines (checkout-only
//     offers — bundle/bxgy/threshold/invoice — apply here, not in the
//     per-product display price);
//   - charges the selected zone's Fee (Nag Hammadi = 0), waived when
//     the post-promo items total reaches FreeDeliveryThreshold (F15),
//     and stores the grand total (items total after promo + effective
//     fee) in TotalAmount with the effective fee also stored
//     separately in DeliveryFee;
//   - generates a random guest tracking token (D6) and stores the
//     e-payment receipt data (amount, reference, file path) when
//     given; an e-payment order with a stored receipt starts at
//     payment_status AWAITING_VERIFICATION, otherwise PENDING;
//   - writes OnlineOrders + the same audit-row shape as
//     CreateOnlineOrder in one Tx, with Status=CREATED and
//     CreatedBy="storefront".
//
// No stock is decremented or reserved at order time (DECISIONS Q10 —
// staff fulfilment decrements at POS-invoice time; the oversell window
// is an accepted residual). A buy_x_get_y grant from EvaluateOffers is
// free goods, not a price cut, so it does not reduce the amount to pay;
// it is NOT persisted on the order (OnlineOrders has no free-units
// field) — staff fulfilment must honour it from the live offers at
// fulfilment time. Any overflow refuses with money.ErrOverflow and
// nothing is stored.
func (s *Store) CreatePublicOnlineOrder(ctx context.Context, in PublicOnlineOrderInput) (*OnlineOrder, error) {
	name := strings.TrimSpace(in.CustomerName)
	// Lane B (D4): the customer name is OPTIONAL — an empty name is
	// stored as "" and the staff order display tolerates it.
	phoneRaw := strings.TrimSpace(in.CustomerPhone)
	address := strings.TrimSpace(in.DeliveryAddress)
	zoneName := strings.TrimSpace(in.DeliveryZone)
	if phoneRaw == "" {
		return nil, errors.New("رقم هاتف العميل مطلوب")
	}
	// D4: Egyptian validation + +20/0020 normalisation; the stored
	// phone is always the canonical 11-digit form.
	phone, err := NormalizeEgyptianPhone(phoneRaw)
	if err != nil {
		return nil, err
	}
	if address == "" {
		return nil, errors.New("عنوان التوصيل مطلوب")
	}
	if zoneName == "" {
		// D4: when the admin activated NO zone at all, checkout is
		// blocked with the reference wording — not the generic
		// "zone required" error.
		if len(s.ActiveDeliveryZones()) == 0 {
			return nil, errors.New(NoZoneActiveMsg)
		}
		return nil, errors.New("منطقة التوصيل مطلوبة")
	}
	method := strings.TrimSpace(in.PaymentMethod)
	if method == "" {
		method = PayMethodCash
	} else if !validStorePaymentMethod(method) {
		return nil, errors.New("طريقة الدفع غير مدعومة — المتاح: الدفع عند الاستلام (كاش) أو انستاباي أو فودافون كاش")
	}
	// D5: e-payments require the transfer amount + reference number
	// before the order is accepted (the receipt file itself is
	// enforced by the checkout handler, which holds the upload).
	if isStoreEPayment(method) {
		if in.TransferAmount <= 0 || strings.TrimSpace(in.ReferenceNumber) == "" {
			return nil, errors.New("للدفع الإلكتروني أرفق صورة إيصال التحويل وأدخل مبلغ التحويل ورقم مرجع التحويل")
		}
	}
	// R7-M1: a supplied EvidenceRef must not be an absolute path or
	// contain ".." — no legitimate caller supplies one (the checkout
	// handler stores the file and attaches it afterwards); an absolute
	// or escaping ref planted here would become an os.Remove target
	// on the next re-upload. Bare filenames and EvidenceDir-relative
	// paths stay allowed.
	if !validIntakeEvidenceRef(in.EvidenceRef) {
		return nil, errors.New("مسار مرجع الإيصال غير مسموح — استخدم اسم ملف أو مساراً نسبياً داخل مجلد الإيصالات")
	}
	// Zone must be an active zone, read fresh — the stored canonical
	// name and fee are used, never a client-supplied fee.
	var zone *DeliveryZone
	for _, z := range s.ActiveDeliveryZones() {
		if strings.EqualFold(strings.TrimSpace(z.Name), zoneName) {
			zz := z
			zone = &zz
			break
		}
	}
	if zone == nil {
		return nil, errors.New("منطقة التوصيل غير متاحة")
	}
	if len(in.Items) == 0 {
		return nil, errors.New("طلب الأونلاين يحتاج صنفاً واحداً على الأقل")
	}
	// Merge duplicate product lines (FIX-3 rule): one line per product,
	// quantities summed checked.
	mergedQty := map[int64]money.Qty{}
	var order []int64
	for _, it := range in.Items {
		if it.ProductID <= 0 {
			return nil, errors.New("المنتج غير موجود")
		}
		if it.Qty <= 0 || it.Qty > money.MaxQty {
			return nil, errors.New("كمية غير صحيحة")
		}
		if _, ok := mergedQty[it.ProductID]; !ok {
			order = append(order, it.ProductID)
		}
		sum, err := money.AddQtyChecked(mergedQty[it.ProductID], it.Qty)
		if err != nil {
			return nil, err
		}
		if sum > money.MaxQty {
			return nil, errors.New("كمية غير صحيحة")
		}
		mergedQty[it.ProductID] = sum
	}
	var items []OnlineOrderItem
	var promoLines []PromoLine
	var itemsGross money.Cents
	for _, pid := range order {
		qty := mergedQty[pid]
		p, err := loadProductDB(s.DB, pid)
		if err != nil {
			return nil, errors.New("المنتج غير موجود")
		}
		if !p.IsActive {
			return nil, errors.New("المنتج غير موجود")
		}
		// M8: demo rows are test data — never orderable from the
		// public storefront, even by a crafted direct product ID.
		if p.IsDemo {
			return nil, errors.New("المنتج غير موجود")
		}
		if p.IsWeighted {
			return nil, fmt.Errorf("المنتج %s غير متاح في المتجر", p.Name)
		}
		if p.Quantity <= 0 {
			return nil, errors.New("المنتج نفد من المخزون")
		}
		if qty > p.Quantity {
			// Generic on purpose: the public checkout error must
			// never leak the stock quantity (same rule as the cart
			// preview — F2, review-1).
			return nil, errors.New("الكمية المطلوبة غير متاحة")
		}
		// Lane B (D9): enforce the product's stored min_quantity
		// (milliunits — the stored value, no invented default when
		// unset: a stored 0 means no minimum). The merged quantity
		// is what counts, so split lines cannot dodge the floor.
		if p.MinQuantity > 0 && qty < p.MinQuantity {
			return nil, fmt.Errorf("الكمية المطلوبة للمنتج %s أقل من الحد الأدنى (%s)", p.Name, money.FormatQty(p.MinQuantity))
		}
		if isExpiredStorefront(p.ExpiryDate) {
			exp := p.ExpiryDate
			if len(exp) > 10 {
				exp = exp[:10]
			}
			return nil, fmt.Errorf("لا يمكن بيع منتج منتهي الصلاحية %s — تاريخ الانتهاء: %s", p.Name, exp)
		}
		if p.RetailPrice <= 0 {
			return nil, errors.New("سعر غير صحيح")
		}
		lineGross, err := money.MulQty(p.RetailPrice, qty)
		if err != nil {
			return nil, err
		}
		itemsGross, err = money.AddChecked(itemsGross, lineGross)
		if err != nil {
			return nil, err
		}
		items = append(items, OnlineOrderItem{ProductID: pid, Name: p.Name, Qty: qty, UnitPrice: p.RetailPrice})
		promoLines = append(promoLines, PromoLine{ProductID: pid, Category: p.Category,
			Qty: qty, UnitPrice: p.RetailPrice, LineGross: lineGross,
			ItemDiscount: 0, LineTotal: lineGross, BuyPrice: p.BuyPrice})
	}
	if itemsGross <= 0 {
		return nil, errors.New("إجمالي الطلب الأونلاين يجب أن يكون أكبر من صفر")
	}
	// Cart promo on the final lines (checkout-only offers apply here).
	promo, err := s.EvaluateOffers(ctx, promoLines)
	if err != nil {
		return nil, err
	}
	itemsTotal := itemsGross
	if promo.LinePromoTotal > 0 {
		itemsTotal, err = money.SubChecked(itemsTotal, promo.LinePromoTotal)
		if err != nil {
			return nil, err
		}
	}
	invoicePromo := promo.InvoiceBest
	if remainder := itemsTotal; invoicePromo > remainder {
		invoicePromo = remainder
	}
	if invoicePromo > 0 {
		itemsTotal, err = money.SubChecked(itemsTotal, invoicePromo)
		if err != nil {
			return nil, err
		}
	}
	grandTotal, err := money.AddChecked(itemsTotal, zone.Fee)
	if err != nil {
		return nil, err
	}
	// Lane B (F15): free delivery — when the post-promo items total
	// reaches FreeDeliveryThreshold (200 EGP) the delivery fee is
	// waived on ANY zone. A fee-0 zone (نجع حمادي) stays 0; the rule
	// only ever zeroes a positive fee. The stored DeliveryFee is the
	// EFFECTIVE fee, so preview total == charged total.
	effectiveFee := zone.Fee
	if itemsTotal >= FreeDeliveryThreshold && effectiveFee > 0 {
		effectiveFee = 0
		grandTotal, err = money.AddChecked(itemsTotal, effectiveFee)
		if err != nil {
			return nil, err
		}
	}
	// F1 (review-1): a public, unauthenticated order whose grand
	// total is zero (or less) is refused — no free-order intent on
	// the anonymous path. A 100% promo on a free-delivery zone, or a
	// fractional qty whose gross is fully eaten by an invoice promo,
	// must not land as a CREATED order. (A 100%-off cart on a PAID
	// zone still pays the delivery fee, so its grand total is > 0
	// and it is a real paid order.)
	if grandTotal <= 0 {
		return nil, errors.New("إجمالي الطلب الأونلاين يجب أن يكون أكبر من صفر")
	}
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	notes := strings.TrimSpace(in.Notes)
	now := Now()
	// Lane B (D6): a random guest access token is generated at order
	// creation and stored on the order; it is shown once on the
	// confirmation page and is the tracking credential.
	token, err := generateGuestToken()
	if err != nil {
		return nil, err
	}
	// Lane B (D5): an e-payment order whose receipt was already
	// stored (EvidenceRef != "") goes straight to
	// AWAITING_VERIFICATION, so the staff pending-evidence flow
	// (PendingEvidenceCount) picks it up. An e-payment order created
	// before its receipt is stored stays PENDING with the method set
	// — the receipt is attached afterwards via AttachPaymentEvidence
	// (the order is never lost when the upload fails).
	payStatus := PayPending
	if isStoreEPayment(method) && strings.TrimSpace(in.EvidenceRef) != "" {
		payStatus = PayAwaitingVerification
	}
	var o *OnlineOrder
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO OnlineOrders(CustomerName,CustomerPhone,ItemsJSON,
			TotalAmount,Status,PaymentStatus,PaymentMethod,EvidenceRef,EvidenceAmount,
			EvidenceReference,GuestToken,Notes,
			DeliveryAddress,DeliveryZone,DeliveryFee,CreatedBy,CreatedAt,UpdatedAt)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			name, phone, string(itemsJSON), int64(grandTotal), OrderCreated, payStatus, method,
			strings.TrimSpace(in.EvidenceRef), int64(in.TransferAmount),
			strings.TrimSpace(in.ReferenceNumber), token, notes, address, zone.Name,
			int64(effectiveFee), StorefrontCreatedBy, now, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		o = &OnlineOrder{ID: id, CustomerName: name, CustomerPhone: phone, Items: items,
			Total: grandTotal, DeliveryAddress: address, DeliveryZone: zone.Name,
			DeliveryFee: effectiveFee, Status: OrderCreated, PaymentStatus: payStatus,
			PaymentMethod: method, EvidenceRef: strings.TrimSpace(in.EvidenceRef),
			EvidenceAmount: in.TransferAmount, EvidenceReference: strings.TrimSpace(in.ReferenceNumber),
			GuestToken: token, Notes: notes,
			CreatedBy: StorefrontCreatedBy, CreatedAt: now, UpdatedAt: now}
		return AuditTx(tx, 0, StorefrontCreatedBy, "إنشاء طلب أونلاين", "طلبات المتجر",
			nil, 0, 0, name,
			fmt.Sprintf("طلب أونلاين #%d — %s — الإجمالي %s — الحالة %s", id, name, money.FormatEGP(grandTotal), OrderCreated))
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}

// generateGuestToken returns a random 32-hex-char guest access token.
func generateGuestToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// StoreEvidenceDir overrides the payment-evidence directory (tests
// only). When empty, EvidenceDir() puts it next to the DB file.
var StoreEvidenceDir = ""

// EvidenceDir is the server-side directory for storefront payment
// evidence files (Lane B, D5): PrivateUploads/store_evidence/ next to
// the database file. There was no existing upload pattern in the tree
// (no multipart/FormFile use anywhere); this is the new location,
// recorded here and in the Lane B report. For an in-memory DB the
// OS temp dir is used so tests never write into the repo.
func (s *Store) EvidenceDir() string {
	if StoreEvidenceDir != "" {
		return StoreEvidenceDir
	}
	if s.Path == "" || s.Path == ":memory:" {
		return filepath.Join(os.TempDir(), "cashierpos-store-evidence")
	}
	return filepath.Join(filepath.Dir(s.Path), "PrivateUploads", "store_evidence")
}

// evidenceRefInsideDir reports whether ref resolves to a file strictly
// inside dir (R7-M1). Both paths are absolute-resolved first, so a
// relative ref is judged exactly as os.Remove would resolve it —
// against the process working directory. A ref equal to the dir itself
// (rel ".") is NOT inside: it must name a file under the dir. Any
// error resolves to false (never delete on doubt).
func evidenceRefInsideDir(dir, ref string) bool {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	absRef, err := filepath.Abs(ref)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absDir, absRef)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// validIntakeEvidenceRef is the syntactic rule for an EvidenceRef
// supplied at order intake (staff intake + public order creation,
// R7-M1): "" is fine, a bare filename is fine, a relative path
// without ".." is fine. An absolute path or any ".." element is
// refused — no legitimate intake ref is ever one (intake stores no
// file; real refs come from storeEvidenceFile under EvidenceDir), and
// either shape could plant an os.Remove target for the next
// re-upload. The semantic guard is evidenceRefInsideDir at delete
// time; this is defense-in-depth at the plant site.
func validIntakeEvidenceRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return true
	}
	if filepath.IsAbs(ref) {
		return false
	}
	for _, part := range strings.Split(ref, string(filepath.Separator)) {
		if part == ".." {
			return false
		}
	}
	return true
}

// evidenceLock returns the mutex serialising AttachPaymentEvidence for
// one order (R7-L1). The map is lazily initialised under evMu so a
// Store built without Open (tests) is safe too.
func (s *Store) evidenceLock(id int64) *sync.Mutex {
	s.evMu.Lock()
	defer s.evMu.Unlock()
	if s.evLocks == nil {
		s.evLocks = make(map[int64]*sync.Mutex)
	}
	mu, ok := s.evLocks[id]
	if !ok {
		mu = &sync.Mutex{}
		s.evLocks[id] = mu
	}
	return mu
}

// GetPublicOrder loads one order for the confirmation page and returns
// it ONLY when the phone matches the stored CustomerPhone. The phone
// is normalised first (D4), so a +20 lookup matches a stored canonical
// number. Any mismatch — including an unknown id, an empty phone or an
// unparseable phone — returns the generic "الطلب غير موجود", so order
// ids cannot be enumerated.
func (s *Store) GetPublicOrder(ctx context.Context, id int64, phone string) (*OnlineOrder, error) {
	normalised, err := NormalizeEgyptianPhone(phone)
	if err != nil {
		return nil, errors.New("الطلب غير موجود")
	}
	o, err := scanOnlineOrder(s.DB.QueryRowContext(ctx, `SELECT `+onlineOrderCols+`
		FROM OnlineOrders WHERE OrderID=?`, id))
	if err == sql.ErrNoRows {
		return nil, errors.New("الطلب غير موجود")
	}
	if err != nil {
		return nil, err
	}
	if o.CustomerPhone != normalised {
		return nil, errors.New("الطلب غير موجود")
	}
	return o, nil
}

// GetPublicOrderByToken loads one order for guest tracking (Lane B,
// D6): the integer order id plus the exact guest token generated at
// creation. A wrong token returns the reference's token error; an
// unknown id returns the generic not-found error.
func (s *Store) GetPublicOrderByToken(ctx context.Context, id int64, token string) (*OnlineOrder, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("رمز التتبع غير صحيح — تأكد من الرمز وحاول مرة أخرى")
	}
	o, err := scanOnlineOrder(s.DB.QueryRowContext(ctx, `SELECT `+onlineOrderCols+`
		FROM OnlineOrders WHERE OrderID=?`, id))
	if err == sql.ErrNoRows {
		return nil, errors.New("الطلب غير موجود")
	}
	if err != nil {
		return nil, err
	}
	if o.GuestToken == "" || subtle.ConstantTimeCompare([]byte(o.GuestToken), []byte(token)) != 1 {
		return nil, errors.New("رمز التتبع غير صحيح — تأكد من الرمز وحاول مرة أخرى")
	}
	return o, nil
}

// AttachPaymentEvidence records a stored receipt file on an order
// (Lane B, D5): the file path, transfer amount and reference number,
// and moves an e-payment order to AWAITING_VERIFICATION so the staff
// pending-evidence flow picks it up. The caller stores the file first
// (EvidenceDir) and passes its path. Authorization: when the order
// has a guest token the request must present it; pre-Lane-B orders
// (no token) require the matching customer phone instead. A canceled
// order never accepts evidence. Evidence is accepted only while the
// order is still awaiting verification (PENDING first upload,
// AWAITING_VERIFICATION corrected re-upload); a VERIFIED/PAID order
// refuses (R5B-M1) so a verified order can never flip back. On a
// successful corrected re-upload the previous receipt file is deleted
// best-effort after the DB update commits (R6B-L1); a failed delete
// is logged, never an error. The delete is confined to EvidenceDir()
// (R7-M1): a stored ref resolving outside it is left alone, so a
// planted absolute path can never become an os.Remove target. The
// read + UPDATE + delete sequence is serialised per order (R7-L1)
// so two concurrent re-uploads cannot orphan each other's receipt.
func (s *Store) AttachPaymentEvidence(ctx context.Context, id int64, guestToken, phone, evidencePath string, amount money.Cents, reference string) (*OnlineOrder, error) {
	evidencePath = strings.TrimSpace(evidencePath)
	reference = strings.TrimSpace(reference)
	if evidencePath == "" {
		return nil, errors.New("ملف الإيصال مطلوب")
	}
	if amount <= 0 {
		return nil, errors.New("مبلغ التحويل يجب أن يكون أكبر من صفر")
	}
	if reference == "" {
		return nil, errors.New("رقم مرجع التحويل مطلوب")
	}
	// R7-L1: serialise the read + UPDATE + delete below per order, so
	// two concurrent corrected re-uploads cannot interleave and orphan
	// each other's receipt. The lock is taken after the cheap input
	// validation and held until the function returns.
	mu := s.evidenceLock(id)
	mu.Lock()
	defer mu.Unlock()
	o, err := scanOnlineOrder(s.DB.QueryRowContext(ctx, `SELECT `+onlineOrderCols+`
		FROM OnlineOrders WHERE OrderID=?`, id))
	if err == sql.ErrNoRows {
		return nil, errors.New("الطلب غير موجود")
	}
	if err != nil {
		return nil, err
	}
	if o.Status == OrderCanceled {
		return nil, errors.New("الطلب ملغى — لا يمكن إرفاق إيصال")
	}
	if o.PaymentStatus != PayPending && o.PaymentStatus != PayAwaitingVerification {
		return nil, errors.New("تم التحقق من الدفع لهذا الطلب بالفعل — لا يمكن إرفاق إيصال جديد")
	}
	if o.GuestToken != "" {
		if subtle.ConstantTimeCompare([]byte(o.GuestToken), []byte(strings.TrimSpace(guestToken))) != 1 {
			return nil, errors.New("رمز التتبع غير صحيح — تأكد من الرمز وحاول مرة أخرى")
		}
	} else {
		normalised, err := NormalizeEgyptianPhone(phone)
		if err != nil || o.CustomerPhone != normalised {
			return nil, errors.New("الطلب غير موجود")
		}
	}
	if o.PaymentMethod == PayMethodCash {
		return nil, errors.New("هذا الطلب دفع عند الاستلام — لا يحتاج إيصال تحويل")
	}
	now := Now()
	// R6B-L1: capture the previous evidence ref BEFORE the UPDATE
	// overwrites it, so a successful corrected re-upload can delete
	// the superseded receipt file afterwards.
	prevRef := o.EvidenceRef
	if _, err := s.DB.ExecContext(ctx, `UPDATE OnlineOrders SET
		EvidenceRef=?,EvidenceAmount=?,EvidenceReference=?,PaymentStatus=?,UpdatedAt=?
		WHERE OrderID=?`, evidencePath, int64(amount), reference, PayAwaitingVerification, now, id); err != nil {
		return nil, err
	}
	// Best-effort cleanup of the superseded receipt, AFTER the DB
	// update commits: a failed delete must never fail the upload or
	// corrupt the order (the new ref is already recorded), so it is
	// logged and swallowed. Empty prevRef = first upload, a no-op;
	// prevRef == evidencePath can only happen on a re-attach of the
	// same file, which must not delete the live ref. R7-M1: the delete
	// is confined to EvidenceDir() — a stored ref resolving outside
	// it (planted absolute path, legacy row, direct DB edit) is left
	// alone and logged, never removed.
	if prevRef != "" && prevRef != evidencePath {
		if !evidenceRefInsideDir(s.EvidenceDir(), prevRef) {
			log.Printf("AttachPaymentEvidence: superseded evidence ref %q for order %d is outside the evidence dir; left alone", prevRef, id)
		} else if err := os.Remove(prevRef); err != nil && !os.IsNotExist(err) {
			log.Printf("AttachPaymentEvidence: could not remove superseded evidence file %q for order %d: %v", prevRef, id, err)
		}
	}
	o.EvidenceRef = evidencePath
	o.EvidenceAmount = amount
	o.EvidenceReference = reference
	o.PaymentStatus = PayAwaitingVerification
	o.UpdatedAt = now
	return o, nil
}
