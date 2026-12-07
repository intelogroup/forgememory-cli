package recall

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/forge/forge/internal/db"
)

type fakeStore map[string]string

func (f fakeStore) Open(a db.EvaluationArtifact) (io.ReadCloser, error) {
	body, ok := f[a.ID]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return io.NopCloser(strings.NewReader(body)), nil
}

func line(role, text string) string {
	return fmt.Sprintf(`{"type":%q,"message":{"content":%q}}`+"\n", role, text)
}

func addTranscript(t *testing.T, d *db.DB, id, project string) {
	t.Helper()
	meta := fmt.Sprintf(`{"project_id":%q,"session_id":"s-%s"}`, project, id)
	err := d.InsertEvaluationArtifact(&db.EvaluationArtifact{ID: id, TraceID: "tr-" + id, Kind: "transcript", Path: id, SHA256: id, Metadata: meta})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTranscriptsAreChunkedScrubbedAndSearchable(t *testing.T) {
	d := openDB(t)
	e := &fakeEmbedder{dim: 3, axes: map[string]int{"tortoise": 0, "kernel": 1}}
	short := line("user", "why is the tortoise slow") + line("assistant", "the tortoise carries a heavy shell")
	long := short + line("user", "my key is sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789 and the kernel panics")
	addTranscript(t, d, "a1", "proj")
	addTranscript(t, d, "a2", "proj")
	store := fakeStore{"a1": short, "a2": long}

	n, err := IndexTranscripts(d, store, 10)
	if err != nil || n != 2 {
		t.Fatalf("IndexTranscripts = %d, %v", n, err)
	}
	if again, _ := IndexTranscripts(d, store, 10); again != 0 {
		t.Fatalf("second pass indexed %d, want 0", again)
	}
	drain(t, d, e)

	resp, err := Search(context.Background(), d, e, "tortoise", all, 5)
	if err != nil {
		t.Fatal(err)
	}
	var found *Result
	for i, r := range resp.Results {
		if r.Kind == db.RecallKindTranscript {
			found = &resp.Results[i]
		}
	}
	if found == nil {
		t.Fatalf("no transcript result: %+v", resp.Results)
	}
	if strings.Contains(found.Body, "sk-ant-api03") {
		t.Fatalf("secret stored in chunk: %q", found.Body)
	}
	// Each copy ends in its own last chunk, so these two give two chunks.
	embedded, total, _, err := d.EmbeddingCoverage("fake")
	if err != nil || embedded != total || total != 2 {
		t.Fatalf("coverage embedded=%d total=%d err=%v, want 2/2", embedded, total, err)
	}
}

func TestTranscriptsRespectScope(t *testing.T) {
	d := openDB(t)
	e := &fakeEmbedder{dim: 2, axes: map[string]int{"tortoise": 0}}
	addTranscript(t, d, "a1", "other")
	if _, err := IndexTranscripts(d, fakeStore{"a1": line("user", "tortoise talk")}, 5); err != nil {
		t.Fatal(err)
	}
	drain(t, d, e)
	for _, scope := range []db.RecallScope{{ProjectID: "mine"}, {}} {
		resp, err := Search(context.Background(), d, e, "tortoise", scope, 5)
		if err != nil || len(resp.Results) != 0 {
			t.Fatalf("scope %+v leaked: %+v err=%v", scope, resp.Results, err)
		}
	}
	resp, err := Search(context.Background(), d, e, "tortoise", db.RecallScope{ProjectID: "other"}, 5)
	if err != nil || len(resp.Results) != 1 {
		t.Fatalf("own project: %+v err=%v", resp.Results, err)
	}
}

func TestMissingTranscriptFileIsMarkedNotRetried(t *testing.T) {
	d := openDB(t)
	addTranscript(t, d, "gone", "p")
	n, err := IndexTranscripts(d, fakeStore{}, 5)
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	pending, _ := d.UnindexedTranscripts(5)
	if len(pending) != 0 {
		t.Fatalf("still pending: %+v", pending)
	}
}

func addEvidence(t *testing.T, d *db.DB, id, kind string) {
	t.Helper()
	meta := fmt.Sprintf(`{"project_id":"proj","session_id":"s-%s"}`, id)
	if err := d.InsertEvaluationArtifact(&db.EvaluationArtifact{ID: id, TraceID: "tr-" + id, Kind: kind, Path: id, SHA256: id, Metadata: meta}); err != nil {
		t.Fatal(err)
	}
}

func TestEvidenceKindsAreChunkedTitledAndSearchable(t *testing.T) {
	d := openDB(t)
	e := &fakeEmbedder{dim: 3, axes: map[string]int{"tortoise": 0, "kernel": 1, "weights": 2}}
	addEvidence(t, d, "d1", "diff")
	addEvidence(t, d, "c1", "command-log")
	addEvidence(t, d, "t1", "test-report")
	addTranscript(t, d, "x1", "proj")
	store := fakeStore{
		"d1": "diff --git a/shell.go b/shell.go\n@@ -1 +1 @@\n-slow\n+tortoise shell\n",
		"c1": `{"tool_name":"Bash","tool_input":{"command":"dmesg"},"tool_response":{"stdout":"kernel panic key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}}`,
		"t1": `{"tool_name":"Bash","tool_input":{"command":"go test"},"tool_response":{"stdout":"FAIL weights loader"}}`,
		"x1": line("user", "hello there"),
	}
	n, err := IndexEvidence(d, store, 10)
	if err != nil || n != 3 {
		t.Fatalf("IndexEvidence = %d, %v", n, err)
	}
	if again, _ := IndexEvidence(d, store, 10); again != 0 {
		t.Fatalf("second pass indexed %d", again)
	}
	if left, _ := d.UnindexedTranscripts(10); len(left) != 1 {
		t.Fatalf("transcript copy should still be waiting, got %d", len(left))
	}
	drain(t, d, e)

	for query, title := range map[string]string{"tortoise": "Code diff", "kernel": "Command log", "weights": "Test report"} {
		resp, err := Search(context.Background(), d, e, query, all, 5)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range resp.Results {
			if r.Title == title && strings.Contains(r.Body, query) {
				found = true
				if strings.Contains(r.Body, "sk-ant-api03") {
					t.Errorf("secret kept in %s", title)
				}
			}
		}
		if !found {
			t.Errorf("query %q did not return a %q result: %+v", query, title, resp.Results)
		}
	}
}
