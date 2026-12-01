// Package store — B4: users management (Admin/Manager only).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/rbac"
)

// UserRecord is one Users row (no password hash exposed).
// M6-2: Phone is the normalised 11-digit form ("" when unset);
// CustomerID links the login account to a Customers row (0 = none).
type UserRecord struct {
	ID                 int64
	UserName           string
	FullName           string
	Role               string
	Phone              string
	CustomerID         int64
	HasCustomerID      bool
	IsActive           bool
	MustChangePassword bool
	CreatedDate        string
}

// UserInput is the create/edit form payload. Password is required on create
// and optional on edit (empty = keep the existing password).
// M6-2: Phone/CustomerID are pointers so "absent" can be told from
// "clear": nil = leave unchanged; on update, Phone pointing at "" clears
// the phone and CustomerID pointing at 0 unlinks the customer; on create
// nil means "no phone / no link".
type UserInput struct {
	UserName   string
	Password   string
	FullName   string
	Role       string
	IsActive   bool
	Phone      *string
	CustomerID *int64
}

// PermissionSummary is one row of the per-role permissions summary.
type PermissionSummary struct {
	Perm    string
	Label   string
	Allowed bool
}

// permissionCatalog lists the permissions shown in the per-role summary.
var permissionCatalog = []struct{ Perm, Label string }{
	{rbac.PermOpenShift, "فتح شيفت"},
	{rbac.PermCloseOwnShift, "إغلاق الشيفت الخاص"},
	{rbac.PermCloseAnyShift, "إغلاق أي شيفت"},
	{rbac.PermMoveCashBox, "حركة الدرج (إيداع/سحب)"},
	{rbac.PermViewAllCashBox, "عرض كل حركات الدرج"},
	{rbac.PermCreateInvoice, "إنشاء فاتورة بيع"},
	{rbac.PermGiveDiscount, "منح خصم"},
	{rbac.PermEditPrice, "تعديل سعر"},
	{rbac.PermViewProfit, "عرض الربح"},
	{rbac.PermDoReturn, "تنفيذ مرتجع"},
	{rbac.PermCancelInvoice, "إلغاء فاتورة"},
	{rbac.PermManageCustomers, "إدارة العملاء"},
	{rbac.PermCollectPayment, "تحصيل مدفوعات"},
	{rbac.PermRegisterExpense, "تسجيل مصروف"},
	{rbac.PermManageProducts, "إدارة المنتجات"},
	{rbac.PermViewProducts, "عرض المنتجات"},
	{rbac.PermAddStock, "إضافة مخزون"},
	{rbac.PermAdjustStock, "تعديل مخزون"},
	{rbac.PermViewStock, "عرض المخزون"},
	{rbac.PermReceivePurchase, "استلام مشتريات"},
	{rbac.PermManageVendors, "إدارة الموردين"},
	{rbac.PermPayVendors, "دفع للموردين"},
	{rbac.PermAddVendorBalance, "إضافة رصيد مورد"},
	{rbac.PermViewReports, "عرض التقارير"},
	{rbac.PermViewPaymentReport, "تقرير طرق الدفع"},
	{rbac.PermViewCustomerReport, "تقرير عميل"},
	{rbac.PermViewProfitAnalysis, "تحليل الربح"},
	{rbac.PermViewReturnAnalysis, "تحليل المرتجعات"},
	{rbac.PermAccessDailyClose, "الإغلاق اليومي"},
	{rbac.PermAccessDashboard, "لوحة المدير"},
	{rbac.PermShiftMonitor, "مراقب الشيفتات"},
	{rbac.PermViewAudit, "عرض سجل التدقيق"},
	{rbac.PermManageMonitor, "إدارة المراقبة الذكية"},
	{rbac.PermViewAttendance, "عرض الحضور"},
	{rbac.PermManageUsers, "إدارة المستخدمين"},
	{rbac.PermAccessSettings, "الوصول للإعدادات"},
	{rbac.PermBackup, "نسخ احتياطي"},
	{rbac.PermRestore, "استعادة نسخة"},
	{rbac.PermResetDB, "إعادة تعيين قاعدة البيانات"},
	{rbac.PermScaleSettings, "إعدادات الميزان"},
	{rbac.PermManageZones, "إدارة مناطق التوصيل"},
	{rbac.PermViewZones, "عرض مناطق التوصيل"},
	{rbac.PermViewCourierDebts, "عرض ديون الساعي"},
	{rbac.PermEditCourierDebts, "تعديل ديون الساعي"},
	{rbac.PermViewTransfers, "عرض التحويلات الإلكترونية"},
	{rbac.PermApproveTransfer, "اعتماد تحويل"},
	{rbac.PermRejectTransfer, "رفض تحويل"},
	{rbac.PermEnterCashCount, "إدخال عدّ نقدية"},
	{rbac.PermReviewCashCount, "مراجعة عدّ نقدية"},
	{rbac.PermViewCashcountApprovals, "عرض سجل اعتماد العدّات"},
	{rbac.PermChangeOwnPassword, "تغيير كلمة السر الخاصة"},
	{rbac.PermExportCSV, "تصدير CSV"},
	{rbac.PermManagePromotions, "إدارة العروض"},
	{rbac.PermStocktakeCount, "العدّ في الجرد"},
	{rbac.PermManageStocktakes, "إدارة الجرد"},
	{rbac.PermApproveStocktake, "اعتماد الجرد"},
	{rbac.PermManageNotifications, "إدارة التنبيهات"},
	{rbac.PermManagePayables, "إدارة المستحقات"},
	{rbac.PermSettlePayable, "تسوية مستحق"},
	// M11-1: the eight rbac perms the summary used to omit — the
	// matrix shows Go's ACTUAL catalogue (67 perms), so the
	// per-role summary now covers every rbac constant.
	{rbac.PermEditPurchasePrice, "تعديل سعر شراء المورد عند الاستلام"},
	{rbac.PermCreateVendor, "إنشاء مورد جديد"},
	{rbac.PermViewVendorReports, "عرض تقارير الموردين"},
	{rbac.PermCreateTransfer, "إنشاء تحويل إلكتروني"},
	{rbac.PermApproveCreditOverride, "الموافقة على تجاوز حد الائتمان"},
	{rbac.PermApproveBelowCost, "الموافقة على البيع بأقل من سعر الشراء"},
	{rbac.PermViewPayables, "عرض المستحقات"},
	{rbac.PermManageOrders, "إدارة طلبات المتجر"},
}

// RolePermissionsSummary returns the ✅/❌ summary for a role.
func RolePermissionsSummary(role string) []PermissionSummary {
	out := make([]PermissionSummary, 0, len(permissionCatalog))
	for _, p := range permissionCatalog {
		out = append(out, PermissionSummary{Perm: p.Perm, Label: p.Label, Allowed: rbac.Can(role, p.Perm)})
	}
	return out
}

// MatrixRole is one column of the permissions matrix.
type MatrixRole struct {
	Role  string
	Label string
}

// MatrixRoles lists the matrix columns in Python's MATRIX_ROLES
// order (settings.py:632): Cashier, Manager, Admin, Supervisor,
// Warehouse, User. Go has no rbac entry for the customer ("User")
// role, so its column is all ❌ — Go holds no customer-role staff
// permissions (customer browsing is the storefront, not staff RBAC).
var MatrixRoles = []MatrixRole{
	{Role: rbac.RoleCashier, Label: "كاشير"},
	{Role: rbac.RoleManager, Label: "مدير"},
	{Role: rbac.RoleAdmin, Label: "مدير النظام"},
	{Role: rbac.RoleSupervisor, Label: "مشرف"},
	{Role: rbac.RoleWarehouse, Label: "أمين مخزن"},
	{Role: "customer", Label: "مستخدم عادي"},
}

// MatrixRow is one permission across all matrix roles; Cells is
// aligned with MatrixRoles (Manager == Admin via EffectiveRole, so
// those two cells always agree).
type MatrixRow struct {
	Perm  string
	Label string
	Cells []bool
}

// PermissionMatrix returns one row per catalogue permission — Go's
// ACTUAL catalogue, never Python's 91-row count (Python's matrix
// lists feature rows, many sharing one auth action; Go's rows are
// the rbac permission constants).
func PermissionMatrix() []MatrixRow {
	rows := make([]MatrixRow, 0, len(permissionCatalog))
	for _, p := range permissionCatalog {
		cells := make([]bool, 0, len(MatrixRoles))
		for _, r := range MatrixRoles {
			cells = append(cells, rbac.Can(r.Role, p.Perm))
		}
		rows = append(rows, MatrixRow{Perm: p.Perm, Label: p.Label, Cells: cells})
	}
	return rows
}

func scanUserRecord(row *sql.Row) (UserRecord, error) {
	var u UserRecord
	var active, must int
	var custID sql.NullInt64
	err := row.Scan(&u.ID, &u.UserName, &u.FullName, &u.Role, &u.Phone, &custID, &active, &must, &u.CreatedDate)
	if err != nil {
		return u, err
	}
	u.IsActive = active == 1
	u.MustChangePassword = must == 1
	if custID.Valid {
		u.CustomerID = custID.Int64
		u.HasCustomerID = true
	}
	return u, nil
}

// ListUsers returns all users (admin).
func (s *Store) ListUsers(ctx context.Context, user *auth.User) ([]UserRecord, error) {
	if err := rbac.Require(user.Role, rbac.PermManageUsers); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT UserID,UserName,FullName,Role,COALESCE(Phone,''),
		CustomerID,IsActive,MustChangePassword,
		COALESCE(CreatedDate,'') FROM Users ORDER BY UserID`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRecord
	for rows.Next() {
		var u UserRecord
		var active, must int
		var custID sql.NullInt64
		if err := rows.Scan(&u.ID, &u.UserName, &u.FullName, &u.Role, &u.Phone, &custID, &active, &must, &u.CreatedDate); err != nil {
			return nil, err
		}
		u.IsActive = active == 1
		u.MustChangePassword = must == 1
		if custID.Valid {
			u.CustomerID = custID.Int64
			u.HasCustomerID = true
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// GetUser returns one user by id (admin).
func (s *Store) GetUser(ctx context.Context, user *auth.User, id int64) (UserRecord, error) {
	var u UserRecord
	if err := rbac.Require(user.Role, rbac.PermManageUsers); err != nil {
		return u, err
	}
	u, err := scanUserRecord(s.DB.QueryRow(`SELECT UserID,UserName,FullName,Role,COALESCE(Phone,''),
		CustomerID,IsActive,MustChangePassword,
		COALESCE(CreatedDate,'') FROM Users WHERE UserID=?`, id))
	if err == sql.ErrNoRows {
		return u, errors.New("المستخدم غير موجود")
	}
	return u, err
}

// normalizePhoneInput normalises an optional phone (M6-2, Python
// services.py create_user/update_user): empty = no phone ("", nil);
// otherwise auth.NormalizePhone (Python's error text, verbatim).
func normalizePhoneInput(phone *string) (string, error) {
	if phone == nil {
		return "", nil
	}
	p := strings.TrimSpace(*phone)
	if p == "" {
		return "", nil
	}
	return auth.NormalizePhone(p)
}

// checkPhoneClashTx enforces Python's unique-among-ACTIVE rule: no other
// ACTIVE user may hold the normalised phone (inactive duplicates are
// allowed, exactly like services.py — the clash query filters IsActive=1).
func checkPhoneClashTx(tx *sql.Tx, phone string, excludeID int64) error {
	if phone == "" {
		return nil
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM Users WHERE Phone=? AND IsActive=1 AND UserID<>?`,
		phone, excludeID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errors.New("رقم الهاتف مستخدم بالفعل")
	}
	return nil
}

// checkCustomerExistsTx enforces Python's "customer must exist" rule
// (services.py: "العميل غير موجود"). No IsActive filter — Python checks
// existence only.
func checkCustomerExistsTx(tx *sql.Tx, customerID int64) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM Customers WHERE CustomerID=?`, customerID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return errors.New("العميل غير موجود")
	}
	return nil
}

// CreateUser creates a user (admin). Username is required and unique;
// password is required (min 4 chars); role must be one of the known roles
// (staff five + "customer", the storefront account role — see validRole).
// M6-2: an optional phone is normalised on write and must be unique among
// ACTIVE users; an optional customer_id must reference an existing
// Customers row.
func (s *Store) CreateUser(ctx context.Context, user *auth.User, in UserInput) (int64, error) {
	if err := rbac.Require(user.Role, rbac.PermManageUsers); err != nil {
		return 0, err
	}
	in.UserName = strings.TrimSpace(in.UserName)
	in.FullName = strings.TrimSpace(in.FullName)
	if in.UserName == "" {
		return 0, errors.New("اسم المستخدم مطلوب")
	}
	if len(in.Password) < 4 {
		return 0, errors.New("كلمة المرور مطلوبة (4 أحرف على الأقل)")
	}
	if !validRole(in.Role) {
		return 0, errors.New("الدور غير صحيح")
	}
	phone, err := normalizePhoneInput(in.Phone)
	if err != nil {
		return 0, err
	}
	var custID sql.NullInt64
	if in.CustomerID != nil && *in.CustomerID != 0 {
		custID = sql.NullInt64{Int64: *in.CustomerID, Valid: true}
	}
	var id int64
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM Users WHERE UserName=?`, in.UserName).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errors.New("اسم المستخدم موجود مسبقًا")
		}
		if err := checkPhoneClashTx(tx, phone, 0); err != nil {
			return err
		}
		if custID.Valid {
			if err := checkCustomerExistsTx(tx, custID.Int64); err != nil {
				return err
			}
		}
		active := 0
		if in.IsActive {
			active = 1
		}
		res, err := tx.Exec(`INSERT INTO Users(UserName,Password,FullName,Role,Phone,CustomerID,IsActive,MustChangePassword,CreatedDate)
			VALUES(?,?,?,?,?,?,?,0,?)`, in.UserName, auth.HashPassword(in.Password), in.FullName, in.Role, phone, custID, active, Today())
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "create_user", "users", nil, 0, 0, "",
			fmt.Sprintf("إنشاء مستخدم %s (%s)", in.UserName, rbac.RoleDisplayName(in.Role)))
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// UpdateUser edits a user (admin). Username cannot change; an empty password
// keeps the existing one. M6-2: Phone/CustomerID follow the pointer
// convention — nil leaves the field unchanged, Phone "" clears the phone,
// CustomerID 0 unlinks the customer; a given phone is normalised and must
// be unique among ACTIVE users (excluding this user), a given customer
// must exist (Python services.py update_user).
func (s *Store) UpdateUser(ctx context.Context, user *auth.User, id int64, in UserInput) error {
	if err := rbac.Require(user.Role, rbac.PermManageUsers); err != nil {
		return err
	}
	in.FullName = strings.TrimSpace(in.FullName)
	if !validRole(in.Role) {
		return errors.New("الدور غير صحيح")
	}
	if in.Password != "" && len(in.Password) < 4 {
		return errors.New("كلمة المرور يجب أن تكون 4 أحرف على الأقل")
	}
	phoneSet := in.Phone != nil
	phone, err := normalizePhoneInput(in.Phone)
	if err != nil {
		return err
	}
	custSet := in.CustomerID != nil
	var custID sql.NullInt64
	if custSet && *in.CustomerID != 0 {
		custID = sql.NullInt64{Int64: *in.CustomerID, Valid: true}
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		var curRole string
		var curActive int
		if err := tx.QueryRow(`SELECT Role,IsActive FROM Users WHERE UserID=?`, id).Scan(&curRole, &curActive); err == sql.ErrNoRows {
			return errors.New("المستخدم غير موجود")
		} else if err != nil {
			return err
		}
		// Refuse demoting/disabling the last admin-level account.
		if (curRole == "admin" || curRole == "manager") && (in.Role != "admin" && in.Role != "manager" || !in.IsActive) {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM Users WHERE Role IN ('admin','manager') AND IsActive=1 AND UserID<>?`, id).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return errors.New("لا يمكن تعطيل أو تنزيل آخر مدير — يجب وجود مدير مفعّل واحد على الأقل")
			}
		}
		if phoneSet {
			if err := checkPhoneClashTx(tx, phone, id); err != nil {
				return err
			}
		}
		if custSet && custID.Valid {
			if err := checkCustomerExistsTx(tx, custID.Int64); err != nil {
				return err
			}
		}
		active := 0
		if in.IsActive {
			active = 1
		}
		// M6-2: phone/customer updates are separate SETs so a nil
		// pointer leaves the stored value untouched.
		sets := `FullName=?,Role=?,IsActive=?`
		args := []any{in.FullName, in.Role, active}
		if in.Password != "" {
			sets = `Password=?,` + sets
			args = append([]any{auth.HashPassword(in.Password)}, args...)
		}
		if phoneSet {
			sets += `,Phone=?`
			args = append(args, phone)
		}
		if custSet {
			sets += `,CustomerID=?`
			args = append(args, custID)
		}
		args = append(args, id)
		if _, err := tx.Exec(`UPDATE Users SET `+sets+` WHERE UserID=?`, args...); err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "update_user", "users", nil, 0, 0, "",
			fmt.Sprintf("تعديل مستخدم %d (%s)", id, rbac.RoleDisplayName(in.Role)))
	})
}

// DeleteUser deletes a user (admin). The currently logged-in user cannot be
// deleted, nor can the last admin-level account.
func (s *Store) DeleteUser(ctx context.Context, user *auth.User, id int64) error {
	if err := rbac.Require(user.Role, rbac.PermManageUsers); err != nil {
		return err
	}
	if id == user.ID {
		return errors.New("لا يمكن حذف المستخدم الحالي")
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		var uname, role string
		if err := tx.QueryRow(`SELECT UserName,Role FROM Users WHERE UserID=?`, id).Scan(&uname, &role); err == sql.ErrNoRows {
			return errors.New("المستخدم غير موجود")
		} else if err != nil {
			return err
		}
		if role == "admin" || role == "manager" {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM Users WHERE Role IN ('admin','manager') AND IsActive=1 AND UserID<>?`, id).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return errors.New("لا يمكن حذف آخر مدير — يجب وجود مدير مفعّل واحد على الأقل")
			}
		}
		if _, err := tx.Exec(`DELETE FROM Users WHERE UserID=?`, id); err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "delete_user", "users", nil, 0, 0, "",
			fmt.Sprintf("حذف مستخدم %s", uname))
	})
}
