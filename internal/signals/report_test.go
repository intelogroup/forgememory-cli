package signals

import (
	"fmt"
	"os"
	"sort"
	"testing"

	"github.com/forge/forge/internal/db"
)

// TestReportOnDB prints signal counts for a database copy. It is skipped unless
// FORGE_SIGNALS_DB points at a copy; never point it at the live database.
// FORGE_SIGNALS_SAMPLE=<kind> also prints up to 25 sample details of that kind.
func TestReportOnDB(t *testing.T) {
	path := os.Getenv("FORGE_SIGNALS_DB")
	if path == "" {
		t.Skip("FORGE_SIGNALS_DB not set")
	}
	d, err := db.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.Conn().Query(`SELECT DISTINCT session_id FROM events`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()

	counts := map[string]int{}
	partial := 0
	withSignal := 0
	sample := os.Getenv("FORGE_SIGNALS_SAMPLE")
	var samples []string
	for _, id := range ids {
		evs, err := d.SessionEventsUpTo(id, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		sigs := Extract(evs)
		if len(sigs) > 0 {
			withSignal++
		}
		for _, s := range sigs {
			counts[s.Kind]++
			if s.Partial {
				partial++
			}
			if sample != "" && s.Kind == sample && len(samples) < 25 && len(samples)*7 < len(ids) {
				samples = append(samples, s.Detail)
			}
		}
	}
	var kinds []string
	for k := range counts {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	fmt.Printf("sessions=%d with_signal=%d partial=%d\n", len(ids), withSignal, partial)
	for _, k := range kinds {
		fmt.Printf("%-16s %d\n", k, counts[k])
	}
	for _, s := range samples {
		fmt.Printf("  sample: %s\n", s)
	}
}
