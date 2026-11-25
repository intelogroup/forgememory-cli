package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/ipc"
)

func openOutboxTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

// A hook treats a missing ack as a lost event, so without one every event it
// sends is also queued in the outbox.
func TestHandleConnAcksStoredEvent(t *testing.T) {
	database := openOutboxTestDB(t)
	// Not t.TempDir: its long path can exceed the unix socket path limit. A real
	// home here would unlink the live daemon's socket.
	home, err := os.MkdirTemp("", "fg")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	ln, _, err := ipc.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err == nil {
			handleConn(conn, database)
		}
	}()

	msg := map[string]string{"type": "event", "id": "acked", "session_id": "s", "project_id": "p", "event_type": "PostToolUse", "payload": "{}"}
	if err := ipc.Send(msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-done
	stored, err := database.HasEvent("acked")
	if err != nil || !stored {
		t.Fatalf("HasEvent = %v, %v; want stored before the ack", stored, err)
	}
}

func TestHealthAlertsReportStall(t *testing.T) {
	var report statusReport
	report.Distillation.LastStatus = "success"
	report.Distillation.StalledSessions = 2
	alerts := healthAlerts(report)
	if len(alerts) != 1 || !strings.HasPrefix(alerts[0], "distillation_stalled: 2 session(s)") {
		t.Fatalf("alerts = %v, want a stall alert despite last status success", alerts)
	}
}

func TestReplayOutboxStoresQueuedEventsAndSkipsStoredOnes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	database := openOutboxTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if err := database.InsertEvent(&db.Event{ID: "already", TS: now, SessionID: "s", ProjectID: "p", EventType: "PostToolUse", Payload: `{"original":true}`}); err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}
	for _, id := range []string{"already", "queued"} {
		if err := ipc.Enqueue(map[string]string{"type": "event", "id": id, "ts": now, "session_id": "s", "project_id": "p", "event_type": "PostToolUse", "payload": "{}"}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}

	replayOutbox(database)

	stored, err := database.HasEvent("queued")
	if err != nil || !stored {
		t.Fatalf("HasEvent(queued) = %v, %v; want stored", stored, err)
	}
	events, err := database.SessionEventsUpTo("s", "", 0)
	if err != nil {
		t.Fatalf("SessionEventsUpTo: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("len(events) = %d, want 2", len(events))
	}
	entries, err := os.ReadDir(filepath.Join(home, ".forge", "outbox"))
	if err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("outbox has %d file(s), want it drained", len(entries))
	}
}
