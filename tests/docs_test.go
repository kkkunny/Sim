package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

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
// generation, and native linking when the snippet itself defines main. Only
// the explicitly listed sections for unimplemented features are skipped; the
// skipped set and counts are asserted so new examples cannot be skipped by
// content heuristics.
func TestDocsExamplesPositiveSnippetsCompile(t *testing.T) {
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
				hasMain := strings.Contains(source, "fn main(")
				if !hasMain {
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
				if hasMain {
					if _, err := compileTestExecutable(t, session, program); err != nil {
						t.Fatalf("failed to compile/link snippet with main: %v\nsource:\n%s", err, source)
					}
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
// example in docs/examples.md fails with exactly the G-categories annotated by
// its `// ERROR Gx` comments. Sections for unimplemented features are skipped
// only through the explicit expected-skip set below.
func TestDocsExamplesNegativeSnippetsReject(t *testing.T) {
	wantSkipped := map[string]int{
		"### 2.11 引用/句柄无零值（G9）":                1,
		"### 2.13 类型集合不能作为值类型（G1 / G13）":       1,
		"### 2.15 `--no-panic` 下调用 panic（G14）": 1,
	}
	const (
		wantNegativeBlocks = 18
		wantChecked        = 15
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
				wantCategories := docsExpectedErrorCategories(snippet)
				if len(wantCategories) == 0 {
					t.Fatal("negative snippet has no `// ERROR Gx` category annotation")
				}
				name := fmt.Sprintf("docs-examples-negative-%s-%d.sim", sectionSlug(section.title), index)
				_, program, diags := check(name, []byte(source))
				var errors []report.Diagnostic
				gotCategories := make(map[report.Category]bool)
				for _, diag := range diags {
					if diag.Severity != report.SeverityError {
						continue
					}
					errors = append(errors, diag)
					gotCategories[diag.Category] = true
				}
				if len(errors) == 0 {
					t.Fatalf("expected compilation errors %v, got none:\n%s\nsource:\n%s",
						wantCategories, formatDiagnostics(diags), source)
				}
				if program != nil {
					t.Errorf("AnalyzeSource returned a program despite error diagnostics")
				}
				for category := range wantCategories {
					if !gotCategories[category] {
						t.Errorf("missing expected error category %s:\n%s", category, formatDiagnostics(diags))
					}
				}
				for category := range gotCategories {
					if !wantCategories[category] {
						t.Errorf("unexpected error category %s:\n%s", category, formatDiagnostics(diags))
					}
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

func docsExpectedErrorCategories(snippet string) map[report.Category]bool {
	categories := make(map[report.Category]bool)
	for _, line := range strings.Split(snippet, "\n") {
		if !docsErrorComment.MatchString(line) {
			continue
		}
		for _, token := range docsErrorCategoryToken.FindAllString(line, -1) {
			categories[report.Category(token)] = true
		}
	}
	return categories
}

func sectionSlug(title string) string {
	fields := strings.Fields(strings.TrimLeft(title, "# "))
	if len(fields) == 0 {
		return "section"
	}
	return strings.ReplaceAll(fields[0], ".", "_")
}
