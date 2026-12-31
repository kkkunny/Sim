package analyze_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func review3ParseUnit(t *testing.T, path, source string) analyze.PackageInput {
	t.Helper()
	src := reader.New(path, []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse %s: %v", path, reporter.Diagnostics())
	}
	return analyze.PackageInput{Path: path, File: file}
}

func review3DiagnosticCodes(diags []report.Diagnostic) []report.Code {
	codes := make([]report.Code, len(diags))
	for i, diag := range diags {
		codes[i] = diag.Code
	}
	return codes
}

func TestReview3GenericTraitTransformedRecursionTerminates(t *testing.T) {
	source := `trait Loop<T>: Loop::<Option::<T>> {}
fn req<T: Loop::<i32>>() {}
fn main() {
    req::<i32>();
}
`
	done := make(chan []report.Diagnostic, 1)
	go func() {
		_, diags := analyzeProgram(source)
		done <- diags
	}()
	select {
	case diags := <-done:
		foundCyclic := false
		for _, diag := range diags {
			if diag.Code == report.CyclicTrait {
				foundCyclic = true
			}
		}
		if !foundCyclic {
			t.Fatalf("expected cyclic-trait diagnostic, got %+v", diags)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("generic trait transformed-argument recursion did not terminate")
	}
}

func TestReview3GenericTraitDifferentArgsFinite(t *testing.T) {
	_, diags := analyzeSource(`trait Base<T> {}
trait Mid<T>: Base::<i32> {}
type X struct {}
impl Base::<i32> for X {}
impl Mid::<str> for X {}
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestReview3GenericStructPathIsNotEnum(t *testing.T) {
	for _, source := range []string{
		`type Box<T> struct { v: T }
fn main() {
    let x = Box::Something;
}
`,
		`type Box<T> struct { v: T }
fn main() {
    let x = Box::<i32>::Something;
}
`,
		`type Box<T> struct { v: T }
fn main() {
    let b: Box::<i32> = Box { v: 1 }
    match b {
        Box::Something => 1,
        _ => 2,
    }
    {}
}
`,
	} {
		_, diags := analyzeSource(source)
		if len(diags) == 0 {
			t.Fatalf("expected diagnostic for non-enum generic path:\n%s", source)
		}
		foundNotEnum := false
		for _, diag := range diags {
			if diag.Code == report.NotEnum {
				foundNotEnum = true
			}
		}
		if !foundNotEnum {
			t.Fatalf("expected not-enum diagnostic, got %+v", diags)
		}
	}
}

func TestReview3QualifiedGenericStructPathIsNotEnum(t *testing.T) {
	lib := review3ParseUnit(t, "lib", `pub type Box<T> struct { pub v: T }
`)
	mainPkg := review3ParseUnit(t, "", `use lib as l
fn main() {
    let x = l::Box::Something;
    let y = l::Box::<i32>::Something;
}
`)
	reporter := report.NewReporter()
	analyze.AnalyzePackages([]analyze.PackageInput{lib, mainPkg}, reporter)
	diags := reporter.Diagnostics()
	if len(diags) != 2 {
		t.Fatalf("expected two not-enum diagnostics, got %+v", diags)
	}
	for _, diag := range diags {
		if diag.Code != report.NotEnum {
			t.Fatalf("diagnostic = %+v, want not-enum", diag)
		}
	}
}

func TestReview3GenericCopyProbeOrderIndependent(t *testing.T) {
	for _, source := range []string{
		`type Good<T> struct { v: T }
type Bad<U> struct { v: U }
impl<T: Copy> Copy for Good::<T> {}
impl<U> Copy for Bad::<U> {}
fn main() {}
`,
		`type Good<T> struct { v: T }
type Bad<U> struct { v: U }
impl<U> Copy for Bad::<U> {}
impl<T: Copy> Copy for Good::<T> {}
fn main() {}
`,
	} {
		_, diags := analyzeSource(source)
		if len(diags) != 1 || diags[0].Code != report.NotCopy || !strings.Contains(diags[0].Message, "Bad") {
			t.Fatalf("expected single not-copy for Bad, got %+v", diags)
		}
	}
	_, diags := analyzeSource(`type Pair<A, B> struct { a: A, b: B }
impl<A: Copy, B> Copy for Pair::<A, B> {}
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.NotCopy || !strings.Contains(diags[0].Message, "`b`") {
		t.Fatalf("expected not-copy for field b, got %+v", diags)
	}
}

func TestReview3GenericCopyConcreteFieldForwardDeclaration(t *testing.T) {
	_, diags := analyzeSource(`type Inner struct { x: i32 }
impl Copy for Inner {}
type Box<T> struct { i: Inner, v: T }
impl<T: Copy> Copy for Box::<T> {}
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	_, diags = analyzeSource(`type Inner struct { s: str }
impl Copy for Inner {}
type Box<T> struct { i: Inner, v: T }
impl<T: Copy> Copy for Box::<T> {}
fn main() {}
`)
	if len(diags) != 2 {
		t.Fatalf("expected not-copy for Inner and Box, got %+v", diags)
	}
	for _, diag := range diags {
		if diag.Code != report.NotCopy {
			t.Fatalf("diagnostic = %+v, want not-copy", diag)
		}
	}
}

func TestReview3GenericCopyTraitBoundsAndSupertraits(t *testing.T) {
	validSources := []string{
		`trait Show { fn show(self: &Self) -> i32 }
type Box<T: Show> struct { v: T }
impl<T: Show & Copy> Copy for Box::<T> {}
fn main() {}
`,
		`trait Base: Copy {}
type Box<T> struct { v: T }
impl<T: Base> Copy for Box::<T> {}
fn main() {}
`,
		`trait Mid: Copy {}
trait Base: Mid {}
type Box<T> struct { v: T }
impl<T: Base> Copy for Box::<T> {}
fn main() {}
`,
		`trait Base<T>: Copy {}
type Box<T> struct { v: T }
impl<T: Base::<i32>> Copy for Box::<T> {}
fn main() {}
`,
		`type Box<T> struct { v: T }
impl<T> Copy for Box::<T> where T: Copy {}
fn main() {}
`,
		`trait Base: Copy {}
type Box<T: Base> struct { v: T }
impl<T> Copy for Box::<T> {}
fn main() {}
`,
	}
	for _, source := range validSources {
		_, diags := analyzeSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics for valid generic Copy impl:\n%s\n%+v", source, diags)
		}
	}
	_, diags := analyzeSource(`trait Show { fn show(self: &Self) -> i32 }
type Box<T: Show> struct { v: T }
impl<T: Show> Copy for Box::<T> {}
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.NotCopy {
		t.Fatalf("expected not-copy when T lacks Copy bound, got %+v", diags)
	}
}

func TestReview3GenericTypeFiniteRecursionOrderIndependent(t *testing.T) {
	orders := []string{
		`type List<T> struct { head: T, rest: () -> List::<i32> }
type UseA = List::<str>
type UseB = List::<i32>
fn main() {}
`,
		`type List<T> struct { head: T, rest: () -> List::<i32> }
type UseB = List::<i32>
type UseA = List::<str>
fn main() {}
`,
		`type List<T> struct { head: T, rest: () -> List::<i32> }
type UseA = List::<str>
type UseB = List::<i32>
type UseC = List::<bool>
fn main() {}
`,
		`type List<T> struct { head: T, rest: () -> List::<i32> }
type UseC = List::<bool>
type UseA = List::<str>
type UseB = List::<i32>
fn main() {}
`,
		`type Swap<T, U> struct { f: () -> Swap::<U, T> }
type Use = Swap::<str, i32>
fn main() {}
`,
	}
	for _, source := range orders {
		_, diags := analyzeSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics:\n%s\n%+v", source, diags)
		}
	}
	_, diags := analyzeSource(`type Loop<T> struct { next: () -> Loop::<Option::<T>> }
type Use = Loop::<i32>
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.RecursiveType {
		t.Fatalf("expected recursive-type for diverging transformation, got %+v", diags)
	}
}

func TestReview3GenericAssocTypeBoundPatterns(t *testing.T) {
	_, diags := analyzeSource(`trait Has<T> {}
type Marker struct {}
impl<T> Has::<Option::<T>> for Marker {}
trait Foo<T> { type A: Has::<Option::<T>> }
impl<T> Foo::<T> for Marker { type A = Marker }
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics for blanket impl pattern: %+v", diags)
	}
	_, diags = analyzeSource(`trait Foo<T> { type A: Copy }
type Marker struct {}
impl<T: Copy> Foo::<T> for Marker { type A = T }
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics for bounded pattern value: %+v", diags)
	}
	_, diags = analyzeSource(`trait Foo<T> { type A: Copy }
type Marker struct {}
impl<T> Foo::<T> for Marker { type A = T }
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.MissingTraitImpl {
		t.Fatalf("expected missing-trait-impl for unproven pattern value, got %+v", diags)
	}
	_, diags = analyzeSource(`trait Foo<T> { type A: Copy }
type Marker struct {}
impl<T: Copy> Foo::<T> for Marker { type A = Option::<T> }
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics for Copy Option<T>: %+v", diags)
	}
	_, diags = analyzeSource(`trait Foo<T> { type A: Copy }
type Marker struct {}
impl<T> Foo::<T> for Marker { type A = Option::<T> }
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.MissingTraitImpl {
		t.Fatalf("expected missing-trait-impl for Option<T> without Copy bound, got %+v", diags)
	}
	_, diags = analyzeSource(`type Wrap<T> struct { v: T }
impl<T: Copy> Copy for Wrap::<T> {}
trait Foo<T> { type A: Copy }
type Marker struct {}
impl<T: Copy> Foo::<T> for Marker { type A = Wrap::<T> }
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics for generic Copy Wrap<T>: %+v", diags)
	}
	_, diags = analyzeSource(`type Wrap<T> struct { v: T }
impl<T: Copy> Copy for Wrap::<T> {}
trait Foo<T> { type A: Copy }
type Marker struct {}
impl<T> Foo::<T> for Marker { type A = Wrap::<T> }
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.MissingTraitImpl {
		t.Fatalf("expected missing-trait-impl for Wrap<T> without Copy bound, got %+v", diags)
	}
	_, diags = analyzeSource(`trait Has<T> {}
trait Need {}
type Marker struct {}
impl<T: Need> Has::<Option::<T>> for Marker {}
trait Foo<T> { type A: Has::<Option::<T>> }
impl<T> Foo::<T> for Marker { type A = Marker }
fn main() {}
`)
	if len(diags) != 1 || diags[0].Code != report.MissingTraitImpl {
		t.Fatalf("expected missing-trait-impl when blanket bound is unproven, got %+v", diags)
	}
	_, diags = analyzeSource(`trait Has<T> {}
trait Need {}
type Marker struct {}
impl<T: Need> Has::<Option::<T>> for Marker {}
trait Foo<T> { type A: Has::<Option::<T>> }
impl<T: Need> Foo::<T> for Marker { type A = Marker }
fn main() {}
`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics when blanket bound is proven: %+v", diags)
	}
}

func TestReview3MissingAssocTypeNoBogusTraitDeclarationError(t *testing.T) {
	_, diags := analyzeSource(`trait Tr<T> {
    type Item;
    fn get(self: &Self) -> Self::Item;
}
type X struct {}
impl<T> Tr::<T> for X {
    fn get(self: &Self) -> Self::Item { return self.get() }
}
fn main() {}
`)
	if len(diags) != 1 {
		t.Fatalf("expected exactly one diagnostic, got %+v", diags)
	}
	if diags[0].Code != report.MissingTraitItem || !strings.Contains(diags[0].Message, "Item") {
		t.Fatalf("diagnostic = %+v, want missing-trait-item Item", diags[0])
	}
	_, diags = analyzeSource(`trait Tr {
    type Item;
    fn get(self: &Self) -> Self::Item;
}
type X struct {}
impl Tr for X {
}
fn main() {}
`)
	codes := review3DiagnosticCodes(diags)
	if len(codes) != 2 || codes[0] != report.MissingTraitItem || codes[1] != report.MissingTraitItem {
		t.Fatalf("expected two missing-trait-item diagnostics, got %+v", diags)
	}
}
