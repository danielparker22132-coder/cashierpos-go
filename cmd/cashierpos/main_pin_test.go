// Package main — FX5-S pin (R5C-L2): the startup log must never print
// the first-run admin credential. The credential stays documented only
// in the seed comment (internal/store/store.go) and the forced-change
// flow handles first login.
package main

import (
	"os"
	"strings"
	"testing"
)

func TestFX5S_StartupLogHasNoAdminCredential(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if strings.Contains(string(src), "admin123") {
		t.Fatal("main.go still contains the first-run admin credential (admin123)")
	}
	if strings.Contains(string(src), "first-run admin") {
		t.Fatal("main.go still logs the first-run admin credential line")
	}
}
