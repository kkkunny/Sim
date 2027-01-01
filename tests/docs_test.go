package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var simCodeBlockPattern = regexp.MustCompile("(?s)```sim\\n(.*?)```")

// TestDocsExamplesPositiveSnippetsCompile checks that positive examples from
// docs/examples.md pass semantic analysis. Arena and std::meta snippets are
// skipped until those language/library features are implemented (see todo.md).
func TestDocsExamplesPositiveSnippetsCompile(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "examples.md"))
	if err != nil {
		t.Fatalf("read docs/examples.md: %v", err)
	}
	positive, _, ok := strings.Cut(string(raw), "## 2.")
	if !ok {
		t.Fatal("docs/examples.md missing negative examples section")
	}
	matches := simCodeBlockPattern.FindAllStringSubmatch(positive, -1)
	if len(matches) == 0 {
		t.Fatal("docs/examples.md has no positive ```sim code blocks")
	}
	checked := 0
	for i, match := range matches {
		snippet := match[1]
		if strings.Contains(snippet, "Arena::<") ||
			strings.Contains(snippet, "size_of(") ||
			strings.Contains(snippet, "struct_of(") {
			continue
		}
		source := snippet
		if !strings.Contains(source, "fn main(") {
			source += "\nfn main() {}\n"
		}
		_, _, diags := check(fmt.Sprintf("docs-examples-positive-%d.sim", i+1), []byte(source))
		if len(diags) != 0 {
			t.Errorf(
				"docs/examples.md positive example %d failed to analyze:\n%s\nsource:\n%s",
				i+1,
				formatDiagnostics(diags),
				source,
			)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no docs/examples.md positive snippets were checked")
	}
}
