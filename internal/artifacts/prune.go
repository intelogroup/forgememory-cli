package artifacts

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/transcript"
	"github.com/klauspost/compress/zstd"
)

// PruneOptions controls Prune. The zero value is a dry run.
type PruneOptions struct {
	Apply  bool
	MinAge time.Duration // only copies older than this may be dropped
	Model  string        // embedding model the chunks must have vectors for
	Limit  int           // most rows dropped in one run; 0 means no limit
	Now    time.Time
}

// PruneReport says what a run did, or with a dry run would do.
type PruneReport struct {
	Traces          int            // transcript sessions seen
	Dropped         int            // copies dropped (rows)
	FreedBytes      int64          // file bytes freed by dropping
	Held            map[string]int // reason a copy was kept, with counts
	Compressed      int            // files compressed
	CompressedFrom  int64          // their size before
	CompressedTo    int64          // their size after
	CompressSkipped int            // files already compressed, tiny, or gone
}

const minCompressBytes = 4 << 10

// Prune drops transcript copies that are redundant and compresses what is kept.
//
// A copy is dropped only when every gate holds:
//   - a newer copy of the same session exists;
//   - that newer copy has all its chunks stored and embedded for opt.Model;
//   - the copy's bytes are an exact prefix of the newer copy, so nothing in it
//     is missing from the newer one;
//   - the copy is older than opt.MinAge.
//
// A copy that fails a gate, or cannot be checked, is kept. Without Apply nothing
// on disk or in the database changes.
func (s Store) Prune(opt PruneOptions) (PruneReport, error) {
	rep := PruneReport{Held: map[string]int{}}
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	rows, err := s.DB.ArtifactsByKind("transcript")
	if err != nil {
		return rep, err
	}
	indexed, err := s.DB.TranscriptIndexedIDs()
	if err != nil {
		return rep, err
	}
	refs, err := s.DB.ArtifactPathRefs()
	if err != nil {
		return rep, err
	}

	var drop []db.EvaluationArtifact
	for _, group := range byTrace(rows) {
		rep.Traces++
		newest, older := group[0], group[1:]
		if len(older) == 0 {
			continue
		}
		reason := s.newestNotReady(newest, indexed, opt.Model)
		for _, c := range older {
			why := reason
			if why == "" && opt.Limit > 0 && len(drop) >= opt.Limit {
				why = "run limit reached"
			}
			if why == "" {
				why = s.copyNotDroppable(c, newest, opt)
			}
			if why != "" {
				rep.Held[why]++
				continue
			}
			drop = append(drop, c)
		}
	}

	// Count how many rows keep each file once the dropped rows are gone.
	left := map[string]int{}
	for p, r := range refs {
		left[p] = r.Rows
	}
	dropIDs := make([]string, 0, len(drop))
	for _, c := range drop {
		dropIDs = append(dropIDs, c.ID)
		left[c.Path]--
	}
	freed := map[string]bool{}
	for _, c := range drop {
		if left[c.Path] > 0 || freed[c.Path] {
			continue
		}
		freed[c.Path] = true
		if info, err := os.Stat(filepath.Join(s.Root, c.Path)); err == nil {
			rep.FreedBytes += info.Size()
		}
	}
	rep.Dropped = len(drop)

	if opt.Apply {
		if err := s.DB.DeleteArtifactRows(dropIDs); err != nil {
			return rep, fmt.Errorf("delete rows: %w", err)
		}
		for p := range freed {
			if err := os.Remove(filepath.Join(s.Root, p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return rep, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}

	return rep, s.compressKept(&rep, refs, left, opt.Apply)
}

// byTrace groups rows by trace, newest first. rows arrive sorted that way.
func byTrace(rows []db.EvaluationArtifact) [][]db.EvaluationArtifact {
	var out [][]db.EvaluationArtifact
	for _, r := range rows {
		if n := len(out); n > 0 && out[n-1][0].TraceID == r.TraceID {
			out[n-1] = append(out[n-1], r)
			continue
		}
		out = append(out, []db.EvaluationArtifact{r})
	}
	return out
}

// newestNotReady returns why the newest copy of a session cannot stand in for
// the older ones, or "" when it can.
func (s Store) newestNotReady(newest db.EvaluationArtifact, indexed map[string]bool, model string) string {
	if !indexed[newest.ID] {
		return "newest copy not indexed yet"
	}
	rc, err := s.Open(newest)
	if err != nil {
		return "newest copy unreadable"
	}
	chunks, err := transcript.Chunks(rc, transcript.DefaultChunkBytes)
	rc.Close()
	if err != nil {
		return "newest copy unreadable"
	}
	hashes := make([]string, len(chunks))
	for i, c := range chunks {
		hashes[i] = c.Hash
	}
	missing, err := s.DB.TranscriptChunksNotReady(hashes, model)
	if err != nil {
		return "embedding check failed"
	}
	if missing > 0 {
		return "newest copy not fully embedded"
	}
	return ""
}

func (s Store) copyNotDroppable(c, newest db.EvaluationArtifact, opt PruneOptions) string {
	made, err := time.Parse(time.RFC3339, c.CreatedAt)
	if err != nil || opt.Now.Sub(made) < opt.MinAge {
		return "too recent"
	}
	if c.Path == newest.Path {
		return "" // same file; dropping the row frees nothing and loses nothing
	}
	ok, err := s.isPrefix(c, newest)
	if err != nil {
		return "unreadable"
	}
	if !ok {
		return "not a prefix of the newest copy"
	}
	return ""
}

// isPrefix reports whether the content of short is the exact start of long.
func (s Store) isPrefix(short, long db.EvaluationArtifact) (bool, error) {
	a, err := s.Open(short)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := s.Open(long)
	if err != nil {
		return false, err
	}
	defer b.Close()
	bufA, bufB := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		n, errA := io.ReadFull(a, bufA)
		if n == 0 && (errA == io.EOF || errA == io.ErrUnexpectedEOF) {
			return true, nil
		}
		if errA != nil && errA != io.EOF && errA != io.ErrUnexpectedEOF {
			return false, errA
		}
		m, errB := io.ReadFull(b, bufB[:n])
		if m < n {
			if errB == io.EOF || errB == io.ErrUnexpectedEOF {
				return false, nil
			}
			return false, errB
		}
		if !bytes.Equal(bufA[:n], bufB[:n]) {
			return false, nil
		}
		if errA == io.ErrUnexpectedEOF || errA == io.EOF {
			return true, nil
		}
	}
}

// compressKept compresses every file that a row still uses. A dry run
// compresses into a counter to measure the saving, then discards the result.
func (s Store) compressKept(rep *PruneReport, refs map[string]db.ArtifactPath, left map[string]int, apply bool) error {
	paths := make([]string, 0, len(refs))
	for p := range refs {
		if left[p] > 0 {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		full := filepath.Join(s.Root, p)
		info, err := os.Stat(full)
		if err != nil || info.Size() < minCompressBytes {
			rep.CompressSkipped++
			continue
		}
		if done, err := isCompressed(full); err != nil || done {
			rep.CompressSkipped++
			continue
		}
		var after int64
		if apply {
			saved, err := compressInPlace(full, refs[p].SHA256)
			if err != nil {
				return fmt.Errorf("compress %s: %w", p, err)
			}
			if saved == 0 {
				rep.CompressSkipped++
				continue
			}
			after = info.Size() - saved
		} else {
			after, err = compressedSize(full)
			if err != nil {
				return fmt.Errorf("measure %s: %w", p, err)
			}
			if after >= info.Size() {
				rep.CompressSkipped++
				continue
			}
		}
		rep.Compressed++
		rep.CompressedFrom += info.Size()
		rep.CompressedTo += after
	}
	return nil
}

type countWriter struct{ n int64 }

func (c *countWriter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

// compressedSize returns how large the file would be after compressInPlace.
func compressedSize(path string) (int64, error) {
	src, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	var cw countWriter
	enc, err := zstd.NewWriter(&cw, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		return 0, err
	}
	if _, err := io.Copy(enc, src); err != nil {
		enc.Close()
		return 0, err
	}
	if err := enc.Close(); err != nil {
		return 0, err
	}
	return cw.n, nil
}

// Summary renders a report for the terminal.
func (r PruneReport) Summary(apply bool) string {
	var b strings.Builder
	verb := "would drop"
	cverb := "would compress"
	if apply {
		verb, cverb = "dropped", "compressed"
	} else {
		b.WriteString("Dry run: nothing changed. Run again with --apply.\n")
	}
	fmt.Fprintf(&b, "  sessions: %d\n", r.Traces)
	fmt.Fprintf(&b, "  %s %d redundant transcript copies, freeing %s\n", verb, r.Dropped, humanBytes(r.FreedBytes))
	fmt.Fprintf(&b, "  %s %d files: %s to %s\n", cverb, r.Compressed, humanBytes(r.CompressedFrom), humanBytes(r.CompressedTo))
	fmt.Fprintf(&b, "  total saved: %s\n", humanBytes(r.FreedBytes+r.CompressedFrom-r.CompressedTo))
	reasons := make([]string, 0, len(r.Held))
	for k := range r.Held {
		reasons = append(reasons, k)
	}
	sort.Strings(reasons)
	for _, k := range reasons {
		fmt.Fprintf(&b, "  kept, %s: %d\n", k, r.Held[k])
	}
	return b.String()
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
