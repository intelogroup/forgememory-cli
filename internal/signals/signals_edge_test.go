package signals

import (
	"strings"
	"testing"

	"github.com/forge/forge/internal/db"
)

func TestTestRunnerCommands(t *testing.T) {
	cases := []struct{ cmd, out, want string }{
		{"npm test", "Tests:       5 passed, 5 total", TestPass},
		{"npm run test", "Tests:       1 failed, 4 passed, 5 total", TestFail},
		{"pnpm test", "3 passed", TestPass},
		{"yarn test", "1 failed", TestFail},
		{"bun test", "2 passed", TestPass},
		{"vitest run", "Tests:  2 passed (2)", TestPass},
		{"python -m unittest", "3 passed", TestPass},
		{"pytest", "1 error in 0.1s", TestFail},
		{"go test ./... && echo done", "ok  \tpkg\t0.1s\ndone", TestPass},
		{"go test -run X ./pkg", "no test files", ""},
		{"cd x && cargo test", "test result: ok. 1 passed", TestPass},
		{"echo go testing", "ok  \tx", ""},
	}
	for _, c := range cases {
		var kind string
		for _, s := range Extract([]db.Event{bash("e", c.cmd, c.out)}) {
			if s.Kind == TestPass || s.Kind == TestFail {
				kind = s.Kind
			}
		}
		if kind != c.want {
			t.Errorf("%q: got %q, want %q", c.cmd, kind, c.want)
		}
	}
}

func TestTestOutcomeFromStderr(t *testing.T) {
	e := bash("e", "pytest", "")
	e.Payload = `{"tool_input":{"command":"pytest"},"tool_response":{"stdout":"","stderr":"2 failed in 1s"}}`
	got := Extract([]db.Event{e})
	if len(got) != 1 || got[0].Kind != TestFail {
		t.Fatalf("got %v", kinds(got))
	}
}

func TestNonBashToolsProduceNoTestOrCommitSignals(t *testing.T) {
	e := bash("e", "go test ./...", "ok  \tx")
	e.ToolName = "Read"
	if got := Extract([]db.Event{e}); len(got) != 0 {
		t.Fatalf("got %v", kinds(got))
	}
}

func TestToolErrorStatuses(t *testing.T) {
	for _, st := range []string{"error", "timeout"} {
		e := bash("e", "ls", "")
		e.Status = st
		got := Extract([]db.Event{e})
		if len(got) != 1 || got[0].Kind != ToolError || got[0].Detail != "Bash:"+st {
			t.Errorf("%s: %+v", st, got)
		}
	}
	e := bash("e", "ls", "")
	e.Status = "success"
	if got := Extract([]db.Event{e}); len(got) != 0 {
		t.Errorf("success produced %v", kinds(got))
	}
}

func TestAdapterEventTypeAliases(t *testing.T) {
	post := bash("a", "go test ./...", "ok  \tx")
	post.EventType = "postToolUse"
	pr := prompt("b", "yes")
	pr.EventType = "beforeSubmitPrompt"
	got := Extract([]db.Event{post, pr})
	if fmt := kinds(got); len(fmt) != 2 || fmt[0] != TestPass || fmt[1] != UserAcceptance {
		t.Fatalf("got %v", fmt)
	}
}

func TestIgnoredEventTypes(t *testing.T) {
	var evs []db.Event
	for _, ty := range []string{"TranscriptPrompt", "ModelTurn", "Stop", "ManualSave", "Unknown"} {
		evs = append(evs, db.Event{ID: ty, EventType: ty, Payload: `{"prompt":"no wrong yes"}`})
	}
	if got := Extract(evs); len(got) != 0 {
		t.Fatalf("got %v", kinds(got))
	}
}

func TestSignalCitesEventAndSession(t *testing.T) {
	e := bash("evt-9", "git commit -m x", "[main abc1234] x")
	e.TS = "2026-02-03T04:05:06Z"
	got := Extract([]db.Event{e})
	if len(got) != 1 {
		t.Fatalf("got %v", kinds(got))
	}
	s := got[0]
	if s.SessionID != "s1" || s.TS != e.TS || len(s.EventIDs) != 1 || s.EventIDs[0] != "evt-9" {
		t.Fatalf("bad citation: %+v", s)
	}
}

func TestOneEventCanYieldSeveralSignals(t *testing.T) {
	e := bash("e", "git commit -m x && go test ./...", "[main abc1234] Revert \"x\"\nok  \tpkg")
	e.Status = "error"
	want := []string{ToolError, TestPass, Commit, Revert}
	got := kinds(Extract([]db.Event{e}))
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestOrderFollowsInput(t *testing.T) {
	got := kinds(Extract([]db.Event{prompt("1", "yes"), prompt("2", "no, wrong"), prompt("3", "ok")}))
	want := []string{UserAcceptance, UserCorrection, UserAcceptance}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v", got)
	}
}

func TestPromptBoundaries(t *testing.T) {
	ok80 := "yes " + strings.Repeat("x", 76)
	over80 := "yes " + strings.Repeat("x", 77)
	cases := []struct{ text, want string }{
		{ok80, UserAcceptance},
		{over80, ""},
		{"yesterday I went", ""},
		{"  no, wrong  ", UserCorrection},
		{"Didn't work", UserCorrection},
		{"it doesn't work", UserCorrection},
		{"the fix is wrong", UserCorrection},
		{"why did you do that", UserCorrection},
		{"you forgot the tests", UserCorrection},
		{"nothing to see", ""},
		{"I know", ""},
	}
	for _, c := range cases {
		got := Extract([]db.Event{prompt("p", c.text)})
		k := ""
		if len(got) > 0 {
			k = got[0].Kind
		}
		if k != c.want {
			t.Errorf("%q: got %q, want %q", c.text, k, c.want)
		}
	}
	// A 300-char correction still counts; 301 does not.
	base := "no, wrong "
	if got := Extract([]db.Event{prompt("p", base+strings.Repeat("x", 300-len(base)))}); len(got) != 1 {
		t.Errorf("300-char correction missed")
	}
	if got := Extract([]db.Event{prompt("p", base+strings.Repeat("x", 301-len(base)))}); len(got) != 0 {
		t.Errorf("301-char prompt classified")
	}
}

func TestDetailIsFirstLineAndBounded(t *testing.T) {
	long := "no, wrong " + strings.Repeat("y", 200)
	got := Extract([]db.Event{prompt("p", long)})
	if len(got) != 1 || len(got[0].Detail) != 120 {
		t.Fatalf("detail len: %+v", got)
	}
	got = Extract([]db.Event{prompt("p", "no, wrong\nsecond line secret")})
	if len(got) != 1 || strings.Contains(got[0].Detail, "secret") {
		t.Fatalf("multi-line detail leaked: %+v", got)
	}
}

func TestRevertCommandVariants(t *testing.T) {
	for _, cmd := range []string{"git revert HEAD", "git reset --hard origin/main", "git checkout -- file.go", "git restore file.go"} {
		got := Extract([]db.Event{bash("e", cmd, "")})
		if len(got) != 1 || got[0].Kind != Revert {
			t.Errorf("%q: got %v", cmd, kinds(got))
		}
	}
	for _, cmd := range []string{"git status", "git checkout main", "git reset HEAD~1"} {
		if got := Extract([]db.Event{bash("e", cmd, "")}); len(got) != 0 {
			t.Errorf("%q: got %v", cmd, kinds(got))
		}
	}
	// stderr output means the command failed: no revert.
	e := bash("e", "git revert HEAD", "")
	e.Payload = `{"tool_input":{"command":"git revert HEAD"},"tool_response":{"stdout":"","stderr":"error: conflict"}}`
	if got := Extract([]db.Event{e}); len(got) != 0 {
		t.Errorf("stderr revert counted: %v", kinds(got))
	}
}

func TestCommitNeedsCommitLineInOutput(t *testing.T) {
	if got := Extract([]db.Event{bash("e", "git commit -m x", "nothing to commit, working tree clean")}); len(got) != 0 {
		t.Fatalf("got %v", kinds(got))
	}
	got := Extract([]db.Event{bash("e", "git commit -m x", "[feature/x-1 1a2b3c4d] add thing\n 2 files changed")})
	if len(got) != 1 || got[0].Detail != "1a2b3c4d add thing" {
		t.Fatalf("got %+v", got)
	}
}

func TestInterruptedBash(t *testing.T) {
	e := db.Event{ID: "i", EventType: "PostToolUse", ToolName: "Bash", SessionID: "s1",
		Payload: `{"tool_input":{"command":"go test ./..."},"tool_response":{"stdout":"","interrupted":true}}`}
	got := kinds(Extract([]db.Event{e}))
	if len(got) != 1 || got[0] != Interrupt {
		t.Fatalf("got %v", got)
	}
}

func TestPartialOnlyWhenTruncated(t *testing.T) {
	clean := Extract([]db.Event{bash("e", "go test ./...", "ok  \tx")})
	if len(clean) != 1 || clean[0].Partial {
		t.Fatalf("clean flagged partial: %+v", clean)
	}
	cut := Extract([]db.Event{bash("e", "git commit -m x", "[main abc1234] x [TRUNCATED]")})
	if len(cut) != 1 || !cut[0].Partial {
		t.Fatalf("truncated not partial: %+v", cut)
	}
}

func TestFromFailuresDetails(t *testing.T) {
	got := FromFailures("s1", []db.FailureSignature{
		{SessionID: "s1", ToolName: "Bash", Fingerprint: "fp", RepeatCount: 2, LastSeenTS: "t-last", ResolvedTS: "t-res"},
	})
	if len(got) != 2 {
		t.Fatalf("got %v", kinds(got))
	}
	if got[0].Kind != ErrorRepeated || got[0].TS != "t-last" || got[0].Detail != "Bash fp" {
		t.Errorf("repeated: %+v", got[0])
	}
	if got[1].Kind != ErrorResolved || got[1].TS != "t-res" {
		t.Errorf("resolved: %+v", got[1])
	}
	if FromFailures("s1", nil) != nil {
		t.Error("nil input should give nil")
	}
	if got := FromFailures("s1", []db.FailureSignature{{SessionID: "s1", RepeatCount: 1}}); len(got) != 0 {
		t.Errorf("single unresolved failure gave %v", kinds(got))
	}
}

func TestEmptyAndNilInput(t *testing.T) {
	if got := Extract(nil); got != nil {
		t.Fatalf("got %v", got)
	}
	if got := Extract([]db.Event{}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestDetailLengthBoundary(t *testing.T) {
	base := "no, wrong "
	for _, c := range []struct{ n, want int }{{120, 120}, {121, 120}} {
		got := Extract([]db.Event{prompt("p", base+strings.Repeat("y", c.n-len(base)))})
		if len(got) != 1 || len(got[0].Detail) != c.want {
			t.Errorf("n=%d: %+v", c.n, got)
		}
	}
}
