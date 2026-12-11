package db

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// A large JSON payload must stay parseable and keep the keys after the big value.
func TestShrinkPayloadKeepsJSON(t *testing.T) {
	big := strings.Repeat("é<\n\"", 40000)
	in, _ := json.Marshal(map[string]any{
		"tool_input":  map[string]any{"old": big, "new": []any{big, big}},
		"tool_use_id": "toolu_1",
		"sequence":    int64(9007199254740993),
	})
	out := shrinkPayload(string(in), 64*1024)
	if len(out) > 64*1024 || !utf8.ValidString(out) || !json.Valid([]byte(out)) {
		t.Fatalf("len=%d valid=%v", len(out), json.Valid([]byte(out)))
	}
	for _, want := range []string{`"tool_use_id":"toolu_1"`, `9007199254740993`, "...[TRUNCATED]"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}
