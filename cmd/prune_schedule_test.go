package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneInterval(t *testing.T) {
	for env, want := range map[string]time.Duration{"": 0, "336h": 336 * time.Hour, "0": 0, "-1h": 0, "junk": 0} {
		t.Setenv("FORGE_PRUNE_ARTIFACTS_INTERVAL", env)
		if got := pruneInterval(); got != want {
			t.Errorf("env %q: %v, want %v", env, got, want)
		}
	}
}

func TestPruneArgsContract(t *testing.T) {
	if len(pruneArgs) != 2 || pruneArgs[0] != "prune-artifacts" || pruneArgs[1] != "--apply" {
		t.Fatalf("args = %v", pruneArgs)
	}
}

func TestPruneLoopRunsWhenDueAndRecordsTheRun(t *testing.T) {
	origCmd, origEvery := pruneCommand, pruneCheckEvery
	t.Cleanup(func() { pruneCommand, pruneCheckEvery = origCmd, origEvery })
	pruneCheckEvery = 5 * time.Millisecond
	runs := make(chan struct{}, 8)
	pruneCommand = func([]string) ([]byte, error) { runs <- struct{}{}; return []byte("ok"), nil }

	stamp := filepath.Join(t.TempDir(), "prune-artifacts.last")
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { pruneLoop(time.Hour, stamp, stop); close(done) }()

	select {
	case <-runs:
	case <-time.After(2 * time.Second):
		t.Fatal("no run with a missing stamp")
	}
	time.Sleep(60 * time.Millisecond) // several checks; the fresh stamp must hold them back
	close(stop)
	<-done
	if len(runs) != 0 {
		t.Fatalf("ran again %d times inside the interval", len(runs))
	}
	if _, err := os.Stat(stamp); err != nil {
		t.Fatalf("run not recorded: %v", err)
	}
}

func TestPruneFailureIsNotRecorded(t *testing.T) {
	orig := pruneCommand
	t.Cleanup(func() { pruneCommand = orig })
	pruneCommand = func([]string) ([]byte, error) { return []byte("boom"), os.ErrInvalid }
	stamp := filepath.Join(t.TempDir(), "prune-artifacts.last")
	stop := make(chan struct{})
	close(stop)
	pruneLoop(time.Hour, stamp, stop)
	if _, err := os.Stat(stamp); err == nil {
		t.Fatal("failed run was recorded as done")
	}
}
