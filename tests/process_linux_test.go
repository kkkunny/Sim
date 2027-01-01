//go:build linux

package tests

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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

// platformProcStat returns the Linux /proc/<pid>/stat state and parent pid for
// pid. The shared process helpers use it when deciding whether an orphan
// zombie can be treated as terminated.
func platformProcStat(pid int) (state string, ppid int, ok bool) {
	if pid <= 0 {
		return "", 0, false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", 0, false
	}
	state, ppid, _, ok = parseLinuxProcStat(data)
	return state, ppid, ok
}

func linuxPidfdSyscalls() (open, send uintptr, ok bool) {
	switch runtime.GOARCH {
	case "amd64", "arm64", "riscv64", "loong64", "386", "arm":
		return 434, 424, true
	default:
		return 0, 0, false
	}
}

func linuxPidfdOpen(pid int) (int, bool) {
	open, _, ok := linuxPidfdSyscalls()
	if !ok {
		return -1, false
	}
	fd, _, errno := syscall.Syscall(open, uintptr(pid), 0, 0)
	if errno != 0 {
		return -1, false
	}
	return int(fd), true
}

func linuxPidfdSendSignal(fd int, sig syscall.Signal) error {
	_, send, ok := linuxPidfdSyscalls()
	if !ok {
		return syscall.ENOSYS
	}
	_, _, errno := syscall.Syscall6(send, uintptr(fd), uintptr(sig), 0, 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// killProcessVerified kills pid only after confirming its kernel start time
// matches startTime. On Linux it sends the signal through a pidfd obtained
// after opening the target, avoiding the /proc read-to-kill TOCTOU window and
// falling back to a verified raw kill when pidfd_open is unavailable.
func killProcessVerified(pid int, startTime uint64) bool {
	if pid <= 0 || startTime == 0 {
		return false
	}
	if fd, ok := linuxPidfdOpen(pid); ok {
		defer syscall.Close(fd)
		current, ok := linuxProcStartTime(pid)
		if !ok || current != startTime {
			return false
		}
		err := linuxPidfdSendSignal(fd, syscall.SIGKILL)
		return err == nil || errors.Is(err, syscall.ESRCH)
	}
	current, ok := linuxProcStartTime(pid)
	if !ok || current != startTime {
		return false
	}
	return syscall.Kill(pid, syscall.SIGKILL) == nil
}

// killAndReapVerifiedProcess kills an adopted orphan if its identity still
// matches and best-effort reaps it while this process is still its subreaper
// parent. Cleanup must call this before restoring PR_SET_CHILD_SUBREAPER so a
// failed test cannot leak an unreaped zombie.
func killAndReapVerifiedProcess(pid int, startTime uint64) {
	killVerifiedProcess(pid, startTime)
	if pid <= 0 || startTime == 0 || isTrackedDirectChild(pid) {
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		current, ok := linuxProcStartTime(pid)
		if !ok || current != startTime {
			return
		}
		var status syscall.WaitStatus
		reaped, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
		if err == nil && reaped == pid {
			return
		}
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func checkReapAdoptedZombieResult(pid, reaped int, status syscall.WaitStatus, err error) error {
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

func reapAdoptedZombie(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid adopted zombie pid %d", pid)
	}
	var status syscall.WaitStatus
	reaped, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
	return checkReapAdoptedZombieResult(pid, reaped, status, err)
}

func TestReapAdoptedZombieResultBranches(t *testing.T) {
	cases := []struct {
		name    string
		pid     int
		reaped  int
		status  syscall.WaitStatus
		err     error
		wantErr string
	}{
		{name: "wait error", pid: 42, err: syscall.EINVAL, wantErr: "wait4(42): invalid argument"},
		{name: "not ready", pid: 42, reaped: 0, wantErr: "zombie was not ready to reap"},
		{name: "unexpected pid", pid: 42, reaped: 43, status: syscall.WaitStatus(0), wantErr: "reaped unexpected pid 43"},
		{name: "unexpected status", pid: 42, reaped: 42, status: syscall.WaitStatus(0x7f), wantErr: "unexpected wait status"},
		{name: "exited", pid: 42, reaped: 42, status: syscall.WaitStatus(0)},
		{name: "signaled", pid: 42, reaped: 42, status: syscall.WaitStatus(9)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkReapAdoptedZombieResult(tc.pid, tc.reaped, tc.status, tc.err)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("checkReapAdoptedZombieResult(%+v) = %v, want nil", tc, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkReapAdoptedZombieResult(%+v) = %v, want substring %q", tc, err, tc.wantErr)
			}
		})
	}
}

func TestReapAdoptedZombieRunningChildNotReady(t *testing.T) {
	requireLinuxProcZombieSupport(t)
	requireCommandTools(t, "sh", "sleep")
	cmd := exec.Command("sh", "-c", "exec sleep 30")
	if err := startTrackedCommand(cmd); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			_ = waitTrackedCommand(cmd)
		}
	})
	if err := reapAdoptedZombie(pid); err == nil || !strings.Contains(err.Error(), "not ready to reap") {
		t.Fatalf("reapAdoptedZombie(running child %d) = %v, want not ready to reap", pid, err)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	waitErr := waitTrackedCommand(cmd)
	waited = true
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("wait running child %d = %v, want *exec.ExitError", pid, waitErr)
	}
}

func TestLinuxAdoptedOrphanZombieOwnedByTest(t *testing.T) {
	requireLinuxProcZombieSupport(t)
	requireCommandTools(t, "sh", "setsid", "sleep")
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
		killAndReapVerifiedProcess(pid, startTime)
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

func TestKillAndReapVerifiedProcessReapsAdoptedZombie(t *testing.T) {
	requireLinuxProcZombieSupport(t)
	requireCommandTools(t, "sh", "setsid", "sleep")
	previous, err := setChildSubreaper(true)
	if err != nil {
		t.Skipf("PR_SET_CHILD_SUBREAPER unavailable: %v", err)
	}
	t.Cleanup(func() {
		if _, err := setChildSubreaper(previous); err != nil {
			t.Errorf("restore child subreaper to %v: %v", previous, err)
			return
		}
	})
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
		killAndReapVerifiedProcess(pid, startTime)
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
			t.Fatalf("orphan %d did not become an adopted zombie", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}
	killAndReapVerifiedProcess(pid, startTime)
	if _, err := os.Stat(fmt.Sprintf("/proc/%d/stat", pid)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("adopted zombie %d still exists after cleanup reap: %v", pid, err)
	}
	// A second cleanup pass on the already-reaped identity must be a no-op.
	killAndReapVerifiedProcess(pid, startTime)
}
