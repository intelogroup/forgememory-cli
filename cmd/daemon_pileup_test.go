//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// `forge stop` kills a daemon that is not its child, so Wait cannot be used.
func TestKillProcessWaitsForNonChild(t *testing.T) {
	out, err := exec.Command("sh", "-c", `(trap "" TERM; exec sleep 30) >/dev/null 2>&1 & echo $!`).Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	time.Sleep(200 * time.Millisecond) // let the trap install
	old := killGrace
	killGrace = 500 * time.Millisecond
	defer func() { killGrace = old }()
	if err := killProcess(pid); err != nil {
		t.Fatal(err)
	}
	if isProcessAlive(pid) {
		_ = exec.Command("kill", "-9", strconv.Itoa(pid)).Run()
		t.Fatal("killProcess returned while the process was still alive")
	}
}

// An exiting daemon must not delete the state of the daemon that replaced it.
func TestReleaseDaemonStateKeepsOtherDaemonsFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(daemonLockPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	other := os.Getpid() + 1
	if err := os.WriteFile(daemonLockPath(), []byte(strconv.Itoa(other)), 0o600); err != nil {
		t.Fatal(err)
	}
	writePID(other)
	releaseDaemonState(os.Getpid())
	if readLockPID(daemonLockPath()) != other || readPID() != other {
		t.Fatalf("removed another daemon's state: lock=%d pid=%d", readLockPID(daemonLockPath()), readPID())
	}
	releaseDaemonState(other)
	if _, err := os.Stat(daemonLockPath()); !os.IsNotExist(err) || readPID() != 0 {
		t.Fatal("own state was not removed")
	}
}
