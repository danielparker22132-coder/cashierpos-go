package store

import "testing"

// M11-1: the permissions matrix shows Go's ACTUAL catalogue — every
// rbac permission exactly once, Manager == Admin on every row, and
// the per-role summary matches the matrix column cell-for-cell.
func TestM11_PermissionMatrix(t *testing.T) {
	rows := PermissionMatrix()
	if len(rows) != 67 {
		t.Fatalf("matrix rows = %d, want 67 (every rbac permission)", len(rows))
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.Perm] {
			t.Fatalf("duplicate matrix row for %s", r.Perm)
		}
		seen[r.Perm] = true
		if len(r.Cells) != len(MatrixRoles) {
			t.Fatalf("row %s has %d cells, want %d", r.Perm, len(r.Cells), len(MatrixRoles))
		}
	}
	// The matrix covers exactly the per-role summary's catalogue.
	summary := RolePermissionsSummary("admin")
	if len(summary) != len(rows) {
		t.Fatalf("summary rows = %d, matrix rows = %d", len(summary), len(rows))
	}
	for i, p := range summary {
		if p.Perm != rows[i].Perm || p.Label != rows[i].Label {
			t.Fatalf("summary[%d] = %s/%s, matrix[%d] = %s/%s", i, p.Perm, p.Label, i, rows[i].Perm, rows[i].Label)
		}
	}
	// Column indexes in MatrixRoles order: cashier 0, manager 1,
	// admin 2, supervisor 3, warehouse 4, customer 5.
	for _, r := range rows {
		if r.Cells[1] != r.Cells[2] {
			t.Fatalf("manager != admin on %s", r.Perm)
		}
		if r.Cells[5] {
			t.Fatalf("customer role must hold no staff permission, has %s", r.Perm)
		}
	}
	// The summary for a role matches the matrix column cell-for-cell.
	for col, mr := range MatrixRoles {
		s := RolePermissionsSummary(mr.Role)
		if len(s) != len(rows) {
			t.Fatalf("summary for %s has %d rows, want %d", mr.Role, len(s), len(rows))
		}
		for i, p := range s {
			if p.Allowed != rows[i].Cells[col] {
				t.Fatalf("summary %s[%d] (%s) = %v, matrix cell = %v", mr.Role, i, p.Perm, p.Allowed, rows[i].Cells[col])
			}
		}
	}
	// Spot checks against the catalogue: a role without a permission
	// shows ❌, a holder shows ✅.
	byPerm := map[string]MatrixRow{}
	for _, r := range rows {
		byPerm[r.Perm] = r
	}
	if byPerm["manage_users"].Cells[0] {
		t.Fatal("cashier must not have manage_users")
	}
	if !byPerm["create_invoice"].Cells[0] {
		t.Fatal("cashier must have create_invoice")
	}
	if !byPerm["approve_stocktake"].Cells[2] || byPerm["approve_stocktake"].Cells[3] {
		t.Fatal("approve_stocktake: admin yes, supervisor no")
	}
	if !byPerm["edit_purchase_price"].Cells[2] {
		t.Fatal("admin must have edit_purchase_price (M11-1 catalogue completion)")
	}
	if !byPerm["manage_orders"].Cells[2] || byPerm["manage_orders"].Cells[0] {
		t.Fatal("manage_orders: admin yes, cashier no")
	}
}
