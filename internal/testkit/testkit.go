// Package testkit has helpers for the tests of all packages.
package testkit

import (
	"testing"
)

func Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
