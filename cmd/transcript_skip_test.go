//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/forge/forge/internal/db"
)

// Every Stop event re-reads the whole transcript; lines already stored are skipped.
func TestIngestTranscriptSkipsStoredLines(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FORGE_TEST_KEYRING_ID", "pileup-test")
	database, err := db.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	line := `{"type":"user","message":{"role":"user","content":"hi"}}` + "\n"
	if err := os.WriteFile(path, []byte(line+line), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := db.Event{SessionID: "s", TraceID: "s", SpanID: "p", TranscriptPath: path}
	for i, want := range []int{2, 0} {
		got, err := ingestTranscript(database, parent)
		if err != nil || got != want {
			t.Fatalf("pass %d: ingested %d, err %v, want %d", i, got, err, want)
		}
	}
}
