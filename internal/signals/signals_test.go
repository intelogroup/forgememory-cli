package signals

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/forge/forge/internal/db"
)

func bash(id, cmd, stdout string) db.Event {
	p, _ := json.Marshal(map[string]any{
		"tool_input":    map[string]any{"command": cmd},
		"tool_response": map[string]any{"stdout": stdout},
	})
	return db.Event{ID: id, TS: "2026-01-01T00:00:00Z", SessionID: "s1", EventType: "PostToolUse", ToolName: "Bash", Payload: string(p)}
}

func prompt(id, text string) db.Event {
	p, _ := json.Marshal(map[string]any{"prompt": text})
	return db.Event{ID: id, TS: "2026-01-01T00:00:00Z", SessionID: "s1", EventType: "UserPromptSubmit", Payload: string(p)}
}

func kinds(sigs []Signal) []string {
	var k []string
	for _, s := range sigs {
		k = append(k, s.Kind)
	}
	return k
}

func TestExtract_TestOutcomes(t *testing.T) {
	cases := []struct {
		name, cmd, out, want string
	}{
		{"go pass", "go test ./...", "ok  \tgithub.com/x/y\t0.2s\n", TestPass},
		{"go fail", "go test ./...", "--- FAIL: TestA (0.00s)\nFAIL\nFAIL\tgithub.com/x/y\t0.1s\n", TestFail},
		{"go mixed is fail", "go test ./...", "ok  \tgithub.com/x/a\nFAIL\tgithub.com/x/b\n", TestFail},
		{"go no output", "go test ./...", "", ""},
		{"go build only", "go build ./...", "ok  \tx\n", ""},
		{"pytest pass", "pytest -q", "175 passed in 3.2s\n", TestPass},
		{"pytest fail", "python3 -m pytest", "2 failed, 10 passed in 1s\n", TestFail},
		{"jest fail", "npx jest", "Tests:       1 failed, 3 passed, 4 total\n", TestFail},
		{"cargo pass", "cargo test", "test result: ok. 4 passed\n", TestPass},
		{"cargo fail", "cargo test", "test result: FAILED. 1 failed\n", TestFail},
	}
	for _, c := range cases {
		got := Extract([]db.Event{bash("e", c.cmd, c.out)})
		var kind string
		for _, s := range got {
			if s.Kind == TestPass || s.Kind == TestFail {
				kind = s.Kind
			}
		}
		if kind != c.want {
			t.Errorf("%s: got %q, want %q (signals %v)", c.name, kind, c.want, kinds(got))
		}
	}
}

func TestExtract_CommitAndRevert(t *testing.T) {
	got := Extract([]db.Event{
		bash("c1", `git commit -m "fix"`, "[main abc1234] fix: thing\n 1 file changed\n"),
		bash("c2", `git commit -m "Revert x"`, "[main def5678] Revert \"fix: thing\"\n"),
		bash("c3", "git reset --hard HEAD~1", "HEAD is now at abc1234"),
		bash("c4", "git commit --dry-run", "[main abc1234] x"),
	})
	want := []string{Commit, Commit, Revert, Revert}
	if fmt.Sprint(kinds(got)) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", kinds(got), want)
	}
	if got[0].EventIDs[0] != "c1" || got[0].Detail != "abc1234 fix: thing" {
		t.Fatalf("commit signal: %+v", got[0])
	}
}

func TestExtract_RevertFailureIsNotARevert(t *testing.T) {
	e := bash("r", "git reset --hard HEAD~1", "fatal: ambiguous argument")
	if got := Extract([]db.Event{e}); len(got) != 0 {
		t.Fatalf("failed revert counted: %v", kinds(got))
	}
}

func TestExtract_Prompts(t *testing.T) {
	cases := []struct {
		text, want string
	}{
		{"yes", UserAcceptance},
		{"Yes new .9.2", UserAcceptance},
		{"pmd", UserAcceptance},
		{"no, that is wrong", UserCorrection},
		{"still broken, I don't see it", UserCorrection},
		{"undo that", UserCorrection},
		{"stop the monitors", ""},
		{"I think no project uses flutter", ""},
		{"nobody", ""},
		{"<task-notification>no wrong</task-notification>", ""},
		{"[SYSTEM NOTIFICATION] yes", ""},
		{"what shd we do with the #62", ""},
		{"", ""},
	}
	for _, c := range cases {
		got := Extract([]db.Event{prompt("p", c.text)})
		kind := ""
		if len(got) > 0 {
			kind = got[0].Kind
		}
		if kind != c.want {
			t.Errorf("%q: got %q, want %q", c.text, kind, c.want)
		}
	}
}

func TestExtract_LongPromptIsNotACorrection(t *testing.T) {
	long := "no " + string(make([]byte, 0))
	for i := 0; i < 400; i++ {
		long += "x"
	}
	if got := Extract([]db.Event{prompt("p", long)}); len(got) != 0 {
		t.Fatalf("long prompt classified: %v", kinds(got))
	}
}

func TestExtract_StatusInterruptAndEnd(t *testing.T) {
	failed := bash("f", "ls", "")
	failed.Status = "error"
	intr := bash("i", "sleep 9", "")
	intr.Payload = `{"tool_input":{"command":"sleep 9"},"tool_response":{"interrupted":true}}`
	got := Extract([]db.Event{
		failed, intr,
		{ID: "x", EventType: "PostToolUseFailure", ToolName: "Edit", SessionID: "s1"},
		{ID: "z", EventType: "SessionEnd", SessionID: "s1"},
	})
	want := []string{ToolError, Interrupt, ToolError, SessionEnd}
	if fmt.Sprint(kinds(got)) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", kinds(got), want)
	}
}

func TestExtract_TruncatedPayloadIsPartial(t *testing.T) {
	e := bash("t", "go test ./...", "ok  \tx\n[TRUNCATED]")
	got := Extract([]db.Event{e})
	if len(got) != 1 || !got[0].Partial {
		t.Fatalf("want one partial signal, got %+v", got)
	}
}

func TestExtract_BadPayloadDoesNotPanic(t *testing.T) {
	got := Extract([]db.Event{
		{ID: "a", EventType: "PostToolUse", ToolName: "Bash", Payload: "not json"},
		{ID: "b", EventType: "UserPromptSubmit", Payload: "{"},
	})
	if len(got) != 0 {
		t.Fatalf("got %v", kinds(got))
	}
}

func TestExtract_Deterministic(t *testing.T) {
	ev := []db.Event{prompt("p", "yes"), bash("c", "go test ./...", "ok  \tx\n")}
	if fmt.Sprint(Extract(ev)) != fmt.Sprint(Extract(ev)) {
		t.Fatal("not deterministic")
	}
}

func TestFromFailures(t *testing.T) {
	got := FromFailures("s1", []db.FailureSignature{
		{SessionID: "s1", Fingerprint: "f1", ToolName: "Bash", RepeatCount: 3, ResolvedTS: "2026-01-02T00:00:00Z"},
		{SessionID: "s1", Fingerprint: "f2", ToolName: "Bash", RepeatCount: 1},
		{SessionID: "other", Fingerprint: "f3", RepeatCount: 5},
	})
	want := []string{ErrorRepeated, ErrorResolved}
	if fmt.Sprint(kinds(got)) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", kinds(got), want)
	}
}
