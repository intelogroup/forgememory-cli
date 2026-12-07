package recall

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/embed"
)

// TestEvidenceEmbeddingEffects checks two assumptions on real data copies:
//
//  1. evidence chunks do not push conversation chunks out of the results;
//
//  2. an evidence chunk is found again from a slice of its own words.
//
//     FORGE_EVID_FULL=<copy with evidence embedded> FORGE_EVID_BASE=<same copy, evidence deleted>
func TestEvidenceEmbeddingEffects(t *testing.T) {
	fullPath, basePath := os.Getenv("FORGE_EVID_FULL"), os.Getenv("FORGE_EVID_BASE")
	if fullPath == "" || basePath == "" {
		t.Skip("set FORGE_EVID_FULL and FORGE_EVID_BASE")
	}
	full, err := db.Open(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close()
	base, err := db.Open(basePath)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	client, err := embed.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	sample := func(kind string, n int) (ids, bodies []string) {
		rows, err := full.Conn().Query(`SELECT chunk_id, body FROM transcript_chunks WHERE artifact_kind = ? AND length(body) > 300
			AND chunk_id IN (SELECT source_id FROM embeddings WHERE source_kind='transcript')
			ORDER BY (rowid * 2654435761) % 1000003 LIMIT ?`, kind, n)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, body string
			rows.Scan(&id, &body)
			ids, bodies = append(ids, id), append(bodies, body)
		}
		return
	}
	// A slice from the middle of the chunk, so the query is not the whole text.
	slice := func(body string) string {
		if len(body) > 260 {
			body = body[len(body)/3 : len(body)/3+160]
		}
		return strings.ToValidUTF8(body, "")
	}
	hit := func(d *db.DB, q, id string) (bool, int) {
		resp, err := Search(context.Background(), d, client, q, db.RecallScope{All: true}, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resp.Results {
			if r.Kind == db.RecallKindTranscript && r.ID == id {
				return true, len(resp.Results)
			}
		}
		return false, len(resp.Results)
	}

	ids, bodies := sample("transcript", 80)
	var inBase, inFull, lost int
	for i := range ids {
		q := slice(bodies[i])
		b, _ := hit(base, q, ids[i])
		f, _ := hit(full, q, ids[i])
		if b {
			inBase++
		}
		if f {
			inFull++
		}
		if b && !f {
			lost++
		}
	}
	t.Logf("conversation chunks found in top results: without evidence %d/%d, with evidence %d/%d, lost %d", inBase, len(ids), inFull, len(ids), lost)

	for _, kind := range []string{"diff", "command-log", "test-report"} {
		ids, bodies := sample(kind, 60)
		found := 0
		for i := range ids {
			if ok, _ := hit(full, slice(bodies[i]), ids[i]); ok {
				found++
			}
		}
		t.Logf("%s chunks found from their own words: %d/%d", kind, found, len(ids))
	}
}
