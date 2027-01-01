package analyze_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound6GroupedNegativeLiteralKeepsSignedMinAdaptation(t *testing.T) {
	pkg, diags := analyzeSource(`fn main() {
    let a: i32 = -(2147483648)
    let b: i32 = -((2147483648))
    let c: i8 = -(128)
    a; b; c;
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body
	want := []struct {
		typ   types.Type
		value uint64
	}{
		{types.I32, 0x80000000},
		{types.I32, 0x80000000},
		{types.I8, 0x80},
	}
	for i, expected := range want {
		let, ok := body.Stmts[i].(*hir.LetStmt)
		if !ok {
			t.Fatalf("stmt %d = %T, want *hir.LetStmt", i, body.Stmts[i])
		}
		if !types.Equal(let.Local.Type, expected.typ) {
			t.Fatalf("binding %d type = %s, want %s", i, let.Local.Type, expected.typ)
		}
		lit, ok := let.Init.(*hir.IntLit)
		if !ok {
			t.Fatalf("binding %d init = %T, want *hir.IntLit", i, let.Init)
		}
		if lit.Value != expected.value {
			t.Fatalf("binding %d value = %#x, want %#x", i, lit.Value, expected.value)
		}
	}
	_, diags = analyzeSource(`fn main() {
    let x: i8 = -(129)
    x;
}`)
	if len(diags) != 1 || diags[0].Code != report.IntegerLiteralOutOfRange {
		t.Fatalf("grouped negative overflow diagnostics = %+v, want one %s", diags, report.IntegerLiteralOutOfRange)
	}
}

func TestRound6CrossPackageGenericTraitDefaultClosuresProcessed(t *testing.T) {
	lib := review3ParseUnit(t, "lib", `pub trait Wrapper<T> {
    fn wrap(self: &Self, x: T) -> T
    fn keep(self: &Self, x: T) -> T {
        let f = fn() -> T { return x }
        return f()
    }
}
`)
	mainPkg := review3ParseUnit(t, "", `use lib as .
type Local struct {
    pub n: i32,
}
impl Wrapper::<i32> for Local {
    fn wrap(self: &Self, x: i32) -> i32 { return self.n + x }
}
fn main() {
    let local: Local = Local { n: 2 }
    let value: i32 = local.keep(5)
    if value != 5 {
        let boom: i32 = 1 / 0
        boom;
    }
    {}
}
`)
	reporter := report.NewReporter()
	program := analyze.AnalyzePackages([]analyze.PackageInput{lib, mainPkg}, reporter)
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if program == nil {
		t.Fatal("AnalyzePackages returned nil program")
	}
	closureCount := 0
	for _, pkg := range program.Packages {
		if pkg == nil {
			continue
		}
		if pkg.Path == "lib" && len(pkg.HiddenFunctions) != 0 {
			t.Fatalf("lib package leaked %d hidden function(s) from generic trait instantiation", len(pkg.HiddenFunctions))
		}
		for _, fn := range pkg.HiddenFunctions {
			if fn == nil {
				continue
			}
			if strings.HasPrefix(fn.Name, "$closure$") {
				closureCount++
			}
			for _, capture := range fn.Captures {
				if capture == nil {
					continue
				}
				if capture.Mode == hir.CaptureNone || capture.PlaceLocal == nil {
					t.Fatalf("hidden function %q (%s) has unprocessed capture %+v in package %q", fn.Name, fn.DisplayName, capture, pkg.Path)
				}
			}
		}
	}
	if closureCount == 0 {
		t.Fatal("expected synthesized default method closure in main package")
	}
}

func TestRound6CompositeCopyAssumptionsAndUnconstrainedParams(t *testing.T) {
	sources := []string{
		`type Box<U> struct { v: U }
type Outer<T> struct { b: Box::<T> }
impl<T> Copy for Outer::<T> where Box::<T>: Copy {}
fn main() {}`,
		`trait Show { fn show(self: &Self) -> i32 }
type Box<U> struct { v: U }
type Inner<U: Show> struct { v: U }
impl<U: Copy> Copy for Box::<U> {}
impl<U: Copy> Show for Box::<U> { fn show(self: &Self) -> i32 { return 1 } }
impl<T: Copy> Copy for Inner::<Box::<T>> where Box::<T>: Show {}
fn main() {}`,
		`trait Show { fn show(self: &Self) -> i32 }
type Box<U> struct { v: U }
type Inner<U: Show> struct { v: U }
impl<T: Copy> Copy for Inner::<Box::<T>> where Box::<T>: Show & Copy {}
fn main() {}`,
		`type X struct { x: i32 }
impl<T> Copy for X {}
fn use_twice(v: X) -> i32 {
    let a: X = v
    let b: X = v
    return a.x + b.x
}
fn main() {
    let x: X = X { x: 3 }
    let n: i32 = use_twice(x)
    n;
}`,
		`trait Marker {}
type X struct {}
impl<T> Marker for X {}
fn require<U: Marker>() {}
fn main() { require::<X>(); }`,
	}
	for i, source := range sources {
		_, diags := analyzeSource(source)
		if len(diags) != 0 {
			t.Fatalf("source %d: unexpected diagnostics: %+v", i, diags)
		}
	}
}
