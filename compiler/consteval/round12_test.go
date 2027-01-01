package consteval_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func intArrayValue(n int) hir.ConstValue {
	elems := make([]hir.ConstValue, n)
	for i := range elems {
		elems[i] = hir.ConstValue{Kind: hir.ConstInt, Int: uint64(i)}
	}
	return hir.ConstValue{Kind: hir.ConstArray, Elems: elems}
}

func TestRound12MatchBindingClonesOnce(t *testing.T) {
	const n = 64
	arrType := &types.Array{Length: n, Elem: types.I32}
	localA := &hir.Local{Name: "a", Type: arrType}
	localX := &hir.Local{Name: "x", Type: arrType}
	match := &hir.MatchExpr{
		Type:      arrType,
		Scrutinee: &hir.LocalRef{Local: localA},
		Arms: []*hir.MatchArm{{
			Pattern: &hir.BindingPattern{Local: localX},
			Value:   &hir.LocalRef{Local: localX},
		}},
	}
	expr := &hir.BlockExpr{
		Type: types.UnitType,
		Block: &hir.Block{
			Type: types.UnitType,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: localA, Init: &hir.ConstRef{Type: arrType, Value: intArrayValue(n)}},
				&hir.ExprStmt{Type: arrType, Value: match},
			},
		},
	}
	// 新实现：let 绑定一次复制 + match  scrutinee 一次 + 模式绑定一次 + arm 值一次，
	// 约 4*n 步；旧实现模式绑定后再 bindLocal 二次复制会超过预算。
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4*n + 64, MaxDepth: 64})
	if _, err := ev.Eval(expr); err != nil {
		t.Fatalf("Eval match binding with once-per-node budget: %v", err)
	}
	ev = consteval.NewEvaluator(consteval.Limits{MaxSteps: 32, MaxDepth: 64})
	if _, err := ev.Eval(expr); err == nil {
		t.Fatal("large match binding ignored step budget")
	}
}

func TestRound12FieldAndIndexReadCloneSelectedOnly(t *testing.T) {
	const n = 128
	arrType := &types.Array{Length: n, Elem: types.I32}
	localA := &hir.Local{Name: "a", Type: arrType}
	read := &hir.IndexExpr{
		Base:  &hir.LocalRef{Local: localA},
		Index: &hir.IntLit{Type: types.Usize, Value: 5},
		Type:  types.I32,
	}
	expr := &hir.BlockExpr{
		Type: types.I32,
		Block: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: localA, Init: &hir.ConstRef{Type: arrType, Value: intArrayValue(n)}},
				&hir.ExprStmt{Type: types.I32, Value: read},
			},
		},
	}
	// let 绑定复制根数组一次（n 步），索引读取只复制选中元素一次，总步数接近 n。
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: n + 64, MaxDepth: 64})
	got, err := ev.Eval(expr)
	if err != nil {
		t.Fatalf("Eval index read with selected-only budget: %v", err)
	}
	if got.Kind != hir.ConstInt || got.Int != 5 {
		t.Fatalf("index read result = %+v, want 5", got)
	}
	// 旧实现会先复制整个基数组再复制选中元素，需要约 2*n 步。
	ev = consteval.NewEvaluator(consteval.Limits{MaxSteps: n + 8, MaxDepth: 64})
	if _, err := ev.Eval(expr); err != nil {
		t.Fatalf("selected-only budget still too tight: %v", err)
	}
}

func TestRound12NestedIndexedCompoundAssignmentAliasIndependent(t *testing.T) {
	inner := &types.Array{Length: 2, Elem: types.I32}
	outer := &types.Array{Length: 2, Elem: inner}
	local := &hir.Local{Name: "a", Type: outer}
	innerVal := hir.ConstValue{Kind: hir.ConstArray, Elems: []hir.ConstValue{
		{Kind: hir.ConstInt, Int: 1},
		{Kind: hir.ConstInt, Int: 2},
	}}
	outerVal := hir.ConstValue{Kind: hir.ConstArray, Elems: []hir.ConstValue{
		innerVal,
		{Kind: hir.ConstArray, Elems: []hir.ConstValue{
			{Kind: hir.ConstInt, Int: 3},
			{Kind: hir.ConstInt, Int: 4},
		}},
	}}
	target := &hir.IndexExpr{
		Base: &hir.IndexExpr{
			Base:  &hir.LocalRef{Local: local},
			Index: &hir.IntLit{Type: types.Usize, Value: 0},
			Type:  inner,
		},
		Index: &hir.IntLit{Type: types.Usize, Value: 1},
		Type:  types.I32,
	}
	assign := &hir.AssignExpr{
		Target:     target,
		Value:      &hir.IntLit{Type: types.I32, Value: 5},
		TargetType: types.I32,
		Compound:   &hir.CompoundAssign{Kind: hir.CompoundAssignBinary, Op: hir.Add},
	}
	readOther := &hir.IndexExpr{
		Base: &hir.IndexExpr{
			Base:  &hir.LocalRef{Local: local},
			Index: &hir.IntLit{Type: types.Usize, Value: 1},
			Type:  inner,
		},
		Index: &hir.IntLit{Type: types.Usize, Value: 0},
		Type:  types.I32,
	}
	expr := &hir.BlockExpr{
		Type: types.I32,
		Block: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: &hir.ConstRef{Type: outer, Value: outerVal}},
				&hir.ExprStmt{Type: types.UnitType, Value: assign},
				&hir.ExprStmt{Type: types.I32, Value: readOther},
			},
		},
	}
	got, err := consteval.NewEvaluator(consteval.Limits{MaxSteps: 512, MaxDepth: 64}).Eval(expr)
	if err != nil {
		t.Fatalf("Eval nested indexed compound assignment: %v", err)
	}
	if got.Kind != hir.ConstInt || got.Int != 3 {
		t.Fatalf("sibling element = %+v, want 3 (alias leaked)", got)
	}
	// 读取被修改元素确认结果。
	readChanged := &hir.IndexExpr{
		Base: &hir.IndexExpr{
			Base:  &hir.LocalRef{Local: local},
			Index: &hir.IntLit{Type: types.Usize, Value: 0},
			Type:  inner,
		},
		Index: &hir.IntLit{Type: types.Usize, Value: 1},
		Type:  types.I32,
	}
	expr.Block.Stmts[2] = &hir.ExprStmt{Type: types.I32, Value: readChanged}
	got, err = consteval.NewEvaluator(consteval.Limits{MaxSteps: 512, MaxDepth: 64}).Eval(expr)
	if err != nil {
		t.Fatalf("Eval modified nested element: %v", err)
	}
	if got.Kind != hir.ConstInt || got.Int != 7 {
		t.Fatalf("modified element = %+v, want 7", got)
	}
}

func TestRound12PlaceReadRespectsMaxDepth(t *testing.T) {
	inner := &types.Array{Length: 1, Elem: types.I32}
	outer := &types.Array{Length: 1, Elem: inner}
	local := &hir.Local{Name: "a", Type: outer}
	read := &hir.IndexExpr{
		Base:  &hir.LocalRef{Local: local},
		Index: &hir.IntLit{Type: types.Usize, Value: 0},
		Type:  inner,
	}
	expr := &hir.BlockExpr{
		Type: inner,
		Block: &hir.Block{
			Type: inner,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: &hir.ConstRef{Type: outer, Value: hir.ConstValue{Kind: hir.ConstArray, Elems: []hir.ConstValue{{
					Kind:  hir.ConstArray,
					Elems: []hir.ConstValue{{Kind: hir.ConstInt, Int: 9}},
				}}}}},
				&hir.ExprStmt{Type: inner, Value: read},
			},
		},
	}
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 64, MaxDepth: 2})
	if _, err := ev.Eval(expr); err == nil {
		t.Fatal("deep place read ignored MaxDepth")
	}
}
