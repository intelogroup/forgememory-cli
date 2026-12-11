package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/forge/forge/internal/db"
)

func TestRepairRecords(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	line := `{"type":"user","message":{"content":"zebra full text"}}`
	path := filepath.Join(dir, "s.jsonl")
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := transcriptSpanID("s", 1, line)
	cut := `{"type":"user","message":{"content":"zeb...[TRUNCATED]`
	if err := database.InsertEvent(&db.Event{ID: id, SessionID: "s", TraceID: "s", Sequence: 1, TranscriptPath: path, EventType: "TranscriptPrompt", Payload: cut}); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkDistilled([]string{id}); err != nil {
		t.Fatal(err)
	}
	check := func(apply bool, wantFound, wantBroken int, wantPayload string) {
		t.Helper()
		found, broken, err := repairRecords(database, apply)
		if err != nil || found != wantFound || broken != wantBroken {
			t.Fatalf("apply=%v: found=%d broken=%d err=%v", apply, found, broken, err)
		}
		events, err := database.SessionEvents("s", 10)
		if err != nil || len(events) != 1 || events[0].Payload != wantPayload || !events[0].Distilled {
			t.Fatalf("apply=%v: events=%+v err=%v", apply, events, err)
		}
	}
	check(false, 1, 1, cut)
	check(true, 1, 1, line)
	check(false, 0, 0, line)
	if hits, err := database.SearchEvents("zebra", 5); err != nil || len(hits) != 1 {
		t.Fatalf("search after repair: %d err=%v", len(hits), err)
	}
}

func TestBackfillSubagents(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	mainPath := filepath.Join(dir, "s1.jsonl")
	subPath := filepath.Join(dir, "s1", "subagents", "agent-a.jsonl")
	if err := os.MkdirAll(filepath.Dir(subPath), 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"role":"assistant","content":"x"}}`
	for _, path := range []string{mainPath, subPath} {
		if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.InsertEvent(&db.Event{ID: "stop", SessionID: "s1", EventType: "Stop", TranscriptPath: mainPath}); err != nil {
		t.Fatal(err)
	}
	// Dry run counts, apply stores the subagent line only, a rerun finds nothing.
	for _, step := range []struct {
		apply      bool
		want, rows int
	}{{false, 1, 1}, {true, 1, 2}, {true, 0, 2}} {
		n, err := backfillSubagents(database, step.apply)
		events, _ := database.SessionEvents("s1", 10)
		if err != nil || n != step.want || len(events) != step.rows {
			t.Fatalf("apply=%v: n=%d rows=%d err=%v", step.apply, n, len(events), err)
		}
	}
}
