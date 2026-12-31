package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestBorrowLivePostLoopLiveness(t *testing.T) {
	src := reader.New("test.sim", []byte(`fn main() {
    let mut x: i32 = 1
    let r: &mut i32 = &mut x
    let mut i: i32 = 0
    for i < 2 {
        i = i + 1
    }
    *r = 3
    {}
}`))
	rep := report.NewReporter()
	file := parse.New(lex.New(src, rep), rep).Parse()
	if rep.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", rep.Diagnostics())
	}
	pkg := New(rep).Analyze(file)
	if rep.HasErrors() {
		t.Fatalf("analyze diagnostics: %+v", rep.Diagnostics())
	}
	var fn *hir.Function
	for _, f := range pkg.Functions {
		if f != nil && f.Name == "main" {
			fn = f
		}
	}
	if fn == nil || fn.Body == nil {
		t.Fatal("main function body missing")
	}
	var r *hir.Local
	var forExpr *hir.ForExpr
	for _, stmt := range fn.Body.Stmts {
		switch s := stmt.(type) {
		case *hir.LetStmt:
			if s.Local != nil && s.Local.Name == "r" {
				r = s.Local
			}
		case *hir.ExprStmt:
			if e, ok := s.Value.(*hir.ForExpr); ok {
				forExpr = e
			}
		}
	}
	if r == nil || forExpr == nil {
		t.Fatalf("r=%v forExpr=%v, want both present", r, forExpr)
	}
	lc := newLiveChecker()
	lc.computeFunction(fn)
	if !lc.exprLiveOut[forExpr][r] {
		t.Fatalf("r should be live after loop, got %v", lc.exprLiveOut[forExpr])
	}
	if !lc.exprLiveOut[forExpr.Cond][r] {
		t.Fatalf("r should be live across loop condition, got %v", lc.exprLiveOut[forExpr.Cond])
	}
	if len(forExpr.Body.Stmts) == 0 {
		t.Fatal("loop body is empty")
	}
	first := forExpr.Body.Stmts[0]
	if !lc.stmtLiveOut[first][r] {
		t.Fatalf("r should remain live in loop body for post-loop use, got %v", lc.stmtLiveOut[first])
	}
}
