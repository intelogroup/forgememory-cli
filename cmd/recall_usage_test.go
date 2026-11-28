package main

import (
	"testing"

	"github.com/forge/forge/internal/db"
)

// Expiry of unused lessons relies on use_count, so CLI recall must count like MCP recall does.
func TestCLIRecallCountsLessonUse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FORGE_TEST_KEYRING_ID", "recall-usage-test")
	t.Setenv("FORGE_EMBED_URL", "http://127.0.0.1:1")
	database, err := db.Open("")
	if err != nil {
		t.Fatal(err)
	}
	p := &db.Principle{Title: "Barge-in guard", Narrative: "full text", ProjectID: "alpha", Type: "pattern", ImpactScore: 0.5}
	if ok, err := database.InsertPrinciple(p); err != nil || !ok {
		t.Fatalf("insert: ok=%v err=%v", ok, err)
	}
	database.Close()

	out := captureStdout(func() { runRecall([]string{"barge", "guard", "--project", "alpha"}) })

	database, err = db.Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	got, err := database.RecentPrinciplesVisibleTo("alpha", "", 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("read back: %d err=%v", len(got), err)
	}
	if got[0].UseCount != 1 || got[0].LastUsedTS == "" {
		t.Fatalf("use_count=%d last_used=%q, output:\n%s", got[0].UseCount, got[0].LastUsedTS, out)
	}
}
