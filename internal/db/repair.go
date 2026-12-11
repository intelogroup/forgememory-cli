package db

import "github.com/forge/forge/internal/sanitize"

// BrokenRow is a transcript event whose payload an older version cut into invalid JSON.
type BrokenRow struct {
	ID, TraceID, TranscriptPath string
	Sequence                    int64
}

// BrokenTranscriptRows lists cut rows that came from a transcript line, grouped by trace.
func (d *DB) BrokenTranscriptRows() ([]BrokenRow, error) {
	rows, err := d.conn.Query(`SELECT id, COALESCE(trace_id,''), COALESCE(transcript_path,''), COALESCE(sequence,0)
		FROM events WHERE id LIKE 'transcript-%' AND substr(payload,-14) = ?
		AND substr(ltrim(payload),1,1) = '{' AND NOT json_valid(payload) ORDER BY trace_id`, truncatedMark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BrokenRow
	for rows.Next() {
		var r BrokenRow
		if err := rows.Scan(&r.ID, &r.TraceID, &r.TranscriptPath, &r.Sequence); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReplacePayload rewrites one event's payload from its source text, scrubbed and
// shortened as on insert. Every other column, including distilled, is kept.
func (d *DB) ReplacePayload(id, source string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rowid int64
	var old string
	if err := tx.QueryRow(`SELECT rowid, payload FROM events WHERE id = ?`, id).Scan(&rowid, &old); err != nil {
		return err
	}
	clean := shrinkPayload(sanitize.ScrubSecrets(source), 64*1024)
	if err := applyChange(tx, textColumn{table: "events", column: "payload"}, purgeChange{rowid: rowid, old: old, new: clean}); err != nil {
		return err
	}
	return tx.Commit()
}

// TranscriptSessions returns each session's latest turn-end event that names a transcript.
func (d *DB) TranscriptSessions() ([]Event, error) {
	rows, err := d.conn.Query(`SELECT ` + eventSelect + ` FROM events WHERE rowid IN (
		SELECT max(rowid) FROM events WHERE event_type IN ('Stop','SessionEnd') AND transcript_path LIKE '%.jsonl' GROUP BY session_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
