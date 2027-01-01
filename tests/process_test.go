package tests

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

// processTerminated reports whether pid has been fully terminated. A zombie
// child still exists until its parent calls wait, so kill(pid, 0) succeeding
// means it is not yet reaped. On Linux an orphan zombie (reparented to PID 1
// or a subreaper that does not reap it) is treated as terminated because this
// test process cannot wait for it.
func processTerminated(pid int) bool {
	if pid <= 0 {
		return true
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return linuxOrphanZombie(pid)
	}
	return errors.Is(err, syscall.ESRCH)
}

func linuxOrphanZombie(pid int) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	closeParen := strings.LastIndexByte(string(data), ')')
	if closeParen < 0 || closeParen+2 >= len(data) {
		return false
	}
	fields := strings.Fields(string(data[closeParen+2:]))
	if len(fields) < 2 {
		return false
	}
	if fields[0] != "Z" && fields[0] != "X" {
		return false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return false
	}
	return ppid != os.Getpid()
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

type processRunResult struct {
	stdout []byte
	stderr []byte
	err    error
}

type killWatchdog struct {
	timer    *time.Timer
	done     chan struct{}
	once     sync.Once
	stopOnce sync.Once
	kill     func()
}

func newKillWatchdog(timeout time.Duration, kill func()) *killWatchdog {
	w := &killWatchdog{done: make(chan struct{}), kill: kill}
	w.timer = time.AfterFunc(timeout, func() {
		defer close(w.done)
		w.once.Do(w.kill)
	})
	return w
}

// stopAndWait stops the watchdog timer and joins an already-started callback.
// It is idempotent so both the test body and cleanup can call it safely.
func (w *killWatchdog) stopAndWait() {
	w.stopOnce.Do(func() {
		if !w.timer.Stop() {
			<-w.done
		}
	})
}

func (w *killWatchdog) killOnce() {
	w.once.Do(w.kill)
}

type processKiller struct {
	mu           sync.Mutex
	killed       map[int]bool
	shellPIDFile string
	childPIDFile string
	shellPID     *atomic.Int64
	childPID     *atomic.Int64
	childLabel   string
	onKill       func()
}

func newProcessKiller(shellPIDFile, childPIDFile string, shellPID, childPID *atomic.Int64, childLabel string) *processKiller {
	return &processKiller{
		killed:       make(map[int]bool),
		shellPIDFile: shellPIDFile,
		childPIDFile: childPIDFile,
		shellPID:     shellPID,
		childPID:     childPID,
		childLabel:   childLabel,
	}
}

func (k *processKiller) kill() {
	k.killLoaded()
}

// killLoaded reloads PIDs from the atomics or PID files, kills any newly
// discovered processes, and returns the loaded PIDs. killLocked deduplicates
// already-killed PIDs, so cleanup can call this again after waiting for the
// run result to catch PID files written by an early-failing test.
func (k *processKiller) killLoaded() (shellPID, childPID int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	shellPID = loadPID(k.shellPID, k.shellPIDFile)
	if shellPID > 0 {
		k.killLocked(shellPID, true)
	}
	childPID = loadPID(k.childPID, k.childPIDFile)
	if childPID > 0 {
		k.killLocked(childPID, false)
	}
	if k.onKill != nil {
		k.onKill()
	}
	return shellPID, childPID
}

func (k *processKiller) killLocked(pid int, processGroup bool) {
	if k.killed[pid] {
		return
	}
	k.killed[pid] = true
	if processTerminated(pid) {
		return
	}
	if processGroup {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func loadPID(atomicPID *atomic.Int64, path string) int {
	if pid := int(atomicPID.Load()); pid > 0 {
		return pid
	}
	if pid, ok := readPIDFile(path); ok {
		atomicPID.Store(int64(pid))
		return pid
	}
	return 0
}

func cleanupRunProcesses(t *testing.T, watchdog *killWatchdog, killer *processKiller, resultCh <-chan processRunResult, gotResult *bool) {
	t.Helper()
	watchdog.stopAndWait()
	killer.kill()
	if !*gotResult {
		select {
		case <-resultCh:
		case <-time.After(2 * time.Second):
			t.Errorf("executable run did not finish during cleanup")
		}
	}
	// Early test failures may occur before the test body records PIDs in the
	// atomics, so load and kill them again after the result wait. This catches
	// PID files written after the first kill pass before waiting/reaping.
	shell, child := killer.killLoaded()
	if shell > 0 {
		if !waitProcessTerminatedQuiet(shell, 2*time.Second) {
			t.Errorf("shell process %d was not reaped after cleanup", shell)
		}
	}
	if child > 0 {
		if !waitProcessTerminatedQuiet(child, 2*time.Second) {
			t.Errorf("%s %d was not reaped after cleanup", killer.childLabel, child)
		}
	}
}

func spawnOrphanWithPIDFile(t *testing.T, pidFile string) int {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	dir := t.TempDir()
	childPath := filepath.Join(dir, "child.sh")
	if err := os.WriteFile(childPath, []byte("#!/bin/sh\nprintf '%s\\n' $$ > \"$1\"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	outer := writeExecutableScript(t, fmt.Sprintf("setsid %s %s &\n", shellQuote(childPath), shellQuote(pidFile)))
	cmd := exec.Command(outer)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("spawn orphan outer script: %v", err)
	}
	return waitForPIDFile(t, pidFile, 5*time.Second)
}

func TestCleanupRunProcessesKillsLatePIDFile(t *testing.T) {
	dir := t.TempDir()
	shellPIDFile := filepath.Join(dir, "shell.pid")
	latePIDFile := filepath.Join(dir, "late.pid")
	var shellPID, latePID atomic.Int64
	killer := newProcessKiller(shellPIDFile, latePIDFile, &shellPID, &latePID, "late descendant")
	firstKill := make(chan struct{})
	var firstKillOnce sync.Once
	killer.onKill = func() {
		firstKillOnce.Do(func() { close(firstKill) })
	}
	watchdog := newKillWatchdog(time.Hour, func() {})
	resultCh := make(chan processRunResult)
	gotResult := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		cleanupRunProcesses(t, watchdog, killer, resultCh, &gotResult)
	}()

	select {
	case <-firstKill:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not run its first kill pass")
	}
	pid := spawnOrphanWithPIDFile(t, latePIDFile)
	t.Cleanup(func() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
	// The PID file appeared only after the cleanup's first kill pass, while
	// cleanup is waiting for the run result. Releasing the result must make
	// cleanup reload and kill the newly discovered PID before reaping checks.
	resultCh <- processRunResult{}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not finish after late PID file appeared")
	}
	if !waitProcessTerminatedQuiet(pid, 2*time.Second) {
		t.Fatalf("late PID %d was not terminated by cleanup", pid)
	}
}

func TestKillWatchdogStopsAndJoinsCallback(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	watchdog := newKillWatchdog(time.Millisecond, func() {
		calls.Add(1)
		close(started)
		<-release
	})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog callback did not start")
	}
	stopped := make(chan struct{})
	go func() {
		watchdog.stopAndWait()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stopAndWait returned before the running watchdog callback finished")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stopAndWait did not return after the watchdog callback finished")
	}
	watchdog.stopAndWait()
	watchdog.killOnce()
	if got := calls.Load(); got != 1 {
		t.Fatalf("watchdog kill calls = %d, want 1", got)
	}
}

func TestKillWatchdogStoppedTimerKillsOnceInCleanup(t *testing.T) {
	var calls atomic.Int32
	watchdog := newKillWatchdog(time.Hour, func() { calls.Add(1) })
	watchdog.stopAndWait()
	watchdog.stopAndWait()
	watchdog.killOnce()
	watchdog.killOnce()
	if got := calls.Load(); got != 1 {
		t.Fatalf("watchdog kill calls = %d, want 1", got)
	}
}

func TestWaitProcessTerminatedRequiresReapNotZombie(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("zombie state requires Linux /proc")
	}
	if _, err := os.ReadFile("/proc/self/stat"); err != nil {
		t.Skipf("/proc/self/stat unavailable: %v", err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err == nil {
			closeParen := strings.LastIndexByte(string(data), ')')
			if closeParen >= 0 && closeParen+2 < len(data) && data[closeParen+2] == 'Z' {
				break
			}
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("child %d did not become a zombie", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if processTerminated(pid) {
		_ = cmd.Wait()
		t.Fatalf("zombie child %d must not be reported as reaped", pid)
	}
	if waitProcessTerminatedQuiet(pid, 50*time.Millisecond) {
		_ = cmd.Wait()
		t.Fatalf("zombie child %d must not be treated as reaped", pid)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait child %d: %v", pid, err)
	}
	if !waitProcessTerminatedQuiet(pid, 2*time.Second) {
		t.Fatalf("reaped child %d was not detected as terminated", pid)
	}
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
	var shellPID, descendantPID atomic.Int64
	killer := newProcessKiller(shellPIDFile, pidFile, &shellPID, &descendantPID, "descendant")
	resultCh := make(chan processRunResult, 1)
	start := time.Now()
	go func() {
		stdout, stderr, err := runExecutableWithTimeout(script, time.Second)
		resultCh <- processRunResult{stdout: stdout, stderr: stderr, err: err}
	}()
	watchdog := newKillWatchdog(5*time.Second, killer.kill)
	gotResult := false
	t.Cleanup(func() {
		cleanupRunProcesses(t, watchdog, killer, resultCh, &gotResult)
	})
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	descendantPID.Store(int64(pid))
	if shell, ok := readPIDFile(shellPIDFile); ok {
		shellPID.Store(int64(shell))
	}
	res := <-resultCh
	gotResult = true
	watchdog.stopAndWait()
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
	var shellPID, escapedPID atomic.Int64
	killer := newProcessKiller(shellPIDFile, pidFile, &shellPID, &escapedPID, "escaped descendant")
	resultCh := make(chan processRunResult, 1)
	timeout := 500 * time.Millisecond
	start := time.Now()
	go func() {
		stdout, stderr, err := runExecutableWithTimeout(script, timeout)
		resultCh <- processRunResult{stdout: stdout, stderr: stderr, err: err}
	}()
	watchdog := newKillWatchdog(5*time.Second, killer.kill)
	gotResult := false
	t.Cleanup(func() {
		cleanupRunProcesses(t, watchdog, killer, resultCh, &gotResult)
	})
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	escapedPID.Store(int64(pid))
	if shell, ok := readPIDFile(shellPIDFile); ok {
		shellPID.Store(int64(shell))
	}
	res := <-resultCh
	gotResult = true
	watchdog.stopAndWait()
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
	var shellPID, escapedPID atomic.Int64
	killer := newProcessKiller(shellPIDFile, pidFile, &shellPID, &escapedPID, "escaped descendant")
	resultCh := make(chan processRunResult, 1)
	start := time.Now()
	go func() {
		stdout, stderr, err := runExecutableWithTimeout(script, 5*time.Second)
		resultCh <- processRunResult{stdout: stdout, stderr: stderr, err: err}
	}()
	watchdog := newKillWatchdog(5*time.Second, killer.kill)
	gotResult := false
	t.Cleanup(func() {
		cleanupRunProcesses(t, watchdog, killer, resultCh, &gotResult)
	})
	pid := waitForPIDFile(t, pidFile, 5*time.Second)
	escapedPID.Store(int64(pid))
	if shell, ok := readPIDFile(shellPIDFile); ok {
		shellPID.Store(int64(shell))
	}
	res := <-resultCh
	gotResult = true
	watchdog.stopAndWait()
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
