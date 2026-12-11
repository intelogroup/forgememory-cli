package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/forge/forge/internal/db"
)

func TestIngestSubagentTranscripts(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	mainPath := filepath.Join(dir, "s1.jsonl")
	mainLine := `{"type":"user","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"hi"}}`
	subLine := `{"type":"assistant","isSidechain":true,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":"sub"}}`
	subPath := filepath.Join(dir, "s1", "subagents", "agent-a.jsonl")
	if err := os.MkdirAll(filepath.Dir(subPath), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, line := range map[string]string{mainPath: mainLine, subPath: subLine} {
		if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	parent := &db.Event{SessionID: "s1", ProjectID: "p", SourceTool: "claude", TranscriptPath: mainPath}

	n, err := ingestSessionTranscript(database, parent)
	if err != nil || n != 2 {
		t.Fatalf("first run: n=%d err=%v, want 2", n, err)
	}
	// Main-line IDs must not change, or every stored line is inserted again.
	if ok, _ := database.HasEvent(transcriptSpanID("s1", 1, mainLine)); !ok {
		t.Fatal("main line span ID changed")
	}
	if n, err = ingestSessionTranscript(database, parent); err != nil || n != 0 {
		t.Fatalf("second run: n=%d err=%v, want 0", n, err)
	}

	// Subagent rows stay out of distillation.
	session, err := database.SessionEventsUpTo("s1", "", 0)
	if err != nil || len(session) != 1 {
		t.Fatalf("session events: %d err=%v, want 1", len(session), err)
	}
	pending, err := database.UndistilledEvents(10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("undistilled: %d err=%v, want 1", len(pending), err)
	}
}
