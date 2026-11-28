//go:build !windows

package main

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

var killGrace = 10 * time.Second

// killProcess sends SIGTERM to the given PID, waits up to killGrace for it to
// exit, then falls back to SIGKILL. The daemon is usually not our child, so
// Wait alone returns at once; poll instead.
func killProcess(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("find process %d: %w", pid, err)
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return nil // process already gone
	}
	go func() { _, _ = proc.Wait() }() // reaps it if it is our child
	if waitForExit(pid, killGrace) {
		return nil
	}
	_ = proc.Kill()
	if !waitForExit(pid, 2*time.Second) {
		return fmt.Errorf("process %d survived SIGKILL", pid)
	}
	return nil
}

func waitForExit(pid int, limit time.Duration) bool {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if !isProcessAlive(pid) {
			return true
		}
	}
	return !isProcessAlive(pid)
}

// isProcessAlive checks whether a process with the given PID exists.
func isProcessAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// On Unix, FindProcess succeeds even for zombie processes.
	// We use syscall.Signal(0) to check if the process is actually alive.
	err = proc.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	_, psErr := processIdentity(pid)
	return psErr == nil
}

// isParentAlive checks if the parent process is still alive.
func isParentAlive(parentPID int) bool {
	proc, err := os.FindProcess(parentPID)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil
}
