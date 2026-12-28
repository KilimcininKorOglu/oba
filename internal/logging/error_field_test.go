package logging

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The reason of a failure must be readable in each log format.
func TestErrorFieldsShowTheirMessage(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "oba.log")
			l := New(Config{Level: "error", Format: format, Output: path})
			l.Error("write failed", "error", errors.New("disk is full"))
			l.WithFields("cause", errors.New("quota reached")).Error("write failed")

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read log: %v", err)
			}
			for _, want := range []string{"disk is full", "quota reached"} {
				if !strings.Contains(string(data), want) {
					t.Errorf("log does not contain %q: %s", want, data)
				}
			}
		})
	}
}
