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

// Direct child processes started by the test helpers stay waitable until
// os/exec reaps them. Adopted orphans (when the test process is PID 1 or a
// child subreaper) become zombies with ppid == os.Getpid() too, so track which
// direct children still need an explicit wait.
var trackedDirectChildren = struct {
	sync.Mutex
	pending map[int]bool
}{pending: make(map[int]bool)}

func trackDirectChild(pid int) {
	if pid <= 0 {
		return
	}
	trackedDirectChildren.Lock()
	trackedDirectChildren.pending[pid] = true
	trackedDirectChildren.Unlock()
}

func untrackDirectChild(pid int) {
	if pid <= 0 {
		return
	}
	trackedDirectChildren.Lock()
	delete(trackedDirectChildren.pending, pid)
	trackedDirectChildren.Unlock()
}

func isTrackedDirectChild(pid int) bool {
	trackedDirectChildren.Lock()
	defer trackedDirectChildren.Unlock()
	return trackedDirectChildren.pending[pid]
}

func startTrackedCommand(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	trackDirectChild(cmd.Process.Pid)
	return nil
}

func waitTrackedCommand(cmd *exec.Cmd) error {
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	defer untrackDirectChild(pid)
	return cmd.Wait()
}

func runTrackedCommand(cmd *exec.Cmd) error {
	if err := startTrackedCommand(cmd); err != nil {
		return err
	}
	return waitTrackedCommand(cmd)
}

// requireLinuxProcZombieSupport gates tests that depend on observing or
// cleaning up orphan zombies through Linux /proc/<pid>/stat.
func requireLinuxProcZombieSupport(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("orphan zombie detection requires Linux /proc")
	}
	if _, err := os.ReadFile("/proc/self/stat"); err != nil {
		t.Skipf("/proc/self/stat unavailable: %v", err)
	}
}

// processTerminated reports whether pid has been fully terminated. A zombie
// child still exists until its parent calls wait, so kill(pid, 0) succeeding
// means it is not yet reaped. On Linux an orphan zombie reparented away from
// this test process is treated as terminated because it cannot be waited for
// through os/exec; an adopted zombie owned by this test when it is PID 1 or a
// child subreaper is reaped and treated as terminated as well. A tracked direct
// child that has not been waited for remains non-terminated.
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

func parseLinuxProcStat(data []byte) (state string, ppid int, startTime uint64, ok bool) {
	closeParen := strings.LastIndexByte(string(data), ')')
	if closeParen < 0 || closeParen+2 >= len(data) {
		return "", 0, 0, false
	}
	fields := strings.Fields(string(data[closeParen+2:]))
	if len(fields) < 20 {
		return "", 0, 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return "", 0, 0, false
	}
	startTime, err = strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return "", 0, 0, false
	}
	return fields[0], ppid, startTime, true
}

// linuxProcStartTime returns the kernel start time identity for pid. Comparing
// it before sending a cleanup signal prevents signalling an unrelated process
// that reused the PID after the original process was reaped.
func linuxProcStartTime(pid int) (uint64, bool) {
	if runtime.GOOS != "linux" || pid <= 0 {
		return 0, false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	_, _, startTime, ok := parseLinuxProcStat(data)
	if !ok {
		return 0, false
	}
	return startTime, true
}

func killVerifiedProcess(pid int, startTime uint64) {
	if pid <= 0 || startTime == 0 {
		return
	}
	current, ok := linuxProcStartTime(pid)
	if !ok || current != startTime {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func linuxZombieTerminal(state string, ppid, selfPID int, trackedDirectChild, reparentingParent bool) bool {
	if state != "Z" && state != "X" {
		return false
	}
	if ppid != selfPID {
		return true
	}
	if trackedDirectChild {
		return false
	}
	return reparentingParent
}

func linuxOrphanZombie(pid int) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	state, ppid, _, ok := parseLinuxProcStat(data)
	if !ok {
		return false
	}
	selfPID := os.Getpid()
	tracked := isTrackedDirectChild(pid)
	reparentingParent := selfPID == 1 || isChildSubreaper()
	terminal := linuxZombieTerminal(state, ppid, selfPID, tracked, reparentingParent)
	if terminal && ppid == selfPID && !tracked {
		if err := reapAdoptedZombie(pid); err != nil {
			return false
		}
	}
	return terminal
}

func processTerminatedWithIdentity(pid int, startTime uint64) bool {
	if pid <= 0 {
		return true
	}
	if runtime.GOOS != "linux" || startTime == 0 {
		return processTerminated(pid)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return processTerminated(pid)
	}
	_, _, currentStart, ok := parseLinuxProcStat(data)
	if !ok {
		return processTerminated(pid)
	}
	if currentStart != startTime {
		return true
	}
	return processTerminated(pid)
}

func waitProcessTerminatedIdentityQuiet(pid int, startTime uint64, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if processTerminatedWithIdentity(pid, startTime) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitProcessTerminatedQuiet(pid int, timeout time.Duration) bool {
	return waitProcessTerminatedIdentityQuiet(pid, 0, timeout)
}

func waitProcessTerminated(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	if waitProcessTerminatedQuiet(pid, timeout) {
		return
	}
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

const cleanupResultTimeout = 2 * time.Second

func cleanupRunProcesses(t *testing.T, watchdog *killWatchdog, killer *processKiller, resultCh <-chan processRunResult, gotResult *bool) {
	t.Helper()
	if err := cleanupRunProcessesWithTimeout(watchdog, killer, resultCh, gotResult, cleanupResultTimeout); err != nil {
		t.Error(err)
	}
}

func cleanupRunProcessesWithTimeout(watchdog *killWatchdog, killer *processKiller, resultCh <-chan processRunResult, gotResult *bool, resultTimeout time.Duration) error {
	watchdog.stopAndWait()
	killer.kill()
	var errs []error
	if !*gotResult {
		timer := time.NewTimer(resultTimeout)
		select {
		case <-resultCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			errs = append(errs, errors.New("executable run did not finish during cleanup"))
		}
	}
	// Early test failures may occur before the test body records PIDs in the
	// atomics, so load and kill them again after the result wait. This catches
	// PID files written after the first kill pass before waiting/reaping.
	shell, child := killer.killLoaded()
	if shell > 0 {
		if !waitProcessTerminatedQuiet(shell, 2*time.Second) {
			errs = append(errs, fmt.Errorf("shell process %d was not reaped after cleanup", shell))
		}
	}
	if child > 0 {
		if !waitProcessTerminatedQuiet(child, 2*time.Second) {
			errs = append(errs, fmt.Errorf("%s %d was not reaped after cleanup", killer.childLabel, child))
		}
	}
	return errors.Join(errs...)
}

func spawnOrphanWithPIDFile(t *testing.T, pidFile string) int {
	t.Helper()
	requireLinuxProcZombieSupport(t)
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
	if err := startTrackedCommand(cmd); err != nil {
		t.Fatal(err)
	}
	if err := waitTrackedCommand(cmd); err != nil {
		t.Fatalf("spawn orphan outer script: %v", err)
	}
	return waitForPIDFile(t, pidFile, 5*time.Second)
}

func TestCleanupRunProcessesKillsLatePIDFile(t *testing.T) {
	requireLinuxProcZombieSupport(t)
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
	// Buffer the result and let cleanup wait longer than spawnOrphanWithPIDFile
	// can take, so a slow orphan spawn cannot time cleanup out before the test
	// releases the result.
	resultCh := make(chan processRunResult, 1)
	gotResult := false
	var cleanupErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		cleanupErr = cleanupRunProcessesWithTimeout(watchdog, killer, resultCh, &gotResult, 10*time.Second)
	}()
	t.Cleanup(func() {
		select {
		case resultCh <- processRunResult{}:
		default:
		}
		// Join deterministically: the cleanup helper's own waits are bounded,
		// and the result send above unblocks a pending result wait.
		<-done
		if cleanupErr != nil {
			t.Errorf("cleanup failed: %v", cleanupErr)
		}
	})

	select {
	case <-firstKill:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not run its first kill pass")
	}
	pid := spawnOrphanWithPIDFile(t, latePIDFile)
	startTime, ok := linuxProcStartTime(pid)
	if !ok {
		t.Fatalf("read start time for late PID %d", pid)
	}
	t.Cleanup(func() {
		killVerifiedProcess(pid, startTime)
	})
	// The PID file appeared only after the cleanup's first kill pass, while
	// cleanup is waiting for the run result. Releasing the result must make
	// cleanup reload and kill the newly discovered PID before reaping checks.
	select {
	case resultCh <- processRunResult{}:
	case <-done:
		t.Fatal("cleanup finished before the late run result was released")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out releasing the late run result to cleanup")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not finish after late PID file appeared")
	}
	if cleanupErr != nil {
		t.Fatalf("cleanup failed: %v", cleanupErr)
	}
	if !waitProcessTerminatedIdentityQuiet(pid, startTime, 2*time.Second) {
		t.Fatalf("late PID %d was not terminated by cleanup", pid)
	}
}

func TestCleanupRunProcessesReturnsResultTimeoutError(t *testing.T) {
	var shellPID, childPID atomic.Int64
	killer := newProcessKiller("", "", &shellPID, &childPID, "child")
	watchdog := newKillWatchdog(time.Hour, func() {})
	resultCh := make(chan processRunResult)
	gotResult := false
	err := cleanupRunProcessesWithTimeout(watchdog, killer, resultCh, &gotResult, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "executable run did not finish during cleanup") {
		t.Fatalf("cleanup error = %v, want result timeout error", err)
	}
}

func TestReapAdoptedZombieReportsWaitError(t *testing.T) {
	requireLinuxProcZombieSupport(t)
	if err := reapAdoptedZombie(os.Getpid()); err == nil {
		t.Fatal("reapAdoptedZombie(self) = nil, want wait error")
	}
	if err := reapAdoptedZombie(-1); err == nil {
		t.Fatal("reapAdoptedZombie(-1) = nil, want invalid pid error")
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

func TestLinuxZombieTerminalDecision(t *testing.T) {
	const (
		selfPID  = 100
		otherPID = 1
		zombie   = "Z"
		dead     = "X"
		running  = "S"
	)
	cases := []struct {
		name              string
		state             string
		ppid              int
		tracked           bool
		reparentingParent bool
		want              bool
	}{
		{"orphan zombie reparented away", zombie, otherPID, false, false, true},
		{"orphan dead reparented away", dead, otherPID, false, false, true},
		{"tracked direct zombie", zombie, selfPID, true, false, false},
		{"tracked direct zombie under subreaper", zombie, selfPID, true, true, false},
		{"untracked direct zombie without subreaper", zombie, selfPID, false, false, false},
		{"adopted zombie under subreaper", zombie, selfPID, false, true, true},
		{"adopted dead under pid1", dead, selfPID, false, true, true},
		{"running process", running, selfPID, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := linuxZombieTerminal(tc.state, tc.ppid, selfPID, tc.tracked, tc.reparentingParent)
			if got != tc.want {
				t.Fatalf("linuxZombieTerminal(%q, ppid=%d, tracked=%v, reparenting=%v) = %v, want %v",
					tc.state, tc.ppid, tc.tracked, tc.reparentingParent, got, tc.want)
			}
		})
	}
}

func TestWaitProcessTerminatedRequiresReapNotZombie(t *testing.T) {
	requireLinuxProcZombieSupport(t)
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := startTrackedCommand(cmd); err != nil {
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
			_ = waitTrackedCommand(cmd)
			t.Fatalf("child %d did not become a zombie", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if processTerminated(pid) {
		_ = waitTrackedCommand(cmd)
		t.Fatalf("zombie child %d must not be reported as reaped", pid)
	}
	if waitProcessTerminatedQuiet(pid, 50*time.Millisecond) {
		_ = waitTrackedCommand(cmd)
		t.Fatalf("zombie child %d must not be treated as reaped", pid)
	}
	if err := waitTrackedCommand(cmd); err != nil {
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
	startTime, _ := linuxProcStartTime(pid)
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
	if !waitProcessTerminatedIdentityQuiet(pid, startTime, 2*time.Second) {
		t.Fatalf("descendant process %d is still alive after timeout", pid)
	}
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
