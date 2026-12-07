package transcript

import (
	"strings"
	"testing"
)

func joined(cs []Chunk) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.Text + "\n---\n")
	}
	return b.String()
}

func TestDiffChunksKeepChangesAndSkipData(t *testing.T) {
	diff := `diff --git a/src/app.go b/src/app.go
index 111..222 100644
--- a/src/app.go
+++ b/src/app.go
@@ -1,3 +1,3 @@ func main
 context line stays out
-old := 1
+new := 2
diff --git a/web/public/assets/city.json b/web/public/assets/city.json
index 1..2
+{"huge":"generated"}
diff --git a/logo.png b/logo.png
Binary files differ
diff --git a/pnpm-lock.yaml b/pnpm-lock.yaml
+lock noise
`
	cs, err := DiffChunks(strings.NewReader(diff), 0)
	if err != nil {
		t.Fatal(err)
	}
	got := joined(cs)
	for _, want := range []string{"diff src/app.go", "-old := 1", "+new := 2", "@@ -1,3"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"context line", "generated", "lock noise", "index 111", "+++", "city.json"} {
		if strings.Contains(got, bad) {
			t.Errorf("kept %q in %q", bad, got)
		}
	}
}

func TestDiffChunksCapOneFileAndWholeDiff(t *testing.T) {
	var b strings.Builder
	for f := 0; f < 100; f++ {
		b.WriteString("diff --git a/f" + string(rune('a'+f%26)) + ".go b/f.go\n@@ -1 +1 @@\n")
		for i := 0; i < 400; i++ {
			b.WriteString("+line of changed code number that is long enough to count\n")
		}
	}
	cs, err := DiffChunks(strings.NewReader(b.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, c := range cs {
		size += len(c.Text)
	}
	if size > maxDiffArtifactBytes+2000 {
		t.Fatalf("kept %d bytes, cap %d", size, maxDiffArtifactBytes)
	}
}

func TestHookChunksKeepCommandAndOutput(t *testing.T) {
	payload := `{"session_id":"s","tool_name":"Bash","tool_input":{"command":"go test ./..."},"tool_response":{"stdout":"FAIL pkg 0.1s","stderr":"boom","interrupted":false}}`
	cs, err := HookChunks(strings.NewReader(payload), 0)
	if err != nil || len(cs) != 1 {
		t.Fatalf("chunks=%d err=%v", len(cs), err)
	}
	for _, want := range []string{"tool: Bash", "command: go test ./...", "output: FAIL pkg", "errors: boom"} {
		if !strings.Contains(cs[0].Text, want) {
			t.Errorf("missing %q in %q", want, cs[0].Text)
		}
	}
	if strings.Contains(cs[0].Text, "session_id") {
		t.Error("metadata leaked into the chunk")
	}
}

func TestHookChunksHandleStringResponseAndJunk(t *testing.T) {
	cs, _ := HookChunks(strings.NewReader(`{"tool_name":"Read","tool_input":{"file_path":"/a/b.go"},"tool_response":"package b"}`), 0)
	if len(cs) != 1 || !strings.Contains(cs[0].Text, "file_path: /a/b.go") || !strings.Contains(cs[0].Text, "output: package b") {
		t.Fatalf("got %+v", cs)
	}
	for _, junk := range []string{"", "not json", `{"hook_event_name":"Stop"}`} {
		if cs, err := HookChunks(strings.NewReader(junk), 0); err != nil || len(cs) != 0 {
			t.Errorf("%q gave %d chunks, err %v", junk, len(cs), err)
		}
	}
}

func TestHookChunksCutLongOutputOnRuneBoundary(t *testing.T) {
	long := strings.Repeat("é", 5000)
	cs, _ := HookChunks(strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"x"},"tool_response":{"stdout":"`+long+`"}}`), 0)
	got := joined(cs)
	if !strings.Contains(got, "[cut]") || len(got) > maxStdoutBytes+500 {
		t.Fatalf("not cut: %d bytes", len(got))
	}
}
