package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func parseArchitectureTestFile(t *testing.T, path, source string) *ast.File {
	t.Helper()
	src := reader.New(path, []byte(source))
	rep := report.NewReporter()
	file := parse.New(lex.New(src, rep), rep).Parse()
	if rep.HasErrors() {
		t.Fatalf("parse %s: %+v", path, rep.Diagnostics())
	}
	return file
}

func TestAnalyzerReuseDoesNotLeakDeclarationsOrImports(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	analyzer.projectPackages = map[string]*packageExports{
		"lib": {Path: "lib"},
	}

	first := analyzer.Analyze(parseArchitectureTestFile(t, "first.sim", `use lib as l
fn helper() {}
fn main() {}
`))
	if rep.HasErrors() {
		t.Fatalf("first analysis diagnostics: %+v", rep.Diagnostics())
	}
	if first == nil || len(first.Functions) != 2 {
		t.Fatalf("first package = %+v, want helper and main", first)
	}

	second := analyzer.Analyze(parseArchitectureTestFile(t, "second.sim", `use lib as l
fn main() {
    helper()
}
`))
	if second == nil {
		t.Fatal("second analysis returned nil package")
	}
	diags := rep.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.UnknownIdentifier {
		t.Fatalf("second analysis diagnostics = %+v, want only unknown-identifier for leaked helper", diags)
	}
	if len(second.Functions) != 1 || second.Functions[0].Name != "main" {
		t.Fatalf("second package functions = %+v, want only main", second.Functions)
	}
}

func TestAnalyzerClearsNewFunctionFlagAfterFinalPasses(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "generic.sim", `fn id<T>(x: T) -> T {
    return x
}

fn main() {
    let x: i32 = id(1)
    x;
    {}
}
`))
	if rep.HasErrors() {
		t.Fatalf("generic analysis diagnostics: %+v", rep.Diagnostics())
	}
	if pkg == nil {
		t.Fatal("generic analysis returned nil package")
	}
	if analyzer.hasNewFunctions {
		t.Fatal("hasNewFunctions must be cleared after final passes run")
	}
}

func TestAnalyzerFinalPassGating(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	analyzer.Analyze(parseArchitectureTestFile(t, "gating.sim", `fn main() {
    let s: str = "x"
    let t: str = s
    s;
    t;
    let bad: i32 = true
    bad;
    {}
}
`))
	diags := rep.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.TypeMismatch {
		t.Fatalf("diagnostics = %+v, want only the earlier type-mismatch", diags)
	}
}

func TestAnalyzePackagesRunsFinalPassesForCrossPackageGeneric(t *testing.T) {
	lib := PackageInput{Path: "lib", File: parseArchitectureTestFile(t, "lib.sim", `pub fn consume<T>(x: T) -> T {
    let y = x
    y;
    return x
}
`)}
	mainPkg := PackageInput{Path: "", File: parseArchitectureTestFile(t, "main.sim", `use lib
fn main() {
    let s: str = "x"
    let t: str = lib::consume(s)
    t;
    {}
}
`)}
	rep := report.NewReporter()
	program := AnalyzePackages([]PackageInput{lib, mainPkg}, rep)
	if program == nil {
		t.Fatal("AnalyzePackages returned nil program")
	}
	diags := rep.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.UseAfterMove {
		t.Fatalf("diagnostics = %+v, want single use-after-move from instantiated generic", diags)
	}
}
