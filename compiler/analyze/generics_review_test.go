package analyze_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestGenericDiagnosticsAreDeterministicAndHumanReadable(t *testing.T) {
	source := `trait Show {
    fn show(self: &Self) -> i32
}

type Box<T> struct {
    pub v: T,
}

impl<T> Show for Box::<T> {
    fn show(self: &Self) -> i32 { return 0 }
}

impl<U> Show for Box::<U> {
    fn show(self: &Self) -> i32 { return 1 }
}

fn main() {}
`
	var first string
	for run := 0; run < 5; run++ {
		_, diags := analyzeProgram(source)
		if len(diags) != 1 {
			t.Fatalf("expected 1 diagnostic, got %d: %+v", len(diags), diags)
		}
		diag := diags[0]
		if diag.Code != report.TraitImplConflict {
			t.Fatalf("diagnostic code = %s, want %s", diag.Code, report.TraitImplConflict)
		}
		if strings.Contains(diag.Message, "0x") || strings.Contains(diag.Message, "$implvar") {
			t.Fatalf("diagnostic leaks internal pattern variable: %q", diag.Message)
		}
		if !strings.Contains(diag.Message, "Box<U>") {
			t.Fatalf("diagnostic should print human-readable pattern target: %q", diag.Message)
		}
		if run == 0 {
			first = diag.Message
		} else if diag.Message != first {
			t.Fatalf("diagnostic message changed across runs: %q vs %q", first, diag.Message)
		}
	}
}

func TestCrossPackageFieldMetadataLabelsShared(t *testing.T) {
	parseUnit := func(path, source string) *analyze.PackageInput {
		src := reader.New(path, []byte(source))
		reporter := report.NewReporter()
		file := parse.New(lex.New(src, reporter), reporter).Parse()
		if reporter.HasErrors() {
			t.Fatalf("parse %s: %v", path, reporter.Diagnostics())
		}
		return &analyze.PackageInput{Path: path, File: file}
	}
	lib := parseUnit("lib", `pub type Data struct {
    pub count: i32,
}
`)
	lib.Path = "lib"
	mainPkg := parseUnit("", `use lib as .

fn main() {
    let d: Data = Data { count: true }
    let _ = d
}
`)
	reporter := report.NewReporter()
	analyze.AnalyzePackages([]analyze.PackageInput{*lib, *mainPkg}, reporter)
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.TypeMismatch {
		t.Fatalf("expected one type-mismatch diagnostic, got %+v", diags)
	}
	if len(diags[0].Labels) == 0 {
		t.Fatalf("expected field declaration label from imported package, got none: %+v", diags[0])
	}
	label := diags[0].Labels[0]
	if label.Position.Source == nil || label.Position.Source.Path() != "lib" {
		t.Fatalf("label source = %v, want lib", label.Position.Source)
	}
	if !strings.Contains(label.Message, "field `count` is declared") {
		t.Fatalf("unexpected label message: %q", label.Message)
	}
}
