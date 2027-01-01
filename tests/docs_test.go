package tests

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

var (
	docsHeadingPattern     = regexp.MustCompile(`^#{2,4} `)
	docsErrorComment       = regexp.MustCompile(`//\s*ERROR\b`)
	docsErrorCategoryToken = regexp.MustCompile(`\bG[0-9]+\b`)
)

type docsExampleSection struct {
	title  string
	blocks []string
}

func parseDocsExampleSections(t *testing.T, raw string) []docsExampleSection {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var sections []docsExampleSection
	current := -1
	inBlock := false
	var block strings.Builder
	for _, line := range lines {
		if inBlock {
			if strings.TrimSpace(line) == "```" {
				if current < 0 {
					t.Fatal("docs/examples.md has a sim code block before any section heading")
				}
				sections[current].blocks = append(sections[current].blocks, block.String())
				block.Reset()
				inBlock = false
				continue
			}
			block.WriteString(line)
			block.WriteByte('\n')
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "```sim") {
			inBlock = true
			block.Reset()
			continue
		}
		if docsHeadingPattern.MatchString(line) {
			sections = append(sections, docsExampleSection{title: strings.TrimSpace(line)})
			current = len(sections) - 1
		}
	}
	if inBlock {
		t.Fatal("docs/examples.md has an unterminated ```sim code block")
	}
	return sections
}

func docsExamplesForTest(t *testing.T) []docsExampleSection {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "docs", "examples.md"))
	if err != nil {
		t.Fatalf("read docs/examples.md: %v", err)
	}
	sections := parseDocsExampleSections(t, string(raw))
	if len(sections) == 0 {
		t.Fatal("docs/examples.md has no sections")
	}
	return sections
}

// TestDocsExamplesPositiveSnippetsCompile checks every implemented positive
// example in docs/examples.md through analysis, lowering, LLVM module
// generation, and native linking. Snippets without a main function get a
// synthetic `fn main() {}` for both analysis and linking. Only the explicitly
// listed sections for unimplemented features are skipped; the skipped set and
// counts are asserted so new examples cannot be skipped by content heuristics.
func TestDocsExamplesPositiveSnippetsCompile(t *testing.T) {
	t.Parallel()
	wantSkipped := map[string]int{
		"### 1.6 Arena 与句柄":                 1,
		"#### 1.7.3 std::meta 类型内省与构造（待实现）": 1,
	}
	const (
		wantPositiveBlocks = 15
		wantChecked        = 13
	)

	sections := docsExamplesForTest(t)
	seenSkipped := make(map[string]int)
	positiveBlocks := 0
	checked := 0
	for _, section := range sections {
		if strings.HasPrefix(section.title, "### 2.") || strings.HasPrefix(section.title, "#### 2.") {
			continue
		}
		if !strings.HasPrefix(section.title, "### 1.") && !strings.HasPrefix(section.title, "#### 1.7") {
			if len(section.blocks) != 0 {
				t.Errorf("positive ```sim block under unexpected heading %q", section.title)
			}
			continue
		}
		if len(section.blocks) == 0 {
			continue
		}
		if want, ok := wantSkipped[section.title]; ok {
			if len(section.blocks) != want {
				t.Errorf("%s has %d sim blocks, want %d skipped", section.title, len(section.blocks), want)
			}
			seenSkipped[section.title] = len(section.blocks)
			positiveBlocks += len(section.blocks)
			continue
		}
		for i, snippet := range section.blocks {
			positiveBlocks++
			checked++
			snippet := snippet
			index := i + 1
			t.Run(fmt.Sprintf("%s/%d", section.title, index), func(t *testing.T) {
				source := snippet
				if !strings.Contains(source, "fn main(") {
					source += "\nfn main() {}\n"
				}
				name := fmt.Sprintf("docs-examples-positive-%s-%d.sim", sectionSlug(section.title), index)
				session, program, diags := check(name, []byte(source))
				if len(diags) != 0 || program == nil {
					t.Fatalf("failed to analyze:\n%s\nsource:\n%s", formatDiagnostics(diags), source)
				}
				lirProgram, err := session.Lower(program)
				if err != nil {
					t.Fatalf("Lower failed: %v\nsource:\n%s", err, source)
				}
				codegen, err := session.GenerateModules(lirProgram)
				if err != nil {
					t.Fatalf("GenerateModules failed: %v\nsource:\n%s", err, source)
				}
				codegen.Close()
				if _, err := compileTestExecutable(t, session, program); err != nil {
					t.Fatalf("failed to compile/link snippet: %v\nsource:\n%s", err, source)
				}
			})
		}
	}

	if len(seenSkipped) != len(wantSkipped) {
		t.Errorf("skipped positive sections = %v, want %v", seenSkipped, wantSkipped)
	}
	for title, want := range wantSkipped {
		if seenSkipped[title] != want {
			t.Errorf("positive section %q skipped %d blocks, want %d", title, seenSkipped[title], want)
		}
	}
	if positiveBlocks != wantPositiveBlocks {
		t.Errorf("docs/examples.md has %d positive ```sim blocks, want %d", positiveBlocks, wantPositiveBlocks)
	}
	if checked != wantChecked {
		t.Errorf("checked %d positive snippets, want %d", checked, wantChecked)
	}
}

// TestDocsExamplesNegativeSnippetsReject checks every implemented negative
// example in docs/examples.md fails with exactly one error diagnostic per
// `// ERROR Gx` annotation, with matching category, source line, compiled
// snippet source bytes, and a non-empty line-bounded source span. The expected
// category must also agree with the compiler/report code-to-category mapping.
// Sections for unimplemented features are skipped only through the explicit
// expected-skip set below.
func TestDocsExamplesNegativeSnippetsReject(t *testing.T) {
	t.Parallel()
	wantSkipped := map[string]int{
		"### 2.11.1 句柄无零值（G9，待实现）":             1,
		"### 2.13 类型集合不能作为值类型（G1 / G13）":       1,
		"### 2.15 `--no-panic` 下调用 panic（G14）": 1,
	}
	const (
		wantNegativeBlocks = 19
		wantChecked        = 16
	)

	sections := docsExamplesForTest(t)
	seenSkipped := make(map[string]int)
	negativeBlocks := 0
	checked := 0
	for _, section := range sections {
		if strings.HasPrefix(section.title, "### 1.") || strings.HasPrefix(section.title, "#### 1.") {
			continue
		}
		if !strings.HasPrefix(section.title, "### 2.") {
			if len(section.blocks) != 0 {
				t.Errorf("negative ```sim block under unexpected heading %q", section.title)
			}
			continue
		}
		if len(section.blocks) == 0 {
			continue
		}
		if want, ok := wantSkipped[section.title]; ok {
			if len(section.blocks) != want {
				t.Errorf("%s has %d sim blocks, want %d skipped", section.title, len(section.blocks), want)
			}
			seenSkipped[section.title] = len(section.blocks)
			negativeBlocks += len(section.blocks)
			continue
		}
		for i, snippet := range section.blocks {
			negativeBlocks++
			checked++
			snippet := snippet
			index := i + 1
			t.Run(fmt.Sprintf("%s/%d", section.title, index), func(t *testing.T) {
				source := snippet
				if !strings.Contains(source, "fn main(") {
					source += "\nfn main() {}\n"
				}
				wantAnnotations := docsErrorAnnotations(t, snippet)
				if len(wantAnnotations) == 0 {
					t.Fatal("negative snippet has no `// ERROR Gx` category annotation")
				}
				name := fmt.Sprintf("docs-examples-negative-%s-%d.sim", sectionSlug(section.title), index)
				sourceBytes := []byte(source)
				// Keep an immutable copy so a compiler mutation of the slice
				// passed to check cannot make the source-byte assertion vacuous.
				wantSource := append([]byte(nil), sourceBytes...)
				_, program, diags := check(name, sourceBytes)
				var errors []report.Diagnostic
				for _, diag := range diags {
					if diag.Severity != report.SeverityError {
						continue
					}
					errors = append(errors, diag)
				}
				if len(errors) == 0 {
					t.Fatalf("expected compilation errors %v, got none:\n%s\nsource:\n%s",
						wantAnnotations, formatDiagnostics(diags), source)
				}
				if program != nil {
					t.Errorf("AnalyzeSource returned a program despite error diagnostics")
				}
				if len(errors) != len(wantAnnotations) {
					t.Fatalf("expected %d error diagnostics matching %v, got %d:\n%s\nsource:\n%s",
						len(wantAnnotations), wantAnnotations, len(errors), formatDiagnostics(diags), source)
				}
				claimed := make([]bool, len(errors))
				for _, annotation := range wantAnnotations {
					matched := -1
					for i, diag := range errors {
						if claimed[i] {
							continue
						}
						line, _ := diag.Position.LineCol()
						if line != annotation.line || diag.Category != annotation.category {
							continue
						}
						mapped, ok := report.KnownCategoryFor(diag.Code)
						if !ok || mapped != annotation.category {
							t.Errorf("line %d: diagnostic %s category %s disagrees with report mapping %s (known=%v)",
								line, diag.Code, diag.Category, mapped, ok)
							continue
						}
						if diag.Position.Source == nil || diag.Position.Source.Path() != name {
							t.Errorf("line %d: diagnostic %s has source %v, want %s",
								line, diag.Code, diag.Position.Source, name)
							continue
						}
						if err := validateDocsErrorSpan(diag.Position, annotation.line, wantSource); err != nil {
							t.Errorf("line %d: diagnostic %s %v",
								line, diag.Code, err)
							continue
						}
						matched = i
						break
					}
					if matched < 0 {
						t.Errorf("missing diagnostic on line %d with category %s for `// ERROR` annotation:\n%s",
							annotation.line, annotation.category, formatDiagnostics(diags))
						continue
					}
					claimed[matched] = true
				}
				for i, diag := range errors {
					if claimed[i] {
						continue
					}
					line, col := diag.Position.LineCol()
					t.Errorf("unexpected error diagnostic %s at %d:%d (%s): %s",
						diag.Code, line, col, diag.Category, diag.Message)
				}
			})
		}
	}

	if len(seenSkipped) != len(wantSkipped) {
		t.Errorf("skipped negative sections = %v, want %v", seenSkipped, wantSkipped)
	}
	for title, want := range wantSkipped {
		if seenSkipped[title] != want {
			t.Errorf("negative section %q skipped %d blocks, want %d", title, seenSkipped[title], want)
		}
	}
	if negativeBlocks != wantNegativeBlocks {
		t.Errorf("docs/examples.md has %d negative ```sim blocks, want %d", negativeBlocks, wantNegativeBlocks)
	}
	if checked != wantChecked {
		t.Errorf("checked %d negative snippets, want %d", checked, wantChecked)
	}
}

// validateDocsErrorSpan requires a diagnostic span to reference the exact
// compiled snippet bytes, be non-empty and within that source, and stay on the
// annotated line. Negative examples carry only a line/category annotation (not
// explicit span markers), so the contract is a non-empty span that starts and
// ends on the annotated line rather than a multi-line span.
func validateDocsErrorSpan(pos reader.Position, annotationLine int, compiledSource []byte) error {
	if pos.Source == nil {
		return fmt.Errorf("has nil source")
	}
	src := pos.Source
	if !bytes.Equal(src.Bytes(), compiledSource) {
		return fmt.Errorf("source bytes do not match compiled snippet")
	}
	if pos.Begin < 0 || pos.End > src.Len() || pos.Begin >= pos.End {
		return fmt.Errorf("has invalid span [%d,%d) for source length %d", pos.Begin, pos.End, src.Len())
	}
	beginLine, _ := src.LineCol(pos.Begin)
	if beginLine != annotationLine {
		return fmt.Errorf("span [%d,%d) starts on line %d, want annotation line %d", pos.Begin, pos.End, beginLine, annotationLine)
	}
	endLine, _ := src.LineCol(pos.End)
	if endLine != annotationLine {
		return fmt.Errorf("span [%d,%d) ends on line %d, must stay on annotation line %d", pos.Begin, pos.End, endLine, annotationLine)
	}
	return nil
}

func TestDocsNegativeSpanMustStayOnAnnotationLine(t *testing.T) {
	source := "let x = true\nlet y = false\n"
	sourceBytes := []byte(source)
	src := reader.New("docs-span.sim", []byte(source))
	trueBegin := strings.Index(source, "true")
	line2 := strings.Index(source, "let y")
	samePathDifferentBytes := reader.New("docs-span.sim", []byte("let x = true\nlet y = bogus\n"))
	mutableSource := []byte(source)
	immutableWant := append([]byte(nil), mutableSource...)
	mutableSource[trueBegin] = 'X'
	mutatedPosition := reader.New("docs-span.sim", mutableSource).Position(trueBegin, trueBegin+len("true"))
	cases := []struct {
		name       string
		pos        reader.Position
		wantSource []byte
		line       int
		wantErr    string
	}{
		{
			name:       "mutated source rejected against immutable expected copy",
			pos:        mutatedPosition,
			wantSource: immutableWant,
			line:       1,
			wantErr:    "source bytes do not match compiled snippet",
		},
		{
			name:       "same line span accepted",
			pos:        src.Position(trueBegin, trueBegin+len("true")),
			wantSource: sourceBytes,
			line:       1,
		},
		{
			name:       "same path different bytes rejected",
			pos:        samePathDifferentBytes.Position(trueBegin, trueBegin+len("true")),
			wantSource: sourceBytes,
			line:       1,
			wantErr:    "source bytes do not match compiled snippet",
		},
		{
			name:       "multi-line span rejected",
			pos:        src.Position(trueBegin, line2+len("let")),
			wantSource: sourceBytes,
			line:       1,
			wantErr:    "must stay on annotation line 1",
		},
		{
			name:       "span including newline rejected",
			pos:        src.Position(trueBegin, line2),
			wantSource: sourceBytes,
			line:       1,
			wantErr:    "must stay on annotation line 1",
		},
		{
			name:       "span ending before newline accepted",
			pos:        src.Position(trueBegin, len("let x = true")),
			wantSource: sourceBytes,
			line:       1,
			wantErr:    "",
		},
		{
			name:       "empty span rejected",
			pos:        src.Position(trueBegin, trueBegin),
			wantSource: sourceBytes,
			line:       1,
			wantErr:    "invalid span",
		},
		{
			name:       "wrong start line rejected",
			pos:        src.Position(line2, line2+len("let")),
			wantSource: sourceBytes,
			line:       1,
			wantErr:    "starts on line 2",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDocsErrorSpan(tc.pos, tc.line, tc.wantSource)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateDocsErrorSpan() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateDocsErrorSpan() = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

type docsErrorAnnotation struct {
	line     int
	category report.Category
}

func docsErrorAnnotations(t *testing.T, snippet string) []docsErrorAnnotation {
	t.Helper()
	var annotations []docsErrorAnnotation
	for i, line := range strings.Split(snippet, "\n") {
		location := docsErrorComment.FindStringIndex(line)
		if location == nil {
			continue
		}
		comment := line[location[0]:]
		tokens := docsErrorCategoryToken.FindAllString(comment, -1)
		if len(tokens) != 1 {
			t.Fatalf("line %d: `// ERROR` annotation must name exactly one G-category, got %v: %s", i+1, tokens, line)
		}
		annotations = append(annotations, docsErrorAnnotation{line: i + 1, category: report.Category(tokens[0])})
	}
	return annotations
}

func sectionSlug(title string) string {
	fields := strings.Fields(strings.TrimLeft(title, "# "))
	if len(fields) == 0 {
		return "section"
	}
	return strings.ReplaceAll(fields[0], ".", "_")
}
