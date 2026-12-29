package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/recall"
	"github.com/forge/forge/internal/sanitize"
)

func convo(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		fmt.Fprintf(&b, `{"type":%q,"message":{"content":%q}}`+"\n", role,
			fmt.Sprintf("message %d %s", i, strings.Repeat("some words here ", 20)))
	}
	return b.String()
}

type pruneEnv struct {
	t     *testing.T
	d     *db.DB
	store Store
}

func newPruneEnv(t *testing.T) *pruneEnv {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &pruneEnv{t: t, d: d, store: Store{DB: d, Root: filepath.Join(dir, "artifacts")}}
}

// put stores one copy of a session, backdated by age.
func (e *pruneEnv) put(trace, content string, age time.Duration) db.EvaluationArtifact {
	e.t.Helper()
	meta := fmt.Sprintf(`{"project_id":"p","session_id":%q}`, trace)
	a, err := e.store.Put(trace, "", "transcript", "application/jsonl", []byte(content), meta)
	if err != nil {
		e.t.Fatal(err)
	}
	when := time.Now().Add(-age).UTC().Format(time.RFC3339)
	if _, err := e.d.Conn().Exec(`UPDATE evaluation_artifacts SET created_at = ? WHERE id = ?`, when, a.ID); err != nil {
		e.t.Fatal(err)
	}
	return a
}

// indexAndEmbed chunks every copy and gives every chunk a vector for model "m".
func (e *pruneEnv) indexAndEmbed() {
	e.t.Helper()
	if _, err := recall.IndexTranscripts(e.d, e.store, 100); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.d.Conn().Exec(`INSERT OR REPLACE INTO embeddings(source_kind, source_id, model, vec, partial, embedded_at)
		SELECT 'transcript', chunk_id, 'm', x'00', 0, '' FROM transcript_chunks`); err != nil {
		e.t.Fatal(err)
	}
}

func (e *pruneEnv) rows() int {
	e.t.Helper()
	var n int
	if err := e.d.Conn().QueryRow(`SELECT COUNT(*) FROM evaluation_artifacts`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *pruneEnv) exists(a db.EvaluationArtifact) bool {
	_, err := os.Stat(filepath.Join(e.store.Root, a.Path))
	return err == nil
}

var old = 30 * 24 * time.Hour

func opts(apply bool) PruneOptions {
	return PruneOptions{Apply: apply, MinAge: 14 * 24 * time.Hour, Model: "m"}
}

func TestPruneDropsPrefixCopiesAndCompressesTheRest(t *testing.T) {
	e := newPruneEnv(t)
	c1 := e.put("s1", convo(0, 20), old+2*time.Hour)
	c2 := e.put("s1", convo(0, 40), old+time.Hour)
	c3 := e.put("s1", convo(0, 60), old)
	e.indexAndEmbed()

	rep, err := e.store.Prune(opts(false))
	if err != nil || rep.Dropped != 2 || rep.Compressed != 1 {
		t.Fatalf("dry run = %+v, %v; want 2 dropped, 1 compressed", rep, err)
	}
	if e.rows() != 3 || !e.exists(c1) || !e.exists(c2) {
		t.Fatal("dry run changed something")
	}
	if on, _ := isCompressed(filepath.Join(e.store.Root, c3.Path)); on {
		t.Fatal("dry run compressed a file")
	}

	rep, err = e.store.Prune(opts(true))
	if err != nil || rep.Dropped != 2 || rep.Compressed != 1 {
		t.Fatalf("apply = %+v, %v", rep, err)
	}
	if e.rows() != 1 || e.exists(c1) || e.exists(c2) || !e.exists(c3) {
		t.Fatalf("after apply rows=%d c1=%v c2=%v c3=%v", e.rows(), e.exists(c1), e.exists(c2), e.exists(c3))
	}
	if on, _ := isCompressed(filepath.Join(e.store.Root, c3.Path)); !on {
		t.Fatal("kept copy is not compressed")
	}
	rc, err := e.store.Open(c3)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	sum := sha256.Sum256(got)
	if hex.EncodeToString(sum[:]) != c3.SHA256 || string(got) != convo(0, 60) {
		t.Fatal("compressed copy does not read back identical")
	}
	// The chunks stay searchable and a second run finds nothing to do.
	rep, _ = e.store.Prune(opts(true))
	if rep.Dropped != 0 || rep.Compressed != 0 {
		t.Fatalf("second run = %+v", rep)
	}
}

func TestPruneKeepsCopyThatIsNotAPrefix(t *testing.T) {
	e := newPruneEnv(t)
	e.put("s1", convo(0, 20), old+time.Hour)
	e.put("s1", convo(100, 140), old) // different story: not a continuation
	e.indexAndEmbed()
	rep, err := e.store.Prune(opts(true))
	if err != nil || rep.Dropped != 0 || rep.Held["not a prefix of the newest copy"] != 1 || e.rows() != 2 {
		t.Fatalf("report = %+v, %v, rows=%d", rep, err, e.rows())
	}
}

func TestPruneKeepsEverythingUntilNewestIsEmbedded(t *testing.T) {
	e := newPruneEnv(t)
	e.put("s1", convo(0, 20), old+time.Hour)
	e.put("s1", convo(0, 40), old)
	if _, err := recall.IndexTranscripts(e.d, e.store, 100); err != nil { // chunked, no vectors
		t.Fatal(err)
	}
	rep, _ := e.store.Prune(opts(true))
	if rep.Dropped != 0 || rep.Held["newest copy not fully embedded"] != 1 || e.rows() != 2 {
		t.Fatalf("report = %+v rows=%d", rep, e.rows())
	}
}

func TestPruneKeepsEverythingUntilIndexed(t *testing.T) {
	e := newPruneEnv(t)
	e.put("s1", convo(0, 20), old+time.Hour)
	e.put("s1", convo(0, 40), old)
	rep, _ := e.store.Prune(opts(true))
	if rep.Dropped != 0 || rep.Held["newest copy not indexed yet"] != 1 || e.rows() != 2 {
		t.Fatalf("report = %+v rows=%d", rep, e.rows())
	}
}

func TestPruneLeavesRecentCopiesAndRespectsLimit(t *testing.T) {
	e := newPruneEnv(t)
	e.put("s1", convo(0, 20), 2*time.Hour) // too recent
	e.put("s1", convo(0, 40), time.Hour)
	e.put("s2", convo(0, 20), old+2*time.Hour)
	e.put("s2", convo(0, 30), old+time.Hour)
	e.put("s2", convo(0, 40), old)
	e.indexAndEmbed()
	o := opts(true)
	o.Limit = 1
	rep, err := e.store.Prune(o)
	if err != nil || rep.Dropped != 1 || rep.Held["too recent"] != 1 || rep.Held["run limit reached"] != 1 {
		t.Fatalf("report = %+v, %v", rep, err)
	}
}

func TestOpenReadsPlainAndCompressedFiles(t *testing.T) {
	e := newPruneEnv(t)
	a := e.put("s1", convo(0, 40), old)
	path := filepath.Join(e.store.Root, a.Path)
	if _, err := compressInPlace(path, a.SHA256); err != nil {
		t.Fatal(err)
	}
	rc, err := e.store.Open(a)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != convo(0, 40) {
		t.Fatal("compressed read differs")
	}
}

func TestCompressRefusesWrongHash(t *testing.T) {
	e := newPruneEnv(t)
	a := e.put("s1", convo(0, 40), old)
	path := filepath.Join(e.store.Root, a.Path)
	before, _ := os.ReadFile(path)
	if _, err := compressInPlace(path, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong hash accepted")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("original changed after a failed compress")
	}
}

func TestPutTranscriptSkipsCopiesAlreadyHeld(t *testing.T) {
	e := newPruneEnv(t)
	put := func(c string) bool {
		_, stored, err := e.store.PutTranscript("s1", "", "application/jsonl", []byte(c), "")
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	if !put(convo(0, 20)) {
		t.Fatal("first copy not stored")
	}
	if put(convo(0, 20)) || put(convo(0, 10)) {
		t.Fatal("same or shorter prefix stored again")
	}
	if !put(convo(0, 30)) {
		t.Fatal("longer copy not stored")
	}
	if put(convo(0, 20)) {
		t.Fatal("prefix of newest stored again")
	}
	if !put(convo(100, 120)) {
		t.Fatal("different story not stored")
	}
	// [0,20) was contained in [0,30) and dropped; the other story stays.
	if e.rows() != 2 {
		t.Fatalf("rows = %d, want 2", e.rows())
	}
}

func TestPutTranscriptKeepsOneRollingCopy(t *testing.T) {
	e := newPruneEnv(t)
	put := func(c string) db.EvaluationArtifact {
		a, _, err := e.store.PutTranscript("s1", "", "application/jsonl", []byte(c), "")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := put(convo(0, 20))
	// Many other artifacts between two captures must not hide the last copy.
	for i := 0; i < 120; i++ {
		if _, err := e.store.Put("s1", "", "command-log", "text/plain", []byte(fmt.Sprint("cmd ", i)), ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.d.Conn().Exec(`UPDATE evaluation_artifacts SET created_at = '2000-01-01T00:00:00Z' WHERE id = ?`, first.ID); err != nil {
		t.Fatal(err)
	}
	last := put(convo(0, 40))
	if _, err := os.Stat(filepath.Join(e.store.Root, first.Path)); !os.IsNotExist(err) {
		t.Fatalf("superseded file still there: %v", err)
	}
	rows, err := e.d.ArtifactsByKind("transcript")
	if err != nil || len(rows) != 1 || rows[0].ID != last.ID {
		t.Fatalf("rows = %v, err = %v", rows, err)
	}
	if got, err := e.store.readAll(last); err != nil || string(got) != convo(0, 40) {
		t.Fatalf("kept copy reads back different: %v", err)
	}
}

// A file another row still points at must survive the drop.
func TestPutTranscriptKeepsSharedFile(t *testing.T) {
	e := newPruneEnv(t)
	other := e.put("s2", convo(0, 20), 0)
	for _, c := range []string{convo(0, 20), convo(0, 40)} {
		if _, _, err := e.store.PutTranscript("s1", "", "application/jsonl", []byte(c), ""); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := e.store.readAll(other); err != nil || string(got) != convo(0, 20) {
		t.Fatalf("shared file lost: %v", err)
	}
}

func TestPutTranscriptRedactsOnlyNewLines(t *testing.T) {
	e := newPruneEnv(t)
	secret := "sk-ant-" + strings.Repeat("a", 30)
	first := []byte("{\"n\":1,\"k\":\"" + secret + "\"}\n")
	longer := append(append([]byte{}, first...), []byte("{\"n\":2,\"k\":\""+secret+"\"}\n")...)

	if _, stored, err := e.store.PutTranscript("t", "", "application/jsonl", first, `{"cwd":"/x"}`); err != nil || !stored {
		t.Fatalf("first: stored=%v err=%v", stored, err)
	}
	art, stored, err := e.store.PutTranscript("t", "", "application/jsonl", longer, `{"cwd":"/x"}`)
	if err != nil || !stored {
		t.Fatalf("longer: stored=%v err=%v", stored, err)
	}
	got, err := e.store.readAll(art)
	if err != nil {
		t.Fatal(err)
	}
	if want := sanitize.ScrubSecrets(string(longer)); string(got) != want || art.SHA256 != sha([]byte(want)) {
		t.Fatalf("incremental copy differs from a full redaction:\n%s", got)
	}
	if !strings.Contains(art.Metadata, `"cwd":"/x"`) {
		t.Fatalf("metadata lost: %s", art.Metadata)
	}
	again, stored, err := e.store.PutTranscript("t", "", "application/jsonl", longer, "")
	if err != nil || stored || again.ID != art.ID {
		t.Fatalf("unchanged source stored again: stored=%v err=%v", stored, err)
	}
}

func TestPutTranscriptCompressesSupersededNonPrefixCopies(t *testing.T) {
	e := newPruneEnv(t)
	put := func(c string) db.EvaluationArtifact {
		a, _, err := e.store.PutTranscript("s1", "", "application/jsonl", []byte(c), "")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := put(convo(0, 20))
	last := put(convo(100, 120))
	if on, _ := isCompressed(filepath.Join(e.store.Root, first.Path)); !on {
		t.Fatal("superseded copy not compressed")
	}
	if on, _ := isCompressed(filepath.Join(e.store.Root, last.Path)); on {
		t.Fatal("newest copy compressed")
	}
	if got, err := e.store.readAll(first); err != nil || string(got) != convo(0, 20) {
		t.Fatalf("superseded copy reads back different: %v", err)
	}
}
