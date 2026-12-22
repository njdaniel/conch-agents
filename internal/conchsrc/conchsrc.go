// Package conchsrc lets tests read Conch's own fixtures from a checkout.
//
// Conch is AGPL-3.0, so its files are never copied into this repository.
package conchsrc

import (
	"os"
	"path/filepath"
)

// TB is the part of testing.TB that this package needs.
type TB interface {
	Helper()
	Skipf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// ReadFile returns a file from the Conch checkout named by CONCH_SRC. name is
// slash-separated and relative to the checkout.
//
// Without CONCH_SRC the test is skipped. If CONCH_SRC_REQUIRED is also set, as
// it is in CI, the test fails instead, so CI can't pass by skipping.
func ReadFile(t TB, name string) []byte {
	t.Helper()
	root := os.Getenv("CONCH_SRC")
	if root == "" {
		if os.Getenv("CONCH_SRC_REQUIRED") != "" {
			t.Fatalf("CONCH_SRC is not set, but CONCH_SRC_REQUIRED is")
			return nil
		}
		t.Skipf("CONCH_SRC is not set; run `make test-conch` to include Conch's fixtures")
		return nil
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read Conch fixture: %v", err)
		return nil
	}
	return data
}
