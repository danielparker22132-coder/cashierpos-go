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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/money"
)

// StorefrontCreatedBy marks orders placed by a public storefront
// customer (DECISIONS Q3).
const StorefrontCreatedBy = "storefront"

// StoreProduct is one catalog row as a customer may see it. It carries
// no cost price, no supplier and no stock quantity — only the display
// fields the store template / public JSON need.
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
}

// ListStoreProducts returns the public catalog: fresh DB read per call
// (no cache). Filters: active only, in stock (Quantity > 0), not
// expired (ExpiryDate == "" or >= Today()), weighted (scale) products
// excluded (DECISIONS Q6 — v1 has no kg pricing). Ordered by name, as
// ListProducts is.
func (s *Store) ListStoreProducts(ctx context.Context) ([]*StoreProduct, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT ProductID,ProductName,Category,Unit,RetailPrice
		FROM Products
		WHERE IsActive=1 AND IsWeighted=0 AND Quantity>0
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
	}
	var raw []rawProduct
	for rows.Next() {
		var r rawProduct
		var name, category, unit sql.NullString
		var retail int64
		if err := rows.Scan(&r.id, &name, &category, &unit, &retail); err != nil {
			rows.Close()
			return nil, err
		}
		r.name = name.String
		r.category = category.String
		r.unit = unit.String
		r.retail = money.Cents(retail)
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
			RetailPrice: r.retail, DisplayPrice: display, OriginalPrice: r.retail}
		if offer != nil {
			sp.OfferName = offer.Name
			sp.IsOffer = true
		}
		out = append(out, sp)
	}
	return out, nil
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
// every line from the live retail price. PaymentMethod must be "Cash"
// (cash on delivery, v1 only).
type PublicOnlineOrderInput struct {
	CustomerName    string
	CustomerPhone   string
	DeliveryAddress string
	DeliveryZone    string // must match an ActiveDeliveryZones() name (case-insensitive)
	Items           []OnlineOrderItem
	PaymentMethod   string
	Notes           string
}

// CreatePublicOnlineOrder records a guest storefront order. It:
//   - validates name/phone/address non-empty (trimmed) and the zone
//     against ActiveDeliveryZones() read fresh;
//   - refuses Cash-on-delivery only: any PaymentMethod other than
//     "Cash" is refused;
//   - loads each product fresh (loadProductDB — no user arg, NOT
//     ListProducts), merges duplicate product lines (FIX-3 rule), and
//     refuses inactive / expired / out-of-stock / over-qty lines;
//   - prices each line at the live retail price via money.MulQty
//     (checked), sums with money.AddChecked, then applies the cart
//     promo via EvaluateOffers on the final lines (checkout-only
//     offers — bundle/bxgy/threshold/invoice — apply here, not in the
//     per-product display price);
//   - charges the selected zone's Fee (Nag Hammadi = 0) and stores the
//     grand total (items total after promo + fee) in TotalAmount with
//     the fee also stored separately in DeliveryFee;
//   - writes OnlineOrders + the same audit-row shape as
//     CreateOnlineOrder in one Tx, with Status=CREATED,
//     PaymentStatus=PENDING, CreatedBy="storefront".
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
	phone := strings.TrimSpace(in.CustomerPhone)
	address := strings.TrimSpace(in.DeliveryAddress)
	zoneName := strings.TrimSpace(in.DeliveryZone)
	if name == "" {
		return nil, errors.New("اسم العميل مطلوب")
	}
	if phone == "" {
		return nil, errors.New("رقم هاتف العميل مطلوب")
	}
	if address == "" {
		return nil, errors.New("عنوان التوصيل مطلوب")
	}
	if zoneName == "" {
		return nil, errors.New("منطقة التوصيل مطلوبة")
	}
	method := strings.TrimSpace(in.PaymentMethod)
	if !strings.EqualFold(method, "Cash") {
		return nil, errors.New("الدفع عند الاستلام (كاش) فقط في هذه النسخة")
	}
	method = "Cash"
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
	var o *OnlineOrder
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO OnlineOrders(CustomerName,CustomerPhone,ItemsJSON,
			TotalAmount,Status,PaymentStatus,PaymentMethod,EvidenceRef,Notes,
			DeliveryAddress,DeliveryZone,DeliveryFee,CreatedBy,CreatedAt,UpdatedAt)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			name, phone, string(itemsJSON), int64(grandTotal), OrderCreated, PayPending, method,
			"", notes, address, zone.Name, int64(zone.Fee), StorefrontCreatedBy, now, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		o = &OnlineOrder{ID: id, CustomerName: name, CustomerPhone: phone, Items: items,
			Total: grandTotal, DeliveryAddress: address, DeliveryZone: zone.Name,
			DeliveryFee: zone.Fee, Status: OrderCreated, PaymentStatus: PayPending,
			PaymentMethod: method, EvidenceRef: "", Notes: notes,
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

// GetPublicOrder loads one order for the confirmation page and returns
// it ONLY when the trimmed phone matches the stored CustomerPhone.
// Any mismatch — including an unknown id or an empty phone — returns
// the generic "الطلب غير موجود", so order ids cannot be enumerated.
func (s *Store) GetPublicOrder(ctx context.Context, id int64, phone string) (*OnlineOrder, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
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
	if o.CustomerPhone != phone {
		return nil, errors.New("الطلب غير موجود")
	}
	return o, nil
}
