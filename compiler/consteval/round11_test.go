package consteval_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound11IndexedAssignmentClonesEachNodeOnce(t *testing.T) {
	const n = 256
	elems := make([]hir.ConstValue, n)
	for i := range elems {
		elems[i] = hir.ConstValue{Kind: hir.ConstInt, Int: uint64(i)}
	}
	arrType := &types.Array{Length: n, Elem: types.I32}
	local := &hir.Local{Name: "a", Type: arrType}
	base := &hir.LocalRef{Local: local}
	idx := &hir.IntLit{Type: types.Usize, Value: 3}
	target := &hir.IndexExpr{Base: base, Index: idx, Type: types.I32}
	assign := &hir.AssignExpr{
		Target:     target,
		Value:      &hir.IntLit{Type: types.I32, Value: 99},
		TargetType: types.I32,
	}
	read := &hir.IndexExpr{Base: &hir.LocalRef{Local: local}, Index: &hir.IntLit{Type: types.Usize, Value: 3}, Type: types.I32}
	expr := &hir.BlockExpr{
		Type: types.I32,
		Block: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: &hir.ConstRef{Type: arrType, Value: hir.ConstValue{Kind: hir.ConstArray, Elems: elems}}},
				&hir.ExprStmt{Type: types.UnitType, Value: assign},
				&hir.ExprStmt{Type: types.I32, Value: read},
			},
		},
	}

	// 新语义下 let 绑定两次复制、索引写根值一次复制、尾部读取一次复制，约 4*n 步；
	// 旧实现的索引读/写双重复制会超过该预算。
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4*n + 64, MaxDepth: 64})
	got, err := ev.Eval(expr)
	if err != nil {
		t.Fatalf("Eval indexed assignment with once-per-node budget: %v", err)
	}
	if got.Kind != hir.ConstInt || got.Int != 99 {
		t.Fatalf("indexed assignment result = %+v, want 99", got)
	}

	ev = consteval.NewEvaluator(consteval.Limits{MaxSteps: 32, MaxDepth: 64})
	if _, err := ev.Eval(expr); err == nil {
		t.Fatal("large aggregate indexed assignment ignored step budget")
	}
}
