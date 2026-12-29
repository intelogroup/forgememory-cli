// Package artifacts stores large evaluation evidence outside SQLite while
// keeping ownership and integrity metadata in the database.
package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/sanitize"
	"github.com/google/uuid"
)

var allowedKinds = map[string]bool{
	"transcript":  true,
	"diff":        true,
	"test-report": true,
	"command-log": true,
	"other":       true,
}

// Store writes content-addressed evidence beneath Root and records its index
// row in DB. Root should be private to the Forge user.
type Store struct {
	DB   *db.DB
	Root string
}

// Put stores one evidence object. Textual content is scrubbed before hashing
// so the persisted bytes and their integrity hash describe the redacted copy.
func (s Store) Put(traceID, taskID, kind, mediaType string, content []byte, metadata string) (db.EvaluationArtifact, error) {
	if s.DB == nil {
		return db.EvaluationArtifact{}, fmt.Errorf("artifact store database is required")
	}
	if strings.TrimSpace(traceID) == "" {
		return db.EvaluationArtifact{}, fmt.Errorf("trace ID is required")
	}
	if !allowedKinds[kind] {
		return db.EvaluationArtifact{}, fmt.Errorf("unsupported artifact kind %q", kind)
	}
	if isTextMedia(mediaType) {
		content = []byte(sanitize.ScrubSecrets(string(content)))
	}
	return s.putClean(traceID, taskID, kind, mediaType, content, metadata)
}

// putClean stores content that is already redacted.
func (s Store) putClean(traceID, taskID, kind, mediaType string, content []byte, metadata string) (db.EvaluationArtifact, error) {
	if metadata == "" {
		metadata = "{}"
	}
	if s.Root == "" {
		return db.EvaluationArtifact{}, fmt.Errorf("artifact store root is required")
	}

	relativePath, hash, err := s.writeContent(content)
	if err != nil {
		return db.EvaluationArtifact{}, err
	}

	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(strings.Join([]string{traceID, taskID, kind, hash}, "\x00"))).String()
	artifact := db.EvaluationArtifact{
		ID: id, CreatedAt: time.Now().UTC().Format(time.RFC3339),
		TraceID: traceID, TaskID: taskID, Kind: kind, MediaType: mediaType,
		Path: relativePath, SHA256: hash, ByteSize: int64(len(content)), Metadata: metadata,
	}
	if err := s.DB.InsertEvaluationArtifact(&artifact); err != nil {
		return db.EvaluationArtifact{}, fmt.Errorf("insert artifact metadata: %w", err)
	}
	return artifact, nil
}

func isTextMedia(mediaType string) bool {
	return strings.HasPrefix(strings.ToLower(mediaType), "text/") || mediaType == "application/json" || mediaType == "application/jsonl" || mediaType == "application/xml"
}

func (s Store) writeContent(content []byte) (relativePath, hash string, err error) {
	hashBytes := sha256.Sum256(content)
	hash = hex.EncodeToString(hashBytes[:])
	relativePath = filepath.Join("sha256", hash[:2], hash)
	absolutePath := filepath.Join(s.Root, relativePath)
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0o700); err != nil {
		return "", "", fmt.Errorf("create artifact directory: %w", err)
	}
	if _, err := os.Stat(absolutePath); os.IsNotExist(err) {
		if err := writeAtomic(absolutePath, content); err != nil {
			return "", "", err
		}
	} else if err != nil {
		return "", "", fmt.Errorf("check artifact: %w", err)
	}
	return relativePath, hash, nil
}

// Rewrite applies rewrite to every text artifact and returns how many files it
// changed, or would change without apply. A changed file moves to its new content
// address and the old one is removed. Rows keep their IDs.
// shortcut: a crash between repointing and removal leaves the old file unreferenced, and a rerun will not see it; check for unindexed files if that happens.
func (s Store) Rewrite(rewrite func(string) string, apply bool) (int, error) {
	files, err := s.DB.ArtifactFiles()
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, file := range files {
		if !isTextMedia(file.MediaType) {
			continue
		}
		reader, err := s.Open(db.EvaluationArtifact{Path: file.Path})
		if os.IsNotExist(err) {
			continue // an indexed file that is gone holds nothing to rewrite
		}
		if err != nil {
			return changed, err
		}
		raw, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			return changed, err
		}
		clean := rewrite(string(raw))
		if clean == string(raw) {
			continue
		}
		changed++
		if !apply {
			continue
		}
		newPath, hash, err := s.writeContent([]byte(clean))
		if err != nil {
			return changed, err
		}
		if err := s.DB.RepointArtifacts(file.Path, newPath, hash, int64(len(clean))); err != nil {
			return changed, err
		}
		if err := os.Remove(filepath.Join(s.Root, file.Path)); err != nil {
			return changed, fmt.Errorf("remove old artifact: %w", err)
		}
	}
	return changed, nil
}

func writeAtomic(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".artifact-*")
	if err != nil {
		return fmt.Errorf("create artifact temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("secure artifact temp file: %w", err)
	}
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return fmt.Errorf("write artifact: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close artifact: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return nil
		}
		return fmt.Errorf("commit artifact: %w", err)
	}
	return nil
}

// Open returns an artifact's content, decompressed if it was compressed, after validating that its indexed path
// remains inside the configured store root.
func (s Store) Open(artifact db.EvaluationArtifact) (io.ReadCloser, error) {
	if s.Root == "" {
		return nil, fmt.Errorf("artifact store root is required")
	}
	root, err := filepath.Abs(s.Root)
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(root, artifact.Path))
	if err != nil {
		return nil, err
	}
	if path != root && !strings.HasPrefix(path, root+string(os.PathSeparator)) {
		return nil, fmt.Errorf("artifact path escapes store root")
	}
	return openFile(path)
}

// PutTranscript stores a session transcript unless an existing copy of the same
// session already holds it: the redacted content is equal to, or an exact prefix of,
// one of the two newest stored copies. It returns stored=false in that case.
//
// content must end at a line break. Redacting is slow (about 4 MB/s), so when
// content extends what the newest copy was made from, only the new lines are
// redacted and appended to that copy.
func (s Store) PutTranscript(traceID, taskID, mediaType string, content []byte, metadata string) (art db.EvaluationArtifact, stored bool, err error) {
	var recent []db.EvaluationArtifact
	if s.DB != nil && strings.TrimSpace(traceID) != "" {
		// Ask for transcripts only: a long session has hundreds of other
		// artifacts between two captures.
		if rows, qerr := s.DB.RecentTranscripts(traceID, 2); qerr == nil {
			recent = rows
		}
	}

	var clean []byte
	for _, r := range recent {
		var src transcriptSource
		if json.Unmarshal([]byte(r.Metadata), &src) != nil || src.Size <= 0 || src.Size > len(content) || src.SHA != sha(content[:src.Size]) {
			continue
		}
		if src.Size == len(content) {
			return r, false, nil
		}
		if old, rerr := s.readAll(r); rerr == nil {
			clean = append(old, sanitize.ScrubSecrets(string(content[src.Size:]))...)
		}
		break
	}
	if clean == nil {
		clean = []byte(sanitize.ScrubSecrets(string(content)))
	}
	for _, r := range recent {
		if r.ByteSize >= int64(len(clean)) && s.hasPrefix(r, clean) {
			return r, false, nil
		}
	}

	fields := map[string]any{}
	if metadata != "" {
		if err := json.Unmarshal([]byte(metadata), &fields); err != nil {
			return art, false, fmt.Errorf("transcript metadata: %w", err)
		}
	}
	fields["source_size"], fields["source_sha256"] = len(content), sha(content)
	meta, err := json.Marshal(fields)
	if err != nil {
		return art, false, err
	}
	art, err = s.putClean(traceID, taskID, "transcript", mediaType, clean, string(meta))
	if err != nil {
		return art, false, err
	}
	if len(recent) > 0 {
		s.dropSuperseded(recent[0], art)
	}
	s.compressSuperseded(traceID, art)
	return art, true, nil
}

// dropSuperseded removes the previous copy of a session when the new one starts
// with all of it, so a session keeps one rolling copy instead of one per turn.
// Only the previous copy: older backlog is left to prune-artifacts. A failure
// keeps the copy and is logged.
func (s Store) dropSuperseded(prev, newest db.EvaluationArtifact) {
	if prev.ID == newest.ID {
		return
	}
	if ok, err := s.isPrefix(prev, newest); err != nil || !ok {
		return
	}
	if err := s.DB.DeleteArtifactRows([]string{prev.ID}); err != nil {
		log.Printf("artifacts: drop superseded copy: %v", err)
		return
	}
	if n, err := s.DB.ArtifactPathCount(prev.Path); err != nil || n > 0 {
		return
	}
	if err := os.Remove(filepath.Join(s.Root, prev.Path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("artifacts: remove superseded copy: %v", err)
	}
}

// transcriptSource records which raw bytes a stored transcript copy was made from.
type transcriptSource struct {
	Size int    `json:"source_size"`
	SHA  string `json:"source_sha256"`
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s Store) readAll(a db.EvaluationArtifact) ([]byte, error) {
	rc, err := s.Open(a)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// compressPerCapture bounds the work one capture does on older copies.
const compressPerCapture = 3

// compressSuperseded compresses older transcript copies of a session as soon as a
// newer one is stored: a long session leaves hundreds of nearly identical copies,
// and pruning waits 14 days. Nothing is deleted. A failure leaves the plain file,
// which the next capture or prune handles, so it is not an error for the capture.
func (s Store) compressSuperseded(traceID string, newest db.EvaluationArtifact) {
	rows, err := s.DB.EvaluationArtifacts(traceID, "", 100)
	if err != nil {
		return
	}
	done := 0
	for _, r := range rows {
		if done >= compressPerCapture {
			return
		}
		if r.Kind != "transcript" || r.SHA256 == newest.SHA256 {
			continue
		}
		path := filepath.Join(s.Root, r.Path)
		if on, err := isCompressed(path); err != nil || on {
			continue
		}
		if _, err := compressInPlace(path, r.SHA256); err != nil {
			log.Printf("artifacts: compress superseded copy: %v", err)
		}
		done++
	}
}

// hasPrefix reports whether the stored copy starts with want.
func (s Store) hasPrefix(a db.EvaluationArtifact, want []byte) bool {
	rc, err := s.Open(a)
	if err != nil {
		return false
	}
	defer rc.Close()
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(rc, buf); err != nil {
		return false
	}
	return string(buf) == string(want)
}
