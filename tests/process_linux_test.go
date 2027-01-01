//go:build linux

package tests

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const (
	prGetChildSubreaper = 37
	prSetChildSubreaper = 36
)

func isChildSubreaper() bool {
	var value uintptr
	_, _, errno := syscall.Syscall6(
		syscall.SYS_PRCTL,
		prGetChildSubreaper,
		uintptr(unsafe.Pointer(&value)),
		0, 0, 0, 0,
	)
	if errno != 0 {
		return false
	}
	return value != 0
}

func setChildSubreaper(enabled bool) (previous bool, err error) {
	var prior uintptr
	_, _, errno := syscall.Syscall6(
		syscall.SYS_PRCTL,
		prGetChildSubreaper,
		uintptr(unsafe.Pointer(&prior)),
		0, 0, 0, 0,
	)
	if errno != 0 {
		return false, errno
	}
	var value uintptr
	if enabled {
		value = 1
	}
	_, _, errno = syscall.Syscall6(
		syscall.SYS_PRCTL,
		prSetChildSubreaper,
		value,
		0, 0, 0, 0,
	)
	if errno != 0 {
		return prior != 0, errno
	}
	return prior != 0, nil
}

func reapAdoptedZombie(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid adopted zombie pid %d", pid)
	}
	var status syscall.WaitStatus
	reaped, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
	if err != nil {
		return fmt.Errorf("wait4(%d): %w", pid, err)
	}
	if reaped == 0 {
		return fmt.Errorf("wait4(%d): zombie was not ready to reap", pid)
	}
	if reaped != pid {
		return fmt.Errorf("wait4(%d): reaped unexpected pid %d", pid, reaped)
	}
	if !status.Exited() && !status.Signaled() {
		return fmt.Errorf("wait4(%d): unexpected wait status %v", pid, status)
	}
	return nil
}

func TestLinuxAdoptedOrphanZombieOwnedByTest(t *testing.T) {
	requireLinuxProcZombieSupport(t)
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	previous, err := setChildSubreaper(true)
	if err != nil {
		t.Skipf("PR_SET_CHILD_SUBREAPER unavailable: %v", err)
	}
	t.Cleanup(func() {
		if _, err := setChildSubreaper(previous); err != nil {
			t.Errorf("restore child subreaper to %v: %v", previous, err)
			return
		}
		if got := isChildSubreaper(); got != previous {
			t.Errorf("child subreaper after restore = %v, want %v", got, previous)
		}
	})
	if !isChildSubreaper() {
		t.Skip("child subreaper not enabled")
	}

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "orphan.pid")
	childPath := filepath.Join(dir, "child.sh")
	if err := os.WriteFile(childPath, []byte("#!/bin/sh\nprintf '%s\\n' $$ > \"$1\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	outer := writeExecutableScript(t, fmt.Sprintf("setsid %s %s &\n", shellQuote(childPath), shellQuote(pidFile)))
	cmd := exec.Command(outer)
	if err := startTrackedCommand(cmd); err != nil {
		t.Fatal(err)
	}
	if err := waitTrackedCommand(cmd); err != nil {
		t.Fatalf("spawn orphan outer script: %v", err)
	}
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	startTime, ok := linuxProcStartTime(pid)
	if !ok {
		t.Fatalf("read start time for orphan %d", pid)
	}
	t.Cleanup(func() {
		killVerifiedProcess(pid, startTime)
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err == nil {
			state, ppid, _, ok := parseLinuxProcStat(data)
			if ok && state == "Z" && ppid == os.Getpid() {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("orphan %d did not become a zombie reparented to test pid %d", pid, os.Getpid())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if isTrackedDirectChild(pid) {
		t.Fatalf("reparented orphan %d must not be tracked as a direct child", pid)
	}
	if !processTerminated(pid) {
		t.Fatalf("adopted zombie %d reparented to subreaper test process must be treated as terminated", pid)
	}
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		t.Fatalf("adopted zombie %d still exists in /proc after reaping: %s", pid, data)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat /proc/%d after reaping: %v", pid, err)
	}
}
