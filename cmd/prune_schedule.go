package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// pruneTimeout bounds one scheduled prune so a stuck run cannot hold a slot forever.
const pruneTimeout = 30 * time.Minute

// pruneCheckEvery is how often the loop asks whether a run is due. The last
// run time lives in a file, so a daemon restart does not push the next run back.
var pruneCheckEvery = time.Hour

var pruneArgs = []string{"prune-artifacts", "--apply"}

// pruneCommand runs one apply pass. Tests replace it.
var pruneCommand = func(args []string) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate forge binary: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), pruneTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = os.Environ()
	return cmd.CombinedOutput()
}

// pruneInterval reads FORGE_PRUNE_ARTIFACTS_INTERVAL (for example 336h for every
// two weeks). Unset, invalid or non-positive disables it: deleting files is opt-in.
func pruneInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("FORGE_PRUNE_ARTIFACTS_INTERVAL"))
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		log.Printf("prune: invalid FORGE_PRUNE_ARTIFACTS_INTERVAL %q: %v", raw, err)
		return 0
	}
	if d <= 0 {
		return 0
	}
	return d
}

func pruneStampPath(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), "prune-artifacts.last")
}

// pruneDue reports whether the last successful run is older than interval.
func pruneDue(stamp string, interval time.Duration) bool {
	info, err := os.Stat(stamp)
	if err != nil {
		return true
	}
	return time.Since(info.ModTime()) >= interval
}

// pruneLoop runs prune-artifacts --apply whenever a run is due, until stop.
func pruneLoop(interval time.Duration, stamp string, stop <-chan struct{}) {
	if interval <= 0 {
		return
	}
	for {
		if pruneDue(stamp, interval) {
			start := time.Now()
			out, err := pruneCommand(pruneArgs)
			if err != nil {
				log.Printf("prune: scheduled run failed after %s: %v: %s",
					time.Since(start).Round(time.Second), err, strings.TrimSpace(string(out)))
			} else {
				log.Printf("prune: scheduled run finished in %s:\n%s", time.Since(start).Round(time.Second), strings.TrimSpace(string(out)))
				if err := os.WriteFile(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
					log.Printf("prune: cannot record run time: %v", err)
				}
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(pruneCheckEvery):
		}
	}
}
