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
	_ = cmd.Run()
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
		"`runner_unit_test.go`",
		"`process_test.go`",
		"`examples/main.sim`",
		"1 + 2 * 3",
		"20 / 3 % 4",
	} {
		if !strings.Contains(agents, want) {
			t.Errorf("AGENTS.md missing testing/example note %q", want)
		}
	}
	readme := read("README.md")
	for _, want := range []string{
		"`go test -race ./...`",
		"`tests/docs_test.go`",
		"`docs/examples.md`",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md missing testing note %q", want)
		}
	}
}

func TestExamplesMainCompilesAndRuns(t *testing.T) {
	path := filepath.Join("..", "examples", "main.sim")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read examples/main.sim: %v", err)
	}
	source := string(raw)
	for _, want := range []string{"1 + 2 * 3", "20 / 3 % 4"} {
		if !strings.Contains(source, want) {
			t.Errorf("examples/main.sim missing documented arithmetic %q", want)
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

type ciWorkflowStep struct {
	name string
	run  string
}

// ciCheckJobSteps parses the jobs.check.steps list from the workflow and
// returns each step's name and executable `run:` content. It deliberately
// ignores comments and non-run fields so a command mentioned in a step name or
// comment cannot satisfy the CI contract check.
func ciCheckJobSteps(t *testing.T, raw string) []ciWorkflowStep {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	indentOf := func(line string) int {
		return len(line) - len(strings.TrimLeft(line, " "))
	}
	blankOrComment := func(line string) bool {
		trimmed := strings.TrimSpace(line)
		return trimmed == "" || strings.HasPrefix(trimmed, "#")
	}
	jobsIndex := -1
	for i, line := range lines {
		if !blankOrComment(line) && indentOf(line) == 0 && strings.TrimSpace(line) == "jobs:" {
			jobsIndex = i
			break
		}
	}
	if jobsIndex < 0 {
		t.Fatal("CI workflow missing top-level `jobs:`")
	}
	checkIndex := -1
	for i := jobsIndex + 1; i < len(lines); i++ {
		line := lines[i]
		if blankOrComment(line) {
			continue
		}
		if indentOf(line) == 0 {
			break
		}
		if indentOf(line) == 2 && strings.TrimSpace(line) == "check:" {
			checkIndex = i
			break
		}
	}
	if checkIndex < 0 {
		t.Fatal("CI workflow missing `jobs.check`")
	}
	stepsIndex := -1
	for i := checkIndex + 1; i < len(lines); i++ {
		line := lines[i]
		if blankOrComment(line) {
			continue
		}
		if indentOf(line) <= 2 {
			break
		}
		if indentOf(line) == 4 && strings.TrimSpace(line) == "steps:" {
			stepsIndex = i
			break
		}
	}
	if stepsIndex < 0 {
		t.Fatal("CI workflow missing `jobs.check.steps`")
	}
	var starts []int
	for i := stepsIndex + 1; i < len(lines); i++ {
		line := lines[i]
		if blankOrComment(line) {
			continue
		}
		if indentOf(line) < 6 {
			break
		}
		if indentOf(line) == 6 && strings.HasPrefix(strings.TrimSpace(line), "- ") {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		t.Fatal("CI workflow `jobs.check.steps` has no steps")
	}
	var steps []ciWorkflowStep
	for si, start := range starts {
		end := len(lines)
		if si+1 < len(starts) {
			end = starts[si+1]
		} else {
			for i := start + 1; i < len(lines); i++ {
				line := lines[i]
				if blankOrComment(line) {
					continue
				}
				if indentOf(line) < 6 {
					end = i
					break
				}
			}
		}
		first := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[start]), "- "))
		stepLines := append([]string{strings.Repeat(" ", 8) + first}, lines[start+1:end]...)
		var step ciWorkflowStep
		for i := 0; i < len(stepLines); i++ {
			line := stepLines[i]
			if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			colon := strings.IndexByte(strings.TrimSpace(line), ':')
			if colon < 0 {
				continue
			}
			trimmed := strings.TrimSpace(line)
			key := strings.TrimSpace(trimmed[:colon])
			value := strings.TrimSpace(trimmed[colon+1:])
			switch key {
			case "name":
				step.name = value
			case "run":
				if value == "|" || value == ">" || value == "|-" || value == ">-" {
					runIndent := indentOf(line)
					var runLines []string
					for j := i + 1; j < len(stepLines); j++ {
						next := stepLines[j]
						if strings.TrimSpace(next) == "" {
							continue
						}
						if indentOf(next) <= runIndent {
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
		steps = append(steps, step)
	}
	return steps
}

func TestCIWorkflowCheckJobRunsExpectedCommands(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read .github/workflows/ci.yml: %v", err)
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
}
