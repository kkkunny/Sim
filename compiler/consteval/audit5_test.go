package consteval_test

import (
	"errors"
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestAudit5EvaluatorIntToFloatDirectRounding(t *testing.T) {
	signed := int64(4611686293305294849)
	negSigned := -signed
	largeSigned := int64(9007199254740993)
	maxU64 := ^uint64(0)
	cases := []struct {
		name string
		raw  uint64
		src  types.Int
		dst  types.Type
		want float64
	}{
		{"i64_to_f32_above_2p53", uint64(signed), types.I64, types.F32, float64(float32(signed))},
		{"neg_i64_to_f32_above_2p53", uint64(negSigned), types.I64, types.F32, float64(float32(negSigned))},
		{"u64_to_f32_max", maxU64, types.U64, types.F32, float64(float32(maxU64))},
		{"i64_to_f64_above_2p53", uint64(largeSigned), types.I64, types.F64, float64(largeSigned)},
		{"u64_to_f64_max", maxU64, types.U64, types.F64, float64(maxU64)},
	}
	if uint64(float64(float32(signed))) != 4611686568183201792 {
		t.Fatalf("test expectation mismatch: %d", uint64(float64(float32(signed))))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, err := consteval.Eval(&hir.CastExpr{
				Value:  &hir.IntLit{Type: tc.src, Value: tc.raw},
				Source: tc.src,
				Type:   tc.dst,
			})
			if err != nil {
				t.Fatalf("Eval cast: %v", err)
			}
			if value.Kind != hir.ConstFloat || value.Float != tc.want {
				t.Fatalf("cast value = %+v, want %v", value, tc.want)
			}
		})
	}
}

func TestAudit5EvaluatorNilEntryFieldsReturnStructuredErrors(t *testing.T) {
	src := reader.New("audit5.sim", []byte("0123456789012345678901234567890123456789"))
	pos := reader.Position{Source: src, Begin: 1, End: 3}
	local := &hir.Local{Name: "x", Type: types.I32}
	unitBlock := &hir.Block{Pos: pos, Type: types.UnitType}

	directNil := func(t *testing.T, expr hir.Expr) {
		t.Helper()
		_, err := consteval.Eval(expr)
		var evalErr *consteval.Error
		if !errors.As(err, &evalErr) {
			t.Fatalf("Eval error = %T %v, want *consteval.Error", err, err)
		}
	}
	positioned := func(t *testing.T, expr hir.Expr, wantPos reader.Position) {
		t.Helper()
		_, err := consteval.Eval(expr)
		var evalErr *consteval.Error
		if !errors.As(err, &evalErr) {
			t.Fatalf("Eval error = %T %v, want *consteval.Error", err, err)
		}
		if evalErr.Pos.Source != wantPos.Source || evalErr.Pos.Begin != wantPos.Begin || evalErr.Pos.End != wantPos.End {
			t.Fatalf("error position = %+v, want %+v", evalErr.Pos, wantPos)
		}
	}

	directNil(t, nil)

	positioned(t, &hir.AssignExpr{Pos: pos, Target: &hir.LocalRef{Pos: pos, Local: local}}, pos)
	positioned(t, &hir.IfExpr{Pos: pos, Cond: nil, Then: unitBlock, Type: types.UnitType}, pos)
	positioned(t, &hir.IfExpr{Pos: pos, Cond: &hir.BoolLit{Value: true}, Then: nil, Type: types.UnitType}, pos)
	positioned(t, &hir.IfExpr{Pos: pos, Cond: &hir.BoolLit{Value: true}, Then: unitBlock, Else: nil, Type: types.I32}, pos)
	positioned(t, &hir.ForExpr{Pos: pos, Cond: nil, Body: unitBlock, Type: types.UnitType}, pos)
	positioned(t, &hir.ForExpr{Pos: pos, Infinite: true, Body: nil, Type: types.UnitType}, pos)
	positioned(t, &hir.MatchExpr{Pos: pos, Scrutinee: nil, Type: types.UnitType}, pos)
	positioned(t, &hir.MatchExpr{Pos: pos, Scrutinee: intLit(1, types.I32), Arms: []*hir.MatchArm{nil}, Type: types.UnitType}, pos)
	positioned(t, &hir.MatchExpr{Pos: pos, Scrutinee: intLit(1, types.I32), Arms: []*hir.MatchArm{{Pattern: nil}}, Type: types.UnitType}, pos)
	positioned(t, &hir.MatchExpr{Pos: pos, Scrutinee: intLit(1, types.I32), Arms: []*hir.MatchArm{{Pattern: &hir.WildcardPattern{Pos: pos}, Value: nil}}, Type: types.UnitType}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Block: nil, Type: types.UnitType}, pos)
	positioned(t, &hir.FieldExpr{Pos: pos, Base: nil}, pos)
	positioned(t, &hir.IndexExpr{Pos: pos, Base: nil}, pos)
	positioned(t, &hir.IndexExpr{Pos: pos, Base: &hir.LocalRef{Pos: pos, Local: local}, Index: nil}, pos)
	positioned(t, &hir.BinaryExpr{Pos: pos, Left: nil, Right: intLit(1, types.I32), Type: types.I32, OperandType: types.I32}, pos)
	positioned(t, &hir.UnaryExpr{Pos: pos, Operand: nil, Type: types.I32}, pos)
	positioned(t, &hir.CastExpr{Pos: pos, Value: nil, Source: types.I32, Type: types.I64}, pos)
	positioned(t, &hir.ArrayLit{Pos: pos, Elems: []hir.Expr{nil}, Type: &types.Array{Length: 1, Elem: types.I32}}, pos)
	positioned(t, &hir.TupleLit{Pos: pos, Elems: []hir.Expr{nil}, Type: types.I32}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Type: types.UnitType, Block: &hir.Block{
		Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{nil},
	}}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Type: types.UnitType, Block: &hir.Block{
		Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{&hir.BlockStmt{Block: nil}},
	}}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Type: types.UnitType, Block: &hir.Block{
		Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{&hir.LetStmt{Pos: pos, Local: nil, Init: intLit(1, types.I32)}},
	}}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Type: types.UnitType, Block: &hir.Block{
		Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{&hir.LetStmt{Pos: pos, Local: local, Init: nil}},
	}}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Type: types.UnitType, Block: &hir.Block{
		Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{&hir.ExprStmt{Pos: pos, Value: nil}},
	}}, pos)
	positioned(t, &hir.BlockExpr{Pos: pos, Type: types.UnitType, Block: &hir.Block{
		Pos: pos, Type: types.UnitType, Stmts: []hir.Stmt{&hir.DiscardStmt{Pos: pos, Value: nil}},
	}}, pos)

	key := hir.SymbolKey{Name: "f"}
	ev := consteval.NewEvaluator(consteval.DefaultLimits)
	ev.SetFunctionResolver(func(hir.SymbolKey) (*hir.Function, bool) {
		return &hir.Function{
			Name:   "f",
			Params: []*hir.Param{{Local: &hir.Local{Name: "x", Type: types.I32}}},
			Result: types.I32,
			Body:   unitBlock,
		}, true
	})
	_, err := ev.Eval(&hir.CallExpr{Pos: pos, Callee: key, Type: types.I32, Args: []hir.Expr{nil}})
	var evalErr *consteval.Error
	if !errors.As(err, &evalErr) {
		t.Fatalf("call arg error = %T %v, want *consteval.Error", err, err)
	}
}
