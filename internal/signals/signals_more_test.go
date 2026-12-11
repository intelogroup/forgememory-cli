package signals

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/forge/forge/internal/db"
)

func firstKind(sigs []Signal) string {
	if len(sigs) == 0 {
		return ""
	}
	return sigs[0].Kind
}

func TestTestOutputZeroFailuresIsNotFail(t *testing.T) {
	cases := []struct{ cmd, out, want string }{
		{"pytest", "5 passed, 0 failed in 1s", TestPass},
		{"pytest", "0 errors, 5 passed", TestPass},
		{"npx jest", "Tests:       0 failed, 5 passed, 5 total", TestPass},
		{"pytest", "5 passed, 2 xfailed in 1s", TestPass},
		{"go test ./...", "FAIL_TOKEN is a constant\nok  \tpkg", TestPass},
		{"go test ./...", "    --- FAIL: TestX/sub (0.00s)\n--- FAIL: TestX (0.00s)\nFAIL", TestFail},
		{"go test ./...", "?   \tpkg\t[no test files]", ""},
		{"go test ./...", "ok  \tpkg\t0.1s\r\nFAIL\tother\t0.1s\r\n", TestFail},
	}
	for _, c := range cases {
		var kind string
		for _, s := range Extract([]db.Event{bash("e", c.cmd, c.out)}) {
			if s.Kind == TestPass || s.Kind == TestFail {
				kind = s.Kind
			}
		}
		if kind != c.want {
			t.Errorf("%q / %q: got %q, want %q", c.cmd, c.out, kind, c.want)
		}
	}
}

func TestCorrectionVariants(t *testing.T) {
	cases := []struct{ text, want string }{
		{"no", UserCorrection},
		{"No.", UserCorrection},
		{"NO, WRONG", UserCorrection},
		{"nope", UserCorrection},
		{"no problem", ""},
		{"no worries, go on", ""},
		{"no need to change it", ""},
		{"yes but that's not what I asked", UserCorrection},
		{"WRONG file", UserCorrection},
		{"Still broken!", UserCorrection},
		{"it's not working", ""}, // "not working" alone is not matched: documents a known gap
		{"nobody knows", ""},
		{"know it", ""},
		{"nowhere", ""},
	}
	for _, c := range cases {
		if k := firstKind(Extract([]db.Event{prompt("p", c.text)})); k != c.want {
			t.Errorf("%q: got %q, want %q", c.text, k, c.want)
		}
	}
}

func TestAcceptanceVariants(t *testing.T) {
	cases := []struct{ text, want string }{
		{"Yes", UserAcceptance},
		{"YES!", UserAcceptance},
		{"ok", UserAcceptance},
		{"okay, do it", UserAcceptance},
		{"Looks good", UserAcceptance},
		{"approve", UserAcceptance},
		{"approved", UserAcceptance},
		{"go", UserAcceptance},
		{"going home", ""},
		{"yesss", ""},
		{"okra", ""},
		{"good luck with that thing you did, it failed again and again and again until the end of day", ""}, // >80 chars
	}
	for _, c := range cases {
		if k := firstKind(Extract([]db.Event{prompt("p", c.text)})); k != c.want {
			t.Errorf("%q: got %q, want %q", c.text, k, c.want)
		}
	}
}

func TestCommitOutputVariants(t *testing.T) {
	cases := []struct{ out, want string }{
		{"[main (root-commit) abc1234] first", "abc1234 first"},
		{"[detached HEAD abc1234] wip", "abc1234 wip"},
		{"[feature/x y9 abc1234def5678] long hash", ""}, // "y9" not hex word before hash is fine; hash is hex
		{"[main abc123] short hash", ""},
		{"[main ABC1234] upper hash", ""},
	}
	cases[2].want = "abc1234def5678 long hash"
	for _, c := range cases {
		got := Extract([]db.Event{bash("e", `git commit -m x`, c.out)})
		d := ""
		if len(got) > 0 {
			d = got[0].Detail
		}
		if d != c.want {
			t.Errorf("%q: got %q, want %q", c.out, d, c.want)
		}
	}
}

func TestStagingOnlyGitCommandsAreNotReverts(t *testing.T) {
	for _, cmd := range []string{"git restore --staged file.go", "git restore -S file.go", "git checkout -- --help"} {
		got := Extract([]db.Event{bash("e", cmd, "")})
		want := 0
		if strings.Contains(cmd, "checkout") {
			want = 1 // a checkout of a file is a real discard
		}
		if len(got) != want {
			t.Errorf("%q: got %v", cmd, kinds(got))
		}
	}
}

func TestCRLFAndWhitespaceDetail(t *testing.T) {
	got := Extract([]db.Event{prompt("p", "no, wrong\r\nmore")})
	if len(got) != 1 || got[0].Detail != "no, wrong" {
		t.Fatalf("got %+v", got)
	}
	got = Extract([]db.Event{bash("e", "go test ./...\r\n&& echo", "ok  \tx")})
	if len(got) != 1 || got[0].Detail != "go test ./..." {
		t.Fatalf("got %+v", got)
	}
}

func TestMalformedPayloadsNeverPanic(t *testing.T) {
	payloads := []string{
		"", "null", "[]", "{}", `"str"`, "123", "{", `{"prompt":5}`, `{"prompt":null}`,
		`{"tool_input":null,"tool_response":null}`, `{"tool_input":"x","tool_response":"y"}`,
		`{"tool_input":{"command":5},"tool_response":{"stdout":7}}`,
		"\x00\xff\xfe", strings.Repeat("{", 5000),
	}
	types := []string{"PostToolUse", "UserPromptSubmit", "PostToolUseFailure", "SessionEnd", "postToolUse", "beforeSubmitPrompt"}
	for _, ty := range types {
		for _, p := range payloads {
			Extract([]db.Event{{ID: "x", EventType: ty, ToolName: "Bash", SessionID: "s", Payload: p}})
		}
	}
}

func TestToolErrorSurvivesBrokenPayload(t *testing.T) {
	e := db.Event{ID: "x", EventType: "PostToolUse", ToolName: "Bash", Status: "error", Payload: "not json"}
	if got := kinds(Extract([]db.Event{e})); len(got) != 1 || got[0] != ToolError {
		t.Fatalf("got %v", got)
	}
}

func TestUnicodePrompts(t *testing.T) {
	cases := []struct{ text, want string }{
		{"✅ yes", ""},
		{"yes ✅", UserAcceptance},
		{"no, wrong — c'est faux", UserCorrection},
		{" no, wrong", UserCorrection}, // non-breaking space is trimmed
		{strings.Repeat("é", 200), ""},
	}
	for _, c := range cases {
		if k := firstKind(Extract([]db.Event{prompt("p", c.text)})); k != c.want {
			t.Errorf("%q: got %q, want %q", c.text, k, c.want)
		}
	}
	long := "no, wrong " + strings.Repeat("é", 200)
	got := Extract([]db.Event{prompt("p", long)})
	if len(got) != 1 {
		t.Fatalf("got %v", kinds(got))
	}
	if !strings.HasPrefix(long, got[0].Detail) {
		t.Errorf("detail is not a clean prefix: %q", got[0].Detail)
	}
}

func TestLargeOutputIsFast(t *testing.T) {
	out := strings.Repeat("some log line without markers\n", 100000) + "ok  \tpkg\t1s\n"
	start := time.Now()
	got := Extract([]db.Event{bash("e", "go test ./...", out)})
	if time.Since(start) > 2*time.Second {
		t.Fatalf("slow: %v", time.Since(start))
	}
	if firstKind(got) != TestPass {
		t.Fatalf("got %v", kinds(got))
	}
}

func TestExtractDoesNotMutateInput(t *testing.T) {
	ev := []db.Event{bash("c", `git commit -m x`, "[main abc1234] x"), prompt("p", "yes")}
	before := []db.Event{ev[0], ev[1]}
	Extract(ev)
	if ev[0] != before[0] || ev[1] != before[1] {
		t.Fatal("input mutated")
	}
}

func TestSessionIDComesFromEachEvent(t *testing.T) {
	a := prompt("a", "yes")
	a.SessionID = "s-a"
	b := prompt("b", "yes")
	b.SessionID = "s-b"
	got := Extract([]db.Event{a, b})
	if len(got) != 2 || got[0].SessionID != "s-a" || got[1].SessionID != "s-b" {
		t.Fatalf("got %+v", got)
	}
}

func TestFromFailuresOrderAndEmptySession(t *testing.T) {
	sigs := []db.FailureSignature{
		{SessionID: "s1", Fingerprint: "a", RepeatCount: 2},
		{SessionID: "s1", Fingerprint: "b", RepeatCount: 3, ResolvedTS: "t"},
	}
	got := FromFailures("s1", sigs)
	want := []string{ErrorRepeated, ErrorRepeated, ErrorResolved}
	if strings.Join(kinds(got), ",") != strings.Join(want, ",") {
		t.Fatalf("got %v", kinds(got))
	}
	if got := FromFailures("", sigs); len(got) != 0 {
		t.Fatalf("empty session matched: %v", kinds(got))
	}
}

func TestMultiByteBoundaries(t *testing.T) {
	// 80 runes (156 bytes) is still a short acceptance.
	if k := firstKind(Extract([]db.Event{prompt("p", "yes "+strings.Repeat("é", 76))})); k != UserAcceptance {
		t.Errorf("80-rune prompt: got %q", k)
	}
	if k := firstKind(Extract([]db.Event{prompt("p", "yes "+strings.Repeat("é", 77))})); k != "" {
		t.Errorf("81-rune prompt: got %q", k)
	}
	// The 120-byte cut falls inside a character: the detail must stay valid UTF-8.
	got := Extract([]db.Event{prompt("p", "no, wrong x"+strings.Repeat("é", 100))})
	if len(got) != 1 || !utf8.ValidString(got[0].Detail) || len(got[0].Detail) > 120 {
		t.Fatalf("bad detail: %+v", got)
	}
}

func TestDetailHasNoTrailingSpaceAfterCut(t *testing.T) {
	text := "no, wrong " + strings.Repeat("y", 109) + " zzz" // byte 120 is a space
	got := Extract([]db.Event{prompt("p", text)})
	if len(got) != 1 || strings.HasSuffix(got[0].Detail, " ") {
		t.Fatalf("got %q", got[0].Detail)
	}
}
