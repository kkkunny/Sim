package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestAnalyzeCopyImplMarksValidatedNominal(t *testing.T) {
	pkg, diags := analyzeSource(`type Pair struct {
    x: i32,
    y: bool,
}

impl Copy for Pair {}

fn main() {}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	nominal, ok := pkg.Types[0].Type.(*types.Nominal)
	if !ok {
		t.Fatalf("type declaration = %T, want *types.Nominal", pkg.Types[0].Type)
	}
	if !nominal.Copy || !types.IsCopy(nominal) {
		t.Fatalf("Pair should be marked Copy after validation: %+v", nominal)
	}
}

func TestAnalyzeInvalidCopyImplLeavesNominalNonCopy(t *testing.T) {
	pkg, diags := analyzeSource(`type Inner struct {
    x: i32,
}

type Outer struct {
    inner: Inner,
}

impl Copy for Outer {}

fn main() {}`)
	if len(diags) == 0 {
		t.Fatal("expected not-copy diagnostic")
	}
	for _, td := range pkg.Types {
		if nominal, ok := td.Type.(*types.Nominal); ok && types.IsCopy(nominal) {
			t.Fatalf("invalid Copy impl left %s marked Copy", nominal)
		}
	}
}
