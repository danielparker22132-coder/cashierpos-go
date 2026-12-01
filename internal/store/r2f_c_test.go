// R2F-C — wave-2 re-review round 2, fix lane C (store layer).
// Pin for F1: ExportReportCSV / ExportReportCSVWithFilters must return
// the clean "يلزم تسجيل الدخول" error on a nil user — never panic —
// mirroring the ProfitReportFor guard (domain_reports.go:572-574).
// The wrapper dereferenced user.Role before reaching that guard.
// Pin for F2: the unfiltered-export default is after-expenses, pinned
// here at the store level on the ExportReportCSV wrapper itself.
package store

import (
	"context"
	"strings"
	"testing"
)

func TestR2FC_NilUserExport(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	if _, _, err := s.ExportReportCSV(ctx, nil, "profit", Today(), Today()); err == nil {
		t.Fatal("ExportReportCSV(nil) must error, not panic/succeed")
	} else if !strings.Contains(err.Error(), "يلزم تسجيل الدخول") {
		t.Fatalf("ExportReportCSV(nil) err = %v, want يلزم تسجيل الدخول", err)
	}
	if _, _, err := s.ExportReportCSVWithFilters(ctx, nil, "profit", Today(), Today(), "", "after"); err == nil {
		t.Fatal("ExportReportCSVWithFilters(nil) must error, not panic/succeed")
	} else if !strings.Contains(err.Error(), "يلزم تسجيل الدخول") {
		t.Fatalf("ExportReportCSVWithFilters(nil) err = %v, want يلزم تسجيل الدخول", err)
	}
}

// F2: the unfiltered-export default is after-expenses — pin it at the
// store level, on the ExportReportCSV wrapper itself (the HTTP test
// leg pins the same default through the handler, which passes its own
// profitViewParam default). Fixture seedReportData: profit TotalSales
// 32000, TotalProfit 7000, one 2000 expense → after-net 5000.
func TestR2FC_UnfilteredExportDefaultAfterExpenses(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	admin := testAdmin()
	mustCreateUser(t, s, "cash1", "cashier")
	seedReportData(t, s)

	csvBytes, _, err := s.ExportReportCSV(ctx, admin, "profit", "2026-11-25", "2026-11-25")
	if err != nil {
		t.Fatalf("ExportReportCSV profit: %v", err)
	}
	body := string(csvBytes)
	if !strings.Contains(body, "الإجمالي,,32000,5000") {
		t.Fatalf("unfiltered export total row wrong: %q", body)
	}
	if !strings.Contains(body, "المصروفات (للفترة كلها),,,2000") {
		t.Fatalf("unfiltered export lacks the expenses row: %q", body)
	}
}
