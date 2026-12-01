// Package web — M5-1: admin expenses HTML handlers.
//
// Python: app/ui/admin_expenses.py FrmAdminExpenses (list + add +
// delete + CSV export). The screen is gated on record_expense
// (§15 row 31: Admin/Manager/Supervisor/Cashier); CSV export is
// Admin/Manager only (§15 row 74, export_csv). Amounts in HTML forms
// are EGP decimals; formMoneyExact refuses sub-piaster input before
// it can be rounded (Python R1-L5).
package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
	"cashierpos-go/internal/store"
)

// registerM5AdminExpensesRoutes registers the M5 admin-expenses
// routes. Called from routes.go inside the delimited M5 block.
func (s *Server) registerM5AdminExpensesRoutes(m *http.ServeMux) {
	// --- M5 admin expenses (HTML) ---
	m.HandleFunc("GET /admin-expenses", s.RequirePerm(rbac.PermRegisterExpense, s.adminExpensesPage))
	m.HandleFunc("POST /admin-expenses", s.RequirePerm(rbac.PermRegisterExpense, s.adminExpenseCreateSubmit))
	m.HandleFunc("POST /admin-expenses/{id}/delete", s.RequirePerm(rbac.PermRegisterExpense, s.adminExpenseDeleteSubmit))
	// Python: CSV export is Admin/Manager only (§15 row 74).
	m.HandleFunc("GET /admin-expenses/export", s.RequirePerm(rbac.PermExportCSV, s.adminExpensesExport))
}

// adminExpenseCategoryTotal is one per-category total for the
// screen's totals line (Python lbl_totals: count — grand total —
// per-category breakdown).
type adminExpenseCategoryTotal struct {
	Category string
	Total    money.Cents
}

// adminExpensesTotals builds the screen totals from the listed rows
// (exact cents — the sums are computed here, not re-queried).
func adminExpensesTotals(list []*store.AdminExpense) (money.Cents, []adminExpenseCategoryTotal) {
	var total money.Cents
	byCat := map[string]money.Cents{}
	var order []string
	for _, e := range list {
		total += e.Amount
		if _, ok := byCat[e.Category]; !ok {
			order = append(order, e.Category)
		}
		byCat[e.Category] += e.Amount
	}
	var cats []adminExpenseCategoryTotal
	for _, c := range order {
		cats = append(cats, adminExpenseCategoryTotal{Category: c, Total: byCat[c]})
	}
	return total, cats
}

// adminExpensesPageData is the admin_expenses.html data.
func (s *Server) adminExpensesPageData(r *http.Request) (map[string]any, error) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" || to == "" {
		// Python screen defaults: from = 1st of the month, to = today.
		today := store.Today()
		if from == "" {
			from = today[:8] + "01"
		}
		if to == "" {
			to = today
		}
	}
	list, err := s.Store.ListAdminExpenses(r.Context(), u, from, to)
	if err != nil {
		return nil, err
	}
	total, cats := adminExpensesTotals(list)
	return map[string]any{"Expenses": list, "From": from, "To": to,
		"Count": len(list), "Total": total, "ByCategory": cats}, nil
}

// adminExpensesErrorData is the error-path data for
// admin_expenses.html (same shape as the success path, so the
// template never derefs a missing key).
func (s *Server) adminExpensesErrorData(r *http.Request) map[string]any {
	data, _ := s.adminExpensesPageData(r)
	if data == nil {
		return map[string]any{"Expenses": nil, "From": "", "To": "",
			"Count": 0, "Total": money.Cents(0), "ByCategory": nil}
	}
	return data
}

// adminExpensesFormErrorData is the create-error data: the list data
// plus every field the user typed, so an error re-render does not
// make them retype the form (R2F-B L-6). The date follows the
// purchase form's B-M1 precedent (purchaseFormDate): a real
// YYYY-MM-DD survives, anything else falls back to the page's To
// (today) — never a garbage value.
func (s *Server) adminExpensesFormErrorData(r *http.Request) map[string]any {
	data := s.adminExpensesErrorData(r)
	date := strings.TrimSpace(r.FormValue("expense_date"))
	if parsed, err := time.Parse("2006-01-02", date); err != nil || parsed.Format("2006-01-02") != date {
		if to, ok := data["To"].(string); ok && to != "" {
			date = to
		}
	}
	data["ExpenseDate"] = date
	data["Category"] = strings.TrimSpace(r.FormValue("category"))
	data["CustomCategory"] = strings.TrimSpace(r.FormValue("custom_category"))
	data["Description"] = strings.TrimSpace(r.FormValue("description"))
	data["Amount"] = strings.TrimSpace(r.FormValue("amount"))
	return data
}

func (s *Server) adminExpensesPage(w http.ResponseWriter, r *http.Request) {
	data, err := s.adminExpensesPageData(r)
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "admin_expenses.html", Page{Title: "المصروفات الإدارية", Error: "تعذّر تحميل المصروفات الإدارية",
			Data: s.adminExpensesErrorData(r)})
		return
	}
	_ = s.render(w, r, "admin_expenses.html", Page{Title: "المصروفات الإدارية", ActiveNav: "admin-expenses",
		Notice: noticeFromQuery(r), Data: data})
}

func (s *Server) adminExpenseCreateSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	amount, err := formMoneyExact(r, "amount")
	if err != nil {
		_ = s.render(w, r, "admin_expenses.html", Page{Title: "المصروفات الإدارية", Error: safeHTMLErr(err),
			Data: s.adminExpensesFormErrorData(r)})
		return
	}
	_, err = s.Store.AddAdminExpense(r.Context(), u, r.FormValue("expense_date"),
		r.FormValue("category"), r.FormValue("custom_category"), r.FormValue("description"), amount)
	if err != nil {
		_ = s.render(w, r, "admin_expenses.html", Page{Title: "المصروفات الإدارية", Error: safeHTMLErr(err),
			Data: s.adminExpensesFormErrorData(r)})
		return
	}
	s.redirectWithNotice(w, r, "/admin-expenses", "تم تسجيل المصروف")
}

func (s *Server) adminExpenseDeleteSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	id, err := pathID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Store.DeleteAdminExpense(r.Context(), u, id); err != nil {
		_ = s.render(w, r, "admin_expenses.html", Page{Title: "المصروفات الإدارية", Error: safeHTMLErr(err),
			Data: s.adminExpensesErrorData(r)})
		return
	}
	s.redirectWithNotice(w, r, "/admin-expenses", "تم حذف المصروف")
}

func (s *Server) adminExpensesExport(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	list, err := s.Store.ListAdminExpenses(r.Context(), u, from, to)
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	var b strings.Builder
	b.WriteString("التاريخ,الفئة,البيان,المبلغ (قرش),المستخدم\n")
	for _, e := range list {
		b.WriteString(e.ExpenseDate + "," + strings.ReplaceAll(e.Category, ",", "،") + "," +
			strings.ReplaceAll(e.Description, ",", "،") + "," + strconv.FormatInt(int64(e.Amount), 10) + "," +
			e.UserName + "\n")
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=admin_expenses.csv")
	_, _ = w.Write([]byte("\xef\xbb\xbf" + b.String()))
}
