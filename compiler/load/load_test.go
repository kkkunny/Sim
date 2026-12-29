package load

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestCollectReferencedPackages(t *testing.T) {
	source := `use a::b
const N: x::T = y::v
fn f(p: z::P) -> w::R {
    let q: u::Q = v::make()
    v::make()
}
`
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	refs := collectReferencedPackages(file)
	var got []string
	for _, ref := range refs {
		got = append(got, ref.pkgPath)
	}
	want := []string{"a/b", "x", "y", "z", "w", "u", "v", "v"}
	if len(got) != len(want) {
		t.Fatalf("referenced packages = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("referenced packages = %v, want %v", got, want)
		}
	}
}

func TestParseProjectUsesConfiguredStdRoot(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "main.sim"), []byte("use std::custom\nfn main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stdRoot, "custom"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stdRoot, "custom", "lib.sim"), []byte("pub fn value() -> i32 { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reporter := report.NewReporter()
	inputs := ParseProjectWithOptions(Options{
		ProjectRoot: project,
		StdRoot:     stdRoot,
		Prelude:     []string{"std/custom"},
	}, reporter)
	if len(reporter.Diagnostics()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", reporter.Diagnostics())
	}
	seen := make(map[string]int)
	for _, input := range inputs {
		seen[input.Path]++
	}
	if seen["std/custom"] != 1 || seen[""] != 1 {
		t.Fatalf("loaded package inputs = %+v", inputs)
	}
}
