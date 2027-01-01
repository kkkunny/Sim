package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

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

func TestProjectFixtureMarkerPolicy(t *testing.T) {
	fixtureRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(fixtureRoot, "main.sim"), []byte("// 测试内容：⟦fixture-header⟧\nfn main() {\n    let x: i32 = ⟦true⟧\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	expected, total, err := copyProjectFixture(fixtureRoot, dest, false)
	if err != nil {
		t.Fatalf("copyProjectFixture: %v", err)
	}
	if total != 2 {
		t.Fatalf("total spans = %d, want 2", total)
	}
	spans := expected["main.sim"]
	if len(spans) != 2 {
		t.Fatalf("main.sim spans = %+v, want 2", spans)
	}
	clean, err := os.ReadFile(filepath.Join(dest, "main.sim"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(clean, []byte(spanOpen)) || bytes.Contains(clean, []byte(spanClose)) {
		t.Fatalf("fixture markers were not stripped:\n%s", clean)
	}
	if !bytes.Contains(clean, []byte("// 测试内容：fixture-header\n")) {
		t.Fatalf("fixture header comment was not preserved in stripped source:\n%s", clean)
	}

	rejectedDest := t.TempDir()
	if _, _, err := copyProjectFixture(fixtureRoot, rejectedDest, true); err == nil || !strings.Contains(err.Error(), "must not contain span markers") {
		t.Fatalf("forbid-spans error = %v, want must not contain span markers", err)
	}

	// Manifest header markers are ignored like standalone test headers rather
	// than being rejected with the manifest body.
	raw := []byte("// 测试内容：⟦manifest-header⟧\n// 期望：manifest header markers are ignored\n//@ project testdata/fixture\n//@ error type-mismatch\n")
	manifest, err := parseTestCase("err_project.sim", raw)
	if err != nil {
		t.Fatalf("parseTestCase project manifest: %v", err)
	}
	if manifest.projectDir != "testdata/fixture" {
		t.Fatalf("projectDir = %q, want testdata/fixture", manifest.projectDir)
	}
	if len(manifest.spans) != 0 {
		t.Fatalf("manifest spans = %+v, want none", manifest.spans)
	}
	if !bytes.Contains(manifest.source, []byte("⟦manifest-header⟧")) {
		t.Fatalf("manifest header marker was stripped:\n%s", manifest.source)
	}

	bodyMarker := append(append([]byte{}, raw...), []byte("⟦body⟧\n")...)
	if _, err := parseTestCase("err_project.sim", bodyMarker); err == nil || !strings.Contains(err.Error(), "project test manifest must not contain span markers") {
		t.Fatalf("manifest body marker error = %v, want project manifest marker rejection", err)
	}
}

func TestProjectManifestRejectsBodyContent(t *testing.T) {
	valid := []byte("// 测试内容：project manifest\n// 期望：manifest has only header comments and directives\n//@ project testdata/fixture\n//@ run\n\n// trailing comment\n/* nested /* block */ comment */\n")
	tc, err := parseTestCase("ok_project.sim", valid)
	if err != nil {
		t.Fatalf("parseTestCase valid manifest: %v", err)
	}
	if tc.projectDir != "testdata/fixture" {
		t.Fatalf("projectDir = %q, want testdata/fixture", tc.projectDir)
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "source line after header",
			raw:  "// 测试内容：x\n// 期望：y\n//@ project testdata/fixture\n//@ run\nfn main() {}\n",
			want: "only header comments and directives",
		},
		{
			name: "misplaced directive after block comment",
			raw:  "// 测试内容：x\n// 期望：y\n//@ project testdata/fixture\n//@ run\n/* note */\n//@ error type-mismatch\n",
			want: "misplaced //@ directive after header",
		},
		{
			name: "source line before misplaced directive",
			raw:  "// 测试内容：x\n// 期望：y\n//@ project testdata/fixture\n//@ run\nlet x: i32 = 1\n//@ error type-mismatch\n",
			want: "only header comments and directives",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseTestCase("ok_project.sim", []byte(tt.raw))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseTestCase error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestValidateProjectDiagnosticsRejectsNilSource(t *testing.T) {
	root := t.TempDir()
	diag := report.Diagnostic{Code: report.TypeMismatch}
	err := validateProjectDiagnostics(root, []report.Code{report.TypeMismatch}, []report.Diagnostic{diag}, map[string][]sourceSpan{})
	if err == nil || !strings.Contains(err.Error(), "nil source") {
		t.Fatalf("nil-source diagnostic error = %v, want nil source", err)
	}

	outside := filepath.Join(t.TempDir(), "outside.sim")
	src := reader.New(outside, []byte("let x: i32 = true\n"))
	diag = report.Diagnostic{
		Code:     report.TypeMismatch,
		Position: src.Position(13, 17),
	}
	err = validateProjectDiagnostics(root, []report.Code{report.TypeMismatch}, []report.Diagnostic{diag}, map[string][]sourceSpan{
		"main.sim": {{begin: 13, end: 17}},
	})
	if err == nil || !strings.Contains(err.Error(), "outside project fixture root") {
		t.Fatalf("outside-source diagnostic error = %v, want outside project fixture root", err)
	}
}

func TestRunErrorAfterDeadlineDoesNotOverrideSuccess(t *testing.T) {
	timeout := time.Second
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	success := exitProcessState(t, 0)
	failure := exitProcessState(t, 1)
	if !success.Success() || failure.Success() {
		t.Fatalf("synthetic process states have unexpected success: success=%v failure=%v", success.Success(), failure.Success())
	}

	if err := runErrorAfterDeadline(expired, nil, success, timeout); err != nil {
		t.Fatalf("successful run at expired deadline returned %v, want nil", err)
	}
	if err := runErrorAfterDeadline(expired, context.DeadlineExceeded, success, timeout); err != nil {
		t.Fatalf("successful run with deadline error returned %v, want nil", err)
	}
	if err := runErrorAfterDeadline(expired, fmt.Errorf("wrapped: %w", context.DeadlineExceeded), success, timeout); err != nil {
		t.Fatalf("successful run with wrapped deadline error returned %v, want nil", err)
	}
	if err := runErrorAfterDeadline(expired, exec.ErrWaitDelay, success, timeout); !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("successful run with WaitDelay error = %v, want ErrWaitDelay preserved", err)
	}
	if err := runErrorAfterDeadline(context.Background(), exec.ErrWaitDelay, success, timeout); !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("successful run with WaitDelay error before deadline = %v, want ErrWaitDelay preserved", err)
	}
	otherErr := errors.New("copy output failed")
	if err := runErrorAfterDeadline(expired, otherErr, success, timeout); !errors.Is(err, otherErr) {
		t.Fatalf("successful run with other error = %v, want original error", err)
	}
	runErr := errors.New("exit status 1")
	if err := runErrorAfterDeadline(expired, runErr, failure, timeout); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("failed run at expired deadline = %v, want timeout error", err)
	}
	if err := runErrorAfterDeadline(context.Background(), runErr, failure, timeout); !errors.Is(err, runErr) {
		t.Fatalf("failed run before deadline = %v, want original error", err)
	}
}

func exitProcessState(t *testing.T, code int) *os.ProcessState {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code))
	_ = runTrackedCommand(cmd)
	if cmd.ProcessState == nil {
		t.Fatalf("sh exit %d did not produce a ProcessState", code)
	}
	return cmd.ProcessState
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

func TestAGENTSDocumentsMarkerPolicy(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	text := strings.Join(strings.Fields(string(raw)), " ")
	for _, want := range []string{
		"markers inside header comments",
		"are literal and neither stripped nor counted",
		"The manifest itself contains only header comments and directives and must not contain markers after its header.",
		"Project fixture `.sim` files are plain source without test headers, so the runner recognizes and strips markers anywhere in each fixture file (including comment lines)",
		"`ok_*`/run/trap project fixtures must contain no markers at all.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("AGENTS.md marker policy missing %q", want)
		}
	}
}

func TestDocsQuestionContinuationIsConditional(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "lexical.md"))
	if err != nil {
		t.Fatalf("read docs/lexical.md: %v", err)
	}
	text := strings.Join(strings.Fields(string(raw)), " ")
	for _, want := range []string{
		"`?` 后的续行是有条件的",
		"仅当紧跟换行的下一 token",
		"若下一 token 是换行（空行或仅含注释的行）或其他 token",
		"`?` 不会跨空行续行",
		"`=` 及复合赋值、`,`、`.`、`::`、`->`、`=>`。",
		"仅作前缀运算符的 `!` 不触发自动续行",
		"其中 `->`/`=>` 在普通位置触发自动续行，但紧跟 `?` 后不续行",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("docs/lexical.md missing continuation rule %q", want)
		}
	}
	for _, old := range []string{
		"`!`、`->`、`=>` 不触发自动续行",
		"`->`、`=>`、`?`。",
		"以及上述二元/赋值运算符、`!`、`,`、`->`、`=>`",
	} {
		if strings.Contains(text, old) {
			t.Errorf("docs/lexical.md still has stale continuation rule: %q", old)
		}
	}
}

func TestDocsDescribeTestingAndCIMatrix(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", path))
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return strings.Join(strings.Fields(string(raw)), " ")
	}
	agents := read("AGENTS.md")
	for _, want := range []string{
		"`go test -race ./...`",
		"`docs_test.go`",
		"`runner_test.go`",
		"`harness_test.go`",
		"compile/run helpers and timeout process-group/`WaitDelay` execution",
		"`runner_unit_test.go`",
		"`process_test.go`",
		"`cleanupRunProcesses*`",
		"`processKiller` identity snapshots",
		"runtime.GOOS-guarded `/proc/<pid>/stat` parsing",
		"`parseLinuxProcStat`/`linuxProcStartTime`/`killVerifiedProcess`/",
		"`processTerminatedWithIdentity`/`linuxOrphanZombie`",
		"`process_linux_test.go`",
		"Linux `prctl` subreaper helpers, `reapAdoptedZombie`",
		"pidfd/verified-kill and reap-branch helpers/tests",
		"`process_other_test.go`",
		"non-Linux stubs for the platform process helpers, including a `ps`-based zombie-state fallback",
		"Linux-adopted orphan-zombie/subreaper ownership tests",
		"`requireLinuxProcZombieSupport`",
		"`/proc/self/stat`",
		"`sh`/`setsid`/`sleep` availability via `requireCommandTools`",
		"`platformProcStat` uses `ps` when available",
		"`examples/main.sim`",
		"1 + 2 * 3",
		"20 / 3 % 4",
		"self-checks",
		"compiled snippet source bytes",
		"non-empty line-bounded span",
		"validation_assumptions.go",
		"hir_reflect.go",
	} {
		if !strings.Contains(agents, want) {
			t.Errorf("AGENTS.md missing testing/example note %q", want)
		}
	}
	for _, stale := range []string{
		"`harness_test.go` (compile/run helpers and process timeout cleanup)",
		"`process_linux_test.go` (Linux `/proc` helpers plus the Linux-adopted orphan-zombie/subreaper ownership test)",
		"process-group and `WaitDelay` tests gate only on `sh`/`setsid` availability",
	} {
		if strings.Contains(agents, stale) {
			t.Errorf("AGENTS.md still has stale testing-file mapping %q", stale)
		}
	}
	readme := read("README.md")
	for _, want := range []string{
		"`go test -race ./...`",
		"`tests/docs_test.go`",
		"`docs/examples.md`",
		"compiled snippet source bytes",
		"non-empty line-bounded span",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md missing testing note %q", want)
		}
	}
}

func TestExamplesMainCompilesAndRuns(t *testing.T) {
	t.Parallel()
	path := filepath.Join("..", "examples", "main.sim")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read examples/main.sim: %v", err)
	}
	source := string(raw)
	for _, want := range []string{"1 + 2 * 3", "20 / 3 % 4", "a != 7", "b != 2", "1 / 0"} {
		if !strings.Contains(source, want) {
			t.Errorf("examples/main.sim missing documented arithmetic or self-check %q", want)
		}
	}
	session, program, diags := check(path, raw)
	if len(diags) != 0 || program == nil {
		t.Fatalf("examples/main.sim failed to analyze:\n%s", formatDiagnostics(diags))
	}
	if err := compileAndRun(t, session, program, testCase{}); err != nil {
		t.Fatalf("examples/main.sim failed to compile and run: %v", err)
	}
}

func TestExamplesMainSelfCheckTrapsOnWrongValue(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "examples", "main.sim"))
	if err != nil {
		t.Fatalf("read examples/main.sim: %v", err)
	}
	source := string(raw)
	cases := []struct {
		name string
		old  string
		new  string
	}{
		{name: "wrong a expectation", old: "a != 7", new: "a != 8"},
		{name: "wrong b expectation", old: "b != 2", new: "b != 3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if count := strings.Count(source, tc.old); count != 1 {
				t.Fatalf("examples/main.sim contains %q %d times, want exactly 1 self-check condition", tc.old, count)
			}
			mutated := strings.Replace(source, tc.old, tc.new, 1)
			session, program, diags := check("examples/main.sim", []byte(mutated))
			if len(diags) != 0 || program == nil {
				t.Fatalf("mutated examples/main.sim failed to analyze:\n%s", formatDiagnostics(diags))
			}
			if err := compileAndExpectTrap(t, session, program, trapExpectation{}); err != nil {
				t.Fatalf("examples/main.sim self-check did not trap after mutating %q to %q: %v", tc.old, tc.new, err)
			}
		})
	}
}

type ciWorkflowStep struct {
	name            string
	uses            string
	run             string
	hasIf           bool
	ifCondition     string
	continueOnError string
}

type ciWorkflow struct {
	triggers           map[string]bool
	runsOn             string
	jobHasIf           bool
	jobIfCondition     string
	jobContinueOnError string
	steps              []ciWorkflowStep
}

func ciIndentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func ciBlankOrComment(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

// ciStripInlineComment removes a YAML inline comment introduced by a `#`
// outside quoted scalars. Only whitespace-preceded `#` starts a comment in YAML.
func ciStripInlineComment(s string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
				return strings.TrimRight(s[:i], " \t")
			}
		}
	}
	return strings.TrimRight(s, " \t")
}

func ciUnquoteYAMLKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) >= 2 && key[0] == '"' && key[len(key)-1] == '"' {
		if unquoted, err := strconv.Unquote(key); err == nil {
			return unquoted
		}
		return key[1 : len(key)-1]
	}
	if len(key) >= 2 && key[0] == '\'' && key[len(key)-1] == '\'' {
		return strings.ReplaceAll(key[1:len(key)-1], "''", "'")
	}
	return key
}

// ciSplitYAMLMapping splits a single-line YAML mapping entry after stripping an
// inline comment and unquoting the key. Quoted keys with `:` or `#` inside are
// kept intact.
func ciSplitYAMLMapping(line string) (key, value string, ok bool) {
	line = ciStripInlineComment(line)
	inSingle, inDouble := false, false
	colon := -1
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case ':':
			if !inSingle && !inDouble {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon < 0 {
		return "", "", false
	}
	return ciUnquoteYAMLKey(line[:colon]), strings.TrimSpace(line[colon+1:]), true
}

// ciYAMLNodePropertyError rejects a scalar that starts with a YAML node
// property (anchor, alias, or tag) this small hand parser does not expand.
func ciYAMLNodePropertyError(value string) error {
	v := strings.TrimSpace(value)
	if v == "" {
		return nil
	}
	switch v[0] {
	case '&':
		return fmt.Errorf("unsupported YAML anchor in %q", v)
	case '*':
		return fmt.Errorf("unsupported YAML alias in %q", v)
	case '!':
		return fmt.Errorf("unsupported YAML tag in %q", v)
	}
	return nil
}

// ciRejectYAMLNodeProperty fails closed on YAML node properties (anchors,
// aliases, and tags) at scalar starts and inside flow collections. Block
// scalar bodies are skipped by the caller so shell content is not misread as
// YAML.
func ciRejectYAMLNodeProperty(value string) error {
	v := strings.TrimSpace(value)
	if err := ciYAMLNodePropertyError(v); err != nil {
		return err
	}
	return ciScanYAMLFlowCollections(v)
}

func ciSkipYAMLSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

func ciSkipYAMLQuoted(s string, i int) (int, error) {
	quote := s[i]
	i++
	for i < len(s) {
		if quote == '\'' {
			if s[i] == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i += 2
					continue
				}
				return i + 1, nil
			}
		} else {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				return i + 1, nil
			}
		}
		i++
	}
	return 0, fmt.Errorf("unterminated YAML quoted scalar in %q", s)
}

func ciParseYAMLFlowPlain(s string, i int, stopColon bool) (int, error) {
	start := i
	for i < len(s) {
		if strings.HasPrefix(s[i:], "${{") {
			if end := strings.Index(s[i+2:], "}}"); end >= 0 {
				i += 2 + end + 2
				continue
			}
		}
		c := s[i]
		if c == '\'' || c == '"' {
			end, err := ciSkipYAMLQuoted(s, i)
			if err != nil {
				return 0, err
			}
			i = end
			continue
		}
		if c == ',' || c == '[' || c == ']' || c == '{' || c == '}' || (stopColon && c == ':') {
			break
		}
		i++
	}
	if strings.TrimSpace(s[start:i]) == "" {
		return 0, fmt.Errorf("invalid empty YAML flow scalar")
	}
	return i, nil
}

func ciParseYAMLFlowNode(s string, i int) (int, error) {
	i = ciSkipYAMLSpace(s, i)
	if i >= len(s) {
		return 0, fmt.Errorf("unexpected end of YAML flow collection")
	}
	if err := ciYAMLNodePropertyError(s[i:]); err != nil {
		return 0, err
	}
	switch s[i] {
	case '[':
		return ciParseYAMLFlowSequence(s, i)
	case '{':
		return ciParseYAMLFlowMapping(s, i)
	case '\'', '"':
		return ciSkipYAMLQuoted(s, i)
	default:
		return ciParseYAMLFlowPlain(s, i, false)
	}
}

func ciParseYAMLFlowSequence(s string, i int) (int, error) {
	i++ // '['
	for {
		i = ciSkipYAMLSpace(s, i)
		if i >= len(s) {
			return 0, fmt.Errorf("unterminated YAML flow sequence")
		}
		if s[i] == ']' {
			return i + 1, nil
		}
		end, err := ciParseYAMLFlowNode(s, i)
		if err != nil {
			return 0, err
		}
		i = ciSkipYAMLSpace(s, end)
		if i >= len(s) {
			return 0, fmt.Errorf("unterminated YAML flow sequence")
		}
		switch s[i] {
		case ',':
			i++
		case ']':
			return i + 1, nil
		default:
			return 0, fmt.Errorf("unexpected character %q in YAML flow sequence", s[i])
		}
	}
}

func ciParseYAMLFlowMapping(s string, i int) (int, error) {
	i++ // '{'
	seen := make(map[string]bool)
	for {
		i = ciSkipYAMLSpace(s, i)
		if i >= len(s) {
			return 0, fmt.Errorf("unterminated YAML flow mapping")
		}
		if s[i] == '}' {
			return i + 1, nil
		}
		keyStart := i
		var keyEnd int
		var err error
		if s[i] == '\'' || s[i] == '"' {
			keyEnd, err = ciSkipYAMLQuoted(s, i)
		} else {
			if err := ciYAMLNodePropertyError(s[i:]); err != nil {
				return 0, err
			}
			keyEnd, err = ciParseYAMLFlowPlain(s, i, true)
		}
		if err != nil {
			return 0, err
		}
		key := ciUnquoteYAMLKey(strings.TrimSpace(s[keyStart:keyEnd]))
		i = ciSkipYAMLSpace(s, keyEnd)
		if i >= len(s) || s[i] != ':' {
			return 0, fmt.Errorf("YAML flow mapping key %q missing ':'", key)
		}
		i++
		i = ciSkipYAMLSpace(s, i)
		if i < len(s) && s[i] != ',' && s[i] != '}' {
			end, err := ciParseYAMLFlowNode(s, i)
			if err != nil {
				return 0, err
			}
			i = ciSkipYAMLSpace(s, end)
		}
		if key != "" {
			if seen[key] {
				return 0, fmt.Errorf("duplicate flow mapping key %q", key)
			}
			seen[key] = true
		}
		if i >= len(s) {
			return 0, fmt.Errorf("unterminated YAML flow mapping")
		}
		switch s[i] {
		case ',':
			i++
		case '}':
			return i + 1, nil
		default:
			return 0, fmt.Errorf("unexpected character %q in YAML flow mapping", s[i])
		}
	}
}

func ciScanYAMLFlowCollections(s string) error {
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "${{") {
			if end := strings.Index(s[i+2:], "}}"); end >= 0 {
				i += 2 + end + 2
				continue
			}
		}
		switch s[i] {
		case '\'', '"':
			end, err := ciSkipYAMLQuoted(s, i)
			if err != nil {
				return err
			}
			i = end
		case '[', '{':
			end, err := ciParseYAMLFlowNode(s, i)
			if err != nil {
				return err
			}
			i = end
		default:
			i++
		}
	}
	return nil
}

func ciIsBlockScalarHeader(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" || (v[0] != '|' && v[0] != '>') {
		return false
	}
	chomp, indent := false, false
	for i := 1; i < len(v); i++ {
		switch c := v[i]; {
		case (c == '+' || c == '-') && !chomp:
			chomp = true
		case c >= '1' && c <= '9' && !indent:
			indent = true
		default:
			return false
		}
	}
	return true
}

func ciValidateYAMLNodeProperties(lines []string) error {
	blockScalarIndent := -1
	for i, line := range lines {
		if blockScalarIndent >= 0 {
			if ciBlankOrComment(line) {
				continue
			}
			if ciIndentOf(line) > blockScalarIndent {
				continue
			}
			blockScalarIndent = -1
		}
		if ciBlankOrComment(line) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || trimmed == "..." {
			continue
		}
		content := trimmed
		if strings.HasPrefix(content, "- ") {
			content = strings.TrimSpace(content[2:])
		} else if content == "-" {
			continue
		}
		if err := ciRejectYAMLNodeProperty(content); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		_, value, ok := ciSplitYAMLMapping(content)
		if !ok {
			continue
		}
		if err := ciRejectYAMLNodeProperty(value); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		if ciIsBlockScalarHeader(value) {
			blockScalarIndent = ciIndentOf(line)
		}
	}
	return nil
}

type ciYAMLMappingScope struct {
	indent int
	keys   map[string]int
}

// ciValidateNestedMappingDuplicates rejects duplicate keys in nested block
// mappings that the focused top-level/trigger/job/step parsers do not already
// inspect. Block scalar bodies are skipped so shell text is not parsed as YAML.
func ciValidateNestedMappingDuplicates(lines []string) error {
	var scopes []ciYAMLMappingScope
	scopeAt := func(indent int) *ciYAMLMappingScope {
		for len(scopes) > 0 && scopes[len(scopes)-1].indent > indent {
			scopes = scopes[:len(scopes)-1]
		}
		if len(scopes) == 0 || scopes[len(scopes)-1].indent < indent {
			scopes = append(scopes, ciYAMLMappingScope{indent: indent, keys: make(map[string]int)})
		}
		return &scopes[len(scopes)-1]
	}
	checkLine := func(lineNo int, indent int, content string) error {
		key, value, ok := ciSplitYAMLMapping(content)
		if !ok || key == "" {
			return nil
		}
		scope := scopeAt(indent)
		if prev, dup := scope.keys[key]; dup {
			return fmt.Errorf("duplicate mapping key %q at lines %d and %d", key, prev+1, lineNo+1)
		}
		scope.keys[key] = lineNo
		_ = value
		return nil
	}
	blockScalarIndent := -1
	for i, line := range lines {
		if blockScalarIndent >= 0 {
			if ciBlankOrComment(line) {
				continue
			}
			if ciIndentOf(line) > blockScalarIndent {
				continue
			}
			blockScalarIndent = -1
		}
		if ciBlankOrComment(line) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || trimmed == "..." {
			continue
		}
		indent := ciIndentOf(line)
		if strings.HasPrefix(trimmed, "- ") {
			for len(scopes) > 0 && scopes[len(scopes)-1].indent > indent {
				scopes = scopes[:len(scopes)-1]
			}
			content := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			if err := checkLine(i, indent+2, content); err != nil {
				return err
			}
			if _, value, ok := ciSplitYAMLMapping(content); ok && ciIsBlockScalarHeader(value) {
				blockScalarIndent = indent
			}
			continue
		}
		if trimmed == "-" {
			for len(scopes) > 0 && scopes[len(scopes)-1].indent > indent {
				scopes = scopes[:len(scopes)-1]
			}
			continue
		}
		if err := checkLine(i, indent, trimmed); err != nil {
			return err
		}
		if _, value, ok := ciSplitYAMLMapping(trimmed); ok && ciIsBlockScalarHeader(value) {
			blockScalarIndent = indent
		}
	}
	return nil
}

func parseCIWorkflow(raw string) (ciWorkflow, error) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var wf ciWorkflow
	wf.triggers = make(map[string]bool)
	if err := ciValidateYAMLNodeProperties(lines); err != nil {
		return ciWorkflow{}, err
	}

	// Parse top-level `on:` triggers. Both block mapping and inline sequence
	// forms are accepted enough to require the documented push/pull_request
	// triggers without allowing them to be omitted or commented out. Duplicate
	// top-level mapping keys are rejected rather than silently taking one.
	topLevelSeen := make(map[string]int)
	onIndex := -1
	inlineTriggers := ""
	jobsIndex := -1
	for i, line := range lines {
		if ciBlankOrComment(line) || ciIndentOf(line) != 0 {
			continue
		}
		key, value, ok := ciSplitYAMLMapping(strings.TrimSpace(line))
		if !ok {
			continue
		}
		if prev, dup := topLevelSeen[key]; dup {
			return ciWorkflow{}, fmt.Errorf("duplicate top-level key %q at lines %d and %d", key, prev+1, i+1)
		}
		topLevelSeen[key] = i
		switch key {
		case "on":
			onIndex = i
			inlineTriggers = value
		case "jobs":
			jobsIndex = i
		}
	}
	if onIndex < 0 {
		return ciWorkflow{}, fmt.Errorf("CI workflow missing top-level `on:` triggers")
	}
	if strings.TrimSpace(inlineTriggers) != "" {
		value := strings.TrimSpace(inlineTriggers)
		if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
			for _, item := range strings.Split(strings.Trim(value, "[]"), ",") {
				key := ciUnquoteYAMLKey(strings.TrimSpace(item))
				if key != "" {
					wf.triggers[key] = true
				}
			}
		} else {
			key := ciUnquoteYAMLKey(strings.TrimSuffix(value, ":"))
			if key != "" {
				wf.triggers[key] = true
			}
		}
	} else {
		triggerIndent := -1
		triggerSeen := make(map[string]int)
		for i := onIndex + 1; i < len(lines); i++ {
			line := lines[i]
			if ciBlankOrComment(line) {
				continue
			}
			indent := ciIndentOf(line)
			if indent == 0 {
				break
			}
			if triggerIndent < 0 {
				triggerIndent = indent
			}
			if indent != triggerIndent {
				continue
			}
			key, _, ok := ciSplitYAMLMapping(strings.TrimSpace(line))
			if !ok {
				continue
			}
			if key == "" {
				continue
			}
			if prev, dup := triggerSeen[key]; dup {
				return ciWorkflow{}, fmt.Errorf("duplicate trigger key %q at lines %d and %d", key, prev+1, i+1)
			}
			triggerSeen[key] = i
			wf.triggers[key] = true
		}
	}
	if len(wf.triggers) == 0 {
		return ciWorkflow{}, fmt.Errorf("CI workflow `on:` has no triggers")
	}
	if jobsIndex < 0 {
		return ciWorkflow{}, fmt.Errorf("CI workflow missing top-level `jobs:`")
	}
	checkIndex := -1
	jobSeen := make(map[string]int)
	for i := jobsIndex + 1; i < len(lines); i++ {
		line := lines[i]
		if ciBlankOrComment(line) {
			continue
		}
		if ciIndentOf(line) == 0 {
			break
		}
		if ciIndentOf(line) != 2 {
			continue
		}
		key, _, ok := ciSplitYAMLMapping(strings.TrimSpace(line))
		if !ok {
			return ciWorkflow{}, fmt.Errorf("line %d: invalid job mapping", i+1)
		}
		if prev, dup := jobSeen[key]; dup {
			return ciWorkflow{}, fmt.Errorf("duplicate job key %q at lines %d and %d", key, prev+1, i+1)
		}
		jobSeen[key] = i
		if key == "check" {
			checkIndex = i
		}
	}
	if checkIndex < 0 {
		return ciWorkflow{}, fmt.Errorf("CI workflow missing `jobs.check`")
	}
	stepsIndex := -1
	jobPropertySeen := make(map[string]int)
	for i := checkIndex + 1; i < len(lines); i++ {
		line := lines[i]
		if ciBlankOrComment(line) {
			continue
		}
		indent := ciIndentOf(line)
		if indent <= 2 {
			break
		}
		if indent != 4 {
			continue
		}
		key, value, ok := ciSplitYAMLMapping(strings.TrimSpace(line))
		if !ok {
			continue
		}
		if prev, dup := jobPropertySeen[key]; dup {
			return ciWorkflow{}, fmt.Errorf("duplicate jobs.check key %q at lines %d and %d", key, prev+1, i+1)
		}
		jobPropertySeen[key] = i
		switch key {
		case "runs-on":
			wf.runsOn = value
		case "if":
			wf.jobHasIf = true
			wf.jobIfCondition = value
		case "continue-on-error":
			wf.jobContinueOnError = value
		case "steps":
			stepsIndex = i
		}
	}
	if stepsIndex < 0 {
		return ciWorkflow{}, fmt.Errorf("CI workflow missing `jobs.check.steps`")
	}
	var starts []int
	for i := stepsIndex + 1; i < len(lines); i++ {
		line := lines[i]
		if ciBlankOrComment(line) {
			continue
		}
		if ciIndentOf(line) < 6 {
			break
		}
		if ciIndentOf(line) == 6 && strings.HasPrefix(strings.TrimSpace(line), "- ") {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		return ciWorkflow{}, fmt.Errorf("CI workflow `jobs.check.steps` has no steps")
	}
	for si, start := range starts {
		end := len(lines)
		if si+1 < len(starts) {
			end = starts[si+1]
		} else {
			for i := start + 1; i < len(lines); i++ {
				line := lines[i]
				if ciBlankOrComment(line) {
					continue
				}
				if ciIndentOf(line) < 6 {
					end = i
					break
				}
			}
		}
		first := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[start]), "- "))
		stepLines := append([]string{strings.Repeat(" ", 8) + first}, lines[start+1:end]...)
		const propertyIndent = 8
		var step ciWorkflowStep
		stepPropertySeen := make(map[string]int)
		for i := 0; i < len(stepLines); i++ {
			line := stepLines[i]
			if ciBlankOrComment(line) {
				continue
			}
			if ciIndentOf(line) != propertyIndent {
				continue
			}
			key, value, ok := ciSplitYAMLMapping(strings.TrimSpace(line))
			if !ok {
				continue
			}
			if _, dup := stepPropertySeen[key]; dup {
				return ciWorkflow{}, fmt.Errorf("duplicate step key %q in step %d", key, si+1)
			}
			stepPropertySeen[key] = i
			switch key {
			case "name":
				step.name = value
			case "uses":
				step.uses = value
			case "if":
				step.hasIf = true
				step.ifCondition = value
			case "continue-on-error":
				step.continueOnError = value
			case "run":
				if ciIsBlockScalarHeader(value) {
					runIndent := ciIndentOf(line)
					var runLines []string
					for j := i + 1; j < len(stepLines); j++ {
						next := stepLines[j]
						if strings.TrimSpace(next) == "" {
							continue
						}
						if ciIndentOf(next) <= runIndent {
							break
						}
						runLines = append(runLines, strings.TrimSpace(next))
						i = j
					}
					step.run = strings.Join(runLines, "\n")
				} else {
					step.run = value
				}
			}
		}
		wf.steps = append(wf.steps, step)
	}
	if err := ciValidateNestedMappingDuplicates(lines); err != nil {
		return ciWorkflow{}, err
	}
	return wf, nil
}

// ciCheckJobSteps parses `jobs.check.steps` and returns each step's fields
// needed by the contract tests. It deliberately ignores comments and non-step
// content so a command mentioned in a step name or comment cannot satisfy the
// CI contract check.
func ciCheckJobSteps(t *testing.T, raw string) []ciWorkflowStep {
	t.Helper()
	wf, err := parseCIWorkflow(raw)
	if err != nil {
		t.Fatal(err)
	}
	return wf.steps
}

func ciTruthy(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" || v == "false" {
		return false
	}
	if strings.HasPrefix(v, "${{") && strings.HasSuffix(v, "}}") {
		expr := strings.TrimSpace(v[len("${{") : len(v)-len("}}")])
		expr = strings.ToLower(strings.Join(strings.Fields(expr), ""))
		switch expr {
		case "false", "fromjson('false')", `fromjson("false")`:
			return false
		}
	}
	// Quoted "false", YAML 1.1 booleans such as no/off/0, and other values
	// remain truthy so weakening conditions fail closed.
	return true
}

func ciStepLabel(step ciWorkflowStep) string {
	if step.name != "" {
		return step.name
	}
	if step.uses != "" {
		return step.uses
	}
	if len(step.run) > 0 {
		return step.run
	}
	return "<unnamed>"
}

func ciStepDisabled(step ciWorkflowStep) bool {
	return step.hasIf || ciTruthy(step.continueOnError)
}

const (
	ciCheckoutActionUses = "actions/checkout@11d5960a326750d5838078e36cf38b85af677262"
	ciSetupGoActionUses  = "actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff"
)

func validateCIWorkflowContract(raw string) error {
	wf, err := parseCIWorkflow(raw)
	if err != nil {
		return err
	}
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}
	for _, trigger := range []string{"push", "pull_request"} {
		if !wf.triggers[trigger] {
			add("CI workflow missing documented trigger %q", trigger)
		}
	}
	if strings.TrimSpace(wf.runsOn) == "" {
		add("CI workflow check job missing `runs-on`")
	}
	if wf.jobHasIf {
		add("CI check job must not have `if:` condition %q", wf.jobIfCondition)
	}
	if ciTruthy(wf.jobContinueOnError) {
		add("CI check job must not have truthy `continue-on-error: %s`", wf.jobContinueOnError)
	}

	checkoutSeen := false
	setupGoSeen := false
	llvmSeen := false
	cgoSeen := false
	for _, step := range wf.steps {
		if strings.HasPrefix(step.uses, "actions/checkout@") {
			checkoutSeen = true
			if step.uses != ciCheckoutActionUses {
				add("CI actions/checkout step must pin %s, got %q", ciCheckoutActionUses, step.uses)
			}
			if ciStepDisabled(step) {
				add("CI required checkout step %q must not be conditional or continue-on-error", ciStepLabel(step))
			}
		}
		if strings.HasPrefix(step.uses, "actions/setup-go@") {
			setupGoSeen = true
			if step.uses != ciSetupGoActionUses {
				add("CI actions/setup-go step must pin %s, got %q", ciSetupGoActionUses, step.uses)
			}
			if ciStepDisabled(step) {
				add("CI required Go setup step %q must not be conditional or continue-on-error", ciStepLabel(step))
			}
		}
		if step.name == "Install LLVM 23" {
			llvmSeen = true
			if ciStepDisabled(step) {
				add("CI required LLVM setup step %q must not be conditional or continue-on-error", step.name)
			}
			for _, want := range []string{"llvm-23-dev", "clang-23", "llvm-config-23"} {
				if !strings.Contains(step.run, want) {
					add("CI LLVM setup step missing %q", want)
				}
			}
		}
		if step.name == "Configure cgo for LLVM 23" {
			cgoSeen = true
			if ciStepDisabled(step) {
				add("CI required cgo setup step %q must not be conditional or continue-on-error", step.name)
			}
			for _, want := range []string{"CGO_CFLAGS", "CGO_CXXFLAGS", "CGO_LDFLAGS", "GITHUB_ENV"} {
				if !strings.Contains(step.run, want) {
					add("CI cgo setup step missing %q", want)
				}
			}
		}
	}
	if !checkoutSeen {
		add("CI workflow missing `actions/checkout` step")
	}
	if !setupGoSeen {
		add("CI workflow missing `actions/setup-go` step")
	}
	if !llvmSeen {
		add("CI workflow missing `Install LLVM 23` step")
	}
	if !cgoSeen {
		add("CI workflow missing `Configure cgo for LLVM 23` step")
	}

	got := make(map[string]ciWorkflowStep)
	for _, step := range wf.steps {
		if step.name == "" {
			continue
		}
		if _, exists := got[step.name]; exists {
			add("CI workflow has duplicate step name %q", step.name)
			continue
		}
		got[step.name] = step
	}
	want := map[string]string{
		"Check formatting": "make fmt-check",
		"Vet":              "go vet ./...",
		"Test":             "go test ./...",
		"Race tests":       "go test -race ./...",
	}
	for name, wantRun := range want {
		step, ok := got[name]
		if !ok {
			add("CI workflow check job missing step %q", name)
			continue
		}
		if step.hasIf {
			add("CI critical step %q must not have `if:` condition %q", name, step.ifCondition)
		}
		if ciTruthy(step.continueOnError) {
			add("CI critical step %q must not have truthy `continue-on-error: %s`", name, step.continueOnError)
		}
		if strings.TrimSpace(step.run) != wantRun {
			add("CI step %q run = %q, want exact executable run line %q", name, step.run, wantRun)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

func TestCIWorkflowParserUnquotesKeysAndStripsInlineComments(t *testing.T) {
	raw := `on: [push, pull_request]
jobs:
  "check":
    runs-on: ubuntu-24.04 # runner
    "if": false # disabled
    'continue-on-error': true # ignored
    steps:
      - name: Test # step label
        "if": ${{ false }} # expr
        'continue-on-error': false # ok
        run: go test ./... # executable line
`
	wf, err := parseCIWorkflow(raw)
	if err != nil {
		t.Fatalf("parseCIWorkflow: %v", err)
	}
	if !wf.triggers["push"] || !wf.triggers["pull_request"] {
		t.Fatalf("triggers = %v, want push and pull_request", wf.triggers)
	}
	if wf.runsOn != "ubuntu-24.04" {
		t.Fatalf("runs-on = %q, want ubuntu-24.04", wf.runsOn)
	}
	if !wf.jobHasIf || wf.jobIfCondition != "false" {
		t.Fatalf("job if = (%v, %q), want (true, false)", wf.jobHasIf, wf.jobIfCondition)
	}
	if wf.jobContinueOnError != "true" {
		t.Fatalf("job continue-on-error = %q, want true", wf.jobContinueOnError)
	}
	if len(wf.steps) != 1 {
		t.Fatalf("steps = %d, want 1", len(wf.steps))
	}
	step := wf.steps[0]
	if step.name != "Test" || !step.hasIf || step.ifCondition != "${{ false }}" ||
		step.continueOnError != "false" || step.run != "go test ./..." {
		t.Fatalf("parsed step = %+v, want quoted keys and comment-stripped values", step)
	}
}

func TestCIWorkflowParserRejectsDuplicateKeysAndUnsupportedYAML(t *testing.T) {
	base := `on:
  push:
  pull_request:
jobs:
  check:
    runs-on: ubuntu-24.04
    steps:
      - uses: actions/checkout@v4
        run: echo hi
`
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "duplicate top-level key",
			raw:  base + "jobs:\n  other:\n    runs-on: ubuntu-24.04\n    steps:\n      - run: true\n",
			want: `duplicate top-level key "jobs"`,
		},
		{
			name: "duplicate trigger key",
			raw:  strings.Replace(base, "  pull_request:\n", "  pull_request:\n  pull_request:\n", 1),
			want: `duplicate trigger key "pull_request"`,
		},
		{
			name: "duplicate check job",
			raw:  base + "  check:\n    runs-on: ubuntu-24.04\n    steps:\n      - run: true\n",
			want: `duplicate job key "check"`,
		},
		{
			name: "duplicate job property",
			raw:  strings.Replace(base, "    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n    if: false\n    if: false\n", 1),
			want: `duplicate jobs.check key "if"`,
		},
		{
			name: "duplicate step property",
			raw:  strings.Replace(base, "        run: echo hi\n", "        continue-on-error: false\n        continue-on-error: false\n        run: echo hi\n", 1),
			want: `duplicate step key "continue-on-error"`,
		},
		{
			name: "unsupported job anchor",
			raw:  strings.Replace(base, "    runs-on: ubuntu-24.04\n", "    runs-on: &runner ubuntu-24.04\n", 1),
			want: "unsupported YAML anchor",
		},
		{
			name: "unsupported step tag",
			raw:  strings.Replace(base, "        run: echo hi\n", "        run: !!str echo hi\n", 1),
			want: "unsupported YAML tag",
		},
		{
			name: "unsupported trigger alias",
			raw:  strings.Replace(base, "  push:\n", "  push: *triggers\n", 1),
			want: "unsupported YAML alias",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseCIWorkflow(tt.raw); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseCIWorkflow() = %v, want substring %q", err, tt.want)
			}
		})
	}

	moreCases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "tag inside flow sequence",
			raw:  strings.Replace(base, "        run: echo hi\n", "        run: [!!str echo hi]\n", 1),
			want: "unsupported YAML tag",
		},
		{
			name: "anchor inside flow sequence",
			raw:  strings.Replace(base, "        run: echo hi\n", "        run: [&a echo hi]\n", 1),
			want: "unsupported YAML anchor",
		},
		{
			name: "alias inside flow mapping",
			raw:  strings.Replace(base, "        run: echo hi\n", "        run: {x: *alias}\n", 1),
			want: "unsupported YAML alias",
		},
		{
			name: "duplicate flow mapping key",
			raw:  strings.Replace(base, "        run: echo hi\n", "        run: {a: 1, a: 2}\n", 1),
			want: `duplicate flow mapping key "a"`,
		},
		{
			name: "duplicate nested flow mapping key",
			raw:  strings.Replace(base, "        run: echo hi\n", "        run: {a: {x: 1, x: 2}}\n", 1),
			want: `duplicate flow mapping key "x"`,
		},
		{
			name: "duplicate nested step mapping key",
			raw:  strings.Replace(base, "        run: echo hi\n", "        env:\n          FOO: 1\n          FOO: 2\n        run: echo hi\n", 1),
			want: `duplicate mapping key "FOO"`,
		},
		{
			name: "duplicate nested job mapping key",
			raw:  strings.Replace(base, "    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n    env:\n      FOO: 1\n      FOO: 2\n", 1),
			want: `duplicate mapping key "FOO"`,
		},
		{
			name: "duplicate nested trigger mapping key",
			raw:  strings.Replace(base, "  push:\n", "  push:\n    branches:\n      - main\n    branches:\n      - dev\n", 1),
			want: `duplicate mapping key "branches"`,
		},
	}
	for _, tt := range moreCases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseCIWorkflow(tt.raw); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseCIWorkflow() = %v, want substring %q", err, tt.want)
			}
		})
	}

	blockScalar := strings.Replace(base, "        run: echo hi\n", "        run: |\n          ! echo tag-like\n          & anchor-like\n          * alias-like\n", 1)
	if _, err := parseCIWorkflow(blockScalar); err != nil {
		t.Fatalf("block scalar shell content was misread as YAML node properties: %v", err)
	}
	for _, header := range []string{"|+", "|2", "|-2", ">+", ">2-"} {
		t.Run("block scalar header "+header, func(t *testing.T) {
			raw := strings.Replace(base, "        run: echo hi\n",
				"        run: "+header+"\n          ! echo tag-like\n          & anchor-like\n          * alias-like\n          FOO: 1\n          FOO: 2\n", 1)
			wf, err := parseCIWorkflow(raw)
			if err != nil {
				t.Fatalf("parseCIWorkflow(%s): %v", header, err)
			}
			if len(wf.steps) != 1 || !strings.Contains(wf.steps[0].run, "! echo tag-like") {
				t.Fatalf("parsed run for block scalar header %s = %+v, want shell lines", header, wf.steps)
			}
		})
	}
}

func TestCIBlockScalarHeaderGrammar(t *testing.T) {
	valid := []string{"|", ">", "|-", ">-", "|+", ">+", "|1", "|2", "|9", "|-2", "|2-", "|+2", "|2+", ">-9", ">9+"}
	for _, header := range valid {
		if !ciIsBlockScalarHeader(header) {
			t.Errorf("ciIsBlockScalarHeader(%q) = false, want true", header)
		}
	}
	invalid := []string{"", "|0", "|10", "|++", "|--", "|22", "|+-", "|-+", ">a", "||", ">|-", "|2x"}
	for _, header := range invalid {
		if ciIsBlockScalarHeader(header) {
			t.Errorf("ciIsBlockScalarHeader(%q) = true, want false", header)
		}
	}
}

func TestCIWorkflowParserAcceptsQuotedFlowCollectionsAndExpressions(t *testing.T) {
	raw := `on:
  push:
  pull_request:
jobs:
  check:
    runs-on: ubuntu-24.04
    steps:
      - name: Flow
        run: ${{ fromJSON('["a", "b"]') }}
        with:
          args: ["${{ matrix.value }}", 'literal ! & *']
          config: {a: 1, b: [true, false]}
`
	if _, err := parseCIWorkflow(raw); err != nil {
		t.Fatalf("parseCIWorkflow rejected valid flow collections: %v", err)
	}
}

func TestCITruthyOnlyAcceptsUnquotedFalseAndExplicitFalseExpressions(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{value: "", want: false},
		{value: "false", want: false},
		{value: " ${{ false }} ", want: false},
		{value: "${{ FALSE }}", want: false},
		{value: "${{ fromJSON('false') }}", want: false},
		{value: `${{ fromJSON("false") }}`, want: false},
		{value: "true", want: true},
		{value: `"false"`, want: true},
		{value: `'false'`, want: true},
		{value: `"${{ false }}"`, want: true},
		{value: "no", want: true},
		{value: "off", want: true},
		{value: "0", want: true},
		{value: "${{ true }}", want: true},
		{value: "${{ fromJSON('true') }}", want: true},
	}
	for _, tt := range cases {
		if got := ciTruthy(tt.value); got != tt.want {
			t.Errorf("ciTruthy(%q) = %v, want %v", tt.value, got, tt.want)
		}
	}
}

func TestCIWorkflowCheckJobRunsExpectedCommands(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read .github/workflows/ci.yml: %v", err)
	}
	if err := validateCIWorkflowContract(string(raw)); err != nil {
		t.Fatalf("CI workflow contract violation: %v", err)
	}
	steps := ciCheckJobSteps(t, string(raw))
	got := make(map[string]string)
	for _, step := range steps {
		if step.name == "" {
			continue
		}
		if _, exists := got[step.name]; exists {
			t.Errorf("CI workflow has duplicate step name %q", step.name)
		}
		got[step.name] = step.run
	}
	want := map[string]string{
		"Check formatting": "make fmt-check",
		"Vet":              "go vet ./...",
		"Test":             "go test ./...",
		"Race tests":       "go test -race ./...",
	}
	for name, wantRun := range want {
		run, ok := got[name]
		if !ok {
			t.Errorf("CI workflow check job missing step %q", name)
			continue
		}
		if strings.TrimSpace(run) != wantRun {
			t.Errorf("CI step %q run = %q, want exact executable run line %q", name, run, wantRun)
		}
	}
	var checkoutUses, setupGoUses []string
	for _, step := range steps {
		switch {
		case strings.HasPrefix(step.uses, "actions/checkout@"):
			checkoutUses = append(checkoutUses, step.uses)
		case strings.HasPrefix(step.uses, "actions/setup-go@"):
			setupGoUses = append(setupGoUses, step.uses)
		}
	}
	if len(checkoutUses) != 1 || checkoutUses[0] != ciCheckoutActionUses {
		t.Errorf("CI workflow actions/checkout uses = %v, want single pinned %q", checkoutUses, ciCheckoutActionUses)
	}
	if len(setupGoUses) != 1 || setupGoUses[0] != ciSetupGoActionUses {
		t.Errorf("CI workflow actions/setup-go uses = %v, want single pinned %q", setupGoUses, ciSetupGoActionUses)
	}
}

func TestCIWorkflowContractRejectsWeakenedWorkflow(t *testing.T) {
	rawBytes, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read .github/workflows/ci.yml: %v", err)
	}
	raw := string(rawBytes)
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "missing push trigger",
			raw:  strings.Replace(raw, "  push:\n", "", 1),
			want: `missing documented trigger "push"`,
		},
		{
			name: "missing pull_request trigger",
			raw:  strings.Replace(raw, "  pull_request:\n", "", 1),
			want: `missing documented trigger "pull_request"`,
		},
		{
			name: "job disabled via if",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    if: false # disabled\n", 1),
			want: "CI check job must not have `if:` condition",
		},
		{
			name: "job weakened via continue-on-error",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    continue-on-error: true # ignore failures\n", 1),
			want: "CI check job must not have truthy `continue-on-error",
		},
		{
			name: "quoted job if key",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    \"if\": false\n", 1),
			want: "CI check job must not have `if:` condition",
		},
		{
			name: "job if key after steps",
			raw:  raw + "    if: false\n",
			want: "CI check job must not have `if:` condition",
		},
		{
			name: "single-quoted job continue-on-error key",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    'continue-on-error': true\n", 1),
			want: "CI check job must not have truthy `continue-on-error",
		},
		{
			name: "disabled formatting step via if",
			raw: strings.Replace(raw,
				"      - name: Check formatting\n        run: make fmt-check\n",
				"      - name: Check formatting\n        if: false\n        run: make fmt-check\n", 1),
			want: "must not have `if:` condition",
		},
		{
			name: "weakened test step via continue-on-error",
			raw: strings.Replace(raw,
				"      - name: Test\n        run: go test ./...\n",
				"      - name: Test\n        continue-on-error: true\n        run: go test ./...\n", 1),
			want: "must not have truthy `continue-on-error",
		},
		{
			name: "race step gated by expression",
			raw: strings.Replace(raw,
				"      - name: Race tests\n        run: go test -race ./...\n",
				"      - name: Race tests\n        if: ${{ github.event_name == 'push' }}\n        run: go test -race ./...\n", 1),
			want: "must not have `if:` condition",
		},
		{
			name: "quoted step if key with inline comment",
			raw: strings.Replace(raw,
				"      - name: Check formatting\n        run: make fmt-check\n",
				"      - name: Check formatting\n        \"if\": false # disabled\n        run: make fmt-check\n", 1),
			want: "must not have `if:` condition",
		},
		{
			name: "quoted step continue-on-error key with inline comment",
			raw: strings.Replace(raw,
				"      - name: Test\n        run: go test ./...\n",
				"      - name: Test\n        'continue-on-error': true # ignore\n        run: go test ./...\n", 1),
			want: "must not have truthy `continue-on-error",
		},
		{
			name: "missing checkout",
			raw:  strings.Replace(raw, "      - uses: "+ciCheckoutActionUses+" # v4\n", "", 1),
			want: "missing `actions/checkout` step",
		},
		{
			name: "missing setup-go",
			raw:  strings.Replace(raw, "      - uses: "+ciSetupGoActionUses+" # v5\n", "", 1),
			want: "missing `actions/setup-go` step",
		},
		{
			name: "checkout ref drift to v4 tag",
			raw:  strings.Replace(raw, ciCheckoutActionUses, "actions/checkout@v4", 1),
			want: "must pin " + ciCheckoutActionUses,
		},
		{
			name: "checkout ref drift to main",
			raw:  strings.Replace(raw, ciCheckoutActionUses, "actions/checkout@main", 1),
			want: "must pin " + ciCheckoutActionUses,
		},
		{
			name: "checkout ref drift to sha",
			raw:  strings.Replace(raw, ciCheckoutActionUses, "actions/checkout@0000000000000000000000000000000000000000", 1),
			want: "must pin " + ciCheckoutActionUses,
		},
		{
			name: "setup-go ref drift to v5 tag",
			raw:  strings.Replace(raw, ciSetupGoActionUses, "actions/setup-go@v5", 1),
			want: "must pin " + ciSetupGoActionUses,
		},
		{
			name: "setup-go ref drift to main",
			raw:  strings.Replace(raw, ciSetupGoActionUses, "actions/setup-go@main", 1),
			want: "must pin " + ciSetupGoActionUses,
		},
		{
			name: "setup-go ref drift to sha",
			raw:  strings.Replace(raw, ciSetupGoActionUses, "actions/setup-go@0000000000000000000000000000000000000000", 1),
			want: "must pin " + ciSetupGoActionUses,
		},
		{
			name: "missing LLVM setup",
			raw:  strings.Replace(raw, "      - name: Install LLVM 23\n", "      - name: Install LLVM\n", 1),
			want: "missing `Install LLVM 23` step",
		},
		{
			name: "weakened LLVM install",
			raw:  strings.Replace(raw, "llvm-23-dev ", "llvm-dev ", 1),
			want: "LLVM setup step missing \"llvm-23-dev\"",
		},
		{
			name: "missing cgo setup",
			raw:  strings.Replace(raw, "      - name: Configure cgo for LLVM 23\n", "      - name: Configure cgo\n", 1),
			want: "missing `Configure cgo for LLVM 23` step",
		},
		{
			name: "weakened cgo flags",
			raw:  strings.Replace(raw, "CGO_CXXFLAGS", "CXXFLAGS", 1),
			want: "cgo setup step missing \"CGO_CXXFLAGS\"",
		},
		{
			name: "disabled LLVM setup",
			raw: strings.Replace(raw,
				"      - name: Install LLVM 23\n        run: |\n",
				"      - name: Install LLVM 23\n        if: false\n        run: |\n", 1),
			want: "required LLVM setup step",
		},
		{
			name: "missing runs-on",
			raw:  strings.Replace(raw, "    runs-on: ubuntu-24.04\n", "", 1),
			want: "missing `runs-on`",
		},
		{
			name: "duplicate check job",
			raw:  raw + "  check:\n    runs-on: ubuntu-24.04\n    steps:\n      - run: true\n",
			want: `duplicate job key "check"`,
		},
		{
			name: "duplicate job if",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    if: false\n    if: false\n", 1),
			want: `duplicate jobs.check key "if"`,
		},
		{
			name: "duplicate job continue-on-error",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    continue-on-error: false\n    continue-on-error: false\n", 1),
			want: `duplicate jobs.check key "continue-on-error"`,
		},
		{
			name: "duplicate job steps",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    steps:\n      - run: true\n", 1),
			want: `duplicate jobs.check key "steps"`,
		},
		{
			name: "duplicate step if",
			raw: strings.Replace(raw,
				"      - name: Vet\n        run: go vet ./...\n",
				"      - name: Vet\n        if: false\n        if: false\n        run: go vet ./...\n", 1),
			want: `duplicate step key "if"`,
		},
		{
			name: "duplicate step continue-on-error",
			raw: strings.Replace(raw,
				"      - name: Vet\n        run: go vet ./...\n",
				"      - name: Vet\n        continue-on-error: false\n        continue-on-error: false\n        run: go vet ./...\n", 1),
			want: `duplicate step key "continue-on-error"`,
		},
		{
			name: "quoted job continue-on-error false",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    continue-on-error: \"false\"\n", 1),
			want: "CI check job must not have truthy `continue-on-error",
		},
		{
			name: "single-quoted step continue-on-error false",
			raw: strings.Replace(raw,
				"      - name: Test\n        run: go test ./...\n",
				"      - name: Test\n        continue-on-error: 'false'\n        run: go test ./...\n", 1),
			want: "must not have truthy `continue-on-error",
		},
		{
			name: "yaml-ish job continue-on-error no",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    continue-on-error: no\n", 1),
			want: "CI check job must not have truthy `continue-on-error",
		},
		{
			name: "anchor in job property",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: &runner ubuntu-24.04\n", 1),
			want: "unsupported YAML anchor",
		},
		{
			name: "tag in step run",
			raw: strings.Replace(raw,
				"      - name: Vet\n        run: go vet ./...\n",
				"      - name: Vet\n        run: !!str go vet ./...\n", 1),
			want: "unsupported YAML tag",
		},
		{
			name: "alias in job if",
			raw: strings.Replace(raw,
				"    runs-on: ubuntu-24.04\n",
				"    runs-on: ubuntu-24.04\n    if: *condition\n", 1),
			want: "unsupported YAML alias",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCIWorkflowContract(tt.raw)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateCIWorkflowContract() = %v, want substring %q", err, tt.want)
			}
		})
	}
	// Explicit false continue-on-error does not weaken the job or step and
	// remains accepted, including quoted keys and inline comments.
	allowed := strings.Replace(raw,
		"    runs-on: ubuntu-24.04\n",
		"    runs-on: ubuntu-24.04\n    continue-on-error: false # explicit\n", 1)
	allowed = strings.Replace(allowed,
		"      - name: Vet\n        run: go vet ./...\n",
		"      - name: Vet\n        continue-on-error: false\n        run: go vet ./...\n", 1)
	if err := validateCIWorkflowContract(allowed); err != nil {
		t.Fatalf("CI workflow with explicit false continue-on-error rejected: %v", err)
	}
	allowedExpr := strings.Replace(raw,
		"    runs-on: ubuntu-24.04\n",
		"    runs-on: ubuntu-24.04\n    continue-on-error: ${{ false }}\n", 1)
	allowedExpr = strings.Replace(allowedExpr,
		"      - name: Vet\n        run: go vet ./...\n",
		"      - name: Vet\n        continue-on-error: ${{ fromJSON('false') }}\n        run: go vet ./...\n", 1)
	if err := validateCIWorkflowContract(allowedExpr); err != nil {
		t.Fatalf("CI workflow with explicit false continue-on-error expressions rejected: %v", err)
	}
}
