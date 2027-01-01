package tests

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

const (
	spanOpen  = "⟦"
	spanClose = "⟧"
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
			t.Parallel()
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
		if err := validateProjectManifestBody(raw, headerEnd); err != nil {
			return testCase{}, err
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

// validateProjectManifestBody rejects anything after the manifest header other
// than blank lines and comments. Project manifests only carry directives;
// source lives in fixture files, and misplaced directives must not be silently
// ignored.
func validateProjectManifestBody(raw []byte, start int) error {
	if start < 0 {
		start = 0
	}
	if start > len(raw) {
		start = len(raw)
	}
	i := start
	for i < len(raw) {
		switch {
		case raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n':
			i++
		case bytes.HasPrefix(raw[i:], []byte("//@")):
			return fmt.Errorf("project test manifest contains misplaced //@ directive after header")
		case bytes.HasPrefix(raw[i:], []byte("//")):
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
		case bytes.HasPrefix(raw[i:], []byte("/*")):
			depth := 1
			i += 2
			for i < len(raw) && depth > 0 {
				switch {
				case bytes.HasPrefix(raw[i:], []byte("/*")):
					depth++
					i += 2
				case bytes.HasPrefix(raw[i:], []byte("*/")):
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth > 0 {
				return fmt.Errorf("project test manifest has unterminated block comment")
			}
		default:
			line := raw[i:]
			if end := bytes.IndexByte(line, '\n'); end >= 0 {
				line = line[:end]
			}
			return fmt.Errorf(
				"project test manifest must contain only header comments and directives after header, found %q",
				strings.TrimSpace(string(line)),
			)
		}
	}
	return nil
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

func runProjectTest(t *testing.T, testPath string, tc testCase) {
	t.Helper()
	fixtureRoot := filepath.Join(filepath.Dir(testPath), tc.projectDir)
	tempRoot := t.TempDir()
	expectedByFile, totalSpans, err := copyProjectFixture(fixtureRoot, tempRoot, tc.run || tc.trap)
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

	if err := validateProjectDiagnostics(tempRoot, tc.codes, diags, expectedByFile); err != nil {
		t.Fatal(err)
	}
}

// copyProjectFixture copies every .sim file from fixtureRoot into tempRoot and
// strips span markers across the whole file. Unlike a standalone test manifest
// (whose header comments and directives are not scanned for markers), project
// fixture files are plain source without a test header, so markers are
// recognized anywhere in each fixture file.
func copyProjectFixture(fixtureRoot, tempRoot string, forbidSpans bool) (map[string][]sourceSpan, int, error) {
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
		relSlash := filepath.ToSlash(rel)
		if forbidSpans {
			if len(spans) != 0 {
				return fmt.Errorf("%s: ok_* project test must not contain span markers", rel)
			}
		} else {
			for _, sp := range spans {
				expectedByFile[relSlash] = append(expectedByFile[relSlash], sourceSpan{
					file:  relSlash,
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
		return nil, 0, err
	}
	return expectedByFile, totalSpans, nil
}

func validateProjectDiagnostics(tempRoot string, codes []report.Code, diags []report.Diagnostic, expectedByFile map[string][]sourceSpan) error {
	if len(diags) != len(codes) {
		return fmt.Errorf("expected %d diagnostics, got %d:\n%s", len(codes), len(diags), formatDiagnostics(diags))
	}
	usedByFile := make(map[string]int)
	for i, code := range codes {
		diag := diags[i]
		if diag.Position.Source == nil {
			return fmt.Errorf("diagnostic %d has nil source:\n%s", i, formatDiagnostics(diags))
		}
		if diag.Code != code {
			return fmt.Errorf("diagnostic %d code = %s, want %s:\n%s", i, diag.Code, code, formatDiagnostics(diags))
		}
		sourcePath := diag.Position.Source.Path()
		rel, err := filepath.Rel(tempRoot, sourcePath)
		if err != nil {
			return fmt.Errorf("diagnostic %d source path %q: %v", i, sourcePath, err)
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			return fmt.Errorf("diagnostic %d source path %q is outside project fixture root %q", i, sourcePath, tempRoot)
		}
		spans := expectedByFile[rel]
		idx := usedByFile[rel]
		if idx >= len(spans) {
			return fmt.Errorf("diagnostic %d in %s has no remaining expected span", i, rel)
		}
		want := spans[idx]
		usedByFile[rel] = idx + 1
		if diag.Position.Begin != want.begin || diag.Position.End != want.end {
			return fmt.Errorf("diagnostic %d %s in %s span = [%d,%d), want [%d,%d)",
				i, diag.Code, rel, diag.Position.Begin, diag.Position.End, want.begin, want.end)
		}
	}
	for rel, spans := range expectedByFile {
		if usedByFile[rel] != len(spans) {
			return fmt.Errorf("%s: used %d span markers, expected %d", rel, usedByFile[rel], len(spans))
		}
	}
	return nil
}
