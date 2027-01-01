package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func TestRound8NonGenericTraitDefaultClosureDoesNotLeak(t *testing.T) {
	source := `trait Wrapper {
    fn run(self: &Self) -> i32 {
        let f = fn() -> i32 {
            return 2
        }
        return f()
    }
}
fn main() {}`
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "non-generic-default-closure.sim", source))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	for _, fn := range pkg.HiddenFunctions {
		if fn != nil && strings.HasPrefix(fn.Name, "$closure$") {
			t.Fatalf("validation-only trait default closure leaked into package: %q", fn.Name)
		}
	}
	if len(analyzer.validationFunctions) == 0 {
		t.Fatal("expected non-generic trait default body to be tracked for final validation")
	}
}

func TestRound8NonGenericTraitDefaultRunsFinalOwnershipChecks(t *testing.T) {
	source := `trait Wrapper {
    fn run(self: &Self) {
        let mut v: i32 = 1
        let r: &i32 = &v
        v = 2
        let _ = r
    }
}
fn main() {}`
	rep := report.NewReporter()
	New(rep).Analyze(parseArchitectureTestFile(t, "non-generic-default-borrow.sim", source))
	diags := rep.Diagnostics()
	if len(diags) == 0 || diags[0].Code != report.BorrowConflict {
		t.Fatalf("diagnostics = %+v, want borrow-conflict", diags)
	}
}
