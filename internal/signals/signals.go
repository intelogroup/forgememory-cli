// Package signals extracts outcome signals from a session's events with plain
// code and no model call. Each signal cites the event IDs it came from, so a
// later stage can interpret signals without inventing outcomes.
package signals

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/forge/forge/internal/db"
)

// Signal kinds.
const (
	TestPass       = "test_pass"
	TestFail       = "test_fail"
	Commit         = "commit"
	Revert         = "revert"
	ToolError      = "tool_error"
	Interrupt      = "interrupt"
	UserCorrection = "user_correction"
	UserAcceptance = "user_acceptance"
	SessionEnd     = "session_end"
)

// ExtractorVersion changes whenever the rules below change, so stored signals
// can be replaced as a set.
const ExtractorVersion = "1"

// Signal is one piece of outcome evidence.
type Signal struct {
	Kind      string   `json:"kind"`
	TS        string   `json:"ts"`
	SessionID string   `json:"session_id"`
	EventIDs  []string `json:"event_ids"`
	Detail    string   `json:"detail,omitempty"`
	// Partial is set when the source payload was truncated or could not be
	// parsed, so the signal may be wrong or incomplete.
	Partial bool `json:"partial,omitempty"`
}

type toolPayload struct {
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	ToolResponse struct {
		Stdout      string `json:"stdout"`
		Stderr      string `json:"stderr"`
		Interrupted bool   `json:"interrupted"`
	} `json:"tool_response"`
}

type promptPayload struct {
	Prompt string `json:"prompt"`
}

var (
	testCmdRe   = regexp.MustCompile(`\b(go test|pytest|py\.test|cargo test|npm (run )?test|npx (vitest|jest)|vitest|jest|bun test|pnpm (run )?test|yarn test|python3? -m (pytest|unittest))\b`)
	pytestFail  = regexp.MustCompile(`\b\d+ (failed|error)`)
	pytestPass  = regexp.MustCompile(`\b\d+ passed\b`)
	jestFail    = regexp.MustCompile(`(?m)^\s*Tests:.*\bfailed\b`)
	jestPass    = regexp.MustCompile(`(?m)^\s*Tests:.*\bpassed\b`)
	goOK        = regexp.MustCompile(`(?m)^ok\s`)
	goFail      = regexp.MustCompile(`(?m)^(FAIL\b|--- FAIL)`)
	commitRe    = regexp.MustCompile(`\[[^\]\n]+ ([0-9a-f]{7,40})\] (.*)`)
	revertCmdRe = regexp.MustCompile(`\bgit (revert|reset --hard|checkout -- |restore )`)

	correctionRe = regexp.MustCompile(`(?i)(^\s*no[,.! ]|(^|[\s,.;!?])(nope|wrong|not what i|that'?s not|isn'?t (right|working)|doesn'?t work|didn'?t work|still (broken|fail|not|doesn|can'?t|see)|i don'?t see|undo|revert that|you (missed|forgot|broke)|why did you))`)
	acceptRe     = regexp.MustCompile(`(?i)^\s*(yes|yeah|yep|ok|okay|agree|agreed|good|great|go|do it|ship it|pmd|approved?|sure|perfect|nice|looks good)\b`)
)

// Extract returns the signals found in one session's events. Events must be in
// chronological order. It is deterministic and does no I/O.
func Extract(events []db.Event) []Signal {
	var out []Signal
	for _, e := range events {
		switch e.EventType {
		case "PostToolUse", "postToolUse":
			out = append(out, fromToolUse(e)...)
		case "PostToolUseFailure":
			out = append(out, Signal{Kind: ToolError, TS: e.TS, SessionID: e.SessionID, EventIDs: []string{e.ID}, Detail: e.ToolName})
		case "UserPromptSubmit", "beforeSubmitPrompt":
			out = append(out, fromPrompt(e)...)
		case "SessionEnd":
			out = append(out, Signal{Kind: SessionEnd, TS: e.TS, SessionID: e.SessionID, EventIDs: []string{e.ID}})
		}
	}
	return out
}

func truncated(payload string) bool { return strings.Contains(payload, "[TRUNCATED]") }

func fromToolUse(e db.Event) []Signal {
	var out []Signal
	mk := func(kind, detail string, partial bool) Signal {
		return Signal{Kind: kind, TS: e.TS, SessionID: e.SessionID, EventIDs: []string{e.ID}, Detail: detail, Partial: partial}
	}
	if e.Status == "error" || e.Status == "timeout" {
		out = append(out, mk(ToolError, e.ToolName+":"+e.Status, false))
	}
	if e.ToolName != "Bash" {
		return out
	}
	var p toolPayload
	partial := truncated(e.Payload)
	if err := json.Unmarshal([]byte(e.Payload), &p); err != nil {
		return out
	}
	if p.ToolResponse.Interrupted {
		out = append(out, mk(Interrupt, "bash", false))
	}
	cmd := p.ToolInput.Command
	stdout := p.ToolResponse.Stdout

	if testCmdRe.MatchString(cmd) {
		if kind := testOutcome(cmd, stdout+"\n"+p.ToolResponse.Stderr); kind != "" {
			out = append(out, mk(kind, firstLine(cmd), partial))
		}
	}
	if strings.Contains(cmd, "git commit") && !strings.Contains(cmd, "--dry-run") {
		if m := commitRe.FindStringSubmatch(stdout); m != nil {
			out = append(out, mk(Commit, m[1]+" "+strings.TrimSpace(m[2]), partial))
			if strings.HasPrefix(strings.TrimSpace(m[2]), "Revert") {
				out = append(out, mk(Revert, "commit "+m[1], partial))
			}
		}
	}
	if revertCmdRe.MatchString(cmd) && p.ToolResponse.Stderr == "" && !strings.Contains(strings.ToLower(stdout), "fatal:") {
		out = append(out, mk(Revert, firstLine(cmd), partial))
	}
	return out
}

// testOutcome classifies test output; it returns "" when the output does not
// say, so unknown never counts as a pass.
func testOutcome(cmd, out string) string {
	switch {
	case strings.Contains(cmd, "cargo test"): // before "go test": "cargo test" contains it
		if strings.Contains(out, "test result: FAILED") {
			return TestFail
		}
		if strings.Contains(out, "test result: ok") {
			return TestPass
		}
	case strings.Contains(cmd, "go test"):
		if goFail.MatchString(out) {
			return TestFail
		}
		if goOK.MatchString(out) {
			return TestPass
		}
	default:
		if pytestFail.MatchString(out) || jestFail.MatchString(out) {
			return TestFail
		}
		if pytestPass.MatchString(out) || jestPass.MatchString(out) {
			return TestPass
		}
	}
	return ""
}

func fromPrompt(e db.Event) []Signal {
	var p promptPayload
	if err := json.Unmarshal([]byte(e.Payload), &p); err != nil {
		return nil
	}
	text := strings.TrimSpace(p.Prompt)
	// System and tool wrappers (task notifications, reminders) are not the user.
	if text == "" || strings.HasPrefix(text, "<") || strings.HasPrefix(text, "[SYSTEM") {
		return nil
	}
	mk := func(kind string) []Signal {
		return []Signal{{Kind: kind, TS: e.TS, SessionID: e.SessionID, EventIDs: []string{e.ID}, Detail: firstLine(text)}}
	}
	if len(text) <= 300 && correctionRe.MatchString(text) {
		return mk(UserCorrection)
	}
	if len(text) <= 80 && acceptRe.MatchString(text) {
		return mk(UserAcceptance)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// Signal kinds derived from stored failure signatures.
const (
	ErrorResolved = "error_resolved"
	ErrorRepeated = "error_repeated"
)

// FromFailures turns a session's stored failure signatures into signals. It has
// no event IDs to cite, so the fingerprint goes in Detail.
func FromFailures(sessionID string, sigs []db.FailureSignature) []Signal {
	var out []Signal
	for _, f := range sigs {
		if f.SessionID != sessionID {
			continue
		}
		if f.RepeatCount > 1 {
			out = append(out, Signal{Kind: ErrorRepeated, TS: f.LastSeenTS, SessionID: sessionID, Detail: f.ToolName + " " + f.Fingerprint})
		}
		if f.ResolvedTS != "" {
			out = append(out, Signal{Kind: ErrorResolved, TS: f.ResolvedTS, SessionID: sessionID, Detail: f.ToolName + " " + f.Fingerprint})
		}
	}
	return out
}
