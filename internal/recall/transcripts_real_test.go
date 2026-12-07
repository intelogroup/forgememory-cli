package recall

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/forge/forge/internal/artifacts"
	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/embed"
)

// TestTranscriptIndexOnRealData chunks every stored transcript copy of a COPY of
// the memory store, embeds a sample with the live model and runs one query:
//
//	FORGE_TRANSCRIPT_REAL_DB=/path/copy.db FORGE_TRANSCRIPT_QUERY="..." go test ./internal/recall -run TranscriptIndexOnReal -v
//
// FORGE_TRANSCRIPT_EMBED=N sets how many chunks to embed (default 200). The
// artifact files are read from beside the DB's original home, ~/.forge/artifacts,
// unless FORGE_TRANSCRIPT_ARTIFACTS names another root.
func TestTranscriptIndexOnRealData(t *testing.T) {
	path := os.Getenv("FORGE_TRANSCRIPT_REAL_DB")
	if path == "" {
		t.Skip("set FORGE_TRANSCRIPT_REAL_DB to a copy of forge.db")
	}
	root := os.Getenv("FORGE_TRANSCRIPT_ARTIFACTS")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, ".forge", "artifacts")
	}
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := artifacts.Store{DB: d, Root: root}

	start := time.Now()
	copies := 0
	for {
		n, err := IndexTranscripts(d, store, 8)
		copies += n
		if err != nil {
			t.Fatalf("after %d copies: %v", copies, err)
		}
		if n == 0 {
			break
		}
	}
	_, chunks, _, _ := d.EmbeddingCoverage("none")
	t.Logf("indexed %d transcript copies in %s; coverage corpus now %d docs", copies, time.Since(start).Round(time.Second), chunks)

	client, err := embed.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	limit := 200
	if v, err := strconv.Atoi(os.Getenv("FORGE_TRANSCRIPT_EMBED")); err == nil {
		limit = v
	}
	// The backlog serves principles and summaries first, so run until enough
	// transcript chunks have vectors.
	start = time.Now()
	have := 0
	for have < limit {
		n, err := IndexBatch(context.Background(), d, client, 32)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if err := d.Conn().QueryRow(`SELECT COUNT(*) FROM embeddings WHERE source_kind = 'transcript'`).Scan(&have); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d transcript chunks embedded after %s", have, time.Since(start).Round(time.Second))

	q := os.Getenv("FORGE_TRANSCRIPT_QUERY")
	if q == "" {
		return
	}
	resp, err := Search(context.Background(), d, client, q, db.RecallScope{All: true}, 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("mode=%s reason=%q", resp.Mode, resp.Reason)
	for _, r := range resp.Results {
		body := r.Body
		if len(body) > 300 {
			body = body[:300]
		}
		t.Logf("%s %s sim=%.2f project=%s\n%s", r.Kind, r.ID[:8], r.Similarity, r.ProjectID, body)
	}
}
