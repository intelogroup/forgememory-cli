package recall

import (
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/sanitize"
	"github.com/forge/forge/internal/transcript"
)

// Opener reads a stored evidence file. artifacts.Store satisfies it.
type Opener interface {
	Open(db.EvaluationArtifact) (io.ReadCloser, error)
}

// IndexTranscripts splits up to n unindexed transcript copies into scrubbed
// chunks and stores them. The embed backlog then picks the chunks up. A copy
// that cannot be opened or read is skipped and retried next time.
func IndexTranscripts(d *db.DB, store Opener, n int) (int, error) {
	pending, err := d.UnindexedTranscripts(n)
	if err != nil {
		return 0, fmt.Errorf("list transcripts: %w", err)
	}
	return indexPending(d, store, pending)
}

// IndexEvidence does the same for diffs, command logs and test reports, using a
// chunker for each kind.
func IndexEvidence(d *db.DB, store Opener, n int) (int, error) {
	pending, err := d.UnindexedEvidence(n)
	if err != nil {
		return 0, fmt.Errorf("list evidence: %w", err)
	}
	return indexPending(d, store, pending)
}

func chunkerFor(kind string) func(io.Reader, int) ([]transcript.Chunk, error) {
	switch kind {
	case "diff":
		return transcript.DiffChunks
	case "command-log", "test-report":
		return transcript.HookChunks
	}
	return transcript.Chunks
}

func indexPending(d *db.DB, store Opener, pending []db.TranscriptArtifact) (int, error) {
	done := 0
	var firstErr error
	for _, t := range pending {
		rc, err := store.Open(t.EvaluationArtifact)
		if errors.Is(err, fs.ErrNotExist) {
			// File already pruned: mark it so it is not retried forever.
			if err := d.SaveTranscriptChunks(t, nil); err != nil {
				return done, fmt.Errorf("save %s: %w", t.ID, err)
			}
			continue
		}
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("open %s: %w", t.ID, err)
			}
			continue
		}
		chunks, err := chunkerFor(t.Kind)(rc, transcript.DefaultChunkBytes)
		rc.Close()
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("read %s: %w", t.ID, err)
			}
			continue
		}
		out := make([]db.TranscriptChunk, len(chunks))
		for i, c := range chunks {
			out[i] = db.TranscriptChunk{Hash: c.Hash, Body: sanitize.ScrubSecrets(c.Text)}
		}
		if err := d.SaveTranscriptChunks(t, out); err != nil {
			return done, fmt.Errorf("save %s: %w", t.ID, err)
		}
		done++
	}
	return done, firstErr
}
