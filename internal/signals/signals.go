// Package signals extracts outcome signals from a session's events with plain
// code and no model call. Each signal cites the event IDs it came from, so a
// later stage can interpret signals without inventing outcomes.
//
// Known limits. These rules are heuristics, and none has been scored against
// human-labeled sessions yet (Distiller v2 spec, build step 2). Treat a signal
// as evidence, never as a verdict.
//
//   - Language: user_correction and user_acceptance match English phrases only.
//     French and Haitian Creole prompts are missed. "it's not working" on its
//     own is not matched either.
//   - Corrections are guessed from short prompts (300 characters or fewer) and
//     acceptances from very short ones (80 or fewer). A long correction is
//     missed. A short prompt that merely contains a trigger word, such as a
//     plain answer starting with "no", can be a false positive. "ok?" counts as
//     an acceptance even when it is a question.
//   - Tests: pass or fail is read from stdout and stderr of a known runner
//     command (go, cargo, pytest, unittest, jest, vitest, npm, pnpm, yarn, bun).
//     Output that does not say is skipped, so unknown never counts as a pass.
//     Other runners are missed. A command that only mentions a runner, for
//     example inside echo, can still match when its output looks like a result.
//     A chain such as "a && b" gives one outcome for the whole output, not one
//     per command, and any failure line makes it a fail.
//   - Commits: only the first commit line in one command's output is read, and
//     only when the command contains "git commit". Commits made by other tools
//     are missed. The session_commits table is not read here.
//   - Reverts: found from the command text (git revert, reset --hard, checkout
//     --, restore) and from a commit subject starting with "Revert". A discard
//     inside a script or alias is missed. The command's success is judged only
//     by empty stderr and no "fatal:" in stdout.
//   - Tool errors: taken from the event status ("error", "timeout") and from
//     PostToolUseFailure events. A command that exits non-zero but is recorded
//     as success is missed, because the exit code is rarely captured.
//   - Truncated payloads set Partial. A payload that is not valid JSON yields
//     no tool-based signal other than the status-based tool_error.
//   - Failure signatures carry no event IDs, so FromFailures cites the
//     fingerprint in Detail instead.
//   - Detail holds the first line of the source text, cut to 120 bytes. It can
//     contain user prompt text, so it must not leave the machine unredacted.
//
// The package does no I/O and never reads the database itself.
package signals

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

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
	pytestFail  = regexp.MustCompile(`\b[1-9]\d* (failed|errors?)\b`)
	pytestPass  = regexp.MustCompile(`\b\d+ passed\b`)
	jestFail    = regexp.MustCompile(`(?m)^\s*Tests:.*\b[1-9]\d* failed\b`)
	jestPass    = regexp.MustCompile(`(?m)^\s*Tests:.*\bpassed\b`)
	goOK        = regexp.MustCompile(`(?m)^ok\s`)
	goFail      = regexp.MustCompile(`(?m)^(FAIL\b|--- FAIL)`)
	commitRe    = regexp.MustCompile(`\[[^\]\n]+ ([0-9a-f]{7,40})\] (.*)`)
	revertCmdRe = regexp.MustCompile(`\bgit (revert|reset --hard|checkout -- |restore )`)

	correctionRe = regexp.MustCompile(`(?i)(^\s*no([,.!?\s]|$)|(^|[\s,.;!?])(nope|wrong|not what i|that'?s not|isn'?t (right|working)|doesn'?t work|didn'?t work|still (broken|fail|not|doesn|can'?t|see)|i don'?t see|undo|revert that|you (missed|forgot|broke)|why did you))`)
	benignNoRe   = regexp.MustCompile(`(?i)^\s*no[,.!?\s]+(problem|worries|need|rush|thanks|thank you|hurry|idea)\b`)
	stagingRe    = regexp.MustCompile(`git restore (--staged|-S)\b`)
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
	if revertCmdRe.MatchString(cmd) && !stagingRe.MatchString(cmd) && p.ToolResponse.Stderr == "" && !strings.Contains(strings.ToLower(stdout), "fatal:") {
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
	if utf8.RuneCountInString(text) <= 300 && correctionRe.MatchString(text) && !benignNoRe.MatchString(text) {
		return mk(UserCorrection)
	}
	if utf8.RuneCountInString(text) <= 80 && acceptRe.MatchString(text) {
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
		for !utf8.ValidString(s) { // never cut a multi-byte character in half
			s = s[:len(s)-1]
		}
	}
	return strings.TrimSpace(s)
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
