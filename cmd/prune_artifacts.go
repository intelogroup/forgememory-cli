package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/forge/forge/internal/artifacts"
	"github.com/forge/forge/internal/db"
	"github.com/forge/forge/internal/embed"
)

// runPruneArtifacts drops transcript copies already contained in a newer copy
// and compresses the files that stay. Dry run unless --apply.
func runPruneArtifacts(args []string) {
	fs := flag.NewFlagSet("prune-artifacts", flag.ExitOnError)
	apply := fs.Bool("apply", false, "delete and compress for real; without it nothing changes")
	days := fs.Int("min-age-days", 14, "only drop copies older than this many days")
	limit := fs.Int("limit", 2000, "most copies dropped in one run, 0 for no limit")
	dbPath := fs.String("db", "", "database path (default: the live one); artifacts are read from <dir>/artifacts")
	fs.Parse(args)

	client, err := embed.FromEnv()
	if err != nil {
		purgeFail(err)
	}
	var database *db.DB
	if *apply {
		database, err = db.Open(*dbPath)
	} else {
		// A dry run must not migrate or write the database.
		database, err = db.OpenReadOnly(*dbPath)
	}
	if err != nil {
		purgeFail(err)
	}
	defer database.Close()
	store := artifacts.Store{DB: database, Root: filepath.Join(filepath.Dir(database.Path), "artifacts")}
	rep, err := store.Prune(artifacts.PruneOptions{
		Apply:  *apply,
		MinAge: time.Duration(*days) * 24 * time.Hour,
		Model:  client.Model(),
		Limit:  *limit,
	})
	fmt.Print(rep.Summary(*apply))
	if err != nil {
		fmt.Fprintf(os.Stderr, "stopped early: %v\n", err)
		os.Exit(1)
	}
}
