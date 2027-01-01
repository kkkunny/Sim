package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func TestRound7CopyProbeDoesNotLeakGenericTraitInstances(t *testing.T) {
	reporter := report.NewReporter()
	analyzer := New(reporter)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round7-copy-probe-leak.sim", `trait Base<T> {}
trait Child<T>: Base::<T> {}
trait Grand<T>: Child::<T> {}
type Box<U> struct { pub v: U, }
impl<U: Base::<U> & Copy> Copy for Box::<U> {}
type Outer<T> struct { pub b: Box::<T>, }
impl<T: Grand::<T> & Copy> Copy for Outer::<T> {}
fn main() {}
`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if analyzer.genericImplStore != nil {
		if len(analyzer.genericImplStore.probeTraits) != 0 {
			t.Fatalf("probeTraits leaked %d entries", len(analyzer.genericImplStore.probeTraits))
		}
		if len(analyzer.genericImplStore.copyProbeTraits) != 0 {
			t.Fatalf("copyProbeTraits leaked %d entries", len(analyzer.genericImplStore.copyProbeTraits))
		}
	}
	for tmpl, instances := range analyzer.genericTraitInstances {
		for key, trait := range instances {
			if strings.Contains(key, "$copyprobe") || strings.Contains(key, "$implvar") || strings.Contains(key, "$implunbound") ||
				traitReferencesSyntheticProbe(trait) {
				t.Fatalf("generic trait instance for %s leaked synthetic args: key=%q trait=%v", tmpl.name, key, trait.GenericArgs)
			}
		}
	}
	for tmpl, instances := range analyzer.genericTypeInstances {
		for key, instance := range instances {
			if strings.Contains(key, "$copyprobe") || strings.Contains(key, "$implvar") ||
				typeReferencesSyntheticProbe(instance) {
				t.Fatalf("generic type instance for %s leaked synthetic args: key=%q instance=%v", tmpl.name, key, instance)
			}
		}
	}
	for gi, instances := range analyzer.genericImplInstances {
		for key, impl := range instances {
			if strings.Contains(key, "$copyprobe") || strings.Contains(key, "$implvar") ||
				(impl != nil && typeReferencesSyntheticProbe(impl.SelfType)) {
				t.Fatalf("generic impl instance %s leaked synthetic args: key=%q impl=%v", gi.displayTarget(), key, impl.SelfType)
			}
		}
	}
	for _, impl := range pkg.Impls {
		if impl != nil && (strings.Contains(impl.SelfType.String(), "$copyprobe") ||
			strings.Contains(impl.SelfType.String(), "$implunbound") ||
			strings.Contains(impl.SelfType.String(), "$implvar")) {
			t.Fatalf("HIR impl leaked synthetic self type %s", impl.SelfType)
		}
	}
	for _, method := range pkg.Methods {
		if method != nil && strings.Contains(method.SelfType.String(), "$copyprobe") {
			t.Fatalf("HIR method leaked synthetic self type %s", method.SelfType)
		}
	}
}
