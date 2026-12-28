// Package testutil holds the checks that the tests of all packages share, so
// that no test drops the error of a setup or cleanup step.
package testutil

import (
	"io"
	"os"
	"testing"
)

// NoError fails the test when a step that must succeed returns an error.
func NoError(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Must returns the value of a call that must succeed.
func Must[T any](value T, err error) func(t testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		NoError(t, err)
		return value
	}
}

// Equal reports an error when got is not want. Name says what is compared.
func Equal[T comparable](t testing.TB, name string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// Close closes c and reports an error. Use it with defer.
func Close(t testing.TB, c io.Closer) {
	t.Helper()
	Run(t, c.Close)
}

// Run runs a cleanup step such as a Stop method and reports its error. Use it
// with defer.
func Run(t testing.TB, step func() error) {
	t.Helper()
	if err := step(); err != nil {
		t.Errorf("cleanup: %v", err)
	}
}

// Remove deletes a file or a directory tree. Use it with defer.
func Remove(t testing.TB, path string) {
	t.Helper()
	Run(t, func() error { return os.RemoveAll(path) })
}
