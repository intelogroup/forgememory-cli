package main

import (
	"os"
	"path/filepath"
	"testing"
)

// os.Exit skips defers, so every error exit after the lock must release it itself.
func TestDistillErrorExitReleasesLock(t *testing.T) {
	home := t.TempDir()
	// A directory where the database file should be makes db.Open fail after the lock is taken.
	if err := os.MkdirAll(filepath.Join(home, ".forge", "forge.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runForge(t, home, "distill")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".forge", "forge.distill.lock")); !os.IsNotExist(err) {
		t.Fatalf("distill lock left behind (stat err = %v)\nstderr: %s", err, stderr)
	}
}
