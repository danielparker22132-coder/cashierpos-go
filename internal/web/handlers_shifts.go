// Package web — B2: shifts / drawer / cash count / returns / expenses /
// daily close handlers.
//
// All routes are registered by the single function
// registerShiftsRoutes, which routes.go (B5) calls from Server.routes().
// Every mutating service call re-checks permissions in the service layer;
// handlers add RequireLogin / RequirePerm as a UI gate only.
// Amounts in HTML forms are EGP decimals ("12.50"); JSON APIs accept
// either "amount": "12.50" (EGP string) or "amount_cents": 1250.
// Template convention (B5, current): each page file is its own
// top-level template wrapped in chrome-top / chrome-bottom — no shared
// {{define "content"}}.
package web

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"

	"cashierpos-go/internal/money"
	"cashierpos-go/internal/rbac"
	"cashierpos-go/internal/store"
)

// registerShiftsRoutes registers every B2 HTML page and JSON API route.
// It is called from routes.go (B5 wiring); do not call it twice.
func (s *Server) registerShiftsRoutes(m *http.ServeMux) {
	// --- Shifts + drawer (HTML) ---
	m.HandleFunc("GET /shifts", s.RequireLogin(s.shiftsPage))
	m.HandleFunc("GET /shifts/{id}", s.RequireLogin(s.shiftDetailPage))
	// M4-4/M4-3: auto-close history view + manual "close stale shifts
	// now" action (Admin/Manager only — the manual sweep bypasses the
	// auto-close toggle, like Python close_all_stale_shifts manual=True).
	m.HandleFunc("GET /shifts/stale-history", s.RequirePerm("view_audit", s.staleHistoryPage))
	m.HandleFunc("POST /shifts/close-stale", s.RequirePerm("access_settings", s.closeStaleShiftsSubmit))
	m.HandleFunc("POST /shifts/open", s.RequirePerm("open_shift", s.shiftOpenSubmit))
	m.HandleFunc("POST /shifts/close", s.RequireLogin(s.shiftCloseSubmit))
	m.HandleFunc("POST /cashbox/in", s.RequirePerm("move_cashbox", s.cashBoxInSubmit))
	m.HandleFunc("POST /cashbox/out", s.RequirePerm("move_cashbox", s.cashBoxOutSubmit))
	m.HandleFunc("POST /cashbox/count", s.RequirePerm("enter_cash_count", s.cashCountSubmit))
	m.HandleFunc("POST /cashbox/count/{id}/review", s.RequirePerm("review_cash_count", s.cashCountReviewSubmit))
	m.HandleFunc("GET /cashcount-approvals", s.RequirePerm("view_cashcount_approvals", s.cashcountApprovalsPage))
	// --- Returns (HTML) ---
	m.HandleFunc("GET /returns", s.RequirePerm("do_return", s.returnsPage))
	m.HandleFunc("POST /returns", s.RequirePerm("do_return", s.returnSubmit))
	m.HandleFunc("POST /returns/all", s.RequirePerm("do_return", s.returnAllSubmit))
	m.HandleFunc("POST /returns/preview", s.RequirePerm("do_return", s.returnPreviewSubmit))
	m.HandleFunc("GET /returns/analysis", s.RequirePerm("view_return_analysis", s.returnsAnalysisPage))
	m.HandleFunc("GET /returns/damaged", s.RequirePerm("do_return", s.damagedStockPage))
	// --- Expenses (HTML) ---
	m.HandleFunc("GET /expenses", s.RequirePerm("register_expense", s.expensesPage))
	m.HandleFunc("POST /expenses", s.RequirePerm("register_expense", s.expenseCreateSubmit))
	m.HandleFunc("POST /expenses/{id}/edit", s.RequirePerm("register_expense", s.expenseEditSubmit))
	m.HandleFunc("POST /expenses/{id}/delete", s.RequirePerm("register_expense", s.expenseDeleteSubmit))
	m.HandleFunc("GET /expenses/export", s.RequirePerm("register_expense", s.expensesExport))
	// --- Daily close (HTML) ---
	m.HandleFunc("GET /dailyclose", s.RequirePerm("access_daily_close", s.dailyClosePage))
	// M12 X-13/P-14: record the counted-cash close of a day.
	m.HandleFunc("POST /dailyclose/close", s.RequirePerm("access_daily_close", s.dailyCloseSubmit))

	// --- JSON API: shifts ---
	m.HandleFunc("POST /api/shifts/open", s.RequirePerm("open_shift", s.apiShiftOpen))
	m.HandleFunc("POST /api/shifts/close", s.RequireLogin(s.apiShiftClose))
	m.HandleFunc("GET /api/shifts/status", s.RequireLogin(s.apiShiftStatus))
	m.HandleFunc("GET /api/shifts/summary", s.RequireLogin(s.apiShiftSummary))
	m.HandleFunc("GET /api/shifts", s.RequireLogin(s.apiShiftsList))
	// FIX-12 SW-M08: CSV export of the shift monitor (open shifts +
	// cashier performance). The /shifts/monitor page itself is wired in
	// handlers_admin.go; this export route lives here (lane D) and
	// serialises the existing ShiftMonitorFor data.
	m.HandleFunc("GET /shifts/monitor/export", s.RequirePerm(rbac.PermShiftMonitor, s.shiftMonitorExport))
	// --- JSON API: cashbox + cash count ---
	m.HandleFunc("POST /api/cashbox/in", s.RequirePerm("move_cashbox", s.apiCashBoxIn))
	m.HandleFunc("POST /api/cashbox/out", s.RequirePerm("move_cashbox", s.apiCashBoxOut))
	m.HandleFunc("GET /api/cashbox", s.RequirePerm("move_cashbox", s.apiCashBoxList))
	m.HandleFunc("POST /api/cashbox/count", s.RequirePerm("enter_cash_count", s.apiCashCountCreate))
	m.HandleFunc("POST /api/cashbox/count/review", s.RequirePerm("review_cash_count", s.apiCashCountReview))
	m.HandleFunc("GET /api/cashbox/counts", s.RequireLogin(s.apiCashCountsList))
	m.HandleFunc("GET /api/cashcount-approvals", s.RequirePerm("view_cashcount_approvals", s.apiCashcountApprovals))
	// --- JSON API: returns ---
	m.HandleFunc("POST /api/returns", s.RequirePerm("do_return", s.apiReturnCreate))
	m.HandleFunc("POST /api/returns/all", s.RequirePerm("do_return", s.apiReturnAll))
	m.HandleFunc("POST /api/returns/preview", s.RequirePerm("do_return", s.apiReturnPreview))
	m.HandleFunc("GET /api/returns", s.RequirePerm("do_return", s.apiReturnsList))
	m.HandleFunc("GET /api/returns/analysis", s.RequirePerm("view_return_analysis", s.apiReturnsAnalysis))
	m.HandleFunc("GET /api/returns/damaged", s.RequirePerm("do_return", s.apiDamagedStockList))
	m.HandleFunc("POST /api/returns/damaged/dispose", s.RequirePerm("adjust_stock", s.apiDamagedStockDispose))
	// --- JSON API: expenses ---
	m.HandleFunc("POST /api/expenses", s.RequirePerm("register_expense", s.apiExpenseCreate))
	m.HandleFunc("GET /api/expenses", s.RequirePerm("register_expense", s.apiExpensesList))
	m.HandleFunc("PUT /api/expenses/{id}", s.RequirePerm("register_expense", s.apiExpenseUpdate))
	m.HandleFunc("DELETE /api/expenses/{id}", s.RequirePerm("register_expense", s.apiExpenseDelete))
	// --- JSON API: daily close + advanced reports ---
	m.HandleFunc("GET /api/dailyclose", s.RequirePerm("access_daily_close", s.apiDailyClose))
	m.HandleFunc("GET /api/dailyclose/report", s.RequirePerm("view_reports", s.apiDailyCloseReport))
}

// ---------------------------------------------------------------- helpers

func (s *Server) shiftsPageData(r *http.Request) (map[string]any, error) {
	u := CurrentUser(r)
	ctx := r.Context()
	data := map[string]any{"Date": store.Today()}
	// M4-1: global stale-shift sweep before the all-users shifts
	// listing is read — best-effort, never blocks the page.
	_, _ = s.Store.CloseAllStaleShifts(ctx, false, nil)
	st, err := s.Store.GetShiftStatus(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	data["Status"] = st
	// M4-5: orphan safety net — a previous-day open shift that
	// survived the rollover (toggle OFF, or a failed close) shows as
	// a banner with an explicit-id close button. Normally nil.
	orphan, _ := s.Store.OrphanShiftForUser(ctx, u.ID)
	data["Orphan"] = orphan
	open, _ := s.Store.OpenShiftForUser(ctx, u.ID)
	data["OpenShift"] = open
	if open != nil {
		sum, err := s.Store.ShiftSummary(ctx, open.ID)
		if err != nil {
			return nil, err
		}
		data["Summary"] = sum
		counts, _ := s.Store.ListCashCounts(ctx, u, open.ID)
		data["CashCounts"] = counts
	}
	movements, _ := s.Store.ListCashBoxMovements(ctx, u, "", 0)
	data["Movements"] = movements
	// PEER APPROVAL (jony 2026-11-25): reviewers see every pending
	// count (any shift, any user) so a peer cashier or a manager can
	// review a count that is not on their own shift.
	data["CanReviewCashCount"] = rbac.Can(u.Role, rbac.PermReviewCashCount)
	if rbac.Can(u.Role, rbac.PermReviewCashCount) {
		pending, _ := s.Store.ListPendingCashCounts(ctx, u)
		data["PendingCounts"] = pending
	}
	expenses, _ := s.Store.ListExpenses(ctx, u, "", "")
	data["Expenses"] = expenses
	shifts, _ := s.Store.ListShiftsByDate(ctx, store.Today())
	if !rbac.Can(u.Role, rbac.PermViewAllCashBox) {
		var own []*store.Shift
		for _, sh := range shifts {
			if sh.UserID == u.ID {
				own = append(own, sh)
			}
		}
		shifts = own
	}
	// PR10-L2: open shifts show the live summary's Expected, not
	// the stored 0.00 — the same override DailyClose applies
	// (shared helper, so the tables cannot drift apart). Best
	// effort on the page: a summary error leaves the stored
	// values in place and is logged, rather than failing the
	// whole page; the API below is strict instead.
	if err := s.Store.ApplyLiveSummaryToOpenShifts(ctx, shifts); err != nil {
		LogErr(r, err)
	}
	data["ShiftsToday"] = shifts
	return data, nil
}

// staleHistoryPage renders the auto-close history (M4-4): which shifts
// were auto-closed, when, and by what rule — built from the flagged
// audit rows (Python close_all_stale_shifts_report detail).
func (s *Server) staleHistoryPage(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	entries, err := s.Store.ListAutoCloseHistory(r.Context(), u, 100)
	if err != nil {
		s.renderAdminErr(w, r, "stale_history.html", Page{Title: "سجل الإغلاق التلقائي للشيفتات"}, err)
		return
	}
	_ = s.render(w, r, "stale_history.html", Page{Title: "سجل الإغلاق التلقائي للشيفتات",
		Data: map[string]any{"Entries": entries}})
}

// closeStaleShiftsSubmit runs the manual "close stale shifts now"
// action (M4-3, Python close_all_stale_shifts manual=True): it works
// even with the auto-close toggle OFF, closes every stale shift for
// all users, and re-renders Settings with the result. R2 #10: a busy
// sweep reports Busy, never "no stale shifts". R2 B-L2: a failed-only
// sweep never claims "تم إغلاق 0".
func (s *Server) closeStaleShiftsSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	rep, err := s.Store.CloseAllStaleShifts(r.Context(), true, u)
	if err != nil {
		s.settingsReload(w, r, "", err)
		return
	}
	var notice string
	switch {
	case rep.Busy:
		notice = "جارٍ إغلاق الشيفتات المتأخرة — حاول مرة أخرى بعد قليل"
	case len(rep.Closed) == 0 && len(rep.Failed) > 0:
		notice = "فشل إغلاق " + strconv.Itoa(len(rep.Failed)) + " شيفت متأخر — لم يُغلق أي شيفت"
	case len(rep.Closed) > 0:
		notice = "تم إغلاق " + strconv.Itoa(len(rep.Closed)) + " شيفت متأخر"
		if len(rep.Failed) > 0 {
			notice += " — فشل إغلاق " + strconv.Itoa(len(rep.Failed)) + " شيفت"
		}
	default:
		notice = "لا توجد شيفتات متأخرة لإغلاقها"
	}
	s.settingsReload(w, r, notice, nil)
}

// ---------------------------------------------------------------- shifts HTML

// shiftsErrorData returns page data for an error render of shifts.html:
// the full page data when it loads, else a minimal map — the template
// derefs .Data.Status directly, so rendering with a nil Data 500s instead
// of showing the guard's message (FIX-12 SW-M04).
func (s *Server) shiftsErrorData(r *http.Request) map[string]any {
	if data, err := s.shiftsPageData(r); err == nil && data != nil {
		return data
	}
	return map[string]any{"Date": store.Today()}
}

// expensesErrorData is the shiftsErrorData equivalent for expenses.html,
// which derefs .Data.From / .Data.To / .Data.Expenses (FIX-12 SW-M04).
func (s *Server) expensesErrorData(r *http.Request) map[string]any {
	list, _ := s.Store.ListExpenses(r.Context(), CurrentUser(r), "", "")
	return map[string]any{"Expenses": list,
		"From": r.URL.Query().Get("from"), "To": r.URL.Query().Get("to")}
}

// returnsFilterFromForm reads the from/to filter a returns POST
// carried. FX-I (L-C): the POST actions are bare (/returns,
// /returns/preview, /returns/all — no query string), so the filter
// can only arrive in the body, via the hidden from/to inputs in the
// return forms. Trimmed raw, exactly like returnsPage passes the GET
// query values straight through; ListReturns treats an empty value
// as today and a garbage value as matching nothing, so no new
// validation is invented here.
func returnsFilterFromForm(r *http.Request) (string, string) {
	return strings.TrimSpace(r.FormValue("from")), strings.TrimSpace(r.FormValue("to"))
}

// returnsRedirectDest builds the /returns destination for a successful
// return POST, keeping the from/to filter the POST carried (FX-K):
// /returns?from=…&to=… when the POST carried non-empty values, else
// bare /returns. redirectWithNotice appends &notice= (or ?notice=)
// to whatever destination it is given, so the notice survives either
// way. Only non-empty values are emitted — no empty from=/to= params.
func returnsRedirectDest(r *http.Request) string {
	from, to := returnsFilterFromForm(r)
	if from == "" && to == "" {
		return "/returns"
	}
	q := url.Values{}
	if from != "" {
		q.Set("from", from)
	}
	if to != "" {
		q.Set("to", to)
	}
	return "/returns?" + q.Encode()
}

// returnsErrorData is the shiftsErrorData equivalent for returns.html,
// which derefs .Data.From / .Data.To / .Data.Returns (FIX-12 SW-M04).
func (s *Server) returnsErrorData(r *http.Request, from, to string) map[string]any {
	list, _ := s.Store.ListReturns(r.Context(), CurrentUser(r), from, to)
	return map[string]any{"Returns": list, "From": from, "To": to}
}

// returnRawFormLines builds PreviewLines from the RAW submitted
// product_id/qty values, padded to the form's 3 rows. Used on parse
// errors, where the values were never parsed: the invalid value
// itself is shown so the user fixes one field instead of retyping
// everything.
func returnRawFormLines(r *http.Request) []returnFormLine {
	_ = r.ParseForm()
	pids := r.Form["product_id"]
	qtys := r.Form["qty"]
	n := len(pids)
	if len(qtys) > n {
		n = len(qtys)
	}
	out := make([]returnFormLine, 0, 3)
	for i := 0; i < n; i++ {
		var pid, qty string
		if i < len(pids) {
			pid = strings.TrimSpace(pids[i])
		}
		if i < len(qtys) {
			qty = strings.TrimSpace(qtys[i])
		}
		out = append(out, returnFormLine{ProductID: pid, Qty: qty})
	}
	for len(out) < 3 {
		out = append(out, returnFormLine{})
	}
	return out
}

// returnsErrorDataWithForm is returnsErrorData plus the submitted
// form values, under the same explicit keys the preview-success path
// sets (InvoiceID/Reason/Method/Condition/PreviewLines — FX-E #2).
// invID is the parsed id when parsing succeeded, else the raw typed
// value. lines are the parsed lines when parsing succeeded; nil falls
// back to the raw form values so a bad qty stays visible. FX-F (F1):
// an EMPTY parsed list falls back the same way — parseReturnLines
// used to silently drop a mistyped/zero product_id or a zero qty and
// return a non-nil empty slice, so the service-error leg took the
// parsed branch (3 blank rows) and the typed value vanished. An
// all-blank submission renders the same 3 blank rows either way, so
// the fallback is invisible there.
func (s *Server) returnsErrorDataWithForm(r *http.Request, invID any, lines []store.ReturnLineInput) map[string]any {
	// FX-I (L-C): the filter the POST carried survives the error
	// render — the list is re-queried for the same range instead of
	// resetting to today/unfiltered.
	from, to := returnsFilterFromForm(r)
	data := s.returnsErrorData(r, from, to)
	data["InvoiceID"] = invID
	data["Reason"] = r.FormValue("reason")
	data["Method"] = r.FormValue("method")
	data["Condition"] = r.FormValue("condition")
	if len(lines) == 0 {
		data["PreviewLines"] = returnRawFormLines(r)
	} else {
		data["PreviewLines"] = returnPreviewLines(lines)
	}
	return data
}

// isDenialErr reports whether err is a permission denial: the rbac
// "غير مسموح …" text. A cashier self-review refusal (ErrSelfReview)
// carries that same prefix (FIX-13 I2); the errors.Is special-case
// below is kept as a guard so the gate stays 403 even if the text
// is ever reworded. Denials answer 403, not 400 (FIX-12 SW-L08).
func isDenialErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, store.ErrSelfReview) {
		return true
	}
	return strings.HasPrefix(err.Error(), "غير مسموح")
}

// FIX-25 Observation E: a raw DB/driver error must never reach the
// client as a 400/404 body ("SQL logic error: no such table: ...").
// apiErrForService maps a store/service-layer error to its HTTP status:
// a permission denial is 403 with the service's own denial text
// (FIX-12 SW-L08); an overflow is 400 with the Arabic message; an
// exact "…غير موجود" sentinel (or "لم يتم العثور على …") is 404 with
// that text; a raw driver/DB error is 500 with the generic message via
// apiErrInternal; any other error is a safe Arabic business error and
// stays 400 with the service text — e.g. CloseShift "لا يوجد شيفت
// مفتوح لإغلاقه" must stay 400 (e2e expectDenied accepts 400/403
// only), so the fall-through is NOT a blanket 500.
func apiErrForService(w http.ResponseWriter, r *http.Request, err error) {
	if isDenialErr(err) {
		apiErr(w, http.StatusForbidden, err)
		return
	}
	if errors.Is(err, money.ErrOverflow) || strings.Contains(strings.ToLower(err.Error()), "integer overflow") {
		apiErr(w, http.StatusBadRequest, money.ErrOverflow)
		return
	}
	if isNotFoundErr(err) {
		apiErr(w, http.StatusNotFound, err)
		return
	}
	if isDriverErr(err) {
		apiErrInternal(w, r, err)
		return
	}
	apiErr(w, http.StatusBadRequest, err)
}

// isNotFoundErr reports whether err is a store "not found" sentinel:
// every such sentinel ends in "غير موجود"/"غير موجودة", except the
// barcode lookup, which reports "لم يتم العثور على المنتج: …".
func isNotFoundErr(err error) bool {
	msg := err.Error()
	return strings.HasSuffix(msg, "غير موجود") || strings.HasSuffix(msg, "غير موجودة") ||
		strings.Contains(msg, "لم يتم العثور على")
}

// isDriverErr reports whether err is a raw DB/driver (or other
// library) error rather than a store Arabic literal. Two layers:
// known sqlite/sql substrings, plus a fallback — every store
// business/validation literal is Arabic, so an error text with no
// Arabic letter at all cannot be a safe service string and is
// treated as a driver/library error.
func isDriverErr(err error) bool {
	// FIX-26 R26-D-F1: OR-union with the former isSQLiteDriverErr
	// (handlers_customers.go): errors.As catches a *sqlite.Error even
	// when its message carries no listed substring and is wrapped in
	// Arabic (where the substring/fallback legs below cannot see it);
	// the substring list + no-Arabic fallback catch Latin-only
	// non-driver errors (real JSON/Scan errors, sql.ErrNoRows,
	// context errors) that errors.As misses.
	var se *sqlite.Error
	if errors.As(err, &se) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, sub := range []string{
		"sql logic error", "no such table", "no such column", "no such function",
		"no such trigger", "no such view", "database is locked",
		"database table is locked", "disk i/o error", "readonly database",
		"unable to open", "constraint failed", "unique constraint",
		"foreign key constraint", "not null constraint", "check constraint",
		"syntax error", "table already exists", "database disk image is malformed",
		"file is not a database", "out of memory", "interrupted",
		"no rows in result set", "sql: ", "driver: ",
		"no such file or directory",
	} {
		if strings.Contains(msg, sub) {
			return true
		}
	}
	for _, r := range err.Error() {
		if r >= 0x0600 && r <= 0x06FF {
			return false
		}
	}
	return true
}

func (s *Server) shiftsPage(w http.ResponseWriter, r *http.Request) {
	data, err := s.shiftsPageData(r)
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: "تعذّر تحميل الشيفت",
			Data: s.shiftsErrorData(r)})
		return
	}
	_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", ActiveNav: "shifts",
		Notice: noticeFromQuery(r), Data: data})
}

func (s *Server) shiftDetailPage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	u := CurrentUser(r)
	sh, err := s.Store.GetShift(r.Context(), id)
	if err != nil {
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err),
			Data: s.shiftsErrorData(r)})
		return
	}
	if sh.UserID != u.ID && !rbac.Can(u.Role, rbac.PermViewAllCashBox) {
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: "لا يمكن عرض شيفت مستخدم آخر",
			Data: s.shiftsErrorData(r)})
		return
	}
	sum, err := s.Store.ShiftSummary(r.Context(), id)
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: "تعذّر تحميل ملخص الشيفت",
			Data: s.shiftsErrorData(r)})
		return
	}
	movements, _ := s.Store.ListCashBoxMovements(r.Context(), u, sh.ShiftDate, sh.UserID)
	counts, _ := s.Store.ListCashCounts(r.Context(), u, id)
	_ = s.render(w, r, "shifts_detail.html", Page{Title: "شيفت #" + strconv.FormatInt(id, 10),
		Notice: noticeFromQuery(r), Data: map[string]any{
			"Shift": sh, "Summary": sum, "Movements": movements, "CashCounts": counts}})
}

func (s *Server) shiftOpenSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	opening := money.Cents(0)
	if v := strings.TrimSpace(r.FormValue("opening")); v != "" {
		amt, err := money.ParseMoney(v)
		if err != nil {
			_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err),
				Data: s.shiftsErrorData(r)})
			return
		}
		opening = amt
	}
	resume := r.FormValue("resume") == "1" || r.FormValue("resume") == "on"
	id, err := s.Store.OpenShift(r.Context(), u, opening, resume)
	if err != nil {
		data, _ := s.shiftsPageData(r)
		if data == nil {
			data = map[string]any{}
		}
		data["ResumeOffer"] = strings.Contains(err.Error(), "استكمال")
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err), Data: data})
		return
	}
	notice := "تم فتح الشيفت"
	if resume {
		notice = "تم استكمال يوم العمل"
	}
	s.redirectWithNotice(w, r, "/shifts/"+strconv.FormatInt(id, 10), notice)
}

func (s *Server) shiftCloseSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	var shiftID int64
	if v := strings.TrimSpace(r.FormValue("shift_id")); v != "" {
		shiftID, _ = strconv.ParseInt(v, 10, 64)
	}
	sum, err := s.Store.CloseShift(r.Context(), u, shiftID)
	if err != nil {
		data, _ := s.shiftsPageData(r)
		if data == nil {
			data = map[string]any{}
		}
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err), Data: data})
		return
	}
	s.redirectWithNotice(w, r, "/shifts", "تم إغلاق الشيفت — المتوقع "+money.FormatEGP(sum.ExpectedBalance)+" (متوازن)")
}

func (s *Server) cashBoxInSubmit(w http.ResponseWriter, r *http.Request) {
	s.cashBoxSubmit(w, r, "in")
}

func (s *Server) cashBoxOutSubmit(w http.ResponseWriter, r *http.Request) {
	s.cashBoxSubmit(w, r, "out")
}

func (s *Server) cashBoxSubmit(w http.ResponseWriter, r *http.Request, kind string) {
	u := CurrentUser(r)
	amount, err := formMoney(r, "amount")
	if err != nil {
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err),
			Data: s.shiftsErrorData(r)})
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	var shiftID int64
	if v := strings.TrimSpace(r.FormValue("shift_id")); v != "" {
		shiftID, _ = strconv.ParseInt(v, 10, 64)
	}
	if kind == "in" {
		_, err = s.Store.CashBoxIn(r.Context(), u, shiftID, amount, reason)
	} else {
		_, err = s.Store.CashBoxOut(r.Context(), u, shiftID, amount, reason)
	}
	if err != nil {
		data, _ := s.shiftsPageData(r)
		if data == nil {
			data = map[string]any{}
		}
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err), Data: data})
		return
	}
	notice := "تمت الإضافة للدرج"
	if kind == "out" {
		notice = "تم السحب من الدرج"
	}
	s.redirectWithNotice(w, r, "/shifts", notice)
}

func (s *Server) cashCountSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	shiftID, _ := strconv.ParseInt(r.FormValue("shift_id"), 10, 64)
	amount, err := formMoney(r, "amount")
	if err != nil {
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err),
			Data: s.shiftsErrorData(r)})
		return
	}
	cc, err := s.Store.RecordCashCount(r.Context(), u, shiftID, amount,
		strings.TrimSpace(r.FormValue("denominations")), strings.TrimSpace(r.FormValue("notes")))
	if err != nil {
		data, _ := s.shiftsPageData(r)
		if data == nil {
			data = map[string]any{}
		}
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err), Data: data})
		return
	}
	s.redirectWithNotice(w, r, "/shifts", "تم تسجيل العدّ — الفرق "+money.FormatEGP(cc.Difference)+" ("+cc.DifferenceStatus+")")
}

func (s *Server) cashCountReviewSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	id, err := pathID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	approve := r.FormValue("approve") == "1" || r.FormValue("approve") == "on"
	_, err = s.Store.ReviewCashCount(r.Context(), u, id, approve, strings.TrimSpace(r.FormValue("note")))
	if err != nil {
		data, _ := s.shiftsPageData(r)
		if data == nil {
			data = map[string]any{}
		}
		_ = s.render(w, r, "shifts.html", Page{Title: "الشيفت والدرج", Error: safeHTMLErr(err), Data: data})
		return
	}
	notice := "تم اعتماد العدّ"
	if !approve {
		notice = "تم رفض العدّ"
	}
	s.redirectWithNotice(w, r, "/shifts", notice)
}

// ---------------------------------------------------------------- cash-count approvals log (peer approval, jony 2026-11-25)

var arabicMonths = [...]string{"يناير", "فبراير", "مارس", "أبريل", "مايو", "يونيو",
	"يوليو", "أغسطس", "سبتمبر", "أكتوبر", "نوفمبر", "ديسمبر"}

// cashcountMonthOption is one entry of the "last 12 months" dropdown.
type cashcountMonthOption struct {
	Value string
	Label string
}

// last12Months returns (label, value) pairs for the last 12 months,
// newest first — label "نوفمبر 2026", value "2026-11".
func last12Months() []cashcountMonthOption {
	now := time.Now()
	year, month := now.Year(), int(now.Month())
	out := make([]cashcountMonthOption, 0, 12)
	for i := 0; i < 12; i++ {
		out = append(out, cashcountMonthOption{
			Value: time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC).Format("2006-01"),
			Label: arabicMonths[month-1] + " " + strconv.Itoa(year),
		})
		month--
		if month == 0 {
			month, year = 12, year-1
		}
	}
	return out
}

// cashcountFilterArgs reads the log filter from the query: mode is one
// of day (default) / month / custom, and only the active mode's values
// are returned as service args (the other three stay empty, so the
// service sees exactly one filter mode).
func cashcountFilterArgs(q url.Values) (mode, day, month, from, to string) {
	mode = q.Get("mode")
	day = strings.TrimSpace(q.Get("day"))
	month = strings.TrimSpace(q.Get("month"))
	from = strings.TrimSpace(q.Get("from"))
	to = strings.TrimSpace(q.Get("to"))
	switch mode {
	case "month":
		if month == "" {
			month = store.Today()[:7]
		}
		return mode, "", month, "", ""
	case "custom":
		// FIX-3 L4: missing bounds are passed through empty, so the
		// store's "both bounds required" error surfaces instead of
		// silently defaulting to today.
		return mode, "", "", from, to
	default:
		mode = "day"
		if day == "" {
			day = store.Today()
		}
		return mode, day, "", "", ""
	}
}

func (s *Server) cashcountApprovalsPage(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	mode, day, month, from, to := cashcountFilterArgs(r.URL.Query())
	reviews, err := s.Store.ListCashcountReviews(r.Context(), u, day, month, from, to)
	if err != nil {
		_ = s.render(w, r, "cashcount_log.html", Page{Title: "سجل اعتماد العدّات", Error: safeHTMLErr(err),
			Data: map[string]any{"Mode": mode, "Day": day, "Month": month,
				"Months": last12Months(), "From": from, "To": to}})
		return
	}
	if r.URL.Query().Get("format") == "csv" {
		var buf bytes.Buffer
		buf.WriteString("\xef\xbb\xbf") // UTF-8 BOM for Excel
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"الوقت", "الكاشير", "المعتمد", "الشيفت", "المتوقع", "المعدود", "الفرق", "القرار"})
		for _, rev := range reviews {
			decision := "مرفوض"
			if rev.Decision == "approved" {
				decision = "معتمد"
			}
			_ = cw.Write([]string{rev.ReviewedAt, rev.Owner, rev.Approver, strconv.FormatInt(rev.ShiftID, 10),
				money.FormatEGP(rev.Expected), money.FormatEGP(rev.Counted), money.FormatEGP(rev.Difference), decision})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=cashcount-approvals.csv")
		_, _ = w.Write(buf.Bytes())
		return
	}
	_ = s.render(w, r, "cashcount_log.html", Page{Title: "سجل اعتماد العدّات", ActiveNav: "shifts",
		Notice: noticeFromQuery(r), Data: map[string]any{
			"Reviews": reviews, "Mode": mode, "Day": day, "Month": month,
			"Months": last12Months(), "From": from, "To": to}})
}

func (s *Server) apiCashcountApprovals(w http.ResponseWriter, r *http.Request) {
	mode, day, month, from, to := cashcountFilterArgs(r.URL.Query())
	reviews, err := s.Store.ListCashcountReviews(r.Context(), CurrentUser(r), day, month, from, to)
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"reviews": reviews, "mode": mode,
		"day": day, "month": month, "from": from, "to": to})
}

// ---------------------------------------------------------------- returns HTML

func (s *Server) returnsPage(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	list, err := s.Store.ListReturns(r.Context(), u, from, to)
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: "تعذّر تحميل المرتجعات",
			Data: s.returnsErrorData(r, from, to)})
		return
	}
	_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", ActiveNav: "returns",
		Notice: noticeFromQuery(r), Data: map[string]any{"Returns": list, "From": from, "To": to}})
}

func parseReturnLines(r *http.Request) ([]store.ReturnLineInput, error) {
	prodIDs := r.Form["product_id"]
	qtys := r.Form["qty"]
	merged := map[int64]money.Qty{}
	var order []int64
	for i := range prodIDs {
		pidRaw := strings.TrimSpace(prodIDs[i])
		qtyRaw := ""
		qtyPresent := i < len(qtys)
		if qtyPresent {
			qtyRaw = strings.TrimSpace(qtys[i])
		}
		// FX-F (F1): a row with BOTH fields blank is an empty row
		// and stays silently ignored — the form always submits 3
		// rows. But a row with anything typed must NOT be silently
		// dropped any more: a mistyped/zero product_id or a zero
		// qty used to `continue` here, the service then errored on
		// the empty list ("لا توجد كمية متاحة للمرتجع") and the
		// error leg re-rendered 3 blank rows, so the user had to
		// retype everything. Now the row is a named error instead,
		// and the error leg shows the typed value (raw fallback).
		if pidRaw == "" && qtyRaw == "" {
			continue
		}
		if pidRaw == "" {
			return nil, fmt.Errorf("كمية بدون رقم منتج: %q", qtyRaw)
		}
		pid, err := strconv.ParseInt(pidRaw, 10, 64)
		if err != nil || pid == 0 {
			return nil, fmt.Errorf("رقم المنتج غير صحيح: %q", pidRaw)
		}
		var q money.Qty
		if qtyPresent {
			q, err = money.ParseQty(qtys[i])
			if err != nil {
				return nil, err
			}
			// ParseQty already refuses negatives and blanks; a
			// typed zero is the remaining silent drop.
			if q <= 0 {
				return nil, fmt.Errorf("كمية المنتج %d غير صحيحة: %q — يجب أن تكون أكبر من صفر", pid, qtyRaw)
			}
		}
		if q > 0 {
			// FIX-1 M3: merge duplicate rows for the same product
			// before the service check (sold − returned).
			// R21-C-F1/F2: checked — duplicate rows must refuse
			// instead of wrapping the merged qty.
			if _, ok := merged[pid]; !ok {
				order = append(order, pid)
			}
			total, merr := money.AddQtyChecked(merged[pid], q)
			if merr != nil {
				return nil, merr
			}
			merged[pid] = total
		}
	}
	lines := make([]store.ReturnLineInput, 0, len(order))
	for _, pid := range order {
		lines = append(lines, store.ReturnLineInput{ProductID: pid, Qty: merged[pid]})
	}
	return lines, nil
}

// returnFormLine is one pre-filled row of the partial-return form.
// String fields so an empty row renders with no value= attribute.
type returnFormLine struct {
	ProductID string
	Qty       string
}

// returnPreviewLines builds the rows for a preview re-render of the
// partial-return form (R2-F2): the submitted (merged) lines first,
// padded with blank rows to the form's 3 rows so the user can still
// add a line before executing. Qty is formatted with FormatQty, which
// round-trips through ParseQty.
func returnPreviewLines(lines []store.ReturnLineInput) []returnFormLine {
	out := make([]returnFormLine, 0, 3)
	for _, ln := range lines {
		out = append(out, returnFormLine{
			ProductID: strconv.FormatInt(ln.ProductID, 10),
			Qty:       money.FormatQty(ln.Qty),
		})
	}
	for len(out) < 3 {
		out = append(out, returnFormLine{})
	}
	return out
}

func (s *Server) returnSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	invID, err := strconv.ParseInt(r.FormValue("invoice_id"), 10, 64)
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: "رقم الفاتورة مطلوب",
			Data: s.returnsErrorDataWithForm(r, strings.TrimSpace(r.FormValue("invoice_id")), nil)})
		return
	}
	lines, err := parseReturnLines(r)
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: safeHTMLErr(err),
			Data: s.returnsErrorDataWithForm(r, invID, nil)})
		return
	}
	res, err := s.Store.ProcessReturnWithCondition(r.Context(), u, invID, lines,
		r.FormValue("reason"), r.FormValue("method"), r.FormValue("condition"))
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: safeHTMLErr(err),
			Data: s.returnsErrorDataWithForm(r, invID, lines)})
		return
	}
	notice := "تم تنفيذ المرتجع — قيمة المرتجع " + money.FormatEGP(res.TotalRefund)
	notice += returnNoticeSuffix(res)
	// FX-K: the success redirect keeps the carried from/to filter.
	s.redirectWithNotice(w, r, returnsRedirectDest(r), notice)
}

// returnNoticeSuffix renders the profit impact, debt offset and
// damaged note of a return result (M2, Python success messages).
func returnNoticeSuffix(res *store.ReturnResult) string {
	notice := ""
	if len(res.DebtAllocations) > 0 {
		parts := make([]string, 0, len(res.DebtAllocations))
		for _, a := range res.DebtAllocations {
			parts = append(parts, "فاتورة "+strconv.FormatInt(a.InvoiceNumber, 10)+": "+money.FormatEGP(a.Amount))
		}
		notice += " — خُصم من مديونية العميل: " + money.FormatEGP(res.DebtReduction) + " (" + strings.Join(parts, "، ") + ")"
	}
	if res.CashRefund > 0 {
		notice += " — المدفوع نقداً: " + money.FormatEGP(res.CashRefund)
	}
	notice += " — تأثير المرتجع على الربح: " + money.FormatEGP(res.ProfitImpact)
	for _, v := range res.VoidedFree {
		notice += " — وحدات مجانية مستردة (تُسلَّم للكاشير): " + v.ProductName + " ×" + money.FormatQty(v.Qty)
	}
	if len(res.DamagedLines) > 0 {
		var dq money.Qty
		for _, d := range res.DamagedLines {
			dq += d.Qty
		}
		notice += " — الحالة: تالف — الكمية التالفة: " + money.FormatQty(dq) + " (لم تُعَد للمخزون القابل للبيع)"
	}
	return notice
}

// returnPreviewSubmit renders the returns page with the preview of
// the requested return (M2-4): refund + profit impact BEFORE
// posting. The preview writes nothing.
func (s *Server) returnPreviewSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	invID, err := strconv.ParseInt(r.FormValue("invoice_id"), 10, 64)
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: "رقم الفاتورة مطلوب",
			Data: s.returnsErrorDataWithForm(r, strings.TrimSpace(r.FormValue("invoice_id")), nil)})
		return
	}
	lines, err := parseReturnLines(r)
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: safeHTMLErr(err),
			Data: s.returnsErrorDataWithForm(r, invID, nil)})
		return
	}
	prev, err := s.Store.PreviewReturn(r.Context(), u, invID, lines, r.FormValue("method"))
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: safeHTMLErr(err),
			Data: s.returnsErrorDataWithForm(r, invID, lines)})
		return
	}
	// FX-I (L-C): the preview-success render keeps the carried
	// filter too — same helper as the error legs.
	from, to := returnsFilterFromForm(r)
	data := s.returnsErrorData(r, from, to)
	data["Preview"] = prev
	data["PreviewInvoiceID"] = invID
	// R2-F2: repopulate the form from the submitted values — the old
	// render showed the preview numbers with a blank form, so the
	// user had to retype everything to execute, and the condition
	// select reset to good (a hurried re-entry could execute a
	// DAMAGED return as good). These explicit keys are what the
	// template reads; PreviewInvoiceID is kept as set before (the
	// template never referenced it).
	data["InvoiceID"] = invID
	data["Reason"] = r.FormValue("reason")
	data["Method"] = r.FormValue("method")
	data["Condition"] = r.FormValue("condition")
	data["PreviewLines"] = returnPreviewLines(lines)
	_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Data: data})
}

func (s *Server) returnAllSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	invID, err := strconv.ParseInt(r.FormValue("invoice_id"), 10, 64)
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: "رقم الفاتورة مطلوب",
			Data: s.returnsErrorDataWithForm(r, strings.TrimSpace(r.FormValue("invoice_id")), nil)})
		return
	}
	res, err := s.Store.ProcessReturnAllWithCondition(r.Context(), u, invID, r.FormValue("reason"), r.FormValue("method"), r.FormValue("condition"))
	if err != nil {
		_ = s.render(w, r, "returns.html", Page{Title: "المرتجعات", Error: safeHTMLErr(err),
			Data: s.returnsErrorDataWithForm(r, invID, nil)})
		return
	}
	// FX-K: the success redirect keeps the carried from/to filter.
	s.redirectWithNotice(w, r, returnsRedirectDest(r), "تم تنفيذ المرتجع الكامل — قيمة المرتجع "+money.FormatEGP(res.TotalRefund)+returnNoticeSuffix(res))
}

// damagedStockPage renders the damaged-stock list (M2-6).
func (s *Server) damagedStockPage(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.GetDamagedStock(r.Context(), CurrentUser(r), 0)
	if err != nil {
		_ = s.render(w, r, "damaged.html", Page{Title: "المخزون التالف", Error: safeHTMLErr(err),
			Data: map[string]any{"Rows": nil}})
		return
	}
	_ = s.render(w, r, "damaged.html", Page{Title: "المخزون التالف", ActiveNav: "returns",
		Notice: noticeFromQuery(r), Data: map[string]any{"Rows": rows}})
}

func (s *Server) returnsAnalysisPage(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if r.URL.Query().Get("format") == "csv" {
		csv, err := s.Store.ReturnAnalysisCSV(r.Context(), u, from, to)
		if err != nil {
			apiErrForService(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=returns-analysis.csv")
		_, _ = w.Write([]byte("\xef\xbb\xbf" + csv)) // UTF-8 BOM for Excel
		return
	}
	rep, err := s.Store.GetReturnsAnalytics(r.Context(), u, from, to)
	if err != nil {
		_ = s.render(w, r, "returns_analysis.html", Page{Title: "تحليلات المرتجعات", Error: safeHTMLErr(err),
			Data: map[string]any{"From": from, "To": to}})
		return
	}
	_ = s.render(w, r, "returns_analysis.html", Page{Title: "تحليلات المرتجعات",
		Data: map[string]any{"Report": rep, "From": from, "To": to}})
}

// ---------------------------------------------------------------- expenses HTML

func (s *Server) expensesPage(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	list, err := s.Store.ListExpenses(r.Context(), u, from, to)
	if err != nil {
		LogErr(r, err)
		_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", Error: "تعذّر تحميل المصروفات",
			Data: s.expensesErrorData(r)})
		return
	}
	_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", ActiveNav: "expenses",
		Notice: noticeFromQuery(r), Data: map[string]any{"Expenses": list, "From": from, "To": to}})
}

func (s *Server) expenseCreateSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	amount, err := formMoney(r, "amount")
	if err != nil {
		_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", Error: safeHTMLErr(err),
			Data: s.expensesErrorData(r)})
		return
	}
	_, err = s.Store.RegisterExpense(r.Context(), u, r.FormValue("description"), amount, r.FormValue("category"))
	if err != nil {
		list, _ := s.Store.ListExpenses(r.Context(), u, "", "")
		_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", Error: safeHTMLErr(err),
			Data: map[string]any{"Expenses": list}})
		return
	}
	s.redirectWithNotice(w, r, "/expenses", "تم تسجيل المصروف")
}

func (s *Server) expenseEditSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	id, err := pathID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	amount, err := formMoney(r, "amount")
	if err != nil {
		_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", Error: safeHTMLErr(err),
			Data: s.expensesErrorData(r)})
		return
	}
	err = s.Store.UpdateExpense(r.Context(), u, id, r.FormValue("description"), amount, r.FormValue("category"))
	if err != nil {
		list, _ := s.Store.ListExpenses(r.Context(), u, "", "")
		_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", Error: safeHTMLErr(err),
			Data: map[string]any{"Expenses": list}})
		return
	}
	s.redirectWithNotice(w, r, "/expenses", "تم حفظ التعديلات")
}

func (s *Server) expenseDeleteSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	id, err := pathID(r, "id")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Store.DeleteExpense(r.Context(), u, id); err != nil {
		list, _ := s.Store.ListExpenses(r.Context(), u, "", "")
		_ = s.render(w, r, "expenses.html", Page{Title: "المصروفات", Error: safeHTMLErr(err),
			Data: map[string]any{"Expenses": list}})
		return
	}
	s.redirectWithNotice(w, r, "/expenses", "تم حذف المصروف")
}

func (s *Server) expensesExport(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	list, err := s.Store.ListExpenses(r.Context(), u, from, to)
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	var b strings.Builder
	b.WriteString("التاريخ,الوصف,الفئة,المبلغ (قرش),المستخدم,الشيفت\n")
	for _, e := range list {
		b.WriteString(e.ExpenseDate + "," + strings.ReplaceAll(e.Description, ",", "،") + "," +
			strings.ReplaceAll(e.Category, ",", "،") + "," + strconv.FormatInt(int64(e.Amount), 10) + "," +
			e.UserName + "," + strconv.FormatInt(e.ShiftID, 10) + "\n")
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=expenses.csv")
	_, _ = w.Write([]byte("\xef\xbb\xbf" + b.String()))
}

// ---------------------------------------------------------------- daily close HTML

func (s *Server) dailyClosePage(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	date := r.URL.Query().Get("date")
	if date == "" {
		date = store.Today()
	}
	// M12 X-13: the recorded close for this day, if one exists.
	lastClose, _ := s.Store.LastDailyClose(r.Context(), u, date)
	rep, err := s.Store.DailyClose(r.Context(), u, date)
	if err != nil {
		_ = s.render(w, r, "dailyclose.html", Page{Title: "الإغلاق اليومي", Error: safeHTMLErr(err),
			Data: map[string]any{"Date": date, "From": date, "To": date, "ReportKind": "", "LastClose": lastClose}})
		return
	}
	data := map[string]any{"Report": rep, "Date": date, "LastClose": lastClose}
	// Advanced report (D-04).
	report := r.URL.Query().Get("report")
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" {
		from = date
	}
	if to == "" {
		to = date
	}
	data["From"] = from
	data["To"] = to
	data["ReportKind"] = report
	switch report {
	case "top", "bottom", "profit":
		rows, err := s.Store.TopProducts(r.Context(), u, from, to, 10, report == "bottom")
		if err == nil {
			data["TopProducts"] = rows
		}
	case "cashier":
		rows, err := s.Store.BestCashiers(r.Context(), u, from, to)
		if err == nil {
			data["Cashiers"] = rows
		}
	case "peak":
		rows, err := s.Store.PeakHours(r.Context(), u, from, to)
		if err == nil {
			data["PeakHours"] = rows
		}
	case "expiry":
		days := 30
		if v := r.URL.Query().Get("days"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				days = n
			}
		}
		rows, err := s.Store.ExpiryAlerts(r.Context(), u, days)
		if err == nil {
			data["ExpiryAlerts"] = rows
		}
		data["Days"] = days
	case "ledger":
		if pid, err := strconv.ParseInt(r.URL.Query().Get("product_id"), 10, 64); err == nil && pid > 0 {
			rows, err := s.Store.StockLedger(r.Context(), u, pid, from, to)
			if err == nil {
				data["StockLedger"] = rows
			}
			data["ProductID"] = pid
		}
	}
	_ = s.render(w, r, "dailyclose.html", Page{Title: "الإغلاق اليومي", ActiveNav: "dailyclose", Data: data})
}

// dailyCloseErrorData builds the dailyclose.html Data for a failed
// close POST (R3 SERVER-L3): the same Report + LastClose the GET path
// (dailyClosePage) supplies, so the close form stays on screen after a
// refusal instead of vanishing behind the {{if .Data.Report}} gate.
// A DailyClose error (e.g. the day's report itself failing) leaves
// Report out, exactly like the GET error branch; LastClose is included
// whenever a record exists.
func (s *Server) dailyCloseErrorData(r *http.Request, date string) map[string]any {
	u := CurrentUser(r)
	data := map[string]any{"Date": date, "From": date, "To": date, "ReportKind": ""}
	if lastClose, _ := s.Store.LastDailyClose(r.Context(), u, date); lastClose != nil {
		data["LastClose"] = lastClose
	}
	if rep, err := s.Store.DailyClose(r.Context(), u, date); err == nil {
		data["Report"] = rep
	}
	return data
}

// dailyCloseSubmit records the counted-cash close of a day (M12
// X-13/P-14, Python close.py close_day): the form posts the cash
// actually counted in the drawer; the service compares it against
// the day's shifts' expected balances and persists the record +
// audit row. On success the page reloads with a notice; on error
// the page re-renders with the Arabic refusal (a day with no shift
// cannot be closed, a bad date or amount is refused — and an EMPTY
// amount is refused too: Python D-07, close_day via to_decimal,
// "النقدية الفعلية: مبلغ غير صحيح"; formMoney's empty branch returns
// (0, nil), so the empty check must happen here, before formMoney,
// or an uncounted drawer would record a false close with Actual 0).
func (s *Server) dailyCloseSubmit(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	date := strings.TrimSpace(r.FormValue("date"))
	if date == "" {
		date = store.Today()
	}
	if strings.TrimSpace(r.FormValue("actual")) == "" {
		_ = s.render(w, r, "dailyclose.html", Page{Title: "الإغلاق اليومي",
			Error: "النقدية الفعلية: مبلغ غير صحيح", Data: s.dailyCloseErrorData(r, date)})
		return
	}
	actual, err := formMoney(r, "actual")
	if err != nil {
		_ = s.render(w, r, "dailyclose.html", Page{Title: "الإغلاق اليومي", Error: safeHTMLErr(err),
			Data: s.dailyCloseErrorData(r, date)})
		return
	}
	rec, err := s.Store.RecordDailyClose(r.Context(), u, date, actual)
	if err != nil {
		_ = s.render(w, r, "dailyclose.html", Page{Title: "الإغلاق اليومي", Error: safeHTMLErr(err),
			Data: s.dailyCloseErrorData(r, date)})
		return
	}
	s.redirectWithNotice(w, r, "/dailyclose?date="+date,
		"تم إغلاق اليوم "+date+" — المتوقع "+money.FormatEGP(rec.Expected)+" — الفعلي "+money.FormatEGP(rec.Actual)+" — الفرق "+money.FormatEGP(rec.Difference)+" ("+rec.Status+")")
}

// ---------------------------------------------------------------- JSON API: shifts

func (s *Server) apiShiftOpen(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	// Opening balance: "opening" (EGP string/number) or
	// "opening_cents" wins; "amount"/"amount_cents" accepted too;
	// omitted means 0.
	amount := money.Cents(0)
	switch v := body["opening"].(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			amt, err := money.ParseMoney(v)
			if err != nil {
				apiErr(w, http.StatusBadRequest, err)
				return
			}
			amount = amt
		}
	case float64:
		// FIX-1 L1: parse the raw number with rounding instead of
		// truncating (int64(v*100) drops 0.99 of a qirsh).
		// R19-B-F3: checked conversion — v*100 can exceed int64.
		amt, aerr := money.CentsFromFloat(v*100 + 0.5)
		if aerr != nil {
			apiErr(w, http.StatusBadRequest, aerr)
			return
		}
		amount = amt
	}
	if v, ok := body["opening_cents"]; ok {
		if f, ok := v.(float64); ok {
			// FIX-2 L-4: round like the numeric "opening" branch above
			// (int64(f) truncated 0.99 of a qirsh).
			// R19-B-F3: checked conversion.
			amt, aerr := money.CentsFromFloat(f + 0.5)
			if aerr != nil {
				apiErr(w, http.StatusBadRequest, aerr)
				return
			}
			amount = amt
		}
	} else if _, hasOpening := body["opening"]; !hasOpening {
		if a, err := apiAmount(body); err == nil {
			amount = a
		}
	}
	resume := false
	if v, ok := body["resume"]; ok {
		if b, ok := v.(bool); ok {
			resume = b
		}
	}
	id, err := s.Store.OpenShift(r.Context(), CurrentUser(r), amount, resume)
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"shift_id": id})
}

func (s *Server) apiShiftClose(w http.ResponseWriter, r *http.Request) {
	body, _ := readJSONBody(r)
	var shiftID int64
	if body != nil {
		shiftID = intVal(body, "shift_id")
	}
	sum, err := s.Store.CloseShift(r.Context(), CurrentUser(r), shiftID)
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"shift_id": sum.ShiftID,
		"expected_cents": int64(sum.ExpectedBalance), "actual_cents": int64(sum.ExpectedBalance),
		"difference_cents": 0, "difference_status": "متوازن", "summary": sum})
}

func (s *Server) apiShiftStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Store.GetShiftStatus(r.Context(), CurrentUser(r).ID)
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	apiOK(w, map[string]any{"state": st.State, "has_open": st.HasOpen,
		"shift_id": st.ShiftID, "user_name": st.UserName, "date": st.Date, "status_text": st.StatusText})
}

func (s *Server) apiShiftSummary(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	shiftID, err := strconv.ParseInt(r.URL.Query().Get("shift_id"), 10, 64)
	if err != nil || shiftID == 0 {
		open, err := s.Store.OpenShiftForUser(r.Context(), u.ID)
		if err != nil || open == nil {
			apiErr(w, http.StatusNotFound, errString("لا يوجد شيفت مفتوح"))
			return
		}
		shiftID = open.ID
	}
	// FIX-17 SW2-M01: a shift summary is its owner's (or a
	// view-all-cashbox holder's) — the same rule shiftDetailPage and
	// apiShiftsList already enforce. Without this any cashier or
	// warehouse user could read any colleague's full shift totals.
	sh, err := s.Store.GetShift(r.Context(), shiftID)
	if err != nil {
		// FIX-24 R24-E-N2: GetShift returns the Arabic "الشيفت غير موجود"
		// only for a genuinely missing shift; any other error is a raw
		// driver error (e.g. a dropped Shifts table) and must not be
		// echoed as a 404 body — it is a 500 with the generic message.
		if err.Error() == "الشيفت غير موجود" {
			apiErr(w, http.StatusNotFound, err)
			return
		}
		apiErrInternal(w, r, err)
		return
	}
	if sh.UserID != u.ID && !rbac.Can(u.Role, rbac.PermViewAllCashBox) {
		apiErr(w, http.StatusForbidden, errString("لا يمكن عرض شيفت مستخدم آخر"))
		return
	}
	sum, err := s.Store.ShiftSummary(r.Context(), shiftID)
	if err != nil {
		// FIX-23 R23-E-F1: a summary refusal on an existing shift is
		// not a missing shift — 404 stays correct only for a genuinely
		// missing shift (the GetShift check above already 404s that
		// case; this branch covers a shift deleted in between). An
		// overflow refusal is a 400 with the Arabic message, like the
		// other overflow refusals; any other error is a 500 with the
		// generic Arabic message (FIX-24 R24-E-N2 — never the raw
		// driver string).
		if errors.Is(err, money.ErrOverflow) {
			apiErr(w, http.StatusBadRequest, err)
			return
		}
		if err.Error() == "الشيفت غير موجود" {
			apiErr(w, http.StatusNotFound, err)
			return
		}
		apiErrInternal(w, r, err)
		return
	}
	apiOK(w, map[string]any{"summary": sum})
}

func (s *Server) apiShiftsList(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	if date == "" {
		date = store.Today()
	}
	// M4-1: global stale-shift sweep before the all-users shifts
	// listing is read — best-effort, never blocks the API.
	_, _ = s.Store.CloseAllStaleShifts(r.Context(), false, nil)
	shifts, err := s.Store.ListShiftsByDate(r.Context(), date)
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	u := CurrentUser(r)
	if !rbac.Can(u.Role, rbac.PermViewAllCashBox) {
		var own []*store.Shift
		for _, sh := range shifts {
			if sh.UserID == u.ID {
				own = append(own, sh)
			}
		}
		shifts = own
	}
	// PR10-L2: same live-summary override as DailyClose and the
	// shifts page — open shifts render the live Expected.
	if err := s.Store.ApplyLiveSummaryToOpenShifts(r.Context(), shifts); err != nil {
		apiErrInternal(w, r, err)
		return
	}
	// FIX-12 SW-M08: ?format=csv exports the shift list instead of JSON,
	// following the cashcount/returns/expenses CSV pattern (BOM for Excel).
	if r.URL.Query().Get("format") == "csv" {
		var buf bytes.Buffer
		buf.WriteString("\xef\xbb\xbf") // UTF-8 BOM for Excel
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"الشيفت", "الكاشير", "التاريخ", "وقت الفتح", "الحالة",
			"رصيد الفتح (قرش)", "المتوقع (قرش)", "الفعلي (قرش)", "الفرق (قرش)"})
		for _, sh := range shifts {
			_ = cw.Write([]string{strconv.FormatInt(sh.ID, 10), sh.UserName, sh.ShiftDate,
				sh.OpenTime, sh.Status, strconv.FormatInt(int64(sh.OpeningBalance), 10),
				strconv.FormatInt(int64(sh.ExpectedBalance), 10),
				strconv.FormatInt(int64(sh.ActualBalance), 10),
				strconv.FormatInt(int64(sh.Difference), 10)})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=shifts.csv")
		_, _ = w.Write(buf.Bytes())
		return
	}
	apiOK(w, map[string]any{"shifts": shifts, "date": date})
}

// shiftMonitorExport writes the shift monitor (open shifts + cashier
// performance for the range) as CSV — FIX-12 SW-M08. It serialises the
// existing ShiftMonitorFor data; no new store method was needed.
func (s *Server) shiftMonitorExport(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := dateRange(r)
	m, err := s.Store.ShiftMonitorFor(r.Context(), u, from, to)
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf") // UTF-8 BOM for Excel
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"القسم", "الكاشير", "التاريخ", "وقت الفتح",
		"رصيد الفتح (قرش)", "الدرج المتوقع (قرش)",
		"عدد الفواتير", "إجمالي المبيعات (قرش)", "ملغاة", "مرتجعات", "قيمة المرتجعات (قرش)"})
	for _, sh := range m.OpenShifts {
		_ = cw.Write([]string{"شيفت مفتوح", sh.UserName, sh.ShiftDate, sh.OpenTime,
			strconv.FormatInt(int64(sh.OpeningBalance), 10),
			strconv.FormatInt(int64(sh.ExpectedDrawer), 10),
			"", "", "", "", ""})
	}
	for _, p := range m.Performance {
		_ = cw.Write([]string{"أداء", p.UserName, m.From + " — " + m.To, "", "", "",
			strconv.FormatInt(p.InvoiceCount, 10),
			strconv.FormatInt(int64(p.TotalSales), 10),
			strconv.FormatInt(p.CanceledCount, 10),
			strconv.FormatInt(p.ReturnCount, 10),
			strconv.FormatInt(int64(p.ReturnTotal), 10)})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=shifts-monitor.csv")
	_, _ = w.Write(buf.Bytes())
}

// ---------------------------------------------------------------- JSON API: cashbox

func (s *Server) apiCashBoxIn(w http.ResponseWriter, r *http.Request) {
	s.apiCashBoxMove(w, r, "in")
}

func (s *Server) apiCashBoxOut(w http.ResponseWriter, r *http.Request) {
	s.apiCashBoxMove(w, r, "out")
}

func (s *Server) apiCashBoxMove(w http.ResponseWriter, r *http.Request, kind string) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	amount, err := apiAmount(body)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	shiftID := intVal(body, "shift_id")
	if kind == "in" {
		id, err := s.Store.CashBoxIn(r.Context(), CurrentUser(r), shiftID, amount, strVal(body, "reason"))
		if err != nil {
			apiErrForService(w, r, err)
			return
		}
		apiOK(w, map[string]any{"movement_id": id})
		return
	}
	id, err := s.Store.CashBoxOut(r.Context(), CurrentUser(r), shiftID, amount, strVal(body, "reason"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"movement_id": id})
}

func (s *Server) apiCashBoxList(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	var userID int64
	if v := r.URL.Query().Get("user_id"); v != "" {
		userID, _ = strconv.ParseInt(v, 10, 64)
	}
	list, err := s.Store.ListCashBoxMovements(r.Context(), CurrentUser(r), date, userID)
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	apiOK(w, map[string]any{"movements": list})
}

func (s *Server) apiCashCountCreate(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	amount, err := apiAmount(body)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	cc, err := s.Store.RecordCashCount(r.Context(), CurrentUser(r), intVal(body, "shift_id"), amount,
		strVal(body, "denominations"), strVal(body, "notes"))
	if err != nil {
		// FIX-19 R19-C1: a missing shift is 404, like the sibling
		// cashbox reads (apiCashCountsList, apiShiftSummary) for
		// the same shift. Kept as an explicit local check; FIX-25
		// now also maps "…غير موجود" to 404 inside
		// apiErrForService, so the two agree.
		if err.Error() == "الشيفت غير موجود" {
			apiErr(w, http.StatusNotFound, err)
			return
		}
		// FIX-18 R18-C1: map the service error like the other
		// cashbox endpoints — a cross-user denial is 403, not 400.
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"count": cc})
}

func (s *Server) apiCashCountReview(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	approve := false
	if v, ok := body["approve"]; ok {
		if b, ok := v.(bool); ok {
			approve = b
		}
	}
	cc, err := s.Store.ReviewCashCount(r.Context(), CurrentUser(r), intVal(body, "count_id"), approve, strVal(body, "note"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"count": cc})
}

func (s *Server) apiCashCountsList(w http.ResponseWriter, r *http.Request) {
	shiftID, err := strconv.ParseInt(r.URL.Query().Get("shift_id"), 10, 64)
	if err != nil || shiftID == 0 {
		apiErr(w, http.StatusBadRequest, errString("رقم الشيفت مطلوب"))
		return
	}
	list, err := s.Store.ListCashCounts(r.Context(), CurrentUser(r), shiftID)
	if err != nil {
		// FIX-18 R18-C2: a missing shift is 404, like apiShiftSummary
		// for the same shift. Kept as an explicit local check;
		// FIX-25 now also maps "…غير موجود" to 404 inside
		// apiErrForService, so the two agree.
		if err.Error() == "الشيفت غير موجود" {
			apiErr(w, http.StatusNotFound, err)
			return
		}
		// FIX-17 SW2-L09: map the service error like the other
		// cashbox endpoints (FIX-12 SW-L08) — a cross-user denial
		// is 403, not 400. Missing shift_id still 400s above.
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"counts": list})
}

// ---------------------------------------------------------------- JSON API: returns

func (s *Server) apiReturnCreate(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	lines, err := parseAPIReturnLines(body)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Store.ProcessReturnWithCondition(r.Context(), CurrentUser(r), intVal(body, "invoice_id"), lines,
		strVal(body, "reason"), strVal(body, "method"), strVal(body, "condition"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{
		"total_refund_cents": int64(res.TotalRefund), "debt_reduction_cents": int64(res.DebtReduction),
		"cash_refund_cents": int64(res.CashRefund), "non_cash_refund_cents": int64(res.NonCashRefund),
		"return_ids": res.ReturnIDs, "invoice_number": res.InvoiceNumber,
		"voided_free": res.VoidedFree, "profit_impact_cents": int64(res.ProfitImpact),
		"debt_allocations": res.DebtAllocations, "condition": res.Condition,
		"damaged_lines": res.DamagedLines})
}

func parseAPIReturnLines(body map[string]any) ([]store.ReturnLineInput, error) {
	raw, ok := body["lines"].([]any)
	if !ok {
		return nil, errString("سطور المرتجع مطلوبة")
	}
	var lines []store.ReturnLineInput
	merged := map[int64]money.Qty{}
	var order []int64
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pid := intVal(m, "product_id")
		var q money.Qty
		switch v := m["qty"].(type) {
		case string:
			var err error
			q, err = money.ParseQty(v)
			if err != nil {
				return nil, err
			}
		case float64:
			// FIX-1 L1: parse the raw number with rounding instead
			// of truncating (int64(v*1000) drops 0.999 of a milli).
			// R19-B-F3: checked conversion.
			qf, qerr := money.QtyFromFloat(v*1000 + 0.5)
			if qerr != nil {
				return nil, qerr
			}
			q = qf
		}
		if pid > 0 && q > 0 {
			// FIX-1 M3: merge duplicate rows for the same product.
			// R21-C-F1/F2: checked — the float path has no per-line
			// MaxQty cap (QtyFromFloat only range-checks), so two
			// near-MaxInt64 lines could wrap the merged qty.
			if _, ok := merged[pid]; !ok {
				order = append(order, pid)
			}
			total, merr := money.AddQtyChecked(merged[pid], q)
			if merr != nil {
				return nil, merr
			}
			merged[pid] = total
		}
	}
	for _, pid := range order {
		lines = append(lines, store.ReturnLineInput{ProductID: pid, Qty: merged[pid]})
	}
	return lines, nil
}

func (s *Server) apiReturnAll(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Store.ProcessReturnAllWithCondition(r.Context(), CurrentUser(r), intVal(body, "invoice_id"),
		strVal(body, "reason"), strVal(body, "method"), strVal(body, "condition"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{
		"total_refund_cents": int64(res.TotalRefund), "debt_reduction_cents": int64(res.DebtReduction),
		"cash_refund_cents": int64(res.CashRefund), "return_ids": res.ReturnIDs,
		"invoice_number": res.InvoiceNumber, "voided_free": res.VoidedFree,
		"profit_impact_cents": int64(res.ProfitImpact),
		"debt_allocations":    res.DebtAllocations, "condition": res.Condition,
		"damaged_lines": res.DamagedLines})
}

// apiReturnPreview answers the read-only return preview (M2-4):
// refund + profit impact BEFORE posting. It writes nothing.
func (s *Server) apiReturnPreview(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	lines, err := parseAPIReturnLines(body)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	prev, err := s.Store.PreviewReturn(r.Context(), CurrentUser(r), intVal(body, "invoice_id"), lines,
		strVal(body, "method"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{
		"total_refund_cents": int64(prev.TotalRefund), "debt_reduction_cents": int64(prev.DebtReduction),
		"cash_refund_cents": int64(prev.CashRefund), "non_cash_refund_cents": int64(prev.NonCashRefund),
		"paid_out_cents":      int64(prev.PaidOut),
		"profit_impact_cents": int64(prev.ProfitImpact),
		"debt_allocations":    prev.DebtAllocations, "voided_free": prev.VoidedFree,
		"shift_open": prev.ShiftOpen, "invoice_number": prev.InvoiceNumber})
}

// apiDamagedStockList answers the damaged-stock list (M2-6).
func (s *Server) apiDamagedStockList(w http.ResponseWriter, r *http.Request) {
	pid, _ := strconv.ParseInt(r.URL.Query().Get("product_id"), 10, 64)
	rows, err := s.Store.GetDamagedStock(r.Context(), CurrentUser(r), pid)
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	apiOK(w, map[string]any{"damaged_stock": rows})
}

// apiDamagedStockDispose writes off damaged stock (M2-6).
func (s *Server) apiDamagedStockDispose(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	qty, err := money.ParseQty(strFromValue(body["qty"]))
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Store.DisposeDamagedStock(r.Context(), CurrentUser(r),
		intVal(body, "product_id"), qty, strVal(body, "reason"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{
		"product_id": int64(res.ProductID), "product_name": res.ProductName,
		"qty_milli": int64(res.Qty), "unit_value_cents": int64(res.UnitValue),
		"value_cents": int64(res.Value), "remaining_qty_milli": int64(res.RemainingQty),
		"remaining_value_cents": int64(res.RemainingValue)})
}

func (s *Server) apiReturnsList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListReturns(r.Context(), CurrentUser(r),
		r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	apiOK(w, map[string]any{"returns": list})
}

func (s *Server) apiReturnsAnalysis(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("format") == "csv" {
		csv, err := s.Store.ReturnAnalysisCSV(r.Context(), CurrentUser(r),
			r.URL.Query().Get("from"), r.URL.Query().Get("to"))
		if err != nil {
			apiErrForService(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=returns-analysis.csv")
		_, _ = w.Write([]byte("\xef\xbb\xbf" + csv))
		return
	}
	rep, err := s.Store.GetReturnsAnalytics(r.Context(), CurrentUser(r),
		r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"analysis": rep})
}

// ---------------------------------------------------------------- JSON API: expenses

func (s *Server) apiExpenseCreate(w http.ResponseWriter, r *http.Request) {
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	amount, err := apiAmount(body)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	id, err := s.Store.RegisterExpense(r.Context(), CurrentUser(r),
		strVal(body, "description"), amount, strVal(body, "category"))
	if err != nil {
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"expense_id": id})
}

func (s *Server) apiExpensesList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListExpenses(r.Context(), CurrentUser(r),
		r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if err != nil {
		apiErrInternal(w, r, err)
		return
	}
	apiOK(w, map[string]any{"expenses": list})
}

func (s *Server) apiExpenseUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		apiErr(w, http.StatusBadRequest, errString("معرّف غير صحيح"))
		return
	}
	body, err := readJSONBody(r)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	amount, err := apiAmount(body)
	if err != nil {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Store.UpdateExpense(r.Context(), CurrentUser(r), id,
		strVal(body, "description"), amount, strVal(body, "category")); err != nil {
		// FIX-18 O-C2: a cross-user update denial is 403
		// (apiErrForService), like the delete handler; a missing
		// expense is 404 and a raw driver error is 500 generic
		// (FIX-25); other safe Arabic business errors stay 400.
		// The HTML edit path surfaces the same service denial text
		// via expenseEditSubmit — no handler change there.
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"expense_id": id})
}

func (s *Server) apiExpenseDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		apiErr(w, http.StatusBadRequest, errString("معرّف غير صحيح"))
		return
	}
	if err := s.Store.DeleteExpense(r.Context(), CurrentUser(r), id); err != nil {
		// FIX-17 expense-delete ruling: a cross-user delete denial
		// is 403 (apiErrForService); a missing expense is 404 and
		// a raw driver error is 500 generic (FIX-25).
		apiErrForService(w, r, err)
		return
	}
	apiOK(w, map[string]any{"expense_id": id, "deleted": true})
}

// ---------------------------------------------------------------- JSON API: daily close

// FIX-25 R25-C-F1: DailyClose/report errors use the apiShiftSummary
// trichotomy — an overflow refusal is a 400 with the Arabic message,
// a genuine "…غير موجود" is a 404, anything else is a 500 with the
// generic message (never the raw driver string). Denials are gated
// before these handlers by RequirePerm on the routes.
func apiErrDailyClose(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, money.ErrOverflow) {
		apiErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.HasSuffix(err.Error(), "غير موجود") {
		apiErr(w, http.StatusNotFound, err)
		return
	}
	apiErrInternal(w, r, err)
}

func (s *Server) apiDailyClose(w http.ResponseWriter, r *http.Request) {
	rep, err := s.Store.DailyClose(r.Context(), CurrentUser(r), r.URL.Query().Get("date"))
	if err != nil {
		apiErrDailyClose(w, r, err)
		return
	}
	apiOK(w, map[string]any{"report": rep})
}

func (s *Server) apiDailyCloseReport(w http.ResponseWriter, r *http.Request) {
	u := CurrentUser(r)
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" {
		from = store.Today()
	}
	if to == "" {
		to = store.Today()
	}
	switch r.URL.Query().Get("report") {
	case "top":
		rows, err := s.Store.TopProducts(r.Context(), u, from, to, 10, false)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"top_products": rows})
	case "bottom":
		rows, err := s.Store.TopProducts(r.Context(), u, from, to, 10, true)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"bottom_products": rows})
	case "cashier":
		rows, err := s.Store.BestCashiers(r.Context(), u, from, to)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"cashiers": rows})
	case "peak":
		rows, err := s.Store.PeakHours(r.Context(), u, from, to)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"peak_hours": rows})
	case "profit":
		rows, err := s.Store.TopProducts(r.Context(), u, from, to, 10, false)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"profit_by_product": rows})
	case "expiry":
		days := 30
		if v := r.URL.Query().Get("days"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				days = n
			}
		}
		rows, err := s.Store.ExpiryAlerts(r.Context(), u, days)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"expiry_alerts": rows})
	case "ledger":
		pid, err := strconv.ParseInt(r.URL.Query().Get("product_id"), 10, 64)
		if err != nil || pid == 0 {
			apiErr(w, http.StatusBadRequest, errString("رقم المنتج مطلوب"))
			return
		}
		rows, err := s.Store.StockLedger(r.Context(), u, pid, from, to)
		if err != nil {
			apiErrDailyClose(w, r, err)
			return
		}
		apiOK(w, map[string]any{"stock_ledger": rows})
	default:
		apiErr(w, http.StatusBadRequest, errString("نوع التقرير غير معروف (top/bottom/cashier/peak/profit/expiry/ledger)"))
	}
}
