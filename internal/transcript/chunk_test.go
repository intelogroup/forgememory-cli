package transcript

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func jl(t *testing.T, objs ...map[string]any) string {
	t.Helper()
	var b strings.Builder
	for _, o := range objs {
		raw, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

func msg(typ string, content any) map[string]any {
	return map[string]any{"type": typ, "message": map[string]any{"content": content}}
}

func texts(chunks []Chunk) string {
	var parts []string
	for _, c := range chunks {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n---\n")
}

func TestKeepsOnlyConversationText(t *testing.T) {
	in := jl(t,
		msg("user", "hello there"),
		msg("assistant", []any{
			map[string]any{"type": "text", "text": "answer one"},
			map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "SECRET_CMD"}},
		}),
		msg("user", []any{map[string]any{"type": "tool_result", "content": "SECRET_RESULT"}}),
		map[string]any{"type": "assistant", "isSidechain": true, "message": map[string]any{"content": "SIDECHAIN"}},
		msg("user", "<system-reminder>INJECTED</system-reminder>"),
		map[string]any{"type": "queue-operation", "operation": "enqueue"},
		msg("user", "second question"),
	)
	chunks, err := Chunks(strings.NewReader(in), 1500)
	if err != nil {
		t.Fatal(err)
	}
	got := texts(chunks)
	for _, bad := range []string{"SECRET_CMD", "SECRET_RESULT", "SIDECHAIN", "INJECTED", "enqueue"} {
		if strings.Contains(got, bad) {
			t.Errorf("chunks contain %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{"user: hello there", "assistant: answer one", "user: second question"} {
		if !strings.Contains(got, want) {
			t.Errorf("chunks missing %q:\n%s", want, got)
		}
	}
}

func TestSkipsMalformedLines(t *testing.T) {
	in := "not json\n{\"type\":\"user\",\"message\":{\"content\":\"kept\"}}\n{broken"
	chunks, err := Chunks(strings.NewReader(in), 1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 1 || !strings.Contains(chunks[0].Text, "kept") {
		t.Fatalf("chunks = %#v, want one chunk with 'kept'", chunks)
	}
}

func TestChunksStayWithinTarget(t *testing.T) {
	long := strings.Repeat("word ", 2000) // 10000 bytes, one message
	multi := strings.Repeat("é€", 1500)   // multi-byte runes, no spaces
	in := jl(t, msg("user", long), msg("assistant", multi), msg("user", "tail"))
	const target = 400
	chunks, err := Chunks(strings.NewReader(in), target)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 10 {
		t.Fatalf("got %d chunks, want many", len(chunks))
	}
	for i, c := range chunks {
		if len(c.Text) > target {
			t.Errorf("chunk %d is %d bytes, over %d", i, len(c.Text), target)
		}
		if !utf8.ValidString(c.Text) {
			t.Errorf("chunk %d is not valid UTF-8", i)
		}
	}
}

func TestHandlesVeryLongLine(t *testing.T) {
	big := strings.Repeat("x", 5<<20) // longer than any default scanner buffer
	in := jl(t, msg("user", "before"), map[string]any{"type": "user", "isSidechain": true, "message": map[string]any{"content": big}}, msg("assistant", "after"))
	chunks, err := Chunks(strings.NewReader(in), 1500)
	if err != nil {
		t.Fatal(err)
	}
	got := texts(chunks)
	if !strings.Contains(got, "before") || !strings.Contains(got, "after") {
		t.Fatalf("lost messages around a 5 MB line: %q", got)
	}
}

func TestDeterministic(t *testing.T) {
	in := manyMessages(t, 60)
	a, _ := Chunks(strings.NewReader(in), 500)
	b, _ := Chunks(strings.NewReader(in), 500)
	if len(a) != len(b) {
		t.Fatalf("len %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("chunk %d differs between runs", i)
		}
	}
}

// A copy of a transcript captured later has the earlier copy as its start. All
// chunks of the earlier copy except its last must reappear unchanged, which is
// what lets identical chunks share one vector across copies.
func TestLongerCopyKeepsEarlierChunks(t *testing.T) {
	full := manyMessages(t, 80)
	lines := strings.SplitAfter(full, "\n")
	short := strings.Join(lines[:40], "")
	a, _ := Chunks(strings.NewReader(short), 500)
	b, _ := Chunks(strings.NewReader(full), 500)
	if len(a) < 3 || len(b) <= len(a) {
		t.Fatalf("setup: short=%d full=%d chunks", len(a), len(b))
	}
	for i := 0; i < len(a)-1; i++ {
		if a[i].Hash != b[i].Hash {
			t.Errorf("chunk %d of the short copy changed in the long copy", i)
		}
	}
}

func TestHashIsOfText(t *testing.T) {
	in := jl(t, msg("user", "same words"))
	a, _ := Chunks(strings.NewReader(in), 1500)
	b, _ := Chunks(strings.NewReader(in), 1500)
	if a[0].Hash == "" || a[0].Hash != b[0].Hash || len(a[0].Hash) != 64 {
		t.Fatalf("hash = %q", a[0].Hash)
	}
	other, _ := Chunks(strings.NewReader(jl(t, msg("user", "other words"))), 1500)
	if other[0].Hash == a[0].Hash {
		t.Fatal("different text produced the same hash")
	}
}

func TestEmptyInput(t *testing.T) {
	chunks, err := Chunks(strings.NewReader(""), 1500)
	if err != nil || len(chunks) != 0 {
		t.Fatalf("chunks=%v err=%v", chunks, err)
	}
}

func manyMessages(t *testing.T, n int) string {
	t.Helper()
	var objs []map[string]any
	for i := 0; i < n; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		objs = append(objs, msg(role, fmt.Sprintf("message %d %s", i, strings.Repeat("filler ", 12))))
	}
	return jl(t, objs...)
}
