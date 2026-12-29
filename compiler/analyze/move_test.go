package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestAnalyzeMarksMoveUseInHIR(t *testing.T) {
	pkg, diags := analyzeSource(`type Pair struct { text: str, n: i32 }
fn main() {
    let p = Pair { text: "x", n: 1 }
    let q = p
    let _ = q
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body
	init := body.Stmts[1].(*hir.LetStmt).Init
	ref, ok := init.(*hir.LocalRef)
	if !ok {
		t.Fatalf("second let init = %T, want *hir.LocalRef", init)
	}
	if !ref.Move {
		t.Fatal("moving read of non-Copy local should be marked Move in HIR")
	}
}

func TestAnalyzeCopyUseIsNotMarkedMove(t *testing.T) {
	pkg, diags := analyzeSource(`type Pair struct { x: i32 }
impl Copy for Pair {}
fn main() {
    let p = Pair { x: 1 }
    let q = p
    let _ = q
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	init := pkg.Functions[0].Body.Stmts[1].(*hir.LetStmt).Init
	ref, ok := init.(*hir.LocalRef)
	if !ok {
		t.Fatalf("second let init = %T, want *hir.LocalRef", init)
	}
	if ref.Move {
		t.Fatal("Copy read must not be marked as Move")
	}
}

func TestAnalyzeRejectsUseAfterMove(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let s: str = "x"
    let t = s
    let _ = t
    let u = s
    let _ = u
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.UseAfterMove {
		t.Fatalf("diagnostics = %+v, want one use-after-move", diags)
	}
}
