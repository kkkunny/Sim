package load

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func writeLoadFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadTestOptions(t *testing.T) Options {
	t.Helper()
	project := t.TempDir()
	stdRoot := t.TempDir()
	writeLoadFile(t, stdRoot, "prelude/lib.sim", "pub const PRELUDE_OK: i32 = 1\n")
	return Options{
		ProjectRoot: project,
		StdRoot:     stdRoot,
		Prelude:     []string{"std/prelude"},
	}
}

func TestCollectReferencedPackagesGenericAndPattern(t *testing.T) {
	source := `trait Shape: dep::Base {
    type Item: assoc::Bound
    const N: tparam::T
    fn get<T: method::Bound>(self: &Self) -> ret::R where T: whereb::W
}
impl<T: imp::B> implt::Tr::<argt::A> for host::Ty where T: implw::W {
    type I = associmpl::V
    const C: cimpl::T = pathimpl::V
    fn f(x: fparam::P) -> freturn::R where fw::X: fb::Y {}
}
fn call<T: callbound::B>() {
    genericcall::<callarg::A>()
    method::<callarg2::B>()
    let s = sty::S { field: expr::V }
    match s {
        patpkg::Color::Red => expr2::V,
        local::Red => value,
    }
}
`
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	refs := collectReferencedPackages(file)
	got := make(map[string]int)
	for _, ref := range refs {
		got[ref.pkgPath]++
	}
	want := []string{
		"dep", "assoc", "tparam", "method", "ret", "whereb",
		"imp", "implt", "argt", "host", "implw", "associmpl", "cimpl", "pathimpl",
		"fparam", "freturn", "fw", "fb",
		"callbound", "callarg", "callarg2", "sty", "expr", "expr2", "patpkg",
	}
	for _, pkg := range want {
		if got[pkg] == 0 {
			t.Errorf("missing referenced package %q in %+v", pkg, got)
		}
	}
	if got["local"] != 0 {
		t.Errorf("local enum pattern path was treated as package reference: %+v", got)
	}
}

func TestParseProjectDependencyCycle(t *testing.T) {
	opts := loadTestOptions(t)
	writeLoadFile(t, opts.ProjectRoot, "main.sim", "use a\nfn main() {}\n")
	writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "use b\n")
	writeLoadFile(t, opts.ProjectRoot, "b/lib.sim", "use a\n")
	reporter := report.NewReporter()
	inputs := ParseProjectWithOptions(opts, reporter)
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.DependencyCycle {
		t.Fatalf("diagnostics = %+v, want one dependency-cycle", diags)
	}
	seen := make(map[string]int)
	for _, input := range inputs {
		seen[input.Path]++
	}
	for _, pkg := range []string{"std/prelude", "b", "a", ""} {
		if seen[pkg] != 1 {
			t.Fatalf("package %q loaded %d times, inputs = %+v", pkg, seen[pkg], seen)
		}
	}
}

func TestParseProjectSkipsMissingPackagesAndDependencies(t *testing.T) {
	opts := loadTestOptions(t)
	writeLoadFile(t, opts.ProjectRoot, "main.sim", "use missing_pkg\nfn main() { missing_dep::f() }\n")
	reporter := report.NewReporter()
	inputs := ParseProjectWithOptions(opts, reporter)
	if len(reporter.Diagnostics()) != 0 {
		t.Fatalf("unexpected load diagnostics: %+v", reporter.Diagnostics())
	}
	paths := make(map[string]bool)
	for _, input := range inputs {
		paths[input.Path] = true
	}
	if paths["missing_pkg"] || paths["missing_dep"] {
		t.Fatalf("missing packages should not be loaded: %+v", paths)
	}
	if !paths[""] || !paths["std/prelude"] {
		t.Fatalf("expected main and prelude inputs: %+v", paths)
	}
}

func TestParseProjectReportsMissingProjectRoot(t *testing.T) {
	opts := loadTestOptions(t)
	opts.ProjectRoot = filepath.Join(t.TempDir(), "does-not-exist")
	reporter := report.NewReporter()
	inputs := ParseProjectWithOptions(opts, reporter)
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.UnknownPath {
		t.Fatalf("diagnostics = %+v, want one unknown-path", diags)
	}
	if len(inputs) != 2 {
		t.Fatalf("inputs = %+v, want prelude and empty main package", inputs)
	}
}

func TestParseProjectReportsUnreadablePackageDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode 000 directories")
	}
	opts := loadTestOptions(t)
	writeLoadFile(t, opts.ProjectRoot, "main.sim", "use locked\nfn main() {}\n")
	locked := filepath.Join(opts.ProjectRoot, "locked")
	writeLoadFile(t, locked, "lib.sim", "pub const X: i32 = 1\n")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	reporter := report.NewReporter()
	ParseProjectWithOptions(opts, reporter)
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.UnknownPath {
		t.Fatalf("diagnostics = %+v, want one unknown-path", diags)
	}
}

func TestParseProjectDependencyOrderingAndMultiFileMerge(t *testing.T) {
	project := t.TempDir()
	writeLoadFile(t, project, "main.sim", "use a\nuse b\nfn main() {}\n")
	writeLoadFile(t, project, "a/lib.sim", "use base\n")
	writeLoadFile(t, project, "b/lib.sim", "use base\n")
	writeLoadFile(t, project, "base/z.sim", "pub const Z: i32 = 1\n")
	writeLoadFile(t, project, "base/a.sim", "pub const A: i32 = 2\n")
	reporter := report.NewReporter()
	inputs := ParseProject(project, reporter)
	if len(reporter.Diagnostics()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", reporter.Diagnostics())
	}
	var custom []string
	byPath := make(map[string]int)
	for i, input := range inputs {
		if input.Path != "" && len(input.Path) >= 4 && input.Path[:4] == "std/" {
			continue
		}
		custom = append(custom, input.Path)
		byPath[input.Path] = i
	}
	wantOrder := []string{"base", "a", "b", ""}
	if len(custom) != len(wantOrder) {
		t.Fatalf("custom package inputs = %v, want %v", custom, wantOrder)
	}
	for i := range wantOrder {
		if custom[i] != wantOrder[i] {
			t.Fatalf("custom package order = %v, want %v", custom, wantOrder)
		}
	}
	for _, input := range inputs {
		if input.Path != "base" {
			continue
		}
		if len(input.File.Decls) != 2 {
			t.Fatalf("merged base declarations = %d, want 2", len(input.File.Decls))
		}
		if input.File.Decls[0].DeclName().Text != "A" || input.File.Decls[1].DeclName().Text != "Z" {
			t.Fatalf("merged base declaration order = %s, %s; want A, Z",
				input.File.Decls[0].DeclName().Text, input.File.Decls[1].DeclName().Text)
		}
	}
}

func TestCollectReferencedPackagesPathFallbackOrder(t *testing.T) {
	source := `fn main() {
    a::b::foo()
    a::b::c::bar()
}
`
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	refs := collectReferencedPackages(file)
	if len(refs) != 2 {
		t.Fatalf("refs = %+v, want 2 path references", refs)
	}
	if refs[0].pkgPath != "a/b" || len(refs[0].fallbacks) != 1 || refs[0].fallbacks[0] != "a" {
		t.Fatalf("3-segment candidates = %+v, want a/b then a", refs[0])
	}
	if refs[1].pkgPath != "a/b/c" || len(refs[1].fallbacks) != 1 || refs[1].fallbacks[0] != "a/b" {
		t.Fatalf("4-segment candidates = %+v, want a/b/c then a/b", refs[1])
	}
}

func TestParseProjectPrefersLongestExistingPackagePrefix(t *testing.T) {
	t.Run("3 segment path ignores malformed parent", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { a::b::foo() }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/b/lib.sim", "pub fn foo() {}\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "fn broken(\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a/b"] || paths["a"] {
			t.Fatalf("loaded packages = %+v, want a/b without parent a", paths)
		}
	})

	t.Run("4 segment path ignores malformed parents", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { a::b::c::foo() }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/b/c/lib.sim", "pub fn foo() {}\n")
		writeLoadFile(t, opts.ProjectRoot, "a/b/lib.sim", "fn broken(\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "fn also_broken(\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a/b/c"] || paths["a/b"] || paths["a"] {
			t.Fatalf("loaded packages = %+v, want only a/b/c among a hierarchy", paths)
		}
	})

	t.Run("falls back to shorter prefix when longer missing", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { a::b::foo() }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub fn foo() {}\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a"] || paths["a/b"] {
			t.Fatalf("loaded packages = %+v, want fallback parent a without a/b", paths)
		}
	})

	t.Run("std nested path does not load project parent std", func(t *testing.T) {
		project := t.TempDir()
		stdRoot := t.TempDir()
		writeLoadFile(t, project, "main.sim", "fn main() { std::io::print() }\n")
		writeLoadFile(t, project, "std/lib.sim", "fn broken(\n")
		writeLoadFile(t, stdRoot, "prelude/lib.sim", "pub const PRELUDE_OK: i32 = 1\n")
		writeLoadFile(t, stdRoot, "io/lib.sim", "pub fn print() {}\n")
		opts := Options{
			ProjectRoot: project,
			StdRoot:     stdRoot,
			Prelude:     []string{"std/prelude"},
		}
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["std/io"] || paths["std"] {
			t.Fatalf("loaded packages = %+v, want std/io without parent std", paths)
		}
	})
}

func TestParseProjectRequiresSourceFilesForProjectPackages(t *testing.T) {
	t.Run("empty type named directory is not a package", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { let c = a::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub type Color enum { Red }\n")
		if err := os.MkdirAll(filepath.Join(opts.ProjectRoot, "a", "Color"), 0o755); err != nil {
			t.Fatal(err)
		}
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a"] || paths["a/Color"] {
			t.Fatalf("loaded packages = %+v, want a without empty a/Color directory", paths)
		}
	})

	t.Run("non-source files do not make a package", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { let c = a::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub type Color enum { Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/Color/README.md", "not a package\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a"] || paths["a/Color"] {
			t.Fatalf("loaded packages = %+v, want a without non-source a/Color", paths)
		}
	})

	t.Run("unused longer candidate is not loaded when fallback declares type", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { let c = a::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub type Color enum { Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/Color/lib.sim", "pub const MARKER: i32 = 1\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a"] || paths["a/Color"] {
			t.Fatalf("loaded packages = %+v, want a without unused a/Color", paths)
		}
	})

	t.Run("longer candidate is loaded when fallback lacks type", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { let c = a::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub const OTHER: i32 = 1\n")
		writeLoadFile(t, opts.ProjectRoot, "a/Color/lib.sim", "pub const Red: i32 = 1\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a/Color"] || paths["a"] {
			t.Fatalf("loaded packages = %+v, want only needed a/Color", paths)
		}
	})

	t.Run("semantic-invalid longer candidate is not loaded", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { let c = a::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub type Color enum { Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/Color/lib.sim", "pub fn broken() -> i32 { return true }\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a"] || paths["a/Color"] {
			t.Fatalf("loaded packages = %+v, want a without semantic-invalid a/Color", paths)
		}
	})

	t.Run("malformed longer candidate is not loaded", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "fn main() { let c = a::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub type Color enum { Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "a/Color/lib.sim", "fn broken(\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["a"] || paths["a/Color"] {
			t.Fatalf("loaded packages = %+v, want a without malformed a/Color", paths)
		}
	})

	t.Run("alias path does not load unrelated directories", func(t *testing.T) {
		opts := loadTestOptions(t)
		writeLoadFile(t, opts.ProjectRoot, "main.sim", "use lib as l\nfn main() { let c: l::Color = l::Color::Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "lib/lib.sim", "pub type Color enum { Red }\n")
		writeLoadFile(t, opts.ProjectRoot, "l/lib.sim", "fn broken(\n")
		writeLoadFile(t, opts.ProjectRoot, "l/Color/lib.sim", "fn broken(\n")
		writeLoadFile(t, opts.ProjectRoot, "l/Color/other.sim", "pub const MARKER: i32 = 1\n")
		reporter := report.NewReporter()
		inputs := ParseProjectWithOptions(opts, reporter)
		if diags := reporter.Diagnostics(); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		paths := make(map[string]bool)
		for _, input := range inputs {
			paths[input.Path] = true
		}
		if !paths["lib"] || paths["l"] || paths["l/Color"] {
			t.Fatalf("loaded packages = %+v, want lib without alias-named unrelated directories", paths)
		}
	})
}

func TestParseProjectRepeatedAmbiguousReferencesUseCachedProbe(t *testing.T) {
	opts := loadTestOptions(t)
	var b strings.Builder
	b.WriteString("fn main() {\n")
	for i := 0; i < 800; i++ {
		b.WriteString("    let v: i32 = a::Color::Red\n")
	}
	b.WriteString("}\n")
	writeLoadFile(t, opts.ProjectRoot, "main.sim", b.String())
	writeLoadFile(t, opts.ProjectRoot, "a/lib.sim", "pub type Color enum { Red }\n")
	writeLoadFile(t, opts.ProjectRoot, "a/Color/lib.sim", "pub const MARKER: i32 = 1\n")
	start := time.Now()
	reporter := report.NewReporter()
	inputs := ParseProjectWithOptions(opts, reporter)
	elapsed := time.Since(start)
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if elapsed >= loadPerfDeadline() {
		t.Fatalf("loading 800 repeated ambiguous references took %s, want <%s", elapsed, loadPerfDeadline())
	}
	paths := make(map[string]bool)
	for _, input := range inputs {
		paths[input.Path] = true
	}
	if !paths["a"] || paths["a/Color"] {
		t.Fatalf("loaded packages = %+v, want a without unused a/Color", paths)
	}
}

func TestParseProjectPreludeAliasFallbackRecognizesBuiltinTypes(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		broken  []string
		notLoad string
	}{
		{
			name:    "option",
			source:  "use std::prelude as p\nfn main() {\n    let x: p::Option::<i32> = p::Option::Some(1)\n}\n",
			broken:  []string{"p/Option/lib.sim"},
			notLoad: "p/Option",
		},
		{
			name:    "ordering",
			source:  "use std::prelude as p\nfn main() {\n    let o: p::Ordering = p::Ordering::Equal\n}\n",
			broken:  []string{"p/Ordering/lib.sim"},
			notLoad: "p/Ordering",
		},
		{
			name:    "result",
			source:  "use std::prelude as p\nfn main() {\n    let r: p::Result::<i32, i32> = p::Result::Ok(1)\n}\n",
			broken:  []string{"p/Result/lib.sim"},
			notLoad: "p/Result",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := loadTestOptions(t)
			writeLoadFile(t, opts.ProjectRoot, "main.sim", tc.source)
			for _, rel := range tc.broken {
				writeLoadFile(t, opts.ProjectRoot, rel, "fn broken(\n")
			}
			reporter := report.NewReporter()
			inputs := ParseProjectWithOptions(opts, reporter)
			if diags := reporter.Diagnostics(); len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			paths := make(map[string]bool)
			for _, input := range inputs {
				paths[input.Path] = true
			}
			if !paths[""] || !paths["std/prelude"] || paths[tc.notLoad] {
				t.Fatalf("loaded packages = %+v, want main and std/prelude without %s", paths, tc.notLoad)
			}
		})
	}
}
