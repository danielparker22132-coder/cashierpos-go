// Package store — M4: global stale-shift sweep family (Python→Go parity,
// Phase 2 lane M4). Ports live Python app/services.py close_all_stale_shifts
// (:345), close_all_stale_shifts_report (:230) and
// auto_close_stale_shifts_enabled (:184), plus the orphan safety net from
// app/ui/shifts.py _refresh_orphan (:483).
//
// Semantics (Python _auto_close_stale_shifts, services.py:389-427):
// a stale shift is any open shift dated before today — a NULL ShiftDate
// counts as stale too (ROUND-1 NULL-date rule: no app code creates one,
// it can only come from a direct DB edit or a legacy DB). The close is
// reconciled at the system-computed expected balance (H-10: no typed
// actual), audit-flagged "إغلاق تلقائي — يوم جديد", with NO CashBox
// 'close' row and NEVER an auto-open — a new day still starts from the
// employee's own button press (H-01).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"cashierpos-go/internal/auth"
	"cashierpos-go/internal/rbac"
)

// AutoCloseStaleShiftsKey is the AppSettings key for the day-rollover
// auto-close toggle (Python AUTO_CLOSE_STALE_SHIFTS_KEY). Default ON:
// a missing row means enabled, exactly like Python.
const AutoCloseStaleShiftsKey = "auto_close_stale_shifts"

// autoCloseOffValues are the explicit off spellings (Python
// auto_close_stale_shifts_enabled): anything else — including a missing
// row — means ON.
var autoCloseOffValues = map[string]bool{
	"0": true, "false": true, "off": true, "no": true, "disabled": true,
}

func parseAutoCloseStaleEnabled(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	return !autoCloseOffValues[strings.ToLower(strings.TrimSpace(raw))]
}

// AutoCloseStaleShiftsEnabled reports whether the admin auto-close
// toggle is ON (default ON when the setting is missing or unreadable —
// Python returns True on any read exception, and the toggle governs the
// AUTOMATIC rule only; the manual sweep bypasses it).
func (s *Store) AutoCloseStaleShiftsEnabled() bool {
	return parseAutoCloseStaleEnabled(s.GetSetting(AutoCloseStaleShiftsKey))
}

// SetAutoCloseStaleShifts saves the admin auto-close toggle (Admin /
// Manager only — the Go equivalent of Python's manage_settings gate on
// the manual sweep; settings writes in Go are gated by access_settings).
func (s *Store) SetAutoCloseStaleShifts(ctx context.Context, user *auth.User, enabled bool) error {
	if err := rbac.Require(user.Role, rbac.PermAccessSettings); err != nil {
		return err
	}
	val := "0"
	state := "معطّل"
	if enabled {
		val = "1"
		state = "مفعّل"
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if err := SetSettingTx(tx, AutoCloseStaleShiftsKey, val); err != nil {
			return err
		}
		return AuditTx(tx, user.ID, user.UserName, "save_auto_close_stale_shifts", "settings", nil, 0, 0, "",
			"الإغلاق التلقائي للشيفتات المتأخرة: "+state)
	})
}

// StaleShiftFailure is one shift the global sweep could not close
// (Python close_all_stale_shifts_report "failed" entry).
type StaleShiftFailure struct {
	ShiftID int64
	Error   string
}

// StaleShiftReport is the global sweep result (Python
// close_all_stale_shifts_report). Unlike Python there is no
// "closed_unlogged" bucket: Go writes the close and its audit row in
// the SAME transaction, so a close whose audit write failed rolls the
// close back too — a shift is either closed-and-audited or failed.
// Busy (R2 #10) means a sweep was already running: nothing was
// attempted, and the caller must NOT read it as "no stale shifts".
type StaleShiftReport struct {
	Closed []int64
	Failed []StaleShiftFailure
	Busy   bool
}

// closeAllStaleMu is the re-entrancy guard for the global sweep
// (Python _CLOSE_ALL_STALE_ACTIVE): a sweep already running makes a
// concurrent call return an empty report instead of double-closing.
var closeAllStaleMu sync.Mutex

// CloseAllStaleShifts is the GLOBAL F32-4 sweep (Python
// close_all_stale_shifts): it closes EVERY open shift dated before
// today, for ALL users — not just the caller. Each shift closes in its
// own transaction, so one poisoned row is recorded in Failed (and in
// the audit log) and the sweep keeps closing the rest (Python ROUND-1
// A-D1). With manual=false the admin toggle is honoured: when OFF the
// sweep closes nothing. With manual=true the toggle is bypassed (the
// toggle governs the AUTOMATIC rule only) and the acting user needs
// access_settings (Python: manage_settings); a summary audit row is
// written for the manual trigger itself.
func (s *Store) CloseAllStaleShifts(ctx context.Context, manual bool, actor *auth.User) (*StaleShiftReport, error) {
	rep := &StaleShiftReport{}
	// R2 #10: the permission check runs BEFORE the TryLock return —
	// a cashier hitting a busy sweep gets 403, never an empty report.
	if manual {
		if actor == nil {
			return nil, errors.New("يلزم تسجيل الدخول")
		}
		if err := rbac.Require(actor.Role, rbac.PermAccessSettings); err != nil {
			return nil, err
		}
	} else if !s.AutoCloseStaleShiftsEnabled() {
		return rep, nil
	}
	if !closeAllStaleMu.TryLock() {
		rep.Busy = true
		return rep, nil
	}
	defer closeAllStaleMu.Unlock()
	rows, err := s.DB.QueryContext(ctx, `SELECT ShiftID,UserID,UserName,ShiftDate FROM Shifts
		WHERE IsOpen=1 AND (ShiftDate IS NULL OR ShiftDate<?) ORDER BY ShiftID`, Today())
	if err != nil {
		return nil, err
	}
	type staleRow struct {
		id       int64
		userID   int64
		userName string
		date     sql.NullString
	}
	var stale []staleRow
	for rows.Next() {
		var r staleRow
		if err := rows.Scan(&r.id, &r.userID, &r.userName, &r.date); err != nil {
			rows.Close()
			return nil, err
		}
		stale = append(stale, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, r := range stale {
		// R2 #9: TxImmediate — the per-shift close persists a computed
		// summary, so it must read that summary after acquiring the
		// write lock; under a plain deferred tx a return committed
		// while the sweep ran would be read pre-return and persisted
		// stale. R2 B-M3: a manual sweep closes with manualSweep=true
		// (rollover semantics, "إغلاق يدوي" audit flag); an automatic
		// sweep closes with the "إغلاق تلقائي — يوم جديد" flag.
		err := s.TxImmediate(ctx, func(tx *sql.Tx) error {
			_, err := closeShiftTx(tx, nil, r.id, true, "", manual)
			return err
		})
		if err != nil {
			// Python ROUND-2 R2A-L1: a close may have committed
			// before the error surfaced — re-read before calling
			// it a failure. In Go the close and its audit share
			// one transaction, so this only fires when another
			// actor closed the shift concurrently; that shift IS
			// closed (and audited by its closer), never failed.
			var isOpen int
			if qerr := s.DB.QueryRow(`SELECT IsOpen FROM Shifts WHERE ShiftID=?`, r.id).Scan(&isOpen); qerr == nil && isOpen == 0 {
				rep.Closed = append(rep.Closed, r.id)
				continue
			}
			rep.Failed = append(rep.Failed, StaleShiftFailure{ShiftID: r.id, Error: err.Error()})
			// The failure itself is visible in the audit log, not
			// silently dropped (Python A-D1).
			_ = s.Audit(r.userID, r.userName, "إغلاق شيفت", "شيفت", nil, 0, 0, "",
				fmt.Sprintf("فشل إغلاق الشيفت رقم %d%s: %v", r.id, staleShiftDateLabel(r.date), err))
			continue
		}
		rep.Closed = append(rep.Closed, r.id)
	}
	if manual && actor != nil && (len(rep.Closed) > 0 || len(rep.Failed) > 0) {
		details := fmt.Sprintf("إغلاق يدوي للشيفتات المتأخرة بواسطة %s", actor.UserName)
		if len(rep.Closed) > 0 {
			details += ": شيفتات " + joinShiftIDs(rep.Closed)
		}
		if len(rep.Failed) > 0 {
			var failedIDs []int64
			for _, f := range rep.Failed {
				failedIDs = append(failedIDs, f.ShiftID)
			}
			details += " — فشل: " + joinShiftIDs(failedIDs)
		}
		_ = s.Audit(actor.ID, actor.UserName, "إغلاق شيفتات متأخرة يدويًا", "شيفت", nil, 0, 0, "", details)
	}
	return rep, nil
}

// staleShiftDateLabel is Python _stale_shift_date_label: "(يوم سابق)"
// only when ShiftDate is known, "(بدون تاريخ)" when it is NULL —
// never assert a past date the row cannot prove.
func staleShiftDateLabel(date sql.NullString) string {
	if date.Valid && date.String != "" {
		return " (يوم سابق)"
	}
	return " (بدون تاريخ)"
}

func joinShiftIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("%d", id)
	}
	return strings.Join(parts, ", ")
}

// OrphanShiftForUser returns the user's open shift from a previous day
// (or with a NULL date) — the safety-net orphan (Python
// shifts.py _refresh_orphan). Normally nil: the per-user rollover
// (and the global sweep) already closed it. It survives only while
// the auto-close toggle is OFF, or when a close failed.
func (s *Store) OrphanShiftForUser(ctx context.Context, userID int64) (*Shift, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT `+shiftCols+` FROM Shifts
		WHERE UserID=? AND IsOpen=1 AND (ShiftDate IS NULL OR ShiftDate<?)
		ORDER BY ShiftID DESC LIMIT 1`, userID, Today())
	sh, err := scanShift(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return sh, err
}

// AutoCloseHistoryEntry is one auto-close (or manual-sweep) audit row,
// parsed for the history view (Python close_all_stale_shifts_report
// detail: which shifts, when, by what rule).
type AutoCloseHistoryEntry struct {
	LogID     int64
	ShiftID   int64  // always set on a close row (R2 B-M1)
	UserName  string // shift owner (auto) or acting admin (manual)
	ShiftDate string // "" only when the shift itself has no date (legacy NULL)
	ClosedAt  string // "hh:mm | yyyy-MM-dd", NO seconds (B9)
	Rule      string // "تلقائي — يوم جديد" | "يدوي"
	Notes     string // raw audit Notes (kept for debugging; NEVER rendered — see Details)
	Details   string // curated money summary (R2 B-M2): "المتوقع …، الفعلي …، الفرق … (…)"
}

var (
	autoCloseShiftIDRe   = regexp.MustCompile(`شيفت رقم ([0-9]+)`)
	autoCloseShiftDateRe = regexp.MustCompile(`بتاريخ ([0-9]{4}-[0-9]{2}-[0-9]{2})`)
)

// ListAutoCloseHistory lists the auto-close history newest-first,
// built from the audit rows (Python close_all_stale_shifts_report
// detail). The per-user rollover writes the same flagged audit rows,
// so both global and per-user auto-closes appear here. R2 B-M1/B-M3:
// ONE row per close — the manual-sweep SUMMARY row ("إغلاق شيفتات
// متأخرة يدويًا", one row covering many shifts) is NOT returned as a
// close row; the manual sweep's per-shift rows carry Rule يدوي with
// their ShiftID + ShiftDate parsed, so a manual sweep never renders
// as a blank —/— row and never double-counts against its summary.
// The summary audit row itself is still written to AuditLog (the
// audit trail); it is only excluded from this close-row listing.
func (s *Store) ListAutoCloseHistory(ctx context.Context, user *auth.User, limit int) ([]AutoCloseHistoryEntry, error) {
	if err := rbac.Require(user.Role, rbac.PermViewAudit); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT LogID,UserName,ActionType,COALESCE(Notes,''),LogDate FROM AuditLog
		WHERE ActionType='إغلاق شيفت'
		  AND (Notes LIKE '%إغلاق تلقائي%' OR Notes LIKE '%إغلاق يدوي — شيفت رقم%')
		ORDER BY LogID DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AutoCloseHistoryEntry
	for rows.Next() {
		var e AutoCloseHistoryEntry
		var action, notes, logDate string
		if err := rows.Scan(&e.LogID, &e.UserName, &action, &notes, &logDate); err != nil {
			return nil, err
		}
		e.Notes = notes
		// The rule is read from the flag in the notes, not from the
		// action: both genuine auto-closes and manual-sweep closes
		// share ActionType 'إغلاق شيفت'.
		switch {
		case strings.Contains(notes, "إغلاق يدوي"):
			e.Rule = "يدوي"
		default:
			e.Rule = "تلقائي — يوم جديد"
		}
		if m := autoCloseShiftIDRe.FindStringSubmatch(notes); m != nil {
			fmt.Sscanf(m[1], "%d", &e.ShiftID)
		}
		if m := autoCloseShiftDateRe.FindStringSubmatch(notes); m != nil {
			e.ShiftDate = m[1]
		}
		e.Details = curatedAutoCloseDetails(notes)
		e.ClosedAt = formatHistoryTime(logDate)
		out = append(out, e)
	}
	return out, rows.Err()
}

// curatedAutoCloseDetails extracts the money summary from a close
// audit row's Notes ("المتوقع …، الفعلي …، الفرق … (…)") for the
// history Details column (R2 B-M2). The raw Notes string is never
// shown: it repeats the parsed ShiftID/ShiftDate columns ("شيفت رقم
// N بتاريخ …") and duplicates them on the page. When the money part
// cannot be found the detail is empty rather than raw text.
func curatedAutoCloseDetails(notes string) string {
	if i := strings.Index(notes, "المتوقع "); i >= 0 {
		return notes[i:]
	}
	return ""
}

// formatHistoryTime renders an AuditLog LogDate ("2006-01-02 15:04:05")
// as "hh:mm | yyyy-MM-dd" with NO seconds (B9). An unparsable stamp
// is returned as-is rather than dropped.
func formatHistoryTime(logDate string) string {
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(logDate), time.Local); err == nil {
		return t.Format("15:04 | 2006-01-02")
	}
	return logDate
}

// sweepStaleShiftsBestEffort runs the global sweep and never fails the
// caller: a sweep failure must never block a listing page (Python
// callers wrap the sweep in try/except: pass). Used at the start of
// every all-users listing (shift monitor, daily close, dashboard,
// shifts list, hub).
func (s *Store) sweepStaleShiftsBestEffort(ctx context.Context) {
	_, _ = s.CloseAllStaleShifts(ctx, false, nil)
}
