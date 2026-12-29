package db

import (
	"database/sql"
	"time"
)

// EvaluationArtifact describes a large evidence object stored outside SQLite.
// SQLite remains the source of truth for ownership, integrity, and lookup.
type EvaluationArtifact struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	TraceID   string `json:"trace_id"`
	TaskID    string `json:"task_id,omitempty"`
	Kind      string `json:"kind"`
	MediaType string `json:"media_type"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	ByteSize  int64  `json:"byte_size"`
	Metadata  string `json:"metadata"`
}

// InsertEvaluationArtifact stores artifact metadata. The artifact ID is
// content-addressed by the filesystem store, so retries are idempotent.
func (d *DB) InsertEvaluationArtifact(artifact *EvaluationArtifact) error {
	if artifact.CreatedAt == "" {
		artifact.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if artifact.MediaType == "" {
		artifact.MediaType = "application/octet-stream"
	}
	if artifact.Metadata == "" {
		artifact.Metadata = "{}"
	}
	_, err := d.conn.Exec(`
		INSERT INTO evaluation_artifacts
			(id, created_at, trace_id, task_id, kind, media_type, path, sha256, byte_size, metadata)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			trace_id=excluded.trace_id, task_id=excluded.task_id,
			kind=excluded.kind, media_type=excluded.media_type,
			path=excluded.path, sha256=excluded.sha256,
			byte_size=excluded.byte_size, metadata=excluded.metadata`,
		artifact.ID, artifact.CreatedAt, artifact.TraceID, artifact.TaskID,
		artifact.Kind, artifact.MediaType, artifact.Path, artifact.SHA256,
		artifact.ByteSize, artifact.Metadata,
	)
	return err
}

// EvaluationArtifactByID returns one artifact metadata row, or nil if absent.
func (d *DB) EvaluationArtifactByID(id string) (*EvaluationArtifact, error) {
	var artifact EvaluationArtifact
	err := d.conn.QueryRow(`
		SELECT id, created_at, trace_id, task_id, kind, media_type, path, sha256, byte_size, metadata
		FROM evaluation_artifacts WHERE id=?`, id).Scan(
		&artifact.ID, &artifact.CreatedAt, &artifact.TraceID, &artifact.TaskID,
		&artifact.Kind, &artifact.MediaType, &artifact.Path, &artifact.SHA256,
		&artifact.ByteSize, &artifact.Metadata,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

// EvaluationArtifacts lists artifacts owned by a trace or task.
func (d *DB) EvaluationArtifacts(traceID, taskID string, limit int) ([]EvaluationArtifact, error) {
	query := `SELECT id, created_at, trace_id, task_id, kind, media_type, path, sha256, byte_size, metadata
		FROM evaluation_artifacts WHERE 1=1`
	args := []any{}
	if traceID != "" {
		query += " AND trace_id=?"
		args = append(args, traceID)
	}
	if taskID != "" {
		query += " AND task_id=?"
		args = append(args, taskID)
	}
	query += " ORDER BY created_at DESC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := d.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var artifacts []EvaluationArtifact
	for rows.Next() {
		var artifact EvaluationArtifact
		if err := rows.Scan(&artifact.ID, &artifact.CreatedAt, &artifact.TraceID, &artifact.TaskID,
			&artifact.Kind, &artifact.MediaType, &artifact.Path, &artifact.SHA256,
			&artifact.ByteSize, &artifact.Metadata); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, rows.Err()
}

// ArtifactsByKind lists every artifact of a kind, newest first within a trace.
func (d *DB) ArtifactsByKind(kind string) ([]EvaluationArtifact, error) {
	rows, err := d.conn.Query(`SELECT id, created_at, trace_id, task_id, kind, media_type, path, sha256, byte_size, metadata
		FROM evaluation_artifacts WHERE kind = ? ORDER BY trace_id, created_at DESC, byte_size DESC, id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EvaluationArtifact
	for rows.Next() {
		var a EvaluationArtifact
		if err := rows.Scan(&a.ID, &a.CreatedAt, &a.TraceID, &a.TaskID, &a.Kind, &a.MediaType,
			&a.Path, &a.SHA256, &a.ByteSize, &a.Metadata); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ArtifactPath is a stored evidence file's content hash and how many rows use it.
type ArtifactPath struct {
	SHA256 string
	Rows   int
}

// ArtifactPathRefs lists each stored evidence path with its hash and row count.
func (d *DB) ArtifactPathRefs() (map[string]ArtifactPath, error) {
	rows, err := d.conn.Query(`SELECT path, MIN(sha256), COUNT(*) FROM evaluation_artifacts GROUP BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ArtifactPath{}
	for rows.Next() {
		var p string
		var a ArtifactPath
		if err := rows.Scan(&p, &a.SHA256, &a.Rows); err != nil {
			return nil, err
		}
		out[p] = a
	}
	return out, rows.Err()
}

// DeleteArtifactRows removes artifact index rows and their transcript-indexed
// marks in one transaction. It never touches files.
func (d *DB) DeleteArtifactRows(ids []string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM evaluation_artifacts WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM transcript_indexed WHERE artifact_id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecentTranscripts returns a session's newest transcript copies, newest first.
func (d *DB) RecentTranscripts(traceID string, limit int) ([]EvaluationArtifact, error) {
	rows, err := d.conn.Query(`SELECT id, created_at, trace_id, task_id, kind, media_type, path, sha256, byte_size, metadata
		FROM evaluation_artifacts WHERE trace_id=? AND kind='transcript'
		ORDER BY created_at DESC, rowid DESC LIMIT ?`, traceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EvaluationArtifact
	for rows.Next() {
		var a EvaluationArtifact
		if err := rows.Scan(&a.ID, &a.CreatedAt, &a.TraceID, &a.TaskID, &a.Kind, &a.MediaType, &a.Path, &a.SHA256, &a.ByteSize, &a.Metadata); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ArtifactPathCount returns how many rows still point at a stored file.
func (d *DB) ArtifactPathCount(path string) (int, error) {
	var n int
	err := d.conn.QueryRow(`SELECT COUNT(*) FROM evaluation_artifacts WHERE path=?`, path).Scan(&n)
	return n, err
}
