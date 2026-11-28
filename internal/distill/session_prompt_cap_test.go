package distill

import (
	"fmt"
	"strings"
	"testing"

	"github.com/forge/forge/internal/db"
)

// A 13k-event session built a 4.8M char prompt that no model accepts, so it failed forever.
func TestSessionPromptKeepsNewestWithinBudget(t *testing.T) {
	events := make([]db.Event, 5000)
	for i := range events {
		events[i] = db.Event{EventType: "ModelTurn", ToolName: "t", Payload: fmt.Sprintf("marker%04d %s", i, strings.Repeat("x ", 250))}
	}
	p := (&Distiller{}).buildSessionPrompt(events)
	if len(p) > maxSessionPromptChars+5000 {
		t.Fatalf("prompt is %d chars", len(p))
	}
	if !strings.Contains(p, "marker4999") || strings.Contains(p, "marker0000") {
		t.Fatal("want newest events kept, oldest dropped")
	}
	if strings.Index(p, "marker4998") > strings.Index(p, "marker4999") {
		t.Fatal("events out of order")
	}
}
