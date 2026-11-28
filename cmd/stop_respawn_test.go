package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/forge/forge/internal/service"
)

// A supervisor can respawn the daemon while `forge stop` is still running; stop
// must not delete the replacement's lock, address or socket.
func TestRunStop_KeepsReplacementDaemonState(t *testing.T) {
	withServiceCLISeamsReset(t)
	home, err := os.MkdirTemp("/tmp", "fs") // short: unix socket paths are limited to ~104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	writeBogusPIDFile(t, home)

	sock := filepath.Join(home, ".forge", "forge.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	lock := filepath.Join(home, ".forge", "forge.lock")
	addr := filepath.Join(home, ".forge", "forge.addr")
	for path, body := range map[string]string{lock: strconv.Itoa(os.Getpid()), addr: sock} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	serviceNew = func() (*service.Manager, error) { return &service.Manager{}, nil }
	serviceIsInstalled = func(*service.Manager) bool { return false }

	captureStdout(func() { runStop(nil) })

	for _, path := range []string{lock, addr, sock} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s of the live daemon was removed: %v", filepath.Base(path), err)
		}
	}
}
