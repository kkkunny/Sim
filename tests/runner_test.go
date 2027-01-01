package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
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
	spanOpen      = "⟦"
	spanClose     = "⟧"
	execTimeout   = 10 * time.Second
	execWaitDelay = time.Second
)

type sourceSpan struct {
	file  string
	begin int
	end   int
}

type testCase struct {
	source        []byte
	spans         []sourceSpan
	run           bool
	trap          bool
	hasTrapStderr bool
	trapStderr    string
	codes         []report.Code
	projectDir    string
	hasOutput     bool
	output        string
}

type trapExpectation struct {
	hasStderr bool
	stderr    string
}

func (tc testCase) trapExpectation() trapExpectation {
	return trapExpectation{hasStderr: tc.hasTrapStderr, stderr: tc.trapStderr}
}

func TestSpec(t *testing.T) {
	for _, path := range discoverTests(t) {
		rel := filepath.ToSlash(path)
		t.Run(rel, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read test: %v", err)
			}
			tc, err := parseTestCase(path, raw)
			if err != nil {
				t.Fatalf("parse test file: %v", err)
			}
			if tc.projectDir != "" {
				runProjectTest(t, path, tc)
				return
			}

			session, program, diags := check(path, tc.source)
			if tc.run || tc.trap {
				if len(diags) != 0 {
					t.Fatalf("expected successful compilation, got diagnostics:\n%s", formatDiagnostics(diags))
				}
				if tc.trap {
					if err := compileAndExpectTrap(t, session, program, tc.trapExpectation()); err != nil {
						t.Fatal(err)
					}
					return
				}
				if err := compileAndRun(t, session, program, tc); err != nil {
					t.Fatal(err)
				}
				return
			}

			if len(diags) != len(tc.codes) {
				t.Fatalf("expected %d diagnostics, got %d:\n%s", len(tc.codes), len(diags), formatDiagnostics(diags))
			}
			src := reader.New(path, tc.source)
			for i, code := range tc.codes {
				diag := diags[i]
				span := tc.spans[i]
				if diag.Position.Source == nil {
					t.Fatalf("diagnostic %d has nil source, want %s:\n%s", i, path, formatDiagnostics(diags))
				}
				if got := diag.Position.Source.Path(); got != path {
					t.Fatalf("diagnostic %d source path = %q, want %q:\n%s", i, got, path, formatDiagnostics(diags))
				}
				if diag.Code != code {
					t.Fatalf("diagnostic %d code = %s, want %s:\n%s", i, diag.Code, code, formatDiagnostics(diags))
				}
				if diag.Position.Begin != span.begin || diag.Position.End != span.end {
					t.Fatalf(
						"diagnostic %d %s span = %s, want %s:\n%s",
						i,
						diag.Code,
						formatSpan(src, diag.Position),
						formatSpan(src, reader.Position{Source: src, Begin: span.begin, End: span.end}),
						formatDiagnostics(diags),
					)
				}
			}
		})
	}
}

func TestFeatureDirectoriesHavePositiveNegativeAndBoundaryTests(t *testing.T) {
	dirs := make(map[string][]string)
	for _, path := range discoverTests(t) {
		dir := filepath.ToSlash(filepath.Dir(path))
		dirs[dir] = append(dirs[dir], filepath.Base(path))
	}
	for dir, files := range dirs {
		var hasPositive, hasNegative, hasBoundary bool
		for _, file := range files {
			switch {
			case strings.HasPrefix(file, "ok_edge_"):
				hasPositive = true
				hasBoundary = true
			case strings.HasPrefix(file, "err_edge_"):
				hasNegative = true
				hasBoundary = true
			case strings.HasPrefix(file, "ok_"):
				hasPositive = true
			case strings.HasPrefix(file, "err_"):
				hasNegative = true
			}
		}
		if !hasPositive {
			t.Errorf("%s: missing ok_* positive test", dir)
		}
		if !hasNegative {
			t.Errorf("%s: missing err_* negative test", dir)
		}
		if !hasBoundary {
			t.Errorf("%s: missing ok_edge_* or err_edge_* boundary test", dir)
		}
	}
}

func discoverTests(t *testing.T) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".sim" {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		t.Fatalf("discover tests: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no .sim tests found")
	}
	return paths
}

func parseTestCase(path string, raw []byte) (testCase, error) {
	hasContent, hasExpectation, directives, headerEnd, err := parseHeader(path, raw)
	if err != nil {
		return testCase{}, err
	}
	if !hasContent {
		return testCase{}, fmt.Errorf("missing '// 测试内容：' comment")
	}
	if !hasExpectation {
		return testCase{}, fmt.Errorf("missing '// 期望：' comment")
	}

	var tc testCase
	for _, directive := range directives {
		fields := strings.Fields(directive)
		if len(fields) == 0 {
			return testCase{}, fmt.Errorf("empty //@ directive")
		}
		name := fields[0]
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(directive), name))
		switch name {
		case "run":
			if rest != "" {
				return testCase{}, fmt.Errorf("//@ run does not take arguments")
			}
			if tc.run {
				return testCase{}, fmt.Errorf("duplicate //@ run")
			}
			tc.run = true
		case "trap":
			if tc.trap {
				return testCase{}, fmt.Errorf("duplicate //@ trap")
			}
			tc.trap = true
			if rest != "" {
				if rest[0] != '"' && rest[0] != '`' {
					return testCase{}, fmt.Errorf("//@ trap optional argument must be a quoted string literal (double-quoted or raw backtick)")
				}
				value, err := strconv.Unquote(rest)
				if err != nil {
					return testCase{}, fmt.Errorf("invalid //@ trap string literal: %v", err)
				}
				tc.hasTrapStderr = true
				tc.trapStderr = value
			}
		case "error":
			args := strings.Fields(rest)
			if len(args) != 1 {
				return testCase{}, fmt.Errorf("//@ error requires exactly one diagnostic code")
			}
			tc.codes = append(tc.codes, report.Code(args[0]))
		case "project":
			args := strings.Fields(rest)
			if len(args) != 1 {
				return testCase{}, fmt.Errorf("//@ project requires exactly one fixture directory")
			}
			if tc.projectDir != "" {
				return testCase{}, fmt.Errorf("duplicate //@ project")
			}
			tc.projectDir = args[0]
		case "output":
			if tc.hasOutput {
				return testCase{}, fmt.Errorf("duplicate //@ output")
			}
			if rest == "" || (rest[0] != '"' && rest[0] != '`') {
				return testCase{}, fmt.Errorf("//@ output requires a quoted string literal (double-quoted or raw backtick)")
			}
			value, err := strconv.Unquote(rest)
			if err != nil {
				return testCase{}, fmt.Errorf("invalid //@ output string literal: %v", err)
			}
			tc.hasOutput = true
			tc.output = value
		default:
			return testCase{}, fmt.Errorf("unknown directive %q", name)
		}
	}

	if tc.run && tc.trap {
		return testCase{}, fmt.Errorf("//@ run cannot be combined with //@ trap")
	}
	if (tc.run || tc.trap) && len(tc.codes) != 0 {
		return testCase{}, fmt.Errorf("//@ run/trap cannot be combined with //@ error")
	}
	if tc.hasOutput && !tc.run {
		return testCase{}, fmt.Errorf("//@ output requires //@ run (stdout is only checked for //@ run tests)")
	}
	if !tc.run && !tc.trap && len(tc.codes) == 0 {
		return testCase{}, fmt.Errorf("missing //@ run, //@ trap or //@ error directive")
	}

	base := filepath.Base(path)
	switch {
	case strings.HasPrefix(base, "ok_"):
		if !tc.run && !tc.trap {
			return testCase{}, fmt.Errorf("%s must use //@ run or //@ trap", base)
		}
	case strings.HasPrefix(base, "err_"):
		if len(tc.codes) == 0 {
			return testCase{}, fmt.Errorf("%s must use //@ error", base)
		}
	default:
		return testCase{}, fmt.Errorf("%s must start with ok_ or err_", base)
	}

	// Span markers are only meaningful in source lines after the test header;
	// markers inside header comments or directives are neither stripped nor counted.
	source, spans, err := stripSpansFrom(raw, headerEnd)
	if err != nil {
		return testCase{}, err
	}
	if tc.projectDir != "" {
		if len(spans) != 0 {
			return testCase{}, fmt.Errorf("project test manifest must not contain span markers")
		}
		tc.source = source
		return tc, nil
	}
	if tc.run || tc.trap {
		if len(spans) != 0 {
			return testCase{}, fmt.Errorf("ok_* test must not contain span markers")
		}
	} else if len(spans) != len(tc.codes) {
		return testCase{}, fmt.Errorf(
			"expected one span marker per //@ error directive (%d), found %d",
			len(tc.codes), len(spans),
		)
	}
	tc.source = source
	tc.spans = spans
	return tc, nil
}

func parseHeader(path string, raw []byte) (hasContent, hasExpectation bool, directives []string, headerEnd int, err error) {
	lines := strings.Split(string(raw), "\n")
	consumed := 0
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\r")
		if strings.HasPrefix(line, "//@") {
			directive := strings.TrimSpace(strings.TrimPrefix(line, "//@"))
			rest := directiveArgument(directive)
			if strings.HasPrefix(rest, "`") && !strings.Contains(rest[1:], "`") {
				var b strings.Builder
				b.WriteString(directive)
				closed := false
				for i+1 < len(lines) {
					i++
					next := strings.TrimSuffix(lines[i], "\r")
					b.WriteByte('\n')
					b.WriteString(next)
					if strings.Contains(next, "`") {
						closed = true
						break
					}
				}
				if !closed {
					return false, false, nil, 0, fmt.Errorf("%s: unterminated raw string literal in //@ directive", path)
				}
				directive = b.String()
			}
			directives = append(directives, directive)
			consumed = i + 1
			continue
		}
		if strings.HasPrefix(line, "// 测试内容：") {
			hasContent = true
			consumed = i + 1
			continue
		}
		if strings.HasPrefix(line, "// 期望：") {
			hasExpectation = true
			consumed = i + 1
			continue
		}
		if strings.HasPrefix(line, "//") || strings.TrimSpace(line) == "" {
			consumed = i + 1
			continue
		}
		break
	}
	if len(directives) == 0 {
		return false, false, nil, 0, fmt.Errorf("%s: missing //@ directive in header", path)
	}
	return hasContent, hasExpectation, directives, offsetAfterLines(raw, consumed), nil
}

func offsetAfterLines(raw []byte, count int) int {
	offset := 0
	for line := 0; line < count && offset < len(raw); line++ {
		next := bytes.IndexByte(raw[offset:], '\n')
		if next < 0 {
			return len(raw)
		}
		offset += next + 1
	}
	return offset
}

func directiveArgument(directive string) string {
	fields := strings.Fields(directive)
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(directive), fields[0]))
}

func stripSpans(raw []byte) ([]byte, []sourceSpan, error) {
	return stripSpansFrom(raw, 0)
}

func stripSpansFrom(raw []byte, start int) ([]byte, []sourceSpan, error) {
	if start < 0 {
		start = 0
	}
	if start > len(raw) {
		start = len(raw)
	}
	var out bytes.Buffer
	out.Write(raw[:start])
	var spans []sourceSpan
	open := -1
	for i := start; i < len(raw); {
		switch {
		case bytes.HasPrefix(raw[i:], []byte(spanOpen)):
			if open >= 0 {
				return nil, nil, fmt.Errorf("nested span marker")
			}
			open = out.Len()
			i += len(spanOpen)
		case bytes.HasPrefix(raw[i:], []byte(spanClose)):
			if open < 0 {
				return nil, nil, fmt.Errorf("unmatched closing span marker")
			}
			spans = append(spans, sourceSpan{begin: open, end: out.Len()})
			open = -1
			i += len(spanClose)
		default:
			out.WriteByte(raw[i])
			i++
		}
	}
	if open >= 0 {
		return nil, nil, fmt.Errorf("unclosed span marker")
	}
	return out.Bytes(), spans, nil
}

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
	err = cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), runErrorAfterDeadline(ctx, err, timeout)
}

// runErrorAfterDeadline only synthesizes a timeout error when the command
// actually failed. A process that exits successfully as the deadline passes
// must retain its successful result.
func runErrorAfterDeadline(ctx context.Context, err error, timeout time.Duration) error {
	if err != nil && ctx.Err() == context.DeadlineExceeded {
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

func runProjectTest(t *testing.T, testPath string, tc testCase) {
	t.Helper()
	fixtureRoot := filepath.Join(filepath.Dir(testPath), tc.projectDir)
	tempRoot := t.TempDir()
	expectedByFile := make(map[string][]sourceSpan)
	totalSpans := 0
	err := filepath.WalkDir(fixtureRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".sim" {
			return nil
		}
		rel, err := filepath.Rel(fixtureRoot, path)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		clean, spans, err := stripSpans(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if tc.run || tc.trap {
			if len(spans) != 0 {
				return fmt.Errorf("%s: ok_* project test must not contain span markers", rel)
			}
		} else {
			for _, sp := range spans {
				expectedByFile[filepath.ToSlash(rel)] = append(expectedByFile[filepath.ToSlash(rel)], sourceSpan{
					file:  filepath.ToSlash(rel),
					begin: sp.begin,
					end:   sp.end,
				})
			}
			totalSpans += len(spans)
		}
		dst := filepath.Join(tempRoot, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, clean, 0o644)
	})
	if err != nil {
		t.Fatalf("prepare project fixture: %v", err)
	}
	if !tc.run && !tc.trap && totalSpans != len(tc.codes) {
		t.Fatalf("expected one span marker per //@ error directive (%d), found %d", len(tc.codes), totalSpans)
	}

	session := driver.New(config.Options{ProjectRoot: tempRoot})
	program := session.LoadProgram()
	diags := session.Reporter().Diagnostics()
	if tc.run || tc.trap {
		if len(diags) != 0 {
			t.Fatalf("expected successful compilation, got diagnostics:\n%s", formatDiagnostics(diags))
		}
		if tc.trap {
			if err := compileAndExpectTrap(t, session, program, tc.trapExpectation()); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := compileAndRun(t, session, program, tc); err != nil {
			t.Fatal(err)
		}
		return
	}

	if len(diags) != len(tc.codes) {
		t.Fatalf("expected %d diagnostics, got %d:\n%s", len(tc.codes), len(diags), formatDiagnostics(diags))
	}
	usedByFile := make(map[string]int)
	for i, code := range tc.codes {
		diag := diags[i]
		if diag.Code != code {
			t.Fatalf("diagnostic %d code = %s, want %s:\n%s", i, diag.Code, code, formatDiagnostics(diags))
		}
		rel, err := filepath.Rel(tempRoot, diag.Position.Source.Path())
		if err != nil {
			t.Fatalf("diagnostic %d source path: %v", i, err)
		}
		rel = filepath.ToSlash(rel)
		spans := expectedByFile[rel]
		idx := usedByFile[rel]
		if idx >= len(spans) {
			t.Fatalf("diagnostic %d in %s has no remaining expected span", i, rel)
		}
		want := spans[idx]
		usedByFile[rel] = idx + 1
		if diag.Position.Begin != want.begin || diag.Position.End != want.end {
			t.Fatalf("diagnostic %d %s in %s span = [%d,%d), want [%d,%d)",
				i, diag.Code, rel, diag.Position.Begin, diag.Position.End, want.begin, want.end)
		}
	}
	for rel, spans := range expectedByFile {
		if usedByFile[rel] != len(spans) {
			t.Fatalf("%s: used %d span markers, expected %d", rel, usedByFile[rel], len(spans))
		}
	}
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

func TestParseTestCaseOutputDirective(t *testing.T) {
	raw := []byte(`// 测试内容：output directive
// 期望：capture exact stdout
//@ run
//@ output "a\nb\n"
fn main() {}
`)
	tc, err := parseTestCase("ok_output.sim", raw)
	if err != nil {
		t.Fatalf("parseTestCase: %v", err)
	}
	if !tc.hasOutput || tc.output != "a\nb\n" {
		t.Fatalf("output directive = (%v, %q), want (true, %q)", tc.hasOutput, tc.output, "a\nb\n")
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "unquoted output",
			raw:  "// 测试内容：x\n// 期望：y\n//@ run\n//@ output hello\nfn main() {}\n",
			want: "quoted string literal",
		},
		{
			name: "duplicate output",
			raw:  "// 测试内容：x\n// 期望：y\n//@ run\n//@ output \"a\"\n//@ output \"b\"\nfn main() {}\n",
			want: "duplicate //@ output",
		},
		{
			name: "output without run",
			raw:  "// 测试内容：x\n// 期望：y\n//@ error type-mismatch\n//@ output \"a\"\n",
			want: "requires //@ run",
		},
		{
			name: "output with trap",
			raw:  "// 测试内容：x\n// 期望：y\n//@ trap\n//@ output \"a\"\nfn main() {}\n",
			want: "requires //@ run",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseTestCase("ok_output.sim", []byte(tt.raw))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseTestCase error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestStripSpansIgnoresMarkersInHeaderAndDirectives(t *testing.T) {
	raw := []byte("// 测试内容：⟦header-only⟧\n// 期望：header markers are ignored\n//@ error type-mismatch\nfn main() {\n    let x: i32 = ⟦true⟧\n}\n")
	tc, err := parseTestCase("err_header_marker.sim", raw)
	if err != nil {
		t.Fatalf("parseTestCase: %v", err)
	}
	if len(tc.spans) != 1 {
		t.Fatalf("spans = %+v, want only the source marker", tc.spans)
	}
	wantBegin := bytes.Index(tc.source, []byte("true"))
	if tc.spans[0].begin != wantBegin || tc.spans[0].end != wantBegin+len("true") {
		t.Fatalf("span = %+v, want [%d,%d)", tc.spans[0], wantBegin, wantBegin+len("true"))
	}
	if !bytes.Contains(tc.source, []byte("⟦header-only⟧")) {
		t.Fatalf("header marker was stripped from source:\n%s", tc.source)
	}

	onlyHeader := []byte("// 测试内容：⟦ignored⟧\n// 期望：header markers are not spans\n//@ error type-mismatch\nfn main() {}\n")
	if _, err := parseTestCase("err_header_only.sim", onlyHeader); err == nil || !strings.Contains(err.Error(), "found 0") {
		t.Fatalf("header-only marker error = %v, want found 0 spans", err)
	}

	directive := []byte("// 测试内容：marker in directive\n// 期望：directive markers are literal\n//@ run\n//@ output \"⟦ok⟧\"\nfn main() {}\n")
	runCase, err := parseTestCase("ok_directive_marker.sim", directive)
	if err != nil {
		t.Fatalf("parseTestCase directive marker: %v", err)
	}
	if !runCase.hasOutput || runCase.output != "⟦ok⟧" {
		t.Fatalf("directive output = (%v, %q), want literal marker output", runCase.hasOutput, runCase.output)
	}
}

func TestRunErrorAfterDeadlineDoesNotOverrideSuccess(t *testing.T) {
	timeout := time.Second
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if err := runErrorAfterDeadline(expired, nil, timeout); err != nil {
		t.Fatalf("successful run at expired deadline returned %v, want nil", err)
	}
	runErr := errors.New("exit status 1")
	if err := runErrorAfterDeadline(expired, runErr, timeout); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("failed run at expired deadline = %v, want timeout error", err)
	}
	if err := runErrorAfterDeadline(context.Background(), runErr, timeout); !errors.Is(err, runErr) {
		t.Fatalf("failed run before deadline = %v, want original error", err)
	}
}

func TestRunExecutableWithTimeoutSuccessfulProcess(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	script := writeExecutableScript(t, "printf 'ok\\n'\n")
	stdout, stderr, err := runExecutableWithTimeout(script, time.Second)
	if err != nil {
		t.Fatalf("runExecutableWithTimeout: %v", err)
	}
	if string(stdout) != "ok\n" || len(stderr) != 0 {
		t.Fatalf("stdout=%q stderr=%q, want ok and empty stderr", stdout, stderr)
	}
}

func TestIsDeliberateTrapSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGILL, syscall.SIGABRT} {
		if !isDeliberateTrapSignal(sig) {
			t.Errorf("%s should be accepted as deliberate trap", sig)
		}
	}
	for _, sig := range []syscall.Signal{syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGFPE, syscall.SIGTERM, syscall.SIGKILL} {
		if isDeliberateTrapSignal(sig) {
			t.Errorf("%s must be rejected as non-deliberate crash", sig)
		}
	}
}

func TestParseTestCaseOutputRawStringDirective(t *testing.T) {
	raw := []byte("// 测试内容：raw output\n// 期望：raw string keeps backslashes\n//@ run\n//@ output `line1\\n\"quoted\"`\nfn main() {}\n")
	tc, err := parseTestCase("ok_output.sim", raw)
	if err != nil {
		t.Fatalf("parseTestCase: %v", err)
	}
	want := "line1\\n\"quoted\""
	if !tc.hasOutput || tc.output != want {
		t.Fatalf("output directive = (%v, %q), want (true, %q)", tc.hasOutput, tc.output, want)
	}
	bad := []byte("// 测试内容：x\n// 期望：y\n//@ run\n//@ output 'x'\nfn main() {}\n")
	if _, err := parseTestCase("ok_output.sim", bad); err == nil || !strings.Contains(err.Error(), "quoted string literal") {
		t.Fatalf("single-quoted output error = %v, want quoted string literal", err)
	}
}

func TestParseTestCaseMultilineRawOutputDirective(t *testing.T) {
	raw := []byte("// 测试内容：multiline raw output\n// 期望：raw string spans lines\n//@ run\n//@ output `line1\nline2\n`\nfn main() {}\n")
	tc, err := parseTestCase("ok_output.sim", raw)
	if err != nil {
		t.Fatalf("parseTestCase: %v", err)
	}
	want := "line1\nline2\n"
	if !tc.hasOutput || tc.output != want {
		t.Fatalf("output directive = (%v, %q), want (true, %q)", tc.hasOutput, tc.output, want)
	}

	unclosed := []byte("// 测试内容：x\n// 期望：y\n//@ run\n//@ output `line1\nfn main() {}\n")
	if _, err := parseTestCase("ok_output.sim", unclosed); err == nil || !strings.Contains(err.Error(), "unterminated raw string") {
		t.Fatalf("unclosed raw output error = %v, want unterminated raw string", err)
	}
}

func TestParseTestCaseTrapDirective(t *testing.T) {
	raw := []byte("// 测试内容：trap\n// 期望：panic message\n//@ trap \"panic: boom\\n\"\nfn main() {}\n")
	tc, err := parseTestCase("ok_panic.sim", raw)
	if err != nil {
		t.Fatalf("parseTestCase: %v", err)
	}
	if !tc.trap || !tc.hasTrapStderr || tc.trapStderr != "panic: boom\n" {
		t.Fatalf("trap directive = (%v, %v, %q), want (true, true, %q)", tc.trap, tc.hasTrapStderr, tc.trapStderr, "panic: boom\n")
	}

	rawMultiline := []byte("// 测试内容：trap\n// 期望：raw panic message\n//@ trap `panic: boom\n`\nfn main() {}\n")
	tc, err = parseTestCase("ok_panic.sim", rawMultiline)
	if err != nil {
		t.Fatalf("parseTestCase raw trap: %v", err)
	}
	if !tc.trap || !tc.hasTrapStderr || tc.trapStderr != "panic: boom\n" {
		t.Fatalf("raw trap directive = (%v, %v, %q), want (true, true, %q)", tc.trap, tc.hasTrapStderr, tc.trapStderr, "panic: boom\n")
	}

	rawBare := []byte("// 测试内容：trap\n// 期望：sigill trap\n//@ trap\nfn main() {}\n")
	tc, err = parseTestCase("ok_trap.sim", rawBare)
	if err != nil {
		t.Fatalf("parseTestCase bare trap: %v", err)
	}
	if !tc.trap || tc.hasTrapStderr {
		t.Fatalf("bare trap directive = (%v, %v), want (true, false)", tc.trap, tc.hasTrapStderr)
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "unquoted trap message",
			raw:  "// 测试内容：x\n// 期望：y\n//@ trap boom\nfn main() {}\n",
			want: "quoted string literal",
		},
		{
			name: "duplicate trap",
			raw:  "// 测试内容：x\n// 期望：y\n//@ trap\n//@ trap\nfn main() {}\n",
			want: "duplicate //@ trap",
		},
		{
			name: "invalid trap string",
			raw:  "// 测试内容：x\n// 期望：y\n//@ trap \"unterminated\nfn main() {}\n",
			want: "invalid //@ trap string literal",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseTestCase("ok_panic.sim", []byte(tt.raw))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseTestCase error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestCheckRunOutputMismatch(t *testing.T) {
	tc := testCase{hasOutput: true, output: "want\n"}
	if err := checkRunOutput([]byte("got\n"), tc); err == nil || !strings.Contains(err.Error(), "stdout mismatch") {
		t.Fatalf("mismatch error = %v, want stdout mismatch", err)
	}
	if err := checkRunOutput([]byte("want\n"), tc); err != nil {
		t.Fatalf("matching output rejected: %v", err)
	}
	if err := checkRunOutput([]byte("anything"), testCase{}); err != nil {
		t.Fatalf("unchecked output rejected: %v", err)
	}
}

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
		{name: "sigill with unexpected stderr rejected", body: "kill -ILL $$\n", expect: trapExpectation{hasStderr: true, stderr: "unexpected\n"}, wantErr: "stderr mismatch"},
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
