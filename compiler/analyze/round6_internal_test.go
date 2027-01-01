package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func TestRound6ProbeMapsAreScopedAndCleared(t *testing.T) {
	reporter := report.NewReporter()
	analyzer := New(reporter)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "probe-scope.sim", `trait Base<T> {}
trait Sub<T>: Base::<T> {}
trait Foo<T> { type A: Base::<T>; }
type Marker struct {}
impl<T: Sub::<T>> Foo::<T> for Marker { type A = T }

type Box<U> struct { v: U }
type Outer<T> struct { b: Box::<T> }
impl<T> Copy for Outer::<T> where Box::<T>: Copy {}

fn main() {}
`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if analyzer.genericImplStore == nil {
		t.Fatal("missing generic impl store")
	}
	if len(analyzer.genericImplStore.probeTraits) != 0 {
		t.Fatalf("probe trait map leaked %d entries", len(analyzer.genericImplStore.probeTraits))
	}
	if len(analyzer.genericImplStore.copyProbeTraits) != 0 {
		t.Fatalf("copy probe assumption map leaked %d entries", len(analyzer.genericImplStore.copyProbeTraits))
	}
}

func TestRound6CopyProbeDoesNotLeakHIR(t *testing.T) {
	reporter := report.NewReporter()
	analyzer := New(reporter)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "copy-probe-leak.sim", `trait Show { fn show(self: &Self) -> i32; }
type Box<U> struct { pub v: U, }
type Inner<U: Show> struct { pub v: U, }
type Outer<T> struct { pub b: Box::<T>, }
impl<U: Copy> Copy for Box::<U> {}
impl<U: Copy> Show for Box::<U> { fn show(self: &Self) -> i32 { return 1 } }
impl<T: Copy> Copy for Inner::<Box::<T>> where Box::<T>: Show {}
impl<T> Copy for Outer::<T> where Box::<T>: Copy {}
fn main() {
    let a: Inner::<Box::<i32>> = Inner { v: Box { v: 3 } }
    let b: Inner::<Box::<i32>> = a
    let o: Outer::<i32> = Outer { b: Box { v: 4 } }
    let p: Outer::<i32> = o
    let _ = b;
    let _ = p;
}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	for _, fn := range pkg.HiddenFunctions {
		if fn != nil && strings.Contains(fn.DisplayName, "$copyprobe") {
			t.Fatalf("copy probe leaked hidden function %q", fn.DisplayName)
		}
	}
	for _, method := range pkg.Methods {
		if method != nil && strings.Contains(method.SelfType.String(), "$copyprobe") {
			t.Fatalf("copy probe leaked method on %s", method.SelfType)
		}
	}
	for _, impl := range pkg.Impls {
		if impl != nil && strings.Contains(impl.SelfType.String(), "$copyprobe") {
			t.Fatalf("copy probe leaked impl for %s", impl.SelfType)
		}
	}
}
