package tests

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func writeExecutableScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func parsePIDFile(data []byte) (int, bool) {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func readPIDFile(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parsePIDFile(data)
}

func waitForPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 && data[len(data)-1] == '\n' {
			pid, ok := parsePIDFile(data)
			if !ok {
				t.Fatalf("invalid pid file %s contents %q", path, strings.TrimSpace(string(data)))
			}
			return pid
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("read pid file %s: %v", path, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for pid file %s", path)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func processTerminated(pid int) bool {
	err := syscall.Kill(pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return true
	}
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	// A zombie has terminated even if its parent has not reaped it yet.
	data, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if readErr != nil {
		// The process was reaped between kill(0) and reading /proc.
		return errors.Is(readErr, os.ErrNotExist)
	}
	closeParen := strings.LastIndexByte(string(data), ')')
	return closeParen >= 0 && closeParen+2 < len(data) && data[closeParen+2] == 'Z'
}

func waitProcessTerminatedQuiet(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if processTerminated(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitProcessTerminated(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	if waitProcessTerminatedQuiet(pid, timeout) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("descendant process %d is still alive after timeout", pid)
}

func TestRunExecutableTimeoutKillsProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	dir := t.TempDir()
	shellPIDFile := filepath.Join(dir, "shell.pid")
	pidFile := filepath.Join(dir, "descendant.pid")
	script := writeExecutableScript(t, fmt.Sprintf(
		"printf '%%s\\n' $$ > %s\nsleep 30 &\nprintf '%%s\\n' $! > %s\nwait\n",
		shellQuote(shellPIDFile), shellQuote(pidFile),
	))
	type runResult struct {
		stdout []byte
		stderr []byte
		err    error
	}
	var shellPID, descendantPID atomic.Int64
	killChildren := func() {
		if pid := int(shellPID.Load()); pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if pid := int(descendantPID.Load()); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid, ok := readPIDFile(shellPIDFile); ok {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid, ok := readPIDFile(pidFile); ok {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	resultCh := make(chan runResult, 1)
	start := time.Now()
	go func() {
		stdout, stderr, err := runExecutableWithTimeout(script, time.Second)
		resultCh <- runResult{stdout: stdout, stderr: stderr, err: err}
	}()
	watchdog := time.AfterFunc(5*time.Second, killChildren)
	gotResult := false
	t.Cleanup(func() {
		watchdog.Stop()
		killChildren()
		if !gotResult {
			select {
			case <-resultCh:
			case <-time.After(2 * time.Second):
			}
		}
		pid := int(descendantPID.Load())
		if pid <= 0 {
			if parsed, ok := readPIDFile(pidFile); ok {
				pid = parsed
				descendantPID.Store(int64(pid))
			}
		}
		if pid > 0 {
			if !waitProcessTerminatedQuiet(pid, 2*time.Second) {
				t.Errorf("descendant process %d was not reaped after cleanup", pid)
			}
		}
	})
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	descendantPID.Store(int64(pid))
	if shell, ok := readPIDFile(shellPIDFile); ok {
		shellPID.Store(int64(shell))
	}
	res := <-resultCh
	gotResult = true
	watchdog.Stop()
	elapsed := time.Since(start)
	if res.err == nil || !strings.Contains(res.err.Error(), "timed out") {
		t.Fatalf("timeout error = %v, want timed out", res.err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took %s, descendants may have kept Wait blocked", elapsed)
	}
	waitProcessTerminated(t, pid, 2*time.Second)
}

func TestRunExecutableWaitDelayBoundsEscapedDescendant(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	dir := t.TempDir()
	shellPIDFile := filepath.Join(dir, "shell.pid")
	pidFile := filepath.Join(dir, "escaped.pid")
	script := writeExecutableScript(t, fmt.Sprintf(
		"printf '%%s\\n' $$ > %s\nsetsid sleep 30 &\nprintf '%%s\\n' $! > %s\nwait\n",
		shellQuote(shellPIDFile), shellQuote(pidFile),
	))
	type runResult struct {
		stdout []byte
		stderr []byte
		err    error
	}
	var shellPID, escapedPID atomic.Int64
	killChildren := func() {
		if pid := int(shellPID.Load()); pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if pid := int(escapedPID.Load()); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid, ok := readPIDFile(shellPIDFile); ok {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid, ok := readPIDFile(pidFile); ok {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	resultCh := make(chan runResult, 1)
	timeout := 500 * time.Millisecond
	start := time.Now()
	go func() {
		stdout, stderr, err := runExecutableWithTimeout(script, timeout)
		resultCh <- runResult{stdout: stdout, stderr: stderr, err: err}
	}()
	watchdog := time.AfterFunc(5*time.Second, killChildren)
	gotResult := false
	t.Cleanup(func() {
		watchdog.Stop()
		killChildren()
		if !gotResult {
			select {
			case <-resultCh:
			case <-time.After(2 * time.Second):
			}
		}
		pid := int(escapedPID.Load())
		if pid <= 0 {
			if parsed, ok := readPIDFile(pidFile); ok {
				pid = parsed
				escapedPID.Store(int64(pid))
			}
		}
		if pid > 0 {
			if !waitProcessTerminatedQuiet(pid, 2*time.Second) {
				t.Errorf("escaped descendant %d was not reaped after cleanup", pid)
			}
		}
	})
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	escapedPID.Store(int64(pid))
	if shell, ok := readPIDFile(shellPIDFile); ok {
		shellPID.Store(int64(shell))
	}
	res := <-resultCh
	gotResult = true
	watchdog.Stop()
	elapsed := time.Since(start)
	if res.err == nil || !strings.Contains(res.err.Error(), "timed out") {
		t.Fatalf("timeout error = %v, want timed out", res.err)
	}
	if elapsed < timeout+execWaitDelay/2 {
		t.Fatalf("timeout returned after %s; WaitDelay should have bounded pipe wait to ~%s", elapsed, timeout+execWaitDelay)
	}
	if elapsed > timeout+execWaitDelay+3*time.Second {
		t.Fatalf("timeout took %s, WaitDelay did not bound escaped descendant pipe", elapsed)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("escaped descendant %d should still be alive before cleanup: %v", pid, err)
	}
}

func TestRunExecutableWaitDelayOnSuccessfulExitWithEscapedDescendant(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	dir := t.TempDir()
	shellPIDFile := filepath.Join(dir, "shell.pid")
	pidFile := filepath.Join(dir, "escaped.pid")
	script := writeExecutableScript(t, fmt.Sprintf(
		"printf '%%s\\n' $$ > %s\nsetsid sleep 30 &\nprintf '%%s\\n' $! > %s\nprintf 'done\\n'\nexit 0\n",
		shellQuote(shellPIDFile), shellQuote(pidFile),
	))
	type runResult struct {
		stdout []byte
		stderr []byte
		err    error
	}
	var shellPID, escapedPID atomic.Int64
	killChildren := func() {
		if pid := int(shellPID.Load()); pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		if pid := int(escapedPID.Load()); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid, ok := readPIDFile(shellPIDFile); ok {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid, ok := readPIDFile(pidFile); ok {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	resultCh := make(chan runResult, 1)
	start := time.Now()
	go func() {
		stdout, stderr, err := runExecutableWithTimeout(script, 5*time.Second)
		resultCh <- runResult{stdout: stdout, stderr: stderr, err: err}
	}()
	watchdog := time.AfterFunc(5*time.Second, killChildren)
	gotResult := false
	t.Cleanup(func() {
		watchdog.Stop()
		killChildren()
		if !gotResult {
			select {
			case <-resultCh:
			case <-time.After(2 * time.Second):
			}
		}
		if shell := int(shellPID.Load()); shell > 0 {
			if !waitProcessTerminatedQuiet(shell, 2*time.Second) {
				t.Errorf("shell process %d was not reaped after cleanup", shell)
			}
		}
		pid := int(escapedPID.Load())
		if pid <= 0 {
			if parsed, ok := readPIDFile(pidFile); ok {
				pid = parsed
				escapedPID.Store(int64(pid))
			}
		}
		if pid > 0 {
			if !waitProcessTerminatedQuiet(pid, 2*time.Second) {
				t.Errorf("escaped descendant %d was not reaped after cleanup", pid)
			}
		}
	})
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	escapedPID.Store(int64(pid))
	if shell, ok := readPIDFile(shellPIDFile); ok {
		shellPID.Store(int64(shell))
	}
	res := <-resultCh
	gotResult = true
	watchdog.Stop()
	elapsed := time.Since(start)
	if !errors.Is(res.err, exec.ErrWaitDelay) {
		t.Fatalf("run error = %v, want exec.ErrWaitDelay", res.err)
	}
	if strings.Contains(res.err.Error(), "timed out") {
		t.Fatalf("successful child misclassified as timeout: %v", res.err)
	}
	if string(res.stdout) != "done\n" {
		t.Fatalf("stdout = %q, want done", res.stdout)
	}
	if elapsed < execWaitDelay/2 || elapsed > execWaitDelay+3*time.Second {
		t.Fatalf("WaitDelay returned after %s, want about %s", elapsed, execWaitDelay)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("escaped descendant %d should still be alive before cleanup: %v", pid, err)
	}
}

func TestValidateTrapResultRuntimeSignals(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	panicExpect := trapExpectation{hasStderr: true, stderr: "panic: boom\n"}
	cases := []struct {
		name    string
		body    string
		expect  trapExpectation
		wantErr string
	}{
		{name: "segv rejected", body: "kill -SEGV $$\n", wantErr: "segmentation fault"},
		{name: "abrt without expected message rejected", body: "kill -ABRT $$\n", wantErr: "requires an explicit expected panic stderr"},
		{name: "panic-shaped abrt without expected message rejected", body: "printf 'panic: boom\\n' >&2\nkill -ABRT $$\n", wantErr: "requires an explicit expected panic stderr"},
		{name: "ordinary abort message rejected", body: "printf 'boom\\n' >&2\nkill -ABRT $$\n", expect: panicExpect, wantErr: "stderr"},
		{name: "libc assertion abort rejected", body: "printf 'Assertion failed: x\\n' >&2\nkill -ABRT $$\n", expect: panicExpect, wantErr: "stderr"},
		{name: "libc allocator abort rejected", body: "printf 'malloc(): corrupted top size\\n' >&2\nkill -ABRT $$\n", expect: panicExpect, wantErr: "stderr"},
		{name: "exact panic message accepted", body: "printf 'panic: boom\\n' >&2\nkill -ABRT $$\n", expect: panicExpect},
		{name: "panic message mismatch rejected", body: "printf 'panic: boom\\n' >&2\nkill -ABRT $$\n", expect: trapExpectation{hasStderr: true, stderr: "panic: other\n"}, wantErr: "stderr mismatch"},
		{name: "non-panic expected message rejected", body: "printf 'boom\\n' >&2\nkill -ABRT $$\n", expect: trapExpectation{hasStderr: true, stderr: "boom\n"}, wantErr: "stderr format"},
		{name: "sigill accepted", body: "kill -ILL $$\n"},
		{name: "sigill with expected stderr accepted", body: "kill -ILL $$\n", expect: trapExpectation{hasStderr: true, stderr: ""}},
		{name: "sigill with unexpected stderr rejected", body: "kill -ILL $$\n", expect: trapExpectation{hasStderr: true, stderr: "unexpected\n"}, wantErr: "stderr"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			script := writeExecutableScript(t, tt.body)
			stdout, stderr, err := runExecutable(script)
			got := validateTrapResult(stdout, stderr, err, tt.expect)
			if tt.wantErr == "" {
				if got != nil {
					t.Fatalf("validateTrapResult error = %v, want nil", got)
				}
				return
			}
			if got == nil || !strings.Contains(got.Error(), tt.wantErr) {
				t.Fatalf("validateTrapResult error = %v, want substring %q", got, tt.wantErr)
			}
		})
	}
}
