package analyze_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func audit4AnalyzeWithTimeout(t *testing.T, source string) []report.Diagnostic {
	t.Helper()
	done := make(chan []report.Diagnostic, 1)
	go func() {
		_, diags := analyzeProgram(source)
		done <- diags
	}()
	select {
	case diags := <-done:
		return diags
	case <-time.After(5 * time.Second):
		t.Fatal("analysis did not terminate")
		return nil
	}
}

func audit4Codes(diags []report.Diagnostic) []report.Code {
	out := make([]report.Code, len(diags))
	for i, d := range diags {
		out[i] = d.Code
	}
	return out
}

func audit4ExpectCodes(t *testing.T, diags []report.Diagnostic, want ...report.Code) {
	t.Helper()
	got := audit4Codes(diags)
	if len(got) != len(want) {
		t.Fatalf("diagnostic codes = %v, want %v\n%+v", got, want, diags)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("diagnostic %d code = %s, want %s\n%+v", i, got[i], want[i], diags)
		}
	}
}

func audit4ParseUnit(t *testing.T, path, source string) analyze.PackageInput {
	t.Helper()
	src := reader.New(path, []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse %s: %v", path, reporter.Diagnostics())
	}
	return analyze.PackageInput{Path: path, File: file}
}

func TestAudit4SelfReferentialGenericBoundsTerminate(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []report.Code
	}{
		{
			name: "param-bound-trait-recursion",
			src: `trait Loop<T: Loop::<T>> {}
trait Show<X> {}
type Box<T: Show::<Box::<T>>> struct { v: T }
type Use = Box::<i32>
fn main() {}`,
			want: []report.Code{report.MissingTraitImpl},
		},
		{
			name: "function-bound-same-args",
			src: `trait Loop<T: Loop::<T>> {}
fn req<T: Loop::<i32>>() {}
fn main() { req::<i32>(); }`,
			want: []report.Code{report.MissingTraitImpl},
		},
		{
			name: "trait-transformed-bound-args",
			src: `trait Loop<T: Loop::<Option::<T>>> {}
fn req<T: Loop::<i32>>() {}
fn main() { req::<i32>(); }`,
			want: []report.Code{report.RecursiveType, report.MissingTraitImpl},
		},
		{
			name: "where-bound-recursion",
			src: `trait Loop<T> where T: Loop::<T> {}
fn req<T: Loop::<i32>>() {}
fn main() { req::<i32>(); }`,
			want: []report.Code{report.MissingTraitImpl},
		},
		{
			name: "bound-type-arg-same-key-placeholder",
			src: `trait Show<X> {}
type Box<T: Show::<Box::<T>>> struct { v: T }
type Use = Box::<i32>
fn main() {}`,
			want: []report.Code{report.MissingTraitImpl},
		},
		{
			name: "concrete-satisfying-bound-is-accepted",
			src: `trait Show<X> {}
type Box<T: Show::<Box::<T>>> struct { v: T }
impl Show::<Box::<i32>> for i32 {}
type Use = Box::<i32>
fn main() {}`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := audit4AnalyzeWithTimeout(t, tc.src)
			audit4ExpectCodes(t, diags, tc.want...)
		})
	}
}

func TestAudit4RecursiveFunctionAliasPatternHelpers(t *testing.T) {
	t.Run("overlap-conflict", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type Callback = () -> Callback
trait Show {}
type Box<T> struct { v: T }
impl<T> Show for Box::<T> {}
impl Show for Box::<Callback> {}
fn main() {}`)
		audit4ExpectCodes(t, diags, report.TraitImplConflict)
		if !strings.Contains(diags[0].Message, "Box<() -> ...>") {
			t.Fatalf("conflict message should format recursive alias safely, got %q", diags[0].Message)
		}
	})
	t.Run("assoc-type-bound", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type Callback = () -> Callback
trait Foo { type A: Copy; }
type Marker struct {}
impl<T> Foo for Marker { type A = Callback }
fn main() {}`)
		audit4ExpectCodes(t, diags, report.MissingTraitImpl)
		if !strings.Contains(diags[0].Message, "() -> ...") {
			t.Fatalf("assoc bound message should format recursive alias safely, got %q", diags[0].Message)
		}
	})
	t.Run("generic-copy-target", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type Callback = () -> Callback
type Pair<A, B> struct { a: A, b: B }
impl<T> Copy for Pair::<Callback, T> {}
fn main() {}`)
		audit4ExpectCodes(t, diags, report.NotCopy, report.NotCopy)
	})
	t.Run("pattern-vars-and-bound-resolution", func(t *testing.T) {
		_, diags := analyzeSource(`type Callback = () -> Callback
trait Show { fn show(self: &Self) -> i32; }
type Box<T> struct { v: T }
impl<T> Show for Box::<T> {
    fn show(self: &Self) -> i32 { return 1 }
}
fn main() {
    let b: Box::<Callback>
    let x: i32 = b.show()
    x;
    {}
}`)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})
}

func audit4CheckPackageHasNoProbeLeak(t *testing.T, pkg *hir.Package) {
	t.Helper()
	if pkg == nil {
		t.Fatal("nil package")
	}
	for _, fn := range pkg.HiddenFunctions {
		if fn != nil && strings.Contains(fn.DisplayName, "$implprobe") {
			t.Fatalf("leaked hidden function: %q", fn.DisplayName)
		}
	}
	for _, m := range pkg.Methods {
		if m != nil && m.Fn != nil && strings.Contains(m.Fn.DisplayName, "$implprobe") {
			t.Fatalf("leaked method: %q", m.Fn.DisplayName)
		}
	}
	for _, impl := range pkg.Impls {
		if impl != nil && strings.Contains(impl.SelfType.String(), "$implprobe") {
			t.Fatalf("leaked impl: %+v", impl)
		}
	}
}

func TestAudit4AssocBoundProbeDoesNotLeakSinglePackage(t *testing.T) {
	pkg, diags := analyzeSource(`trait Has<T> {
    fn f(self: &Self, x: T) -> T;
}
type Marker struct {}
impl<T> Has::<Option::<T>> for Marker {
    fn f(self: &Self, x: Option::<T>) -> Option::<T> { return x }
}
trait Foo<T> { type A: Has::<Option::<T>>; }
impl<T> Foo::<T> for Marker { type A = Marker }
fn main() {}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	audit4CheckPackageHasNoProbeLeak(t, pkg)
}

func TestAudit4AssocBoundProbeDoesNotLeakCrossPackage(t *testing.T) {
	lib := audit4ParseUnit(t, "lib", `pub trait Has<T> { fn f(self: &Self, x: T) -> T; }
pub type Marker struct {}
impl<T> Has::<Option::<T>> for Marker {
    fn f(self: &Self, x: Option::<T>) -> Option::<T> { return x }
}
`)
	mainPkg := audit4ParseUnit(t, "", `use lib as lib
trait Foo<T> { type A: lib::Has::<Option::<T>>; }
impl<T> Foo::<T> for lib::Marker { type A = lib::Marker }
fn main() {}`)
	reporter := report.NewReporter()
	program := analyze.AnalyzePackages([]analyze.PackageInput{lib, mainPkg}, reporter)
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	for _, pkg := range program.Packages {
		for _, fn := range pkg.HiddenFunctions {
			if fn != nil && strings.Contains(fn.DisplayName, "$implprobe") {
				t.Fatalf("leaked hidden function: %q", fn.DisplayName)
			}
		}
		for _, m := range pkg.Methods {
			if m != nil && m.Fn != nil && strings.Contains(m.Fn.DisplayName, "$implprobe") {
				t.Fatalf("leaked method: %q", m.Fn.DisplayName)
			}
		}
		for _, impl := range pkg.Impls {
			if impl != nil && strings.Contains(impl.SelfType.String(), "$implprobe") {
				t.Fatalf("leaked impl: %+v", impl)
			}
		}
	}
}

func TestAudit4GenericAttributesRejected(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []report.Code
	}{
		{
			name: "generic-import-with-body",
			src:  `@import(abs) fn call_abs<T>(x: i32) -> i32 { return x }; fn main() {}`,
			want: []report.Code{report.InvalidAttributeTarget},
		},
		{
			name: "generic-import-without-body",
			src: `@import(abs)
fn call_abs<T>(x: i32) -> i32
fn main() {}`,
			want: []report.Code{report.InvalidAttributeTarget, report.MissingFunctionBody},
		},
		{
			name: "generic-export",
			src:  `@export(c_gen) fn gen<T>(x: i32) -> i32 { return x }; fn main() {}`,
			want: []report.Code{report.InvalidAttributeTarget},
		},
		{
			name: "reserved-main-export",
			src:  `@export(main) fn f(x: i32) -> i32 { return x }; fn main() {}`,
			want: []report.Code{report.InvalidAttributeArgument},
		},
		{
			name: "reserved-main-import",
			src: `@import(main)
fn f() -> i32
fn main() {}`,
			want: []report.Code{report.InvalidAttributeArgument, report.MissingFunctionBody},
		},
		{
			name: "duplicate-export",
			src:  `@export(c_dup) fn a(x: i32) -> i32 { return x }; @export(c_dup) fn b(x: i32) -> i32 { return x }; fn main() {}`,
			want: []report.Code{report.DuplicateDeclaration},
		},
		{
			name: "export-import-collision",
			src: `@import(c_same) fn a(x: i32) -> i32
@export(c_same) fn b(x: i32) -> i32 { return x }
fn main() {}`,
			want: []report.Code{report.DuplicateDeclaration},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := audit4AnalyzeWithTimeout(t, tc.src)
			audit4ExpectCodes(t, diags, tc.want...)
		})
	}
}

func TestAudit4CrossPackageABISymbolCollision(t *testing.T) {
	lib := audit4ParseUnit(t, "lib", `@export(c_same)
pub fn f(x: i32) -> i32 { return x }`)
	mainPkg := audit4ParseUnit(t, "", `@export(c_same) fn g(x: i32) -> i32 { return x }
fn main() {}`)
	reporter := report.NewReporter()
	analyze.AnalyzePackages([]analyze.PackageInput{lib, mainPkg}, reporter)
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.DuplicateDeclaration {
		t.Fatalf("expected duplicate C symbol diagnostic, got %+v", diags)
	}
}

func TestAudit4GenericInherentSelfAssocDiagnostic(t *testing.T) {
	t.Run("uninstantiated", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type S<T> struct { v: T }
impl<T> S::<T> { fn f(self: &Self) -> Self::Item { return *self } }
fn main() {}`)
		audit4ExpectCodes(t, diags, report.InvalidSelfContext)
	})
	t.Run("instantiated", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type S<T> struct { v: T }
impl<T> S::<T> { fn f(self: &Self) -> Self::Item { return *self } }
fn main() {
    let s: S::<i32> = S { v: 1 }
    let _ = s.f()
}`)
		if len(diags) == 0 || diags[0].Code != report.InvalidSelfContext {
			t.Fatalf("expected invalid-self-context diagnostic, got %+v", diags)
		}
	})
	t.Run("non-generic", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type S struct { v: i32 }
impl S { fn f(self: &Self) -> Self::Item { return *self } }
fn main() {}`)
		audit4ExpectCodes(t, diags, report.InvalidSelfContext)
	})
}

func TestAudit4CopyProbePhantomBound(t *testing.T) {
	t.Run("outer-missing-bound-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type Inner<U> struct { x: i32 }
impl<U: Copy> Copy for Inner::<U> {}
type Outer<T> struct { i: Inner::<T> }
impl<T> Copy for Outer::<T> {}
fn main() {}`)
		audit4ExpectCodes(t, diags, report.NotCopy)
		if !strings.Contains(diags[0].Message, "Outer") {
			t.Fatalf("expected Outer not-copy diagnostic, got %q", diags[0].Message)
		}
	})
	t.Run("phantom-inner-alone-valid", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type Inner<U> struct { x: i32 }
impl<U: Copy> Copy for Inner::<U> {}
fn main() {}`)
		audit4ExpectCodes(t, diags)
	})
	t.Run("declared-trait-bound-still-allows-probe", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `trait Show { fn show(self: &Self) -> i32; }
type Box<T: Show> struct { v: T }
impl<T: Show & Copy> Copy for Box::<T> {}
fn main() {}`)
		audit4ExpectCodes(t, diags)
	})
}

func TestAudit4GenericCopyValidationOrderIndependent(t *testing.T) {
	orders := []string{
		`type Inner<T> struct { v: T }
impl<T> Copy for Inner::<T> {}
type Outer<T> struct { inner: Inner::<T> }
impl<T> Copy for Outer::<T> {}
fn main() {}`,
		`type Outer<T> struct { inner: Inner::<T> }
impl<T> Copy for Outer::<T> {}
type Inner<T> struct { v: T }
impl<T> Copy for Inner::<T> {}
fn main() {}`,
	}
	for _, source := range orders {
		t.Run("invalid", func(t *testing.T) {
			diags := audit4AnalyzeWithTimeout(t, source)
			audit4ExpectCodes(t, diags, report.NotCopy, report.NotCopy)
			joined := diags[0].Message + " " + diags[1].Message
			if !strings.Contains(joined, "Inner") || !strings.Contains(joined, "Outer") {
				t.Fatalf("expected both Inner and Outer diagnostics, got %+v", diags)
			}
		})
	}
	validOrders := []string{
		`type Inner<T> struct { v: T }
impl<T: Copy> Copy for Inner::<T> {}
type Outer<T> struct { inner: Inner::<T> }
impl<T: Copy> Copy for Outer::<T> {}
fn main() {}`,
		`type Outer<T> struct { inner: Inner::<T> }
impl<T: Copy> Copy for Outer::<T> {}
type Inner<T> struct { v: T }
impl<T: Copy> Copy for Inner::<T> {}
fn main() {}`,
	}
	for _, source := range validOrders {
		if diags := audit4AnalyzeWithTimeout(t, source); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics for valid nested Copy impls: %+v", diags)
		}
	}
}

func TestAudit4AssocBoundWhereAssumptions(t *testing.T) {
	t.Run("composite-where-supplies-evidence", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `trait Need<X> {}
trait Foo<T> { type A: Need::<Option::<T>>; }
type Marker struct {}
impl<T> Foo::<T> for Marker where Marker: Need::<Option::<T>> { type A = Marker }
fn main() {}`)
		audit4ExpectCodes(t, diags)
	})
	t.Run("composite-where-other-type-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `trait Need<X> {}
trait Foo<T> { type A: Need::<Option::<T>>; }
type Marker struct {}
impl<T> Foo::<T> for Marker where Marker: Need::<T> { type A = Marker }
fn main() {}`)
		audit4ExpectCodes(t, diags, report.MissingTraitImpl)
	})
	t.Run("box-where-supplies-evidence", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `trait Show {}
type Box<T> struct { v: T }
trait Foo<T> { type A: Show; }
type Marker struct {}
impl<T> Foo::<T> for Marker where Box::<T>: Show { type A = Box::<T> }
fn main() {}`)
		audit4ExpectCodes(t, diags)
	})
	t.Run("box-copy-where-supplies-evidence", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type Box<T> struct { v: T }
trait Foo<T> { type A: Copy; }
type Marker struct {}
impl<T> Foo::<T> for Marker where Box::<T>: Copy { type A = Box::<T> }
fn main() {}`)
		audit4ExpectCodes(t, diags)
	})
}

func TestAudit4ImplicitSumInjection(t *testing.T) {
	t.Run("accepted-contexts", func(t *testing.T) {
		_, diags := analyzeSource(`type E enum { A, B: i32 }
fn make(x: i32) -> E { return x }
fn consume(e: E) -> i32 {
    return match e {
        E::A => 0 as i32,
        E::B(v) => v,
    }
}
fn main() {
    let e1: E = 42
    let e2: E = make(7)
    let mut e3: E = E::A
    e3 = 9
    let n: i32 = consume(e1)
    let n2: i32 = consume(7)
    let _ = (e2, e3, n, n2)
}`)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})
	t.Run("unique-exact-payload-among-multiple", func(t *testing.T) {
		_, diags := analyzeSource(`type E enum { A: i32, B: i64 }
fn main() {
    let e: E = 7
    let _ = e
}`)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})
	t.Run("wrong-type-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type E enum { A, B: i32 }
fn main() { let e: E = true; let _ = e }`)
		audit4ExpectCodes(t, diags, report.TypeMismatch)
	})
	t.Run("ambiguous-payload-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type E enum { A, B: i32, C: i32 }
fn main() { let e: E = 7; let _ = e }`)
		audit4ExpectCodes(t, diags, report.TypeMismatch)
	})
}

func TestAudit4NominalCastRules(t *testing.T) {
	t.Run("distinct-structs-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type S struct { x: i32 }
type T struct { x: i32 }
fn main() { let s = S { x: 1 }; let t = s as T; let _ = t }`)
		audit4ExpectCodes(t, diags, report.InvalidCast)
	})
	t.Run("distinct-newtypes-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type A i32
type B i32
fn main() { let a: A = 1 as A; let b = a as B; let _ = b }`)
		audit4ExpectCodes(t, diags, report.InvalidCast)
	})
	t.Run("nominal-to-foreign-numeric-rejected", func(t *testing.T) {
		diags := audit4AnalyzeWithTimeout(t, `type A i32
fn main() { let a: A = 1 as A; let x: i64 = a as i64; let _ = x }`)
		audit4ExpectCodes(t, diags, report.InvalidCast)
	})
	t.Run("direct-underlying-and-numeric-allowed", func(t *testing.T) {
		_, diags := analyzeSource(`type A i32
type B i32
fn main() {
    let a: A = 7 as A
    let raw: i32 = a as i32
    let b: B = raw as B
    let x: i64 = raw as i64
    let _ = (raw, b, x)
}`)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})
}

func TestAudit4ArrayLengthLimit(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want report.Code
	}{
		{
			name: "max-uint64",
			src: `const N: u64 = 18446744073709551615
fn main() { let a: [N]u8 }`,
			want: report.InvalidArrayLength,
		},
		{
			name: "max-int-plus-one",
			src: `const N: u64 = 9223372036854775808
fn main() { let a: [N]u8 }`,
			want: report.InvalidArrayLength,
		},
		{
			name: "negative",
			src: `const N: i32 = -1
type Bad = [N]u8
fn main() {}`,
			want: report.InvalidArrayLength,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := audit4AnalyzeWithTimeout(t, tc.src)
			audit4ExpectCodes(t, diags, tc.want)
		})
	}
	t.Run("normal-lengths", func(t *testing.T) {
		_, diags := analyzeSource(`const N: usize = 3
type Row = [N]i32
type Empty = [0]u8
fn main() { let a: Row; let b: Empty; let _ = (a, b) }`)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})
}

func TestAudit4ExactIntegerFloatLiterals(t *testing.T) {
	negative := []string{
		`fn main() { let x: f32 = 16777217; let _ = x }`,
		`fn main() { let x: f64 = 9007199254740993; let _ = x }`,
		`fn main() { let x: f32 = -16777217; let _ = x }`,
		`fn main() { let x: f32 = 1.0; let _ = match x { -16777217 => 0, _ => 1 } }`,
		`fn take(x: f32) -> f32 { return x }
fn main() { let x: f32 = take(16777217); let _ = x }`,
		`fn main() { let x: f32 = 1.0; let _ = match x { 16777217 => 0, _ => 1 } }`,
	}
	for i, source := range negative {
		diags := audit4AnalyzeWithTimeout(t, source)
		if len(diags) != 1 || diags[0].Code != report.IntegerLiteralOutOfRange {
			t.Fatalf("case %d: expected integer-literal-out-of-range, got %+v", i, diags)
		}
	}
	positive := []string{
		`fn main() { let x: f32 = 16777216; let _ = x }`,
		`fn main() { let x: f64 = 9007199254740992; let _ = x }`,
		`fn main() { let x: f32 = -16777216; let _ = x }`,
		`fn main() { let x: f32 = 1152921504606846976; let _ = x }`,
		`fn main() { let x: f32 = 2; let _ = match x { 3 => 0, _ => 1 } }`,
	}
	for i, source := range positive {
		if diags := audit4AnalyzeWithTimeout(t, source); len(diags) != 0 {
			t.Fatalf("case %d: unexpected diagnostics: %+v", i, diags)
		}
	}
}

func TestAudit4CrossPackageInherentAssociatedCall(t *testing.T) {
	lib := audit4ParseUnit(t, "lib", `pub type Point struct { pub x: i32 }
impl Point {
    fn make(x: i32) -> Point { return Point { x: x } }
}
pub type Box<T> struct { pub value: T }
impl<T> Box::<T> {
    fn make(value: T) -> Box::<T> { return Box { value: value } }
}
pub trait Maker { fn make(x: i32) -> Self; }
impl Maker for Point {
    fn make(x: i32) -> Self { return Point { x: x } }
}
`)
	mainPkg := audit4ParseUnit(t, "", `use lib as lib
fn main() {
    let p: lib::Point = lib::Point::make(3)
    let b: lib::Box::<i32> = lib::Box::<i32>::make(4)
    let q: lib::Point = lib::Maker::make(5)
    let _ = (p, b, q)
}`)
	reporter := report.NewReporter()
	program := analyze.AnalyzePackages([]analyze.PackageInput{lib, mainPkg}, reporter)
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if program == nil {
		t.Fatal("nil program")
	}
}
