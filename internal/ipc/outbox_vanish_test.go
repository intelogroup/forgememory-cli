package ipc

import (
	"os"
	"path/filepath"
	"testing"
)

// A second drainer may remove a message first; that must not stop the replay.
func TestDrainOutboxToleratesVanishedMessage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, m := range []string{"a", "b"} {
		if err := Enqueue(m); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(home, ".forge", "outbox", "*.json"))
	sent := 0
	_, err := DrainOutbox(func([]byte) error {
		sent++
		if sent == 1 { // the other drainer takes both
			for _, f := range files {
				_ = os.Remove(f)
			}
		}
		return nil
	})
	if err != nil || sent != 1 {
		t.Fatalf("sent=%d err=%v", sent, err)
	}
}
