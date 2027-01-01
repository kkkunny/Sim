package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestParseArgsOptions(t *testing.T) {
	tests := []struct {
		raw    []string
		stage  string
		format errorFormat
		output string
		target config.Target
		args   []string
	}{
		{
			raw:    []string{"analyze", "main.sim"},
			stage:  "analyze",
			format: formatText,
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"--error-format=json", "analyze", "main.sim"},
			stage:  "analyze",
			format: formatJSON,
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"compile", "--error-format", "json", "main.sim"},
			stage:  "compile",
			format: formatJSON,
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"-o", "out/app", "--opt=0", "compile", "main.sim"},
			stage:  "compile",
			format: formatText,
			output: "out/app",
			target: config.Target{OptLevel: config.OptNone},
			args:   []string{"main.sim"},
		},
		{
			raw:    []string{"compile", "--output=bin/a", "--opt", "3", "--target=x86_64-unknown-linux-gnu", "--cpu=native", "--features=+sse2", "main.sim"},
			stage:  "compile",
			format: formatText,
			output: "bin/a",
			target: config.Target{
				Triple: "x86_64-unknown-linux-gnu", CPU: "native", Features: "+sse2",
				OptLevel: config.OptAggressive,
			},
			args: []string{"main.sim"},
		},
		{
			raw:    []string{"debug", "--error-format=text"},
			stage:  "debug",
			format: formatText,
			args:   nil,
		},
	}
	for _, tt := range tests {
		stage, opts, args, err := parseArgs(tt.raw)
		if err != nil {
			t.Fatalf("parseArgs(%v) error: %v", tt.raw, err)
		}
		if stage != tt.stage || opts.format != tt.format || opts.output != tt.output || opts.target != tt.target {
			t.Errorf("parseArgs(%v) = (%q, %+v), want (%q, %+v)", tt.raw, stage, opts, tt.stage, struct {
				format errorFormat
				output string
				target config.Target
			}{tt.format, tt.output, tt.target})
		}
		if len(args) != len(tt.args) {
			t.Errorf("parseArgs(%v) args = %v, want %v", tt.raw, args, tt.args)
			continue
		}
		for i := range args {
			if args[i] != tt.args[i] {
				t.Errorf("parseArgs(%v) args = %v, want %v", tt.raw, args, tt.args)
				break
			}
		}
	}
}

func TestParseArgsErrors(t *testing.T) {
	tests := []struct {
		raw     []string
		contain string
	}{
		{[]string{}, "missing stage"},
		{[]string{"--unknown", "lex", "main.sim"}, "unknown option"},
		{[]string{"--error-format"}, "requires a value"},
		{[]string{"--error-format=xml", "lex", "main.sim"}, "unknown error format"},
		{[]string{"--opt=9", "compile", "main.sim"}, "unknown optimization level"},
		{[]string{"-o"}, "requires a value"},
		{[]string{"--opt"}, "requires a value"},
		{[]string{"--target"}, "requires a value"},
		{[]string{"--cpu"}, "requires a value"},
		{[]string{"--features"}, "requires a value"},
	}
	for _, tt := range tests {
		_, _, _, err := parseArgs(tt.raw)
		if err == nil {
			t.Errorf("parseArgs(%v) unexpectedly succeeded", tt.raw)
			continue
		}
		if !strings.Contains(err.Error(), tt.contain) {
			t.Errorf("parseArgs(%v) error = %q, want substring %q", tt.raw, err, tt.contain)
		}
		var argErr *argError
		if !errors.As(err, &argErr) || !argErr.showUsage {
			t.Errorf("parseArgs(%v) error should request usage", tt.raw)
		}
	}
}

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func writeSim(t *testing.T, dir, name, source string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunUsageAndArgumentErrors(t *testing.T) {
	dir := t.TempDir()
	valid := writeSim(t, dir, "main.sim", "fn main() {}\n")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no args", nil, "missing stage"},
		{"unknown stage", []string{"frobnicate", valid}, "unknown stage"},
		{"unknown option", []string{"--bogus", "lex", valid}, "unknown option"},
		{"bad format", []string{"--error-format", "xml", "lex", valid}, "unknown error format"},
		{"bad opt", []string{"--opt=4", "compile", valid}, "unknown optimization level"},
		{"missing value", []string{"--output"}, "requires a value"},
		{"lex extra args", []string{"lex", valid, valid}, "lex requires exactly one"},
		{"parse missing arg", []string{"parse"}, "parse requires exactly one"},
		{"analyze missing arg", []string{"analyze"}, "analyze requires exactly one"},
		{"codegen extra args", []string{"codegen", valid, valid}, "codegen requires exactly one"},
		{"compile missing arg", []string{"compile"}, "compile requires exactly one"},
		{"debug extra args", []string{"debug", valid, valid}, "debug takes at most one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d\nstderr:\n%s", code, exitUsage, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout should be empty, got %q", stdout)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr, tt.want)
			}
			if !strings.Contains(stderr, "usage: sim") {
				t.Fatalf("stderr should include usage:\n%s", stderr)
			}
		})
	}
}

func TestRunMissingPathDoesNotLoadSiblingSource(t *testing.T) {
	dir := t.TempDir()
	writeSim(t, dir, "main.sim", "fn main() {}\n")
	missing := filepath.Join(dir, "does_not_exist.sim")
	code, stdout, stderr := runCLI(t, "analyze", missing)
	if code != exitUsage {
		t.Fatalf("analyze missing path exit = %d, want %d\nstderr:\n%s", code, exitUsage, stderr)
	}
	if stdout != "" {
		t.Fatalf("missing path must not dump sibling HIR:\n%s", stdout)
	}
	if !strings.Contains(stderr, "does not exist") || !strings.Contains(stderr, missing) {
		t.Fatalf("stderr = %q, want missing path diagnostic", stderr)
	}
}

func TestRunFileAndDirectoryProjectMode(t *testing.T) {
	dir := t.TempDir()
	mainPath := writeSim(t, dir, "main.sim", "fn main() {}\n")

	code, stdout, stderr := runCLI(t, "analyze", mainPath)
	if code != exitOK {
		t.Fatalf("analyze file exit = %d, stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "fn main") {
		t.Fatalf("analyze file output missing HIR:\n%s", stdout)
	}

	code, dirStdout, stderr := runCLI(t, "analyze", dir)
	if code != exitOK {
		t.Fatalf("analyze directory exit = %d, stderr:\n%s", code, stderr)
	}
	if !strings.Contains(dirStdout, "fn main") {
		t.Fatalf("analyze directory output missing HIR:\n%s", dirStdout)
	}
	if dirStdout != stdout {
		t.Fatalf("file and directory project mode should analyze same package")
	}

	code, stdout, stderr = runCLI(t, "lex", dir)
	if code != exitUsage {
		t.Fatalf("lex directory exit = %d, want %d", code, exitUsage)
	}
	if stdout != "" || !strings.Contains(stderr, "regular .sim file") {
		t.Fatalf("lex directory stdout=%q stderr=%q", stdout, stderr)
	}

	// A directory ending in .sim is still a directory, not a source file.
	dirNamedSim := filepath.Join(t.TempDir(), "project.sim")
	if err := os.MkdirAll(dirNamedSim, 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI(t, "lex", dirNamedSim)
	if code != exitUsage || !strings.Contains(stderr, "directory") {
		t.Fatalf("lex directory named .sim: exit=%d stderr=%q", code, stderr)
	}
}

func TestRunValidatesRegularSimFile(t *testing.T) {
	dir := t.TempDir()
	wrongExt := filepath.Join(dir, "main.txt")
	if err := os.WriteFile(wrongExt, []byte("fn main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI(t, "parse", wrongExt)
	if code != exitUsage || !strings.Contains(stderr, ".sim extension") {
		t.Fatalf("wrong extension: exit=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "lex", filepath.Join(dir, "missing.sim"))
	if code != exitUsage || !strings.Contains(stderr, "does not exist") {
		t.Fatalf("missing source: exit=%d stderr=%q", code, stderr)
	}
}

func TestRunJSONDiagnostics(t *testing.T) {
	dir := t.TempDir()
	source := "fn main() {\n    let a: i32 = true\n    let b: bool = 1\n}\n"
	path := writeSim(t, dir, "bad.sim", source)
	code, stdout, stderr := runCLI(t, "--error-format=json", "analyze", path)
	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d\nstderr:\n%s", code, exitFailure, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty on error, got %q", stdout)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON diagnostics, got %d:\n%s", len(lines), stderr)
	}
	wantRanges := []struct {
		startOffset int
		startLine   int
		startCol    int
		endOffset   int
		endLine     int
		endCol      int
	}{
		{29, 2, 18, 33, 2, 22},
		{52, 3, 19, 53, 3, 20},
	}
	for i, line := range lines {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("diagnostic %d is not JSON: %v\n%s", i, err, line)
		}
		if decoded["severity"] != "error" || decoded["code"] != "type-mismatch" || decoded["category"] != "G2" {
			t.Fatalf("diagnostic %d has unexpected metadata: %+v", i, decoded)
		}
		if decoded["path"] != path {
			t.Fatalf("diagnostic %d path = %v, want %s", i, decoded["path"], path)
		}
		rangeMap := decoded["range"].(map[string]any)
		start := rangeMap["start"].(map[string]any)
		end := rangeMap["end"].(map[string]any)
		want := wantRanges[i]
		if start["offset"] != float64(want.startOffset) || start["line"] != float64(want.startLine) ||
			start["column"] != float64(want.startCol) || end["offset"] != float64(want.endOffset) ||
			end["line"] != float64(want.endLine) || end["column"] != float64(want.endCol) {
			t.Fatalf("diagnostic %d range = %+v, want %+v", i, rangeMap, want)
		}
		labels, ok := decoded["labels"].([]any)
		if !ok || len(labels) == 0 {
			t.Fatalf("diagnostic %d missing labels: %+v", i, decoded["labels"])
		}
		for _, rawLabel := range labels {
			label := rawLabel.(map[string]any)
			if label["path"] != path {
				t.Fatalf("diagnostic %d label path = %v, want %s", i, label["path"], path)
			}
			if _, ok := label["range"].(map[string]any); !ok {
				t.Fatalf("diagnostic %d label missing range: %+v", i, label)
			}
		}
	}
}

func TestRunNestingLimitDiagnosticJSONAndText(t *testing.T) {
	dir := t.TempDir()
	const bangs = 1023
	prefix := "fn main() {\n    let x = "
	source := prefix + strings.Repeat("!", bangs) + "true\n}\n"
	path := writeSim(t, dir, "nesting_limit.sim", source)
	triggerOffset := len(prefix) + bangs - 1
	const line = 2
	column := triggerOffset - len("fn main() {\n") + 1

	code, stdout, stderr := runCLI(t, "--error-format=json", "analyze", path)
	if code != exitFailure {
		t.Fatalf("nesting limit JSON exit = %d, want %d\nstderr:\n%s", code, exitFailure, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty on error, got %q", stdout)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly one JSON diagnostic, got %d:\n%s", len(lines), stderr)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
		t.Fatalf("diagnostic is not JSON: %v\n%s", err, lines[0])
	}
	if decoded["code"] != "nesting-limit" || decoded["category"] != "G1" {
		t.Fatalf("diagnostic metadata = %+v, want nesting-limit / G1", decoded)
	}
	if decoded["path"] != path {
		t.Fatalf("diagnostic path = %v, want %s", decoded["path"], path)
	}
	message, _ := decoded["message"].(string)
	if !strings.Contains(message, "expression nesting exceeds parser limit") {
		t.Fatalf("diagnostic message = %q, want parser nesting limit", message)
	}
	rangeMap, ok := decoded["range"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic missing range: %+v", decoded)
	}
	start, ok := rangeMap["start"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic missing range.start: %+v", rangeMap)
	}
	end, ok := rangeMap["end"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic missing range.end: %+v", rangeMap)
	}
	wantStart := map[string]any{
		"offset": float64(triggerOffset),
		"line":   float64(line),
		"column": float64(column),
	}
	wantEnd := map[string]any{
		"offset": float64(triggerOffset + 1),
		"line":   float64(line),
		"column": float64(column + 1),
	}
	for key, want := range wantStart {
		if start[key] != want {
			t.Errorf("range.start.%s = %v, want %v (trigger token is the last `!`)", key, start[key], want)
		}
	}
	for key, want := range wantEnd {
		if end[key] != want {
			t.Errorf("range.end.%s = %v, want %v (trigger token is the last `!`)", key, end[key], want)
		}
	}

	textCode, textStdout, textStderr := runCLI(t, "analyze", path)
	if textCode != exitFailure {
		t.Fatalf("nesting limit text exit = %d, want %d\nstderr:\n%s", textCode, exitFailure, textStderr)
	}
	if textStdout != "" {
		t.Fatalf("stdout should be empty on error, got %q", textStdout)
	}
	for _, want := range []string{
		fmt.Sprintf("%s:%d:%d: error[nesting-limit]:", path, line, column),
		"expression nesting exceeds parser limit",
		"= category: G1",
	} {
		if !strings.Contains(textStderr, want) {
			t.Errorf("text diagnostic missing %q:\n%s", want, textStderr)
		}
	}
}

func TestRunLongTypeArgCommaListLimitDiagnostic(t *testing.T) {
	dir := t.TempDir()
	var source strings.Builder
	source.WriteString("type T = A::<")
	const argCount = 20000
	for i := 0; i < argCount; i++ {
		if i > 0 {
			source.WriteString(", ")
		}
		source.WriteString("i32")
	}
	source.WriteString(">\n")
	body := source.String()
	path := writeSim(t, dir, "long_type_args.sim", body)

	code, stdout, stderr := runCLI(t, "--error-format=json", "parse", path)
	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d\nstderr:\n%s", code, exitFailure, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout should be empty on error, got %q", stdout)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly one JSON diagnostic, got %d:\n%s", len(lines), stderr)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
		t.Fatalf("diagnostic is not JSON: %v\n%s", err, lines[0])
	}
	if decoded["code"] != "invalid-type-arguments" || decoded["category"] != "G2" {
		t.Fatalf("diagnostic metadata = %+v, want invalid-type-arguments / G2", decoded)
	}
	rangeMap, ok := decoded["range"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic missing range: %+v", decoded)
	}
	start, ok := rangeMap["start"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic missing range.start: %+v", rangeMap)
	}
	end, ok := rangeMap["end"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostic missing range.end: %+v", rangeMap)
	}
	startOffset, startOK := start["offset"].(float64)
	endOffset, endOK := end["offset"].(float64)
	if !startOK || !endOK {
		t.Fatalf("diagnostic offsets are not numeric: start=%+v end=%+v", start, end)
	}
	if startOffset < 0 || endOffset > float64(len(body)) || startOffset >= endOffset {
		t.Fatalf("diagnostic span [%v,%v) is invalid for source length %d", startOffset, endOffset, len(body))
	}

	textCode, textStdout, textStderr := runCLI(t, "parse", path)
	if textCode != exitFailure {
		t.Fatalf("text exit code = %d, want %d\nstderr:\n%s", textCode, exitFailure, textStderr)
	}
	if textStdout != "" {
		t.Fatalf("stdout should be empty on error, got %q", textStdout)
	}
	for _, want := range []string{
		"error[invalid-type-arguments]:",
		"= category: G2",
	} {
		if !strings.Contains(textStderr, want) {
			t.Errorf("text diagnostic missing %q:\n%s", want, textStderr)
		}
	}
}

func TestRunRelativeFilePathDiagnosticsUseAbsolutePath(t *testing.T) {
	cases := []struct {
		name   string
		stage  string
		source string
	}{
		{name: "lex", stage: "lex", source: "fn main() { # }\n"},
		{name: "parse", stage: "parse", source: "fn main() { # }\n"},
		{name: "analyze", stage: "analyze", source: "fn main() {\n    let x: i32 = true\n}\n"},
	}
	for _, tc := range cases {
		for _, format := range []string{"text", "json"} {
			t.Run(tc.name+"_"+format, func(t *testing.T) {
				dir := t.TempDir()
				absPath := writeSim(t, dir, "relative.sim", tc.source)
				t.Chdir(dir)

				args := []string{tc.stage, "relative.sim"}
				if format == "json" {
					args = append([]string{"--error-format=json"}, args...)
				}
				code, _, stderr := runCLI(t, args...)
				if code != exitFailure {
					t.Fatalf("%s %s exit = %d, want %d\nstderr:\n%s", tc.stage, format, code, exitFailure, stderr)
				}
				if format == "text" {
					if !strings.HasPrefix(stderr, absPath+":") {
						t.Fatalf("text diagnostic path should be absolute %q:\n%s", absPath, stderr)
					}
					if strings.HasPrefix(stderr, "relative.sim:") || strings.Contains(stderr, "\nrelative.sim:") {
						t.Fatalf("text diagnostic leaked relative path:\n%s", stderr)
					}
					return
				}
				lines := strings.Split(strings.TrimSpace(stderr), "\n")
				if len(lines) == 0 || lines[0] == "" {
					t.Fatalf("expected JSON diagnostics, got %q", stderr)
				}
				for i, line := range lines {
					var decoded map[string]any
					if err := json.Unmarshal([]byte(line), &decoded); err != nil {
						t.Fatalf("diagnostic %d is not JSON: %v\n%s", i, err, line)
					}
					if decoded["path"] != absPath {
						t.Fatalf("diagnostic %d path = %v, want %s", i, decoded["path"], absPath)
					}
					labels, _ := decoded["labels"].([]any)
					for j, rawLabel := range labels {
						label := rawLabel.(map[string]any)
						if label["path"] != absPath {
							t.Fatalf("diagnostic %d label %d path = %v, want %s", i, j, label["path"], absPath)
						}
					}
				}
			})
		}
	}
}

func TestPrintDiagnosticsRendersWarningsAndExitZero(t *testing.T) {
	src := reader.New("warn.sim", []byte("fn main() {}\n"))
	reporter := report.NewReporter()
	reporter.Warning(src.Position(0, 2), report.UnusedLocal, "unused test warning")

	var out, errOut bytes.Buffer
	c := &cli{stdout: &out, stderr: &errOut}
	if code := c.handleDiagnostics(reporter, formatText); code != exitOK {
		t.Fatalf("warning-only exit code = %d, want %d\nstderr:\n%s", code, exitOK, errOut.String())
	}
	if !strings.Contains(errOut.String(), "warning[unused-local]: unused test warning") {
		t.Fatalf("warning was not rendered:\n%s", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := c.handleDiagnostics(reporter, formatJSON); code != exitOK {
		t.Fatalf("warning-only JSON exit code = %d", code)
	}
	var decoded map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(errOut.Bytes()), &decoded); err != nil {
		t.Fatalf("JSON warning output invalid: %v\n%s", err, errOut.String())
	}
	if decoded["severity"] != "warning" || decoded["code"] != "unused-local" {
		t.Fatalf("unexpected warning JSON: %+v", decoded)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestHandleDiagnosticsReturnsFailureOnWriteError(t *testing.T) {
	src := reader.New("bad.sim", []byte("fn main() {}\n"))
	reporter := report.NewReporter()
	reporter.Error(src.Position(0, 2), report.TypeMismatch, "bad")
	c := &cli{stdout: &bytes.Buffer{}, stderr: failingWriter{}}
	if code := c.handleDiagnostics(reporter, formatText); code != exitFailure {
		t.Fatalf("exit code = %d, want %d", code, exitFailure)
	}
}

func TestRunDumpWriteFailureExitsFailure(t *testing.T) {
	dir := t.TempDir()
	valid := writeSim(t, dir, "main.sim", "fn main() {}\n")
	for _, stage := range []string{"parse", "analyze"} {
		t.Run(stage, func(t *testing.T) {
			var stderr bytes.Buffer
			c := &cli{stdout: failingWriter{}, stderr: &stderr}
			code := c.run([]string{stage, valid})
			if code != exitFailure {
				t.Fatalf("%s dump write failure exit = %d, want %d\nstderr:\n%s", stage, code, exitFailure, stderr.String())
			}
			if !strings.Contains(stderr.String(), "write failed") {
				t.Fatalf("%s dump write failure stderr = %q, want writer error", stage, stderr.String())
			}
		})
	}
}

func TestProcessExitCode(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command("sh", "-c", "exit 7")
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected ExitError, got %v", err)
	}
	if got := processExitCode(exitErr.ProcessState); got != 7 {
		t.Fatalf("exit code = %d, want 7", got)
	}

	cmd = exec.Command("sh", "-c", "kill -TERM $$")
	err = cmd.Run()
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected ExitError for signaled process, got %v", err)
	}
	if got := processExitCode(exitErr.ProcessState); got != 128+int(syscall.SIGTERM) {
		t.Fatalf("signal exit code = %d, want %d", got, 128+int(syscall.SIGTERM))
	}
}

func TestRunDebugPropagatesChildExitStatus(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	path := writeSim(t, dir, "exit.sim", `@import(_exit)
fn c_exit(code: i32) -> unit

fn main() {
    c_exit(7)
}
`)
	code, _, stderr := runCLI(t, "debug", path)
	if code != 7 {
		t.Fatalf("debug exit code = %d, want 7\nstderr:\n%s", code, stderr)
	}
}

func TestRunDebugRunsInTempDirectory(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir := t.TempDir()
	path := writeSim(t, dir, "cwd.sim", `@import(getcwd)
fn c_getcwd(buf: &mut [1024]u8, size: usize) -> unit
@import(puts)
fn c_puts(s: &[1024]u8) -> i32

fn main() {
    let mut buf: [1024]u8
    c_getcwd(&mut buf, 1024)
    let _ = c_puts(&buf)
}
`)
	code, stdout, stderr := runCLI(t, "debug", path)
	if code != exitOK {
		t.Fatalf("debug exit code = %d, want %d\nstderr:\n%s", code, exitOK, stderr)
	}
	cwd := strings.TrimSpace(stdout)
	if filepath.Dir(cwd) != filepath.Clean(tmp) || !strings.HasPrefix(filepath.Base(cwd), "sim-debug-") {
		t.Fatalf("debug child cwd = %q, want a sim-debug-* directory inside %q", cwd, tmp)
	}
}

func TestRunDebugRelativeTMPDIR(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	parent := t.TempDir()
	sourceDir := t.TempDir()
	tmp := filepath.Join(parent, "relative-tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	path := writeSim(t, sourceDir, "cwd.sim", `@import(getcwd)
fn c_getcwd(buf: &mut [1024]u8, size: usize) -> unit
@import(puts)
fn c_puts(s: &[1024]u8) -> i32

fn main() {
    let mut buf: [1024]u8
    c_getcwd(&mut buf, 1024)
    let _ = c_puts(&buf)
}
`)
	t.Chdir(parent)
	t.Setenv("TMPDIR", "relative-tmp")

	code, stdout, stderr := runCLI(t, "debug", path)
	if code != exitOK {
		t.Fatalf("debug exit code = %d, want %d\nstderr:\n%s", code, exitOK, stderr)
	}
	cwd := strings.TrimSpace(stdout)
	if !filepath.IsAbs(cwd) {
		t.Fatalf("debug child cwd = %q, want absolute path", cwd)
	}
	if filepath.Dir(cwd) != tmp || !strings.HasPrefix(filepath.Base(cwd), "sim-debug-") {
		t.Fatalf("debug child cwd = %q, want a sim-debug-* directory inside %q", cwd, tmp)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "sim-debug-") || strings.HasPrefix(entry.Name(), "sim-compile-") {
			t.Fatalf("temporary directory leaked after debug success: %s", entry.Name())
		}
	}
}

func TestRunDebugRelativeTMPDIRCleansTempDirOnChildFailure(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	parent := t.TempDir()
	sourceDir := t.TempDir()
	tmp := filepath.Join(parent, "relative-tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	path := writeSim(t, sourceDir, "exit.sim", `@import(_exit)
fn c_exit(code: i32) -> unit

fn main() {
    c_exit(7)
}
`)
	t.Chdir(parent)
	t.Setenv("TMPDIR", "relative-tmp")

	code, _, stderr := runCLI(t, "debug", path)
	if code != 7 {
		t.Fatalf("debug exit code = %d, want 7\nstderr:\n%s", code, stderr)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "sim-debug-") || strings.HasPrefix(entry.Name(), "sim-compile-") {
			t.Fatalf("temporary directory leaked after debug child failure: %s", entry.Name())
		}
	}
}

func TestRunDebugCleansTempDirOnCompileFailure(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	path := writeSim(t, dir, "broken_link.sim", `@import(no_such_symbol_for_sim_debug_test)
fn missing() -> i32

fn main() {
    let x: i32 = missing()
    x;
    {}
}
`)
	code, _, stderr := runCLI(t, "debug", path)
	if code == exitOK {
		t.Fatalf("debug should fail when linking unresolved symbol")
	}
	if !strings.Contains(stderr, "compile failed") {
		t.Fatalf("stderr should mention compile failure:\n%s", stderr)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "sim-debug-") || strings.HasPrefix(entry.Name(), "sim-compile-") {
			t.Fatalf("temporary directory leaked after failure: %s", entry.Name())
		}
	}
}
