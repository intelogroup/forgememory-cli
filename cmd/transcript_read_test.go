package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadTranscriptKeepsEverythingPastTheEvidenceCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	whole := strings.Repeat(strings.Repeat("a", 1<<20-1)+"\n", maxEvidenceReadBytes>>20+1)
	if err := os.WriteFile(path, []byte(whole+"half written"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readTranscript(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != whole {
		t.Fatalf("got %d bytes, want %d complete lines' worth", len(got), len(whole))
	}
}
