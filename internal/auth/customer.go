// Package auth — M6: customer (storefront) sessions.
//
// Customer accounts live on the storefront only (Python "User" role,
// app/auth.py:26). Their sessions are a SEPARATE namespace from staff
// sessions: a separate table (CustomerSessions) and a separate cookie
// (cashierpos_customer). A customer token is never a staff session token
// and never a staff JWT, so it can never authenticate a staff endpoint —
// staff gates read only the staff Sessions table / staff JWTs.
package auth

import (
	"database/sql"
	"time"
)

// RoleCustomer is the storefront customer account role (Go slug for
// Python's "User" role). It is deliberately NOT in rbac: rbac.Can
// returns false for it on every permission, and staff login refuses it.
const RoleCustomer = "customer"

// CreateCustomerSession inserts a 12-hour customer session row.
func CreateCustomerSession(db *sql.DB, u *User) (string, error) {
	token, err := NewSessionToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	exp := now.Add(12 * time.Hour)
	_, err = db.Exec(`INSERT INTO CustomerSessions(Token,UserID,UserName,Role,CreatedAt,ExpiresAt)
		VALUES(?,?,?,?,?,?)`, token, u.ID, u.UserName, u.Role,
		now.Format("2006-01-02 15:04:05"), exp.Format("2006-01-02 15:04:05"))
	if err != nil {
		return "", err
	}
	return token, nil
}

// CustomerUserFromSession validates a customer token and returns the
// customer user (role "customer", active only), or nil.
func CustomerUserFromSession(db *sql.DB, token string) *User {
	if token == "" {
		return nil
	}
	var u User
	var isActive, mustChange int
	var phone sql.NullString
	var custID sql.NullInt64
	err := db.QueryRow(`SELECT s.UserID,s.UserName,u.FullName,s.Role,u.IsActive,u.MustChangePassword,
			COALESCE(u.Phone,''),u.CustomerID
		FROM CustomerSessions s JOIN Users u ON u.UserID=s.UserID
		WHERE s.Token=? AND s.ExpiresAt > datetime('now','localtime')`, token).
		Scan(&u.ID, &u.UserName, &u.FullName, &u.Role, &isActive, &mustChange, &phone, &custID)
	if err != nil {
		return nil
	}
	if isActive != 1 || u.Role != RoleCustomer {
		return nil
	}
	u.IsActive = true
	u.MustChangePassword = mustChange == 1
	u.Phone = phone.String
	if custID.Valid {
		u.CustomerID = custID.Int64
	}
	return &u
}

// DeleteCustomerSession removes a customer session (logout).
func DeleteCustomerSession(db *sql.DB, token string) {
	_, _ = db.Exec(`DELETE FROM CustomerSessions WHERE Token=?`, token)
}
