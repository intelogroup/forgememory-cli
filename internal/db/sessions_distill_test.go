package db

import (
	"fmt"
	"testing"
	"time"
)

func insertSessionEvent(t *testing.T, database *DB, sessionID, eventType string, ts time.Time) {
	t.Helper()
	e := &Event{
		TS:         ts.UTC().Format(time.RFC3339),
		SessionID:  sessionID,
		ProjectID:  "test-project",
		SourceTool: "claude",
		EventType:  eventType,
		ToolName:   "Bash",
		Payload:    `{"command":"echo"}`,
	}
	if err := database.InsertEvent(e); err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}
}

func seedSessionEvents(t *testing.T, database *DB, sessionID string, n int, withBoundary bool) {
	t.Helper()
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		insertSessionEvent(t, database, sessionID, "PostToolUse", base.Add(time.Duration(i)*time.Minute))
	}
	if withBoundary {
		insertSessionEvent(t, database, sessionID, "SessionEnd", base.Add(time.Duration(n)*time.Minute))
	}
}

func TestSessionEventsUpTo_LimitZero_ReturnsAll(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-all"
	seedSessionEvents(t, database, sessionID, 120, false)

	events, err := database.SessionEventsUpTo(sessionID, "", 0)
	if err != nil {
		t.Fatalf("SessionEventsUpTo: %v", err)
	}
	if len(events) != 120 {
		t.Fatalf("len(events) = %d, want 120", len(events))
	}
}

func TestSessionEventsUpTo_Limit50_Caps(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-cap"
	seedSessionEvents(t, database, sessionID, 120, false)

	events, err := database.SessionEventsUpTo(sessionID, "", 50)
	if err != nil {
		t.Fatalf("SessionEventsUpTo: %v", err)
	}
	if len(events) != 50 {
		t.Fatalf("len(events) = %d, want 50", len(events))
	}
}

func TestSessionEventsUpTo_CutoffTS(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-cutoff"
	base := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		insertSessionEvent(t, database, sessionID, "PostToolUse", base.Add(time.Duration(i)*time.Hour))
	}
	cutoff := base.Add(2 * time.Hour).UTC().Format(time.RFC3339)

	events, err := database.SessionEventsUpTo(sessionID, cutoff, 0)
	if err != nil {
		t.Fatalf("SessionEventsUpTo: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("len(events) = %d, want 3 (ts <= cutoff)", len(events))
	}
	if events[len(events)-1].TS > cutoff {
		t.Fatalf("last event ts %q after cutoff %q", events[len(events)-1].TS, cutoff)
	}
}

func TestSessionEventsUpTo_OrderChronological(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-order"
	base := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	for i := 4; i >= 0; i-- {
		insertSessionEvent(t, database, sessionID, "PostToolUse", base.Add(time.Duration(i)*time.Minute))
	}

	events, err := database.SessionEventsUpTo(sessionID, "", 0)
	if err != nil {
		t.Fatalf("SessionEventsUpTo: %v", err)
	}
	for i := 1; i < len(events); i++ {
		if events[i].TS < events[i-1].TS {
			t.Fatalf("events not in ASC order at %d: %q before %q", i, events[i].TS, events[i-1].TS)
		}
	}
}

func TestSessionEventsForCheckpoint_UnderBudget_ReturnsAllUnchanged(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-small"
	seedSessionEvents(t, database, sessionID, 10, true) // 10 PostToolUse + 1 SessionEnd = 11

	events, err := database.SessionEventsForCheckpoint(sessionID, "", 20, 30)
	if err != nil {
		t.Fatalf("SessionEventsForCheckpoint: %v", err)
	}
	if len(events) != 11 {
		t.Fatalf("len(events) = %d, want 11 (under head+tail budget)", len(events))
	}
	if events[len(events)-1].EventType != "SessionEnd" {
		t.Fatalf("last event = %q, want SessionEnd", events[len(events)-1].EventType)
	}
}

func TestSessionEventsForCheckpoint_OverBudget_KeepsTerminalBoundaryEvent(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-long"
	// 80 PostToolUse events + a terminal Stop far past the head+tail budget of 50.
	seedSessionEvents(t, database, sessionID, 80, false)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	insertSessionEvent(t, database, sessionID, "Stop", base.Add(80*time.Minute))

	events, err := database.SessionEventsForCheckpoint(sessionID, "", 20, 30)
	if err != nil {
		t.Fatalf("SessionEventsForCheckpoint: %v", err)
	}
	if len(events) != 50 {
		t.Fatalf("len(events) = %d, want 50 (head 20 + tail 30)", len(events))
	}
	if events[len(events)-1].EventType != "Stop" {
		t.Fatalf("last event = %q, want Stop — the terminal boundary event must survive truncation", events[len(events)-1].EventType)
	}
	for i := 1; i < len(events); i++ {
		if events[i].TS < events[i-1].TS {
			t.Fatalf("events not in ASC order at %d: %q before %q", i, events[i].TS, events[i-1].TS)
		}
	}
}

func TestUndistilledCompletedSessions_ReturnsSessionWithStop(t *testing.T) {
	database := openTestDB(t)
	base := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	for _, boundary := range []string{"Stop", "SessionEnd", "AfterAgent"} {
		sid := "sess-" + boundary
		seedSessionEvents(t, database, sid, 3, false)
		insertSessionEvent(t, database, sid, boundary, base)
	}

	got, err := database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) < 3 {
		t.Fatalf("len(sessions) = %d, want at least 3", len(got))
	}
}

func TestUndistilledCompletedSessions_ExcludesUnknown(t *testing.T) {
	database := openTestDB(t)
	insertSessionEvent(t, database, "unknown", "SessionEnd", time.Now().UTC())
	for i := 0; i < 5; i++ {
		insertSessionEvent(t, database, "unknown", "PostToolUse", time.Now().UTC().Add(time.Duration(i)*time.Minute))
	}

	got, err := database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	for _, sid := range got {
		if sid == "unknown" {
			t.Fatal("unknown session must not be returned")
		}
	}
}

func TestUndistilledCompletedSessions_SummaryDoesNotStrandEvents(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-summarized"
	seedSessionEvents(t, database, sessionID, 4, true)
	if err := database.InsertSessionSummary(&SessionSummary{
		SessionID: sessionID,
		ProjectID: "test-project",
		Summary:   "written by the first Stop",
	}); err != nil {
		t.Fatalf("InsertSessionSummary: %v", err)
	}

	got, err := database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) != 1 || got[0] != sessionID {
		t.Fatalf("got %v, want the summarized session with undistilled events", got)
	}

	if err := database.MarkSessionDistilled(sessionID); err != nil {
		t.Fatalf("MarkSessionDistilled: %v", err)
	}
	got, err = database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %v, want none once distilled", got)
	}

	// Resuming the session queues it again.
	insertSessionEvent(t, database, sessionID, "Stop", time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))
	got, err = database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %v, want the resumed session", got)
	}
}

// Transcript ingestion runs after the Stop that triggered it, so a marked Stop
// can be followed by undistilled rows with no boundary event of their own.
func TestUndistilledCompletedSessions_ReturnsTailAfterMarkedStop(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-tail"
	seedSessionEvents(t, database, sessionID, 2, true)
	if err := database.MarkSessionDistilled(sessionID); err != nil {
		t.Fatalf("MarkSessionDistilled: %v", err)
	}
	insertSessionEvent(t, database, sessionID, "ModelTurn", time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC))

	got, err := database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) != 1 || got[0] != sessionID {
		t.Fatalf("got %v, want the session with an undistilled tail", got)
	}
}

func TestStalledSessions(t *testing.T) {
	database := openTestDB(t)
	seedSessionEvents(t, database, "sess-stuck", 2, true)
	seedSessionEvents(t, database, "sess-no-boundary", 2, false)
	insertSessionEvent(t, database, "sess-active", "Stop", time.Now().UTC())
	insertSessionEvent(t, database, "unknown", "Stop", time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))

	got, err := database.StalledSessions()
	if err != nil {
		t.Fatalf("StalledSessions: %v", err)
	}
	if got != 1 {
		t.Fatalf("StalledSessions = %d, want 1", got)
	}

	if err := database.MarkSessionDistilled("sess-stuck"); err != nil {
		t.Fatalf("MarkSessionDistilled: %v", err)
	}
	got, err = database.StalledSessions()
	if err != nil {
		t.Fatalf("StalledSessions: %v", err)
	}
	if got != 0 {
		t.Fatalf("StalledSessions = %d, want 0 once distilled", got)
	}
}

func TestDeleteSessionCheckpoint(t *testing.T) {
	database := openTestDB(t)
	if err := database.InsertSessionSummary(&SessionSummary{SessionID: "s", ProjectID: "p", CheckpointKey: "s:daemon:1", Summary: "x"}); err != nil {
		t.Fatalf("InsertSessionSummary: %v", err)
	}
	if err := database.DeleteSessionCheckpoint("s:daemon:1"); err != nil {
		t.Fatalf("DeleteSessionCheckpoint: %v", err)
	}
	if exists, err := database.HasSessionCheckpoint("s:daemon:1"); err != nil || exists {
		t.Fatalf("HasSessionCheckpoint = %v, %v; want removed", exists, err)
	}
}

func TestUndistilledCompletedSessions_SkipsActiveSession(t *testing.T) {
	database := openTestDB(t)
	insertSessionEvent(t, database, "sess-active", "Stop", time.Now().UTC())

	got, err := database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %v, want active session skipped", got)
	}
}

func TestUndistilledCompletedSessions_IgnoresOrphanEvents(t *testing.T) {
	database := openTestDB(t)
	for i := 0; i < 20; i++ {
		insertSessionEvent(t, database, "orphan-no-boundary", "PostToolUse", time.Now().UTC().Add(time.Duration(i)*time.Second))
	}

	got, err := database.UndistilledCompletedSessions(10)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	for _, sid := range got {
		if sid == "orphan-no-boundary" {
			t.Fatal("session without boundary event must not be returned")
		}
	}
}

func TestUndistilledCompletedSessions_RespectsLimit(t *testing.T) {
	database := openTestDB(t)
	for i := 0; i < 8; i++ {
		sid := fmt.Sprintf("sess-limit-%d", i)
		seedSessionEvents(t, database, sid, 2, true)
	}

	got, err := database.UndistilledCompletedSessions(3)
	if err != nil {
		t.Fatalf("UndistilledCompletedSessions: %v", err)
	}
	if len(got) > 3 {
		t.Fatalf("len(sessions) = %d, want at most 3", len(got))
	}
}

func TestMarkSessionDistilled_MarksAllSessionEvents(t *testing.T) {
	database := openTestDB(t)
	const sessionID = "sess-mark"
	seedSessionEvents(t, database, sessionID, 6, true)

	if err := database.MarkSessionDistilled(sessionID); err != nil {
		t.Fatalf("MarkSessionDistilled: %v", err)
	}

	events, err := database.SessionEvents(sessionID, 20)
	if err != nil {
		t.Fatalf("SessionEvents: %v", err)
	}
	for _, e := range events {
		if !e.Distilled {
			t.Fatalf("event %s not marked distilled", e.ID)
		}
	}
}

// TestUndistilledEvents_ExcludesUnknownByDefault reproduces the original
// v0.5.13 behavior: the default UndistilledEvents query still excludes
// session_id='unknown' orphans so one-shot `forge distill` does not pull
// them into a batch with no session context.
func TestUndistilledEvents_ExcludesUnknownByDefault(t *testing.T) {
	database := openTestDB(t)
	seedSessionEvents(t, database, "unknown", 5, false)

	got, err := database.UndistilledEvents(50)
	if err != nil {
		t.Fatalf("UndistilledEvents: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("UndistilledEvents returned %d events for session_id=unknown backlog; want 0 (excluded by default)", len(got))
	}
}

// TestUndistilledEventsIncludingUnknown_DrainsOrphans reproduces the #34
// no-op: when the entire backlog is session_id='unknown', default
// UndistilledEvents returns nothing (drain stalls forever reporting success
// in 15ms), but UndistilledEventsIncludingUnknown MUST drain them so the
// `forge distill --all` backlog can flush.
func TestUndistilledEventsIncludingUnknown_DrainsOrphans(t *testing.T) {
	database := openTestDB(t)
	// Seed only orphans — simulates the #34 repro exactly: backlog is
	// 100% session_id='unknown' hook events.
	seedSessionEvents(t, database, "unknown", 7, false)

	// Default path: returns nothing → drain no-ops.
	def, err := database.UndistilledEvents(50)
	if err != nil {
		t.Fatalf("UndistilledEvents: %v", err)
	}
	if len(def) != 0 {
		t.Fatalf("expected default path to exclude unknowns, got %d", len(def))
	}

	// New path: drains the unknown backlog.
	got, err := database.UndistilledEventsIncludingUnknown(50)
	if err != nil {
		t.Fatalf("UndistilledEventsIncludingUnknown: %v", err)
	}
	if len(got) != 7 {
		t.Fatalf("expected 7 unknown events drained, got %d", len(got))
	}
	for _, e := range got {
		if e.SessionID != "unknown" {
			t.Fatalf("event returned with session_id=%q, want 'unknown'", e.SessionID)
		}
	}
}
