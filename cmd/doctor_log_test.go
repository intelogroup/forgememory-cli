package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/forge/forge/internal/db"
)

func TestDaemonLogPathPicksNewestIncludingLaunchdTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(path, body string, age time.Duration) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-age)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	stale := filepath.Join(home, ".forge", "daemon.log")
	live := filepath.Join(home, "elsewhere", "daemon.log")
	if got := daemonLogPath(); got != stale {
		t.Fatalf("with no log at all: got %s, want %s", got, stale)
	}
	write(stale, "old", time.Hour)
	write(live, "new", 0)
	write(filepath.Join(home, "Library", "LaunchAgents", "com.forgememo.daemon.plist"),
		"<key>StandardErrorPath</key>\n\t<string>"+live+"</string>", 0)
	if got := daemonLogPath(); got != live {
		t.Fatalf("got %s, want the launchd log %s", got, live)
	}
}

func TestIngestTranscriptMissingFileIsNotAnError(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	n, err := ingestTranscript(database, db.Event{TranscriptPath: filepath.Join(t.TempDir(), "gone.jsonl")})
	if n != 0 || err != nil {
		t.Fatalf("got n=%d err=%v, want a silent skip", n, err)
	}
}
