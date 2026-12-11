package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/forge/forge/internal/artifacts"
	"github.com/forge/forge/internal/db"
)

// runRepairRecords restores transcript rows an older version cut into invalid
// JSON, from the transcript file or a kept copy. Dry run unless --apply.
func runRepairRecords(args []string) {
	fs := flag.NewFlagSet("repair-records", flag.ExitOnError)
	apply := fs.Bool("apply", false, "rewrite the rows; without it nothing changes")
	subagents := fs.Bool("subagents", false, "instead, store subagent transcripts of sessions already recorded")
	dbPath := fs.String("db", "", "database path (default: the live one); artifacts are read from <dir>/artifacts")
	fs.Parse(args)

	open := db.OpenReadOnly
	if *apply {
		open = db.Open
	}
	database, err := open(*dbPath)
	if err != nil {
		purgeFail(err)
	}
	defer database.Close()
	if *subagents {
		n, err := backfillSubagents(database, *apply)
		if err != nil {
			purgeFail(err)
		}
		verb := "missing (dry run, nothing changed)"
		if *apply {
			verb = "stored"
		}
		fmt.Printf("subagent transcript lines %s: %d\n", verb, n)
		return
	}
	found, broken, err := repairRecords(database, *apply)
	if err != nil {
		purgeFail(err)
	}
	verb := "can be repaired (dry run, nothing changed)"
	if *apply {
		verb = "repaired"
	}
	fmt.Printf("cut transcript rows: %d, %s: %d, no source left: %d\n", broken, verb, found, broken-found)
}

// repairRecords matches each cut row to its source line by the row ID, which is a
// hash of that whole line, so a wrong line can never be written.
func repairRecords(database *db.DB, apply bool) (found, broken int, err error) {
	rows, err := database.BrokenTranscriptRows()
	if err != nil {
		return 0, 0, err
	}
	pending := map[string]map[string]db.BrokenRow{} // trace -> row ID -> row
	for _, r := range rows {
		if pending[r.TraceID] == nil {
			pending[r.TraceID] = map[string]db.BrokenRow{}
		}
		pending[r.TraceID][r.ID] = r
	}
	store := artifacts.Store{DB: database, Root: filepath.Join(filepath.Dir(database.Path), "artifacts")}
	for trace, want := range pending {
		scan := func(open func() (io.ReadCloser, error)) error {
			rc, err := open()
			if err != nil {
				return nil // source gone or unreadable: try the next one
			}
			defer rc.Close()
			bySequence := map[int64][]string{}
			for id, r := range want {
				bySequence[r.Sequence] = append(bySequence[r.Sequence], id)
			}
			scanner := bufio.NewScanner(rc)
			scanner.Buffer(make([]byte, 64*1024), transcriptMaxLineBytes)
			for number := int64(1); len(bySequence) > 0 && scanner.Scan(); number++ {
				line := strings.TrimSpace(scanner.Text())
				for _, id := range bySequence[number] {
					if transcriptSpanID(trace, number, line) != id {
						continue
					}
					if apply {
						if err := database.ReplacePayload(id, line); err != nil {
							return err
						}
					}
					delete(want, id)
					found++
				}
				delete(bySequence, number)
			}
			return nil
		}
		paths := map[string]bool{}
		for _, r := range want {
			paths[r.TranscriptPath] = true
		}
		for path := range paths {
			if err := scan(func() (io.ReadCloser, error) { return os.Open(path) }); err != nil {
				return found, len(rows), err
			}
		}
		if len(want) == 0 {
			continue
		}
		copies, err := database.EvaluationArtifacts(trace, "", 10000)
		if err != nil {
			return found, len(rows), err
		}
		for _, a := range copies {
			if a.Kind != "transcript" || len(want) == 0 {
				continue
			}
			if err := scan(func() (io.ReadCloser, error) { return store.Open(a) }); err != nil {
				return found, len(rows), err
			}
		}
	}
	return found, len(rows), nil
}

// backfillSubagents stores subagent lines of recorded sessions. It never reads
// the main transcript, so nothing new is queued for distillation.
func backfillSubagents(database *db.DB, apply bool) (int, error) {
	sessions, err := database.TranscriptSessions()
	if err != nil {
		return 0, err
	}
	total := 0
	for _, parent := range sessions {
		if parent.TraceID == "" {
			parent.TraceID = parent.SessionID
		}
		if parent.SpanID == "" {
			parent.SpanID = parent.ID
		}
		if apply {
			n, err := ingestSubagents(database, parent)
			total += n
			if err != nil {
				return total, err
			}
			continue
		}
		files, err := subagentFiles(parent.TranscriptPath)
		if err != nil {
			return total, err
		}
		for _, path := range files {
			n, err := countMissingLines(database, parent.TraceID, path)
			total += n
			if err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

// countMissingLines counts the turns of one subagent file that are not stored.
func countMissingLines(database *db.DB, trace, path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), transcriptMaxLineBytes)
	count := 0
	for number := int64(1); scanner.Scan(); number++ {
		line := strings.TrimSpace(scanner.Text())
		var raw map[string]any
		if json.Unmarshal([]byte(line), &raw) != nil || transcriptEventType(raw) == "" {
			continue
		}
		stored, err := database.HasEvent(transcriptSpanID(trace+":"+filepath.Base(path), number, line))
		if err != nil {
			return count, err
		}
		if !stored {
			count++
		}
	}
	return count, scanner.Err()
}
