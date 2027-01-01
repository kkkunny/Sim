package consteval_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func nestedFieldChain(base hir.Expr, depth int, typ types.Type) hir.Expr {
	cur := base
	curType := typ
	for i := 0; i < depth; i++ {
		cur = &hir.FieldExpr{Base: cur, FieldIndex: 0, Type: typ}
		curType = typ
	}
	_ = curType
	return cur
}

func TestRound13RawFieldReadChargesDepthAndSteps(t *testing.T) {
	outerType := types.Type(types.I32)
	value := hir.ConstValue{Kind: hir.ConstInt, Int: 7}
	depth := 24
	for i := 0; i < depth; i++ {
		nominal := types.NewContext().Nominal(types.NominalKey{PackagePath: "p", Name: "N"})
		nominal.Underlying = &types.Struct{Fields: []types.StructField{{Name: "next", Type: outerType}}}
		outerType = nominal
		value = hir.ConstValue{Kind: hir.ConstStruct, Elems: []hir.ConstValue{value}}
	}
	local := &hir.Local{Name: "v", Type: outerType}
	field := nestedFieldChain(&hir.LocalRef{Local: local}, depth, outerType)
	field.(*hir.FieldExpr).Type = types.I32
	expr := &hir.BlockExpr{
		Type: types.I32,
		Block: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: &hir.ConstRef{Type: outerType, Value: value}},
				&hir.ExprStmt{Type: types.I32, Value: field},
			},
		},
	}
	if _, err := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4096, MaxDepth: uint32(depth + 8)}).Eval(expr); err != nil {
		t.Fatalf("deep field read failed with sufficient budget: %v", err)
	}
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4096, MaxDepth: 8})
	if _, err := ev.Eval(expr); err == nil {
		t.Fatal("deep raw field chain ignored MaxDepth")
	}
	ev = consteval.NewEvaluator(consteval.Limits{MaxSteps: uint64(depth / 2), MaxDepth: uint32(depth + 8)})
	if _, err := ev.Eval(expr); err == nil {
		t.Fatal("deep raw field chain ignored MaxSteps")
	}
}

func TestRound13DeepTupleChainChargesDepth(t *testing.T) {
	outerType := types.Type(types.I32)
	value := hir.ConstValue{Kind: hir.ConstInt, Int: 3}
	depth := 20
	for i := 0; i < depth; i++ {
		outerType = &types.Tuple{Elems: []types.Type{outerType}}
		value = hir.ConstValue{Kind: hir.ConstTuple, Elems: []hir.ConstValue{value}}
	}
	local := &hir.Local{Name: "v", Type: outerType}
	var chain hir.Expr = &hir.LocalRef{Local: local}
	for i := 0; i < depth; i++ {
		chain = &hir.IndexExpr{Base: chain, IsTuple: true, TupleIndex: 0, Type: types.I32}
	}
	expr := &hir.BlockExpr{
		Type: types.I32,
		Block: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: &hir.ConstRef{Type: outerType, Value: value}},
				&hir.ExprStmt{Type: types.I32, Value: chain},
			},
		},
	}
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4096, MaxDepth: 8})
	if _, err := ev.Eval(expr); err == nil {
		t.Fatal("deep raw tuple chain ignored MaxDepth")
	}
}

func TestRound13DeepAssignmentPlaceTargetChargesDepthAndSteps(t *testing.T) {
	outerType := types.Type(types.I32)
	value := hir.ConstValue{Kind: hir.ConstInt, Int: 1}
	depth := 24
	for i := 0; i < depth; i++ {
		nominal := types.NewContext().Nominal(types.NominalKey{PackagePath: "p", Name: "N"})
		nominal.Underlying = &types.Struct{Fields: []types.StructField{{Name: "next", Type: outerType}}}
		outerType = nominal
		value = hir.ConstValue{Kind: hir.ConstStruct, Elems: []hir.ConstValue{value}}
	}
	local := &hir.Local{Name: "v", Type: outerType}
	target := nestedFieldChain(&hir.LocalRef{Local: local}, depth, outerType)
	assign := &hir.AssignExpr{
		Target:     target,
		Value:      &hir.IntLit{Type: types.I32, Value: 5},
		TargetType: types.I32,
	}
	expr := &hir.BlockExpr{
		Type: types.UnitType,
		Block: &hir.Block{
			Type: types.UnitType,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: &hir.ConstRef{Type: outerType, Value: value}},
				&hir.ExprStmt{Type: types.UnitType, Value: assign},
			},
		},
	}
	if _, err := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4096, MaxDepth: uint32(depth + 8)}).Eval(expr); err != nil {
		t.Fatalf("deep assignment target failed with sufficient budget: %v", err)
	}
	if _, err := consteval.NewEvaluator(consteval.Limits{MaxSteps: 4096, MaxDepth: 8}).Eval(expr); err == nil {
		t.Fatal("deep assignment place target ignored MaxDepth")
	}
	if _, err := consteval.NewEvaluator(consteval.Limits{MaxSteps: uint64(depth / 2), MaxDepth: uint32(depth + 8)}).Eval(expr); err == nil {
		t.Fatal("deep assignment place target ignored MaxSteps")
	}
}
