package db

import (
	"path/filepath"
	"testing"
)

func TestForgetReachesTranscriptChunks(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := d.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO transcript_chunks(chunk_id, project_id, session_id, ts, body, artifact_kind) VALUES ('c1','p','s','','the zanzibar token plan','command-log')`)
	exec(`INSERT INTO embeddings(source_kind, source_id, model, vec, partial, embedded_at) VALUES ('transcript','c1','m',x'00000000',0,'')`)
	pattern, err := ForgetPattern("zanzibar")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Forget(pattern, true); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"chunk body":  `SELECT COUNT(*) FROM transcript_chunks WHERE body LIKE '%zanzibar%'`,
		"keyword hit": `SELECT COUNT(*) FROM recall_fts WHERE recall_fts MATCH 'zanzibar'`,
		"old vector":  `SELECT COUNT(*) FROM embeddings WHERE source_id = 'c1'`,
	} {
		var n int
		if err := d.conn.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s survived forget: %d", name, n)
		}
	}
}
