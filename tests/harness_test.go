package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

const (
	execTimeout   = 10 * time.Second
	execWaitDelay = time.Second
)

func check(path string, source []byte) (*driver.Session, *hir.Program, []report.Diagnostic) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource(path, source)
	return session, program, session.Reporter().Diagnostics()
}

func compileTestExecutable(t *testing.T, session *driver.Session, program *hir.Program) (string, error) {
	t.Helper()
	if _, err := compile.LookupLinker(); err != nil {
		t.Skipf("native execution unavailable: %v", err)
		return "", nil
	}
	output := filepath.Join(t.TempDir(), "main.out")
	if err := session.Compile(program, output); err != nil {
		return "", fmt.Errorf("compile native executable: %w", err)
	}
	return output, nil
}

func compileAndRun(t *testing.T, session *driver.Session, program *hir.Program, tc testCase) error {
	t.Helper()
	output, err := compileTestExecutable(t, session, program)
	if err != nil {
		return err
	}
	stdout, stderr, err := runExecutable(output)
	if err != nil {
		return fmt.Errorf("run executable: %w\n%s", err, formatOutput(stdout, stderr))
	}
	return checkRunOutput(stdout, tc)
}

func checkRunOutput(stdout []byte, tc testCase) error {
	if tc.hasOutput && string(stdout) != tc.output {
		return fmt.Errorf("stdout mismatch:\ngot:  %q\nwant: %q", string(stdout), tc.output)
	}
	return nil
}

func runExecutable(path string) (stdout, stderr []byte, err error) {
	return runExecutableWithTimeout(path, execTimeout)
}

func runExecutableWithTimeout(path string, timeout time.Duration) (stdout, stderr []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	// Put the child in its own process group so a timeout kills the entire
	// process tree; descendants inheriting stdout/stderr cannot keep Wait blocked.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = execWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = runTrackedCommand(cmd)
	return outBuf.Bytes(), errBuf.Bytes(), runErrorAfterDeadline(ctx, err, cmd.ProcessState, timeout)
}

// runErrorAfterDeadline classifies a finished command. A process whose
// ProcessState reports success stays successful only when exec's context
// watcher raced the exit and surfaced context.DeadlineExceeded; other errors
// from a successful exit (such as exec.ErrWaitDelay when an escaped descendant
// still holds the output pipes) are returned unchanged. Only a failed process
// is reclassified as a timeout.
func runErrorAfterDeadline(ctx context.Context, err error, state *os.ProcessState, timeout time.Duration) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	if state != nil && state.Success() {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil
		}
		return err
	}
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("executable timed out after %s", timeout)
	}
	return err
}

func compileAndExpectTrap(t *testing.T, session *driver.Session, program *hir.Program, expect trapExpectation) error {
	t.Helper()
	output, err := compileTestExecutable(t, session, program)
	if err != nil {
		return err
	}
	stdout, stderr, err := runExecutable(output)
	return validateTrapResult(stdout, stderr, err, expect)
}

const panicStderrPrefix = "panic: "

func validateTrapResult(stdout, stderr []byte, err error, expect trapExpectation) error {
	if err == nil {
		return fmt.Errorf("expected trap, but executable exited successfully\n%s", formatOutput(stdout, stderr))
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return fmt.Errorf("run executable: %w\n%s", err, formatOutput(stdout, stderr))
	}
	status, ok := exitErr.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return fmt.Errorf("expected deliberate trap signal (SIGILL or SIGABRT), got exit status %d\n%s",
			exitErr.ExitCode(), formatOutput(stdout, stderr))
	}
	signal := status.Signal()
	if !isDeliberateTrapSignal(signal) {
		return fmt.Errorf("expected deliberate trap signal (SIGILL or SIGABRT), got %s\n%s",
			signal, formatOutput(stdout, stderr))
	}
	if signal == syscall.SIGABRT {
		// SIGABRT can be forged by any process, so a panic test must spell out
		// the exact stderr message it expects via `//@ trap <Go string literal>`.
		if !expect.hasStderr {
			return fmt.Errorf("SIGABRT trap requires an explicit expected panic stderr via `//@ trap <Go string literal>` matching %q, got stderr %q\n%s",
				panicStderrPrefix+"<msg>\n", stderr, formatOutput(stdout, stderr))
		}
		if !hasPanicStderrFormat(stderr) {
			return fmt.Errorf("expected SIGABRT from standard library panic with stderr format %q, got stderr %q\n%s",
				panicStderrPrefix+"<msg>\n", stderr, formatOutput(stdout, stderr))
		}
	}
	if expect.hasStderr && string(stderr) != expect.stderr {
		return fmt.Errorf("stderr mismatch:\ngot:  %q\nwant: %q\n%s",
			string(stderr), expect.stderr, formatOutput(stdout, stderr))
	}
	return nil
}

// isDeliberateTrapSignal accepts only signals produced by deliberate termination:
// llvm.trap (SIGILL) and the standard library panic abort (SIGABRT).
// Crashes such as SIGSEGV/SIGBUS/SIGFPE are test failures, not valid traps.
func isDeliberateTrapSignal(signal syscall.Signal) bool {
	return signal == syscall.SIGILL || signal == syscall.SIGABRT
}

// hasPanicStderrFormat requires the standard library panic format
// `panic: <msg>\n`; SIGABRT alone is not proof of a deliberate panic
// (assertions/heap corruption also abort). Exact stderr matching is still
// required by validateTrapResult for every SIGABRT test.
func hasPanicStderrFormat(stderr []byte) bool {
	if len(stderr) <= len(panicStderrPrefix) || stderr[len(stderr)-1] != '\n' {
		return false
	}
	return bytes.HasPrefix(stderr, []byte(panicStderrPrefix))
}

func formatOutput(stdout, stderr []byte) string {
	return fmt.Sprintf("stdout:\n%s\nstderr:\n%s", stdout, stderr)
}

func formatDiagnostics(diags []report.Diagnostic) string {
	if len(diags) == 0 {
		return "(none)"
	}
	var b strings.Builder
	for i, diag := range diags {
		if i > 0 {
			b.WriteByte('\n')
		}
		line, col := diag.Position.LineCol()
		fmt.Fprintf(
			&b,
			"%d: %s at %d:%d [%d,%d): %s",
			i,
			diag.Code,
			line,
			col,
			diag.Position.Begin,
			diag.Position.End,
			diag.Message,
		)
	}
	return b.String()
}

func formatSpan(src *reader.Source, pos reader.Position) string {
	line, col := pos.LineCol()
	return fmt.Sprintf("%d:%d [%d,%d)", line, col, pos.Begin, pos.End)
}
