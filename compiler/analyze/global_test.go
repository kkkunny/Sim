package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestAnalyzeGlobals(t *testing.T) {
	pkg, diags := analyzeSource(`const BASE: i32 = 4

let READONLY: i32 = BASE + 1
let mut COUNTER: i32 = 2
let INFERRED = 9
let ZERO: bool
let mut ARR: [2]i32

@import(c_var)
pub let C_VAR: i32

fn main() {
    COUNTER = READONLY
    let x: i32 = COUNTER
    let b: bool = ZERO
    ARR[0] = x
    x; b;
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(pkg.Globals) != 6 {
		t.Fatalf("global count = %d, want 6", len(pkg.Globals))
	}
	readonly := pkg.Globals[0]
	if readonly.Name != "READONLY" || readonly.Mutable || !readonly.HasInit ||
		readonly.Init.Kind != hir.ConstInt || readonly.Init.Int != 5 || !types.Equal(readonly.Type, types.I32) {
		t.Fatalf("READONLY = %+v", readonly)
	}
	counter := pkg.Globals[1]
	if !counter.Mutable || !counter.HasInit || counter.Init.Int != 2 {
		t.Fatalf("COUNTER = %+v", counter)
	}
	inferred := pkg.Globals[2]
	if !types.Equal(inferred.Type, types.I64) || inferred.Init.Int != 9 {
		t.Fatalf("INFERRED = %+v", inferred)
	}
	zero := pkg.Globals[3]
	if zero.HasInit || !types.Equal(zero.Type, types.BoolType) {
		t.Fatalf("ZERO = %+v", zero)
	}
	arr := pkg.Globals[4]
	if !arr.Mutable || arr.HasInit || !types.Equal(arr.Type, &types.Array{Length: 2, Elem: types.I32}) {
		t.Fatalf("ARR = %+v", arr)
	}
	ext := pkg.Globals[5]
	if !ext.Pub || !ext.External || ext.ImportSymbol != "c_var" || ext.HasInit || !types.Equal(ext.Type, types.I32) {
		t.Fatalf("C_VAR = %+v", ext)
	}
}

func TestAnalyzeGlobalDiagnostics(t *testing.T) {
	expectDiagnostic(t, "let S: str = \"\"\nfn main() {}", report.InvalidGlobalType)
	expectDiagnostic(t, "let G: i32 = true\nfn main() {}", report.TypeMismatch)
	expectDiagnostic(t, "let G: i32 = 1\nfn main() { G = 2 }", report.ImmutableAssignment)
	expectDiagnostic(t, "let G: i32 = 1\nfn main() { let r = &G; let _ = r }", report.InvalidBorrowPlace)
	expectDiagnostic(t, "let G: i32 = 1\nlet H: i32 = G\nfn main() {}", report.ConstEvalError)
	expectDiagnostic(t, "@import(c_var)\nconst C: i32 = 1\nfn main() {}", report.InvalidAttributeTarget)
}
