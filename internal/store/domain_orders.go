// domain_orders.go — local online-orders store (FIX-3 H1, web bell).
//
// Jony's decision 2026-11-25: the Go build gets the web bell for real,
// backed by a LOCAL SQLite table (OnlineOrders) fed by a local intake API
// with the CloudApi shape. The bell reads this local store; when CloudApi
// sync lands, the intake moves to the server. Nothing here claims a
// server connection that does not exist.
//
// Pending (CloudApi semantics, literal): Status CREATED or PREPARED, or
// PaymentStatus AWAITING_VERIFICATION. Pending evidence: PaymentStatus
// AWAITING_VERIFICATION (an order waiting for its payment proof to be
// reviewed). Statuses: CREATED → PREPARED → READY → DELIVERED →
// COMPLETED, CANCELED from CREATED/PREPARED. Payment statuses: PENDING,
// AWAITING_VERIFICATION, VERIFIED, PAID.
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
	"cashierpos-go/internal/rbac"
)

// Online order statuses.
const (
	OrderCreated   = "CREATED"
	OrderPrepared  = "PREPARED"
	OrderReady     = "READY"
	OrderDelivered = "DELIVERED"
	OrderCompleted = "COMPLETED"
	OrderCanceled  = "CANCELED"
)

// Online payment statuses.
const (
	PayPending              = "PENDING"
	PayAwaitingVerification = "AWAITING_VERIFICATION"
	PayVerified             = "VERIFIED"
	PayPaid                 = "PAID"
)

var orderStatuses = map[string]bool{
	OrderCreated: true, OrderPrepared: true, OrderReady: true,
	OrderDelivered: true, OrderCompleted: true, OrderCanceled: true,
}

var orderPayStatuses = map[string]bool{
	PayPending: true, PayAwaitingVerification: true, PayVerified: true, PayPaid: true,
}

// orderNextStatus lists the statuses an order may move to from each state.
var orderNextStatus = map[string][]string{
	OrderCreated:   {OrderPrepared, OrderCanceled},
	OrderPrepared:  {OrderReady, OrderCanceled},
	OrderReady:     {OrderDelivered},
	OrderDelivered: {OrderCompleted},
	OrderCompleted: {},
	OrderCanceled:  {},
}

// OnlineOrderItem is one line of an online order (stored as ItemsJSON).
type OnlineOrderItem struct {
	ProductID int64       `json:"product_id"`
	Name      string      `json:"name"`
	Qty       money.Qty   `json:"qty"` // milliunits
	UnitPrice money.Cents `json:"unit_price"`
}

// OnlineOrder is one row of OnlineOrders.
type OnlineOrder struct {
	ID              int64
	CustomerName    string
	CustomerPhone   string
	Items           []OnlineOrderItem
	Total           money.Cents // grand total INCLUDING the delivery fee (DECISIONS Q2)
	DeliveryAddress string
	DeliveryZone    string
	DeliveryFee     money.Cents // delivery fee alone, so staff see the split
	Status          string
	PaymentStatus   string
	PaymentMethod   string
	EvidenceRef     string
	EvidenceAmount  money.Cents // transfer amount on the receipt (Lane B, D5); 0 = none given
	EvidenceReference string   // transfer reference number (Lane B, D5); "" = none given
	GuestToken      string     // random guest tracking token (Lane B, D6); "" on pre-Lane-B rows
	Notes           string
	CreatedBy       string
	CreatedAt       string
	UpdatedAt       string
}

// OnlineOrderInput is the intake payload (CloudApi shape).
type OnlineOrderInput struct {
	CustomerName    string
	CustomerPhone   string
	Items           []OnlineOrderItem
	Total           money.Cents // 0 = compute from items; otherwise must match
	DeliveryAddress string
	DeliveryZone    string
	DeliveryFee     money.Cents // stored as given; NOT added to Total here (staff intake prices items only)
	Status          string      // "" = CREATED
	PaymentStatus   string      // "" = PENDING
	PaymentMethod   string
	EvidenceRef     string // optional payment-proof reference
	Notes           string
}

func scanOnlineOrder(row *sql.Row) (*OnlineOrder, error) {
	var o OnlineOrder
	var itemsJSON, createdAt, updatedAt sql.NullString
	var evidenceRef, evidenceReference, guestToken sql.NullString
	var total, deliveryFee, evidenceAmount int64
	if err := row.Scan(&o.ID, &o.CustomerName, &o.CustomerPhone, &itemsJSON, &total,
		&o.Status, &o.PaymentStatus, &o.PaymentMethod, &evidenceRef, &evidenceAmount,
		&evidenceReference, &guestToken, &o.Notes,
		&o.DeliveryAddress, &o.DeliveryZone, &deliveryFee,
		&o.CreatedBy, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	o.Total = money.Cents(total)
	o.DeliveryFee = money.Cents(deliveryFee)
	o.EvidenceRef = evidenceRef.String
	o.EvidenceAmount = money.Cents(evidenceAmount)
	o.EvidenceReference = evidenceReference.String
	o.GuestToken = guestToken.String
	o.CreatedAt = createdAt.String
	o.UpdatedAt = updatedAt.String
	if itemsJSON.String != "" {
		if err := json.Unmarshal([]byte(itemsJSON.String), &o.Items); err != nil {
			return nil, fmt.Errorf("طلب أونلاين %d: أصناف غير صالحة", o.ID)
		}
	}
	return &o, nil
}

const onlineOrderCols = `OrderID,CustomerName,CustomerPhone,ItemsJSON,TotalAmount,
	Status,PaymentStatus,PaymentMethod,EvidenceRef,EvidenceAmount,EvidenceReference,GuestToken,
	Notes,DeliveryAddress,DeliveryZone,DeliveryFee,CreatedBy,CreatedAt,UpdatedAt`

// CreateOnlineOrder records an online order from the local intake API
// (admin/manager only). The public storefront does NOT call this — it
// calls CreatePublicOnlineOrder (domain_storefront.go), which validates
// against live products/prices/stock and records address/zone/fee.
func (s *Store) CreateOnlineOrder(ctx context.Context, user *auth.User, in OnlineOrderInput) (*OnlineOrder, error) {
	if err := rbac.Require(user.Role, rbac.PermManageOrders); err != nil {
		return nil, err
	}
	in.CustomerName = strings.TrimSpace(in.CustomerName)
	if in.CustomerName == "" {
		return nil, errors.New("اسم عميل الطلب الأونلاين مطلوب")
	}
	if len(in.Items) == 0 {
		return nil, errors.New("طلب الأونلاين يحتاج صنفاً واحداً على الأقل")
	}
	var computed money.Cents
	for i, it := range in.Items {
		if strings.TrimSpace(it.Name) == "" {
			return nil, fmt.Errorf("صنف %d: الاسم مطلوب", i+1)
		}
		if it.Qty <= 0 {
			return nil, fmt.Errorf("صنف %d: الكمية يجب أن تكون أكبر من صفر", i+1)
		}
		if it.UnitPrice < 0 {
			return nil, fmt.Errorf("صنف %d: سعر الوحدة لا يمكن أن يكون سالباً", i+1)
		}
		lineTotal, err := money.MulQty(it.UnitPrice, it.Qty)
		if err != nil {
			return nil, err
		}
		computed, err = money.AddChecked(computed, lineTotal)
		if err != nil {
			return nil, err
		}
	}
	if computed <= 0 {
		return nil, errors.New("إجمالي الطلب الأونلاين يجب أن يكون أكبر من صفر")
	}
	if in.Total == 0 {
		in.Total = computed
	} else if in.Total != computed {
		return nil, errors.New("إجمالي الطلب لا يطابق مجموع الأصناف")
	}
	status := strings.ToUpper(strings.TrimSpace(in.Status))
	if status == "" {
		status = OrderCreated
	}
	if !orderStatuses[status] {
		return nil, errors.New("حالة الطلب غير صحيحة")
	}
	// R5B-L1: staff intake creates CREATED orders only — an order must
	// not be born past the fulfilment/payment gates (DELIVERED,
	// COMPLETED, ...). Payment is never VERIFIED/PAID at intake;
	// verification happens via ResolveOrderEvidence. AWAITING_VERIFICATION
	// intake stays allowed (FX3-S staff-intake path).
	if status != OrderCreated {
		return nil, errors.New("إنشاء الطلب يبدأ من حالة «تم الإنشاء» فقط")
	}
	pay := strings.ToUpper(strings.TrimSpace(in.PaymentStatus))
	if pay == "" {
		pay = PayPending
	}
	if !orderPayStatuses[pay] {
		return nil, errors.New("حالة الدفع غير صحيحة")
	}
	if pay == PayVerified || pay == PayPaid {
		return nil, errors.New("لا يمكن إنشاء طلب بحالة دفع موثّقة — التحقق من الدفع يتم بعد إرفاق الإيصال")
	}
	// R7-M1: a supplied EvidenceRef must not be an absolute path or
	// contain ".." — no legitimate intake ref is ever one (intake
	// stores no file; real refs come from storeEvidenceFile under
	// EvidenceDir), and either shape could plant an os.Remove target
	// for the next re-upload. Bare filenames and EvidenceDir-relative
	// paths stay allowed. The semantic guard is evidenceRefInsideDir
	// at delete time; this is defense-in-depth at the plant site.
	if !validIntakeEvidenceRef(in.EvidenceRef) {
		return nil, errors.New("مسار مرجع الإيصال غير مسموح — استخدم اسم ملف أو مساراً نسبياً داخل مجلد الإيصالات")
	}
	itemsJSON, err := json.Marshal(in.Items)
	if err != nil {
		return nil, err
	}
	now := Now()
	var o *OnlineOrder
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO OnlineOrders(CustomerName,CustomerPhone,ItemsJSON,
			TotalAmount,Status,PaymentStatus,PaymentMethod,EvidenceRef,Notes,
			DeliveryAddress,DeliveryZone,DeliveryFee,CreatedBy,CreatedAt,UpdatedAt)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			in.CustomerName, strings.TrimSpace(in.CustomerPhone), string(itemsJSON),
			int64(in.Total), status, pay, strings.TrimSpace(in.PaymentMethod),
			strings.TrimSpace(in.EvidenceRef), strings.TrimSpace(in.Notes),
			strings.TrimSpace(in.DeliveryAddress), strings.TrimSpace(in.DeliveryZone),
			int64(in.DeliveryFee),
			user.UserName, now, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		o = &OnlineOrder{ID: id, CustomerName: in.CustomerName,
			CustomerPhone: strings.TrimSpace(in.CustomerPhone), Items: in.Items,
			Total: in.Total, Status: status, PaymentStatus: pay,
			PaymentMethod: strings.TrimSpace(in.PaymentMethod),
			EvidenceRef: strings.TrimSpace(in.EvidenceRef),
			Notes: strings.TrimSpace(in.Notes),
			DeliveryAddress: strings.TrimSpace(in.DeliveryAddress),
			DeliveryZone:    strings.TrimSpace(in.DeliveryZone),
			DeliveryFee:     in.DeliveryFee, CreatedBy: user.UserName,
			CreatedAt: now, UpdatedAt: now}
		return AuditTx(tx, user.ID, user.UserName, "إنشاء طلب أونلاين", "طلبات المتجر",
			nil, 0, 0, in.CustomerName,
			fmt.Sprintf("طلب أونلاين #%d — %s — الإجمالي %s — الحالة %s", id, in.CustomerName, money.FormatEGP(in.Total), status))
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}

// PendingOrdersCount returns the web-bell pending count (any logged-in
// staff): Status CREATED or PREPARED, or PaymentStatus
// AWAITING_VERIFICATION. A CANCELED order never counts, even when its
// payment is still awaiting verification (FIX-5 R5-L3: a cancelled order
// owes no delivery and its proof is moot). A COMPLETED order with
// awaiting payment still counts — payment review is still owed there.
func (s *Store) PendingOrdersCount(ctx context.Context, user *auth.User) (int, error) {
	if user == nil {
		return 0, errors.New("يلزم تسجيل الدخول")
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM OnlineOrders
		WHERE Status <> 'CANCELED' AND
			(Status IN ('CREATED','PREPARED') OR PaymentStatus='AWAITING_VERIFICATION')`).Scan(&n)
	return n, err
}

// PendingEvidenceCount returns the orders waiting for payment-proof
// review (any logged-in staff). A CANCELED order never counts
// (FIX-5 R5-L3).
func (s *Store) PendingEvidenceCount(ctx context.Context, user *auth.User) (int, error) {
	if user == nil {
		return 0, errors.New("يلزم تسجيل الدخول")
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM OnlineOrders
		WHERE PaymentStatus='AWAITING_VERIFICATION' AND Status <> 'CANCELED'`).Scan(&n)
	return n, err
}

// ListPendingEvidenceOrders lists the orders waiting for payment-proof
// review (PaymentStatus AWAITING_VERIFICATION, never CANCELED), newest
// first — the evidence tab of the orders page (M10-4: the hub evidence
// chip opens /orders?tab=evidence).
func (s *Store) ListPendingEvidenceOrders(ctx context.Context, user *auth.User) ([]*OnlineOrder, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+onlineOrderCols+` FROM OnlineOrders
		WHERE PaymentStatus='AWAITING_VERIFICATION' AND Status <> 'CANCELED'
		ORDER BY OrderID DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OnlineOrder
	for rows.Next() {
		var o OnlineOrder
		var itemsJSON, createdAt, updatedAt sql.NullString
		var evidenceRef, evidenceReference, guestToken sql.NullString
		var total, deliveryFee, evidenceAmount int64
		if err := rows.Scan(&o.ID, &o.CustomerName, &o.CustomerPhone, &itemsJSON, &total,
			&o.Status, &o.PaymentStatus, &o.PaymentMethod, &evidenceRef, &evidenceAmount,
			&evidenceReference, &guestToken, &o.Notes,
			&o.DeliveryAddress, &o.DeliveryZone, &deliveryFee,
			&o.CreatedBy, &createdAt, &updatedAt); err != nil {
			// FIX-26 R26-D-F1: never return the raw Scan error (it leaks
			// column index/name); Arabic wrap, same pattern as
			// ListOnlineOrders.
			return nil, fmt.Errorf("طلب أونلاين %d: بيانات غير صالحة", o.ID)
		}
		o.Total = money.Cents(total)
		o.DeliveryFee = money.Cents(deliveryFee)
		o.EvidenceRef = evidenceRef.String
		o.EvidenceAmount = money.Cents(evidenceAmount)
		o.EvidenceReference = evidenceReference.String
		o.GuestToken = guestToken.String
		o.CreatedAt = createdAt.String
		o.UpdatedAt = updatedAt.String
		if itemsJSON.String != "" {
			if err := json.Unmarshal([]byte(itemsJSON.String), &o.Items); err != nil {
				return nil, fmt.Errorf("طلب أونلاين %d: أصناف غير صالحة", o.ID)
			}
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

// ListOnlineOrders lists online orders, newest first (any logged-in
// staff). status "" lists all.
func (s *Store) ListOnlineOrders(ctx context.Context, user *auth.User, status string) ([]*OnlineOrder, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	q := `SELECT ` + onlineOrderCols + ` FROM OnlineOrders`
	var args []any
	if status != "" {
		if !orderStatuses[strings.ToUpper(status)] {
			return nil, errors.New("حالة الطلب غير صحيحة")
		}
		q += ` WHERE Status=?`
		args = append(args, strings.ToUpper(status))
	}
	q += ` ORDER BY OrderID DESC`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OnlineOrder
	for rows.Next() {
		var o OnlineOrder
		var itemsJSON, createdAt, updatedAt sql.NullString
		var evidenceRef, evidenceReference, guestToken sql.NullString
		var total, deliveryFee, evidenceAmount int64
		if err := rows.Scan(&o.ID, &o.CustomerName, &o.CustomerPhone, &itemsJSON, &total,
			&o.Status, &o.PaymentStatus, &o.PaymentMethod, &evidenceRef, &evidenceAmount,
			&evidenceReference, &guestToken, &o.Notes,
			&o.DeliveryAddress, &o.DeliveryZone, &deliveryFee,
			&o.CreatedBy, &createdAt, &updatedAt); err != nil {
			// FIX-26 R26-D-F1: never return the raw Scan error (it leaks
			// column index/name); Arabic wrap, same pattern as
			// scanOnlineOrder/GetOnlineOrder.
			return nil, fmt.Errorf("طلب أونلاين %d: بيانات غير صالحة", o.ID)
		}
		o.Total = money.Cents(total)
		o.DeliveryFee = money.Cents(deliveryFee)
		o.EvidenceRef = evidenceRef.String
		o.EvidenceAmount = money.Cents(evidenceAmount)
		o.EvidenceReference = evidenceReference.String
		o.GuestToken = guestToken.String
		o.CreatedAt = createdAt.String
		o.UpdatedAt = updatedAt.String
		if itemsJSON.String != "" {
			if err := json.Unmarshal([]byte(itemsJSON.String), &o.Items); err != nil {
				// FIX-26 R26-D-F1: same Arabic wrap as GetOnlineOrder
				// (:118) — never return the raw json error.
				return nil, fmt.Errorf("طلب أونلاين %d: أصناف غير صالحة", o.ID)
			}
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

// GetOnlineOrder returns one online order (any logged-in staff).
func (s *Store) GetOnlineOrder(ctx context.Context, user *auth.User, id int64) (*OnlineOrder, error) {
	if user == nil {
		return nil, errors.New("يلزم تسجيل الدخول")
	}
	o, err := scanOnlineOrder(s.DB.QueryRowContext(ctx, `SELECT `+onlineOrderCols+`
		FROM OnlineOrders WHERE OrderID=?`, id))
	if err == sql.ErrNoRows {
		return nil, errors.New("الطلب غير موجود")
	}
	return o, err
}

// ResolveOrderEvidence marks an awaiting-verification order's payment
// proof as verified (admin/manager only — "الأدمن يحل").
func (s *Store) ResolveOrderEvidence(ctx context.Context, user *auth.User, id int64) (*OnlineOrder, error) {
	if err := rbac.Require(user.Role, rbac.PermManageOrders); err != nil {
		return nil, err
	}
	var o *OnlineOrder
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanOnlineOrder(tx.QueryRow(`SELECT ` + onlineOrderCols + `
			FROM OnlineOrders WHERE OrderID=?`, id))
		if err == sql.ErrNoRows {
			return errors.New("الطلب غير موجود")
		}
		if err != nil {
			return err
		}
		if cur.PaymentStatus != PayAwaitingVerification {
			return errors.New("هذا الطلب ليس في انتظار مراجعة دليل الدفع")
		}
		if cur.Status == OrderCanceled {
			return errors.New("لا يمكن مراجعة دليل دفع طلب ملغى")
		}
		// FX3-S (R3B-L1): a declared transfer below the order total is
		// underpaid — refuse, no override; the order stays awaiting
		// verification and staff contacts the customer. EvidenceAmount
		// 0 means no amount was declared at all (staff intake and
		// pre-Lane-B rows never set it), so only a declared amount is
		// gated; overpayment stays allowed.
		if cur.EvidenceAmount > 0 && cur.EvidenceAmount < cur.Total {
			return fmt.Errorf("المبلغ المحوّل المعلن (%s) أقل من إجمالي الطلب (%s) — راجع العميل قبل التحقق",
				money.FormatEGP(cur.EvidenceAmount), money.FormatEGP(cur.Total))
		}
		if _, err := tx.Exec(`UPDATE OnlineOrders SET PaymentStatus=?, UpdatedAt=?
			WHERE OrderID=?`, PayVerified, Now(), id); err != nil {
			return err
		}
		cur.PaymentStatus = PayVerified
		o = cur
		return AuditTx(tx, user.ID, user.UserName, "مراجعة دليل دفع طلب أونلاين", "طلبات المتجر",
			nil, 0, 0, cur.CustomerName,
			fmt.Sprintf("طلب أونلاين #%d — تم التحقق من دليل الدفع", id))
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}

// SetOnlineOrderStatus advances an order to a valid next status
// (admin/manager only).
func (s *Store) SetOnlineOrderStatus(ctx context.Context, user *auth.User, id int64, status string) (*OnlineOrder, error) {
	if err := rbac.Require(user.Role, rbac.PermManageOrders); err != nil {
		return nil, err
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if !orderStatuses[status] {
		return nil, errors.New("حالة الطلب غير صحيحة")
	}
	var o *OnlineOrder
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanOnlineOrder(tx.QueryRow(`SELECT ` + onlineOrderCols + `
			FROM OnlineOrders WHERE OrderID=?`, id))
		if err == sql.ErrNoRows {
			return errors.New("الطلب غير موجود")
		}
		if err != nil {
			return err
		}
		allowed := false
		for _, next := range orderNextStatus[cur.Status] {
			if next == status {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("لا يمكن نقل الطلب من %s إلى %s", cur.Status, status)
		}
		// FX4-S (R4B-M1): an order whose payment evidence is still
		// AWAITING_VERIFICATION must not advance — the FX3-S verify
		// gate would otherwise be bypassed via the status machine
		// (an underpaid order could reach DELIVERED and book full
		// courier debt). CANCELED stays allowed so staff can cancel
		// an underpaid order; COD orders (PayPending) are exempt by
		// construction since the gate triggers only on
		// AWAITING_VERIFICATION.
		if cur.PaymentStatus == PayAwaitingVerification && status != OrderCanceled {
			return errors.New("لا يمكن نقل الطلب قبل التحقق من دليل الدفع")
		}
		if _, err := tx.Exec(`UPDATE OnlineOrders SET Status=?, UpdatedAt=?
			WHERE OrderID=?`, status, Now(), id); err != nil {
			return err
		}
		cur.Status = status
		o = cur
		return AuditTx(tx, user.ID, user.UserName, "تغيير حالة طلب أونلاين", "طلبات المتجر",
			nil, 0, 0, cur.CustomerName,
			fmt.Sprintf("طلب أونلاين #%d — الحالة الجديدة %s", id, status))
	})
	if err != nil {
		return nil, err
	}
	return o, nil
}
