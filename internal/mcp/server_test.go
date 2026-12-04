package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/forge/forge/internal/db"
)

func TestHandleRequestEmptyResourcesAndPrompts(t *testing.T) {
	// OpenCode (and other MCP clients) probe resources/list and prompts/list
	// even when the server does not declare those capabilities. Returning
	// -32601 makes the client log an ERROR. We respond with empty payloads
	// instead so probing is silent.
	database := openTestDB(t)
	server := New(database)

	for _, method := range []string{"resources/list", "resources/templates/list", "prompts/list"} {
		req := Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: method}
		resp := server.handleRequest(req)
		if resp == nil {
			t.Fatalf("%s: expected response", method)
		}
		if resp.Error != nil {
			t.Fatalf("%s: returned error %+v, expected empty result", method, resp.Error)
		}
		if resp.Result == nil {
			t.Fatalf("%s: nil result", method)
		}
	}

	// A genuinely unknown method should still produce -32601.
	req := Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "totally/made/up"}
	resp := server.handleRequest(req)
	if resp == nil || resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("unknown method should return -32601, got %+v", resp)
	}
}

func TestHandleToolsListIncludesScopedReadTools(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	req := Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/list"}
	resp := server.handleRequest(req)
	if resp == nil {
		t.Fatal("expected response")
	}

	result, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type %T", resp.Result)
	}
	tools, ok := result["tools"].([]Tool)
	if !ok {
		t.Fatalf("unexpected tools type %T", result["tools"])
	}

	names := make(map[string]Tool)
	for _, tool := range tools {
		names[tool.Name] = tool
	}

	for _, name := range []string{
		"get_recent_context",
		"search_memories",
		"recall",
		"get_principles",
		"get_session_summaries",
		"get_project_timeline",
		"get_external_context",
		"get_active_failures",
		"get_coaching_status",
		"list_coaching_items",
		"explain_coaching_item",
	} {
		if _, ok := names[name]; !ok {
			t.Fatalf("missing tool %q", name)
		}
	}

	for _, name := range []string{
		"get_recent_context",
		"search_memories",
		"recall",
		"get_principles",
		"get_session_summaries",
		"get_project_timeline",
		"get_external_context",
		"get_active_failures",
	} {
		props := names[name].InputSchema["properties"].(map[string]any)
		if _, ok := props["project_id"]; !ok {
			t.Fatalf("%s missing project_id schema", name)
		}
	}

	if got := names["explain_coaching_item"].InputSchema["required"]; !reflect.DeepEqual(got, []string{"item_id"}) {
		t.Fatalf("explain_coaching_item required schema = %#v", got)
	}
	for _, name := range []string{"get_coaching_status", "list_coaching_items", "explain_coaching_item"} {
		if _, ok := names[name].InputSchema["properties"].(map[string]any); !ok {
			t.Fatalf("%s missing properties schema", name)
		}
	}
}

func TestCoachingMCPReadToolsFilterAndExplain(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	alphaObservation := db.Observation{
		ID: "obs-alpha", ProjectID: "project-alpha", SessionID: "session-alpha", Kind: "verification",
		SkillKey: "verification.pre_ship", Confidence: 0.91, Severity: "high", Status: "active",
		Summary: "Add a focused test before shipping.", CreatedAt: "2026-08-13T12:00:00Z",
	}
	if err := database.InsertObservation(&alphaObservation); err != nil {
		t.Fatalf("insert alpha observation: %v", err)
	}
	if err := database.AddObservationEvidence(&db.ObservationEvidence{
		ObservationID: "obs-alpha", SourceType: "test_command", SourceID: "run-1", Role: "supporting", Excerpt: "go test ./... was not run",
	}); err != nil {
		t.Fatalf("insert supporting evidence: %v", err)
	}
	if err := database.AddObservationEvidence(&db.ObservationEvidence{
		ObservationID: "obs-alpha", SourceType: "commit", SourceID: "commit-1", Role: "counter", Excerpt: "follow-up commit added coverage",
	}); err != nil {
		t.Fatalf("insert counter evidence: %v", err)
	}
	if err := database.UpsertSkillState(&db.SkillState{
		SkillKey: "verification.pre_ship", ScopeType: "project", ScopeID: "project-alpha", State: "suspected_gap",
		Confidence: 0.91, EvidenceCount: 3, UpdatedAt: "2026-08-13T12:01:00Z",
	}); err != nil {
		t.Fatalf("insert alpha skill state: %v", err)
	}
	if err := database.InsertCoachingItem(&db.CoachingItem{
		ID: "item-alpha", ObservationID: "obs-alpha", SkillKey: "verification.pre_ship", ProjectID: "project-alpha",
		Status: "queued", DeliveryMode: "normal", Question: "What behavior should the test prove?",
		NextAction: "Run the relevant tests", Lesson: alphaObservation.Summary, CreatedAt: "2026-08-13T12:02:00Z",
	}); err != nil {
		t.Fatalf("insert alpha coaching item: %v", err)
	}

	betaObservation := db.Observation{ID: "obs-beta", ProjectID: "project-beta", SkillKey: "verification.pre_ship", Status: "active", Summary: "beta-only lesson"}
	if err := database.InsertObservation(&betaObservation); err != nil {
		t.Fatalf("insert beta observation: %v", err)
	}
	if err := database.InsertCoachingItem(&db.CoachingItem{ID: "item-beta", ObservationID: "obs-beta", SkillKey: "verification.pre_ship", ProjectID: "project-beta", Status: "queued", Lesson: "beta-only lesson"}); err != nil {
		t.Fatalf("insert beta coaching item: %v", err)
	}

	listText := callToolText(t, server, "list_coaching_items", map[string]any{"project_id": "project-alpha", "limit": 10})
	var listed struct {
		ProjectID string `json:"project_id"`
		Items     []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(listText), &listed); err != nil {
		t.Fatalf("list JSON: %v (%s)", err, listText)
	}
	if listed.ProjectID != "project-alpha" || len(listed.Items) != 1 || listed.Items[0].ID != "item-alpha" {
		t.Fatalf("unexpected project-filtered list: %+v", listed)
	}
	if strings.Contains(listText, "item-beta") {
		t.Fatalf("cross-project item leaked: %s", listText)
	}

	statusText := callToolText(t, server, "get_coaching_status", map[string]any{"project_id": "project-alpha"})
	var status struct {
		ProjectID string         `json:"project_id"`
		Total     int            `json:"total"`
		Counts    map[string]int `json:"counts"`
	}
	if err := json.Unmarshal([]byte(statusText), &status); err != nil {
		t.Fatalf("status JSON: %v (%s)", err, statusText)
	}
	if status.ProjectID != "project-alpha" || status.Total != 1 || status.Counts["queued"] != 1 || status.Counts["accepted"] != 0 {
		t.Fatalf("unexpected coaching status: %+v", status)
	}

	explainText := callToolText(t, server, "explain_coaching_item", map[string]any{"item_id": "item-alpha", "project_id": "project-alpha"})
	var explanation struct {
		Item struct {
			ID            string  `json:"id"`
			Confidence    float64 `json:"confidence"`
			EvidenceCount int     `json:"evidence_count"`
		} `json:"item"`
		Observation struct {
			ID string `json:"id"`
		} `json:"observation"`
		SupportingEvidence []db.ObservationEvidence `json:"supporting_evidence"`
		CounterEvidence    []db.ObservationEvidence `json:"counter_evidence"`
	}
	if err := json.Unmarshal([]byte(explainText), &explanation); err != nil {
		t.Fatalf("explain JSON: %v (%s)", err, explainText)
	}
	if explanation.Item.ID != "item-alpha" || explanation.Observation.ID != "obs-alpha" || explanation.Item.Confidence != 0.91 || explanation.Item.EvidenceCount != 3 {
		t.Fatalf("unexpected explanation: %+v", explanation)
	}
	if len(explanation.SupportingEvidence) != 1 || len(explanation.CounterEvidence) != 1 {
		t.Fatalf("unexpected evidence split: supporting=%d counter=%d", len(explanation.SupportingEvidence), len(explanation.CounterEvidence))
	}
}

func TestCoachingMCPUnknownIDsReturnToolErrors(t *testing.T) {
	server := New(openTestDB(t))
	for _, args := range []map[string]any{
		{"item_id": "missing-item"},
		{"item_id": "missing-item", "project_id": "project-alpha"},
	} {
		result := server.handleToolsCall(Request{
			JSONRPC: "2.0", ID: json.RawMessage("1"),
			Params: mustMarshal(t, map[string]any{"name": "explain_coaching_item", "arguments": args}),
		})
		if result == nil || result.Error != nil {
			t.Fatalf("unknown coaching item should be a tool error result: %+v", result)
		}
		toolResult, ok := result.Result.(ToolResult)
		if !ok || !toolResult.IsError || len(toolResult.Content) == 0 || !strings.Contains(toolResult.Content[0].Text, "was not found") {
			t.Fatalf("unexpected unknown-ID result: %+v", result.Result)
		}
	}
}

func TestGetPrinciplesDefaultsToCurrentProject(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	projectDir := filepath.Join(t.TempDir(), "project-alpha")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir project dir: %v", err)
	}
	t.Chdir(projectDir)

	mustInsertPrinciple(t, database, "project-alpha", "alpha principle")
	mustInsertPrinciple(t, database, "project-beta", "beta principle")

	text := callToolText(t, server, "get_principles", map[string]any{"limit": 10})
	if !strings.Contains(text, "alpha principle") {
		t.Fatalf("expected alpha principle in %q", text)
	}
	if strings.Contains(text, "beta principle") {
		t.Fatalf("unexpected beta principle in %q", text)
	}
}

func TestSearchMemoriesUsesProjectScope(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	mustInsertEvent(t, database, "project-alpha", "panic: repeated rust failure")
	mustInsertEvent(t, database, "project-beta", "panic: repeated rust failure")

	text := callToolText(t, server, "search_memories", map[string]any{
		"project_id": "project-alpha",
		"query":      "repeated rust failure",
		"limit":      10,
	})
	if !strings.Contains(text, "project-alpha") && !strings.Contains(text, "Search Results") {
		t.Fatalf("unexpected search text %q", text)
	}
	if strings.Count(text, "panic: repeated rust failure") != 1 {
		t.Fatalf("expected one scoped match, got %q", text)
	}
}

func TestSearchMemoriesFindsTokenMatchesWhenPhraseDoesNotMatch(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	if err := database.InsertEvent(&db.Event{
		TS:         time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		SessionID:  "sess-alpha",
		ProjectID:  "project-alpha",
		SourceTool: "codex",
		EventType:  "PostToolUse",
		ToolName:   "Bash",
		Payload:    "cargo build error e0599 no method named serve found for struct appstate",
	}); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	text := callToolText(t, server, "search_memories", map[string]any{
		"project_id": "project-alpha",
		"query":      "fix appstate serve method",
		"limit":      5,
	})
	if !strings.Contains(text, "no method named serve found for struct appstate") {
		t.Fatalf("expected token-ranked match in %q", text)
	}
}

func TestGetExternalContextReturnsCachedSummaries(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	now := time.Now().UTC()
	mustUpsertExternalSummary(t, database, &db.ExternalContextSummary{
		ProjectID:   "project-alpha",
		Source:      "context7",
		Query:       "rust result map_err",
		LibraryName: "rust",
		Title:       "Rust Result docs",
		Narrative:   "Use map_err to transform error values.",
		TrustScore:  0.9,
		CacheRef:    "/rust-lang/rust",
		ExpiresAt:   now.Add(time.Hour).Format(time.RFC3339),
	})
	mustUpsertExternalSummary(t, database, &db.ExternalContextSummary{
		ProjectID:   "project-beta",
		Source:      "context7",
		Query:       "react use effect",
		LibraryName: "react",
		Title:       "React Effect docs",
		Narrative:   "Effects synchronize with external systems.",
		TrustScore:  0.9,
		CacheRef:    "/facebook/react",
		ExpiresAt:   now.Add(time.Hour).Format(time.RFC3339),
	})

	text := callToolText(t, server, "get_external_context", map[string]any{
		"project_id":   "project-alpha",
		"library_name": "rust",
		"source":       "context7",
	})
	if !strings.Contains(text, "Rust Result docs") || !strings.Contains(text, "/rust-lang/rust") {
		t.Fatalf("expected cached rust summary in %q", text)
	}
	if strings.Contains(text, "React Effect docs") {
		t.Fatalf("unexpected cross-project summary in %q", text)
	}

	summaries, err := database.SearchExternalContextSummariesByProject("project-alpha", "context7", "rust", "", 5)
	if err != nil {
		t.Fatalf("SearchExternalContextSummariesByProject: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("len(summaries) = %d, want 1", len(summaries))
	}
	if strings.TrimSpace(summaries[0].LastUsedAt) == "" {
		t.Fatalf("expected LastUsedAt to be updated after read, got %#v", summaries[0])
	}
}

func TestGetActiveFailuresReturnsScopedAlerts(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	now := time.Now().UTC()
	mustUpsertAlert(t, database, &db.Alert{
		ProjectID: "project-alpha",
		SessionID: "sess-1",
		AlertType: "repeated_failure",
		Severity:  "high",
		Title:     "Repeated rust build failure",
		Narrative: "cargo test failed repeatedly with the same compiler error.",
		Score:     0.92,
		SourceRef: "failure:alpha",
		ExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
	})
	mustUpsertAlert(t, database, &db.Alert{
		ProjectID:    "project-alpha",
		SessionID:    "sess-2",
		AlertType:    "repeated_failure",
		Severity:     "low",
		Title:        "Acknowledged failure",
		Narrative:    "should not show",
		Score:        0.4,
		SourceRef:    "failure:ack",
		ExpiresAt:    now.Add(time.Hour).Format(time.RFC3339),
		Acknowledged: true,
	})
	mustUpsertAlert(t, database, &db.Alert{
		ProjectID: "project-beta",
		SessionID: "sess-3",
		AlertType: "repeated_failure",
		Severity:  "medium",
		Title:     "Other project failure",
		Narrative: "should not show",
		Score:     0.7,
		SourceRef: "failure:beta",
		ExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
	})

	text := callToolText(t, server, "get_active_failures", map[string]any{
		"project_id": "project-alpha",
		"limit":      10,
	})
	if !strings.Contains(text, "Repeated rust build failure") {
		t.Fatalf("expected active failure in %q", text)
	}
	if strings.Contains(text, "Acknowledged failure") || strings.Contains(text, "Other project failure") {
		t.Fatalf("unexpected alert leakage in %q", text)
	}
}

func TestGetProjectTimeline_ShortSessionIDDoesNotPanic(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	defer database.Close()

	if err := database.InsertEvent(&db.Event{
		ID:         "e1",
		SessionID:  "s",
		ProjectID:  detectProject(),
		SourceTool: "claude",
		EventType:  "PostToolUse",
		Payload:    "{}",
	}); err != nil {
		t.Fatalf("InsertEvent failed: %v", err)
	}

	s := New(database)
	result := s.getProjectTimeline(map[string]any{"limit": 10.0})
	if result.IsError {
		t.Fatalf("getProjectTimeline returned error: %+v", result)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0].Text, "`s`") {
		t.Fatalf("expected short session id in output, got: %q", result.Content[0].Text)
	}
}

func TestGetDistillationHealth_ReturnsJSON(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	defer database.Close()
	now := time.Now().UTC()
	if err := database.RecordDistillationSuccess(now, 500*time.Millisecond, 5, 1, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("RecordDistillationSuccess failed: %v", err)
	}

	s := New(database)
	result := s.getDistillationHealth(nil)
	if result.IsError {
		t.Fatalf("getDistillationHealth returned error: %+v", result)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0].Text, `"status": "success"`) {
		t.Fatalf("unexpected health payload: %q", result.Content[0].Text)
	}
}

func TestGetAlerts_ReturnsFailureAlert(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	defer database.Close()
	now := time.Now().UTC()
	if err := database.RecordDistillationFailure(now, 500*time.Millisecond, 20, "bad key", now.Add(10*time.Minute)); err != nil {
		t.Fatalf("RecordDistillationFailure failed: %v", err)
	}

	s := New(database)
	result := s.getAlerts(nil)
	if result.IsError {
		t.Fatalf("getAlerts returned error: %+v", result)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0].Text, "distillation_failed") {
		t.Fatalf("expected distillation_failed alert, got: %q", result.Content[0].Text)
	}
}

func TestGetPrinciples_ShortTimestampDoesNotPanic(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	defer database.Close()

	if _, err := database.InsertPrinciple(&db.Principle{
		ID:        "p1",
		TS:        "x",
		Type:      "pattern",
		Title:     "title",
		Narrative: "narrative",
		ProjectID: "proj",
	}); err != nil {
		t.Fatalf("InsertPrinciple failed: %v", err)
	}

	s := New(database)
	result := s.getPrinciples(map[string]any{"limit": 10.0, "project_id": "proj"})
	if result.IsError {
		t.Fatalf("getPrinciples returned error: %+v", result)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0].Text, "**Date**: x") {
		t.Fatalf("expected short date in output, got: %q", result.Content[0].Text)
	}
}

func TestRecallCountsPrincipleUse(t *testing.T) {
	database := openTestDB(t)
	if _, err := database.InsertPrinciple(&db.Principle{
		ID: "p1", TS: "2026-10-28T00:00:00Z", Type: "pattern", Title: "t", Narrative: "n", ProjectID: "proj",
	}); err != nil {
		t.Fatalf("InsertPrinciple failed: %v", err)
	}
	s := New(database)
	args := map[string]any{"limit": 10.0, "project_id": "proj"}
	s.getPrinciples(args)
	s.getRecentContext(args)
	got, err := database.RecentPrinciplesByProject("proj", 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("read back: %v %v", got, err)
	}
	if got[0].UseCount != 2 || got[0].LastUsedTS == "" {
		t.Fatalf("want use_count 2 and last_used_ts set, got %d %q", got[0].UseCount, got[0].LastUsedTS)
	}
}

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func callToolText(t *testing.T, server *Server, name string, args map[string]any) string {
	t.Helper()
	result := server.handleToolsCall(Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Params: mustMarshal(t, map[string]any{
			"name":      name,
			"arguments": args,
		}),
	})
	if result == nil || result.Error != nil {
		t.Fatalf("tool %s returned error: %+v", name, result)
	}
	toolResult, ok := result.Result.(ToolResult)
	if !ok {
		t.Fatalf("unexpected tool result type %T", result.Result)
	}
	if toolResult.IsError {
		t.Fatalf("tool %s returned tool error: %+v", name, toolResult)
	}
	if len(toolResult.Content) == 0 {
		t.Fatalf("tool %s returned no content", name)
	}
	return toolResult.Content[0].Text
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}

func mustInsertPrinciple(t *testing.T, database *db.DB, projectID, title string) {
	t.Helper()
	if _, err := database.InsertPrinciple(&db.Principle{
		TS:          time.Now().UTC().Format(time.RFC3339),
		Type:        "pattern",
		Title:       title,
		Narrative:   title + " narrative",
		ImpactScore: 0.8,
		ProjectID:   projectID,
	}); err != nil {
		t.Fatalf("insert principle: %v", err)
	}
}

func mustInsertEvent(t *testing.T, database *db.DB, projectID, payload string) {
	t.Helper()
	if err := database.InsertEvent(&db.Event{
		TS:         time.Now().UTC().Format(time.RFC3339),
		SessionID:  "sess-" + projectID,
		ProjectID:  projectID,
		SourceTool: "codex",
		EventType:  "PostToolUse",
		ToolName:   "Bash",
		Payload:    payload,
	}); err != nil {
		t.Fatalf("insert event: %v", err)
	}
}

func mustUpsertExternalSummary(t *testing.T, database *db.DB, summary *db.ExternalContextSummary) {
	t.Helper()
	if err := database.UpsertExternalContextSummary(summary); err != nil {
		t.Fatalf("upsert external summary: %v", err)
	}
}

func mustUpsertAlert(t *testing.T, database *db.DB, alert *db.Alert) {
	t.Helper()
	if err := database.UpsertActiveAlert(alert); err != nil {
		t.Fatalf("upsert alert: %v", err)
	}
}

func TestMCPValidationConstraints(t *testing.T) {
	database := openTestDB(t)
	server := New(database)

	// 1. Path traversal guard test
	req := Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  "tools/call",
		Params: mustMarshal(t, map[string]any{
			"name": "get_principles",
			"arguments": map[string]any{
				"project_id": "../../../unsafe-project-dir",
				"limit":      5,
			},
		}),
	}
	resp := server.handleRequest(req)
	if resp == nil {
		t.Fatal("expected response")
	}
	// The path ../../../unsafe-project-dir should be sanitized to "unsafe-project-dir"
	// Since no principles exist for "unsafe-project-dir", it should return a result showing that.
	result, ok := resp.Result.(ToolResult)
	if !ok {
		t.Fatalf("expected ToolResult, got %T", resp.Result)
	}
	if !strings.Contains(result.Content[0].Text, "unsafe-project-dir") {
		t.Errorf("expected clean project id 'unsafe-project-dir' to be used, got: %s", result.Content[0].Text)
	}

	// 2. Limit bounds test (limit > 100 should be constrained to 100, limit < 1 to 1)
	args := map[string]any{"limit": 200.0}
	if limit := intFromArgs(args, "limit", 10); limit != 100 {
		t.Errorf("expected limit capped at 100, got %d", limit)
	}
	args = map[string]any{"limit": -5.0}
	if limit := intFromArgs(args, "limit", 10); limit != 1 {
		t.Errorf("expected limit capped at 1, got %d", limit)
	}

	// 3. String length caps test for query in search_memories
	longQuery := strings.Repeat("a", 1001)
	req = Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage("2"),
		Method:  "tools/call",
		Params: mustMarshal(t, map[string]any{
			"name": "search_memories",
			"arguments": map[string]any{
				"query":      longQuery,
				"project_id": "test-proj",
			},
		}),
	}
	resp = server.handleRequest(req)
	if resp == nil {
		t.Fatal("expected response")
	}
	result, ok = resp.Result.(ToolResult)
	if !ok {
		t.Fatalf("expected ToolResult, got %T", resp.Result)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, "exceeds maximum length") {
		t.Errorf("expected tool error for long query, got: %+v", result)
	}

	// 4. String length caps test for prompt in inject_principles
	longPrompt := strings.Repeat("b", 100001)
	req = Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage("3"),
		Method:  "tools/call",
		Params: mustMarshal(t, map[string]any{
			"name": "inject_principles",
			"arguments": map[string]any{
				"prompt":     longPrompt,
				"project_id": "test-proj",
			},
		}),
	}
	resp = server.handleRequest(req)
	if resp == nil {
		t.Fatal("expected response")
	}
	result, ok = resp.Result.(ToolResult)
	if !ok {
		t.Fatalf("expected ToolResult, got %T", resp.Result)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, "exceeds maximum length") {
		t.Errorf("expected tool error for long prompt, got: %+v", result)
	}

	// 5. Test inject_principles with new params (query_hint, active_files)
	req = Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage("4"),
		Method:  "tools/call",
		Params: mustMarshal(t, map[string]any{
			"name": "inject_principles",
			"arguments": map[string]any{
				"prompt":       "test prompt",
				"project_id":   "test-proj",
				"query_hint":   "some query hint",
				"active_files": []any{"src/main.go"},
			},
		}),
	}
	resp = server.handleRequest(req)
	if resp == nil {
		t.Fatal("expected response")
	}
	result, ok = resp.Result.(ToolResult)
	if !ok {
		t.Fatalf("expected ToolResult, got %T", resp.Result)
	}
	if result.IsError {
		t.Errorf("unexpected error for inject_principles with arguments: %s", result.Content[0].Text)
	}
}

func TestWildcardProjectReadsAllProjects(t *testing.T) {
	database := openTestDB(t)
	server := New(database)
	ts := time.Now().UTC().Format(time.RFC3339)

	for _, p := range []string{"project-alpha", "project-beta"} {
		if err := database.InsertCrossSessionPattern(&db.CrossSessionPattern{
			ID: "pat-" + p, TS: ts, ProjectID: p, Pattern: p + " pattern",
			PatternType: "workflow", EvidenceSessionIDs: `["s1","s2","s3"]`, Confidence: 0.9,
		}); err != nil {
			t.Fatalf("insert pattern: %v", err)
		}
		if err := database.UpsertActiveAlert(&db.Alert{
			ID: "alert-" + p, TS: ts, ProjectID: p, SessionID: "s1", AlertType: "repeated_failure",
			Severity: "high", Title: p + " failure", Narrative: "n", Fingerprint: "fp-" + p, Score: 1,
		}); err != nil {
			t.Fatalf("upsert alert: %v", err)
		}
	}

	for tool, want := range map[string]string{"get_cross_session_patterns": "pattern", "get_active_failures": "failure"} {
		text := callToolText(t, server, tool, map[string]any{"project_id": "*", "limit": 10})
		for _, p := range []string{"project-alpha", "project-beta"} {
			if !strings.Contains(text, p+" "+want) {
				t.Fatalf("%s with project_id=* missing %q in %q", tool, p+" "+want, text)
			}
		}
	}
}
