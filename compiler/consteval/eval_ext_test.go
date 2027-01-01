package consteval_test

import (
	"errors"
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestEvaluatorStepAndDepthLimits(t *testing.T) {
	expr := binary(hir.Add, intLit(1, types.I8), intLit(2, types.I8), types.I8, types.I8)
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 2, MaxDepth: 16})
	_, err := ev.Eval(expr)
	var evalErr *consteval.Error
	if !errors.As(err, &evalErr) || evalErr.Kind != consteval.ErrorStepLimit {
		t.Fatalf("Eval error = %v, want step limit", err)
	}
	deep := binary(hir.Add, intLit(1, types.I8), intLit(2, types.I8), types.I8, types.I8)
	for i := 0; i < 5; i++ {
		deep = binary(hir.Add, deep, intLit(1, types.I8), types.I8, types.I8)
	}
	ev = consteval.NewEvaluator(consteval.Limits{MaxSteps: 1000, MaxDepth: 2})
	_, err = ev.Eval(deep)
	if !errors.As(err, &evalErr) || evalErr.Kind != consteval.ErrorDepthLimit {
		t.Fatalf("Eval error = %v, want depth limit", err)
	}
}

func TestEvaluatorBlockLocalsAndIf(t *testing.T) {
	local := &hir.Local{Name: "x", Type: types.I8}
	thenBlock := &hir.Block{
		Type: types.I8,
		Stmts: []hir.Stmt{
			&hir.ExprStmt{
				Type: types.I8,
				Value: binary(
					hir.Add,
					&hir.LocalRef{Local: local},
					intLit(4, types.I8),
					types.I8, types.I8,
				),
			},
		},
	}
	expr := &hir.BlockExpr{
		Type: types.I8,
		Block: &hir.Block{
			Type: types.I8,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: intLit(3, types.I8)},
				&hir.ExprStmt{
					Type: types.I8,
					Value: &hir.IfExpr{
						Cond: &hir.BoolLit{Value: true},
						Then: thenBlock,
						Else: intLit(0, types.I8),
						Type: types.I8,
					},
				},
			},
		},
	}
	value, err := consteval.Eval(expr)
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}
	if value.Kind != hir.ConstInt || value.Int != 7 {
		t.Fatalf("value = %+v, want 7", value)
	}
}

func TestEvaluatorCast(t *testing.T) {
	value, err := consteval.Eval(&hir.CastExpr{
		Value:  intLit(200, types.U8),
		Source: types.U8,
		Type:   types.I8,
	})
	if err != nil {
		t.Fatalf("Eval cast: %v", err)
	}
	if value.Kind != hir.ConstInt || value.Int != 200 || !consteval.IsNegative(value.Int, types.I8) {
		t.Fatalf("u8 200 as i8 = %+v, want raw 200 (-56)", value)
	}
	_, err = consteval.Eval(&hir.CastExpr{
		Value:  &hir.FloatLit{Value: 1e30, Type: types.F64},
		Source: types.F64,
		Type:   types.I32,
	})
	var evalErr *consteval.Error
	if !errors.As(err, &evalErr) || evalErr.Kind != consteval.ErrorOverflow {
		t.Fatalf("float cast error = %v, want overflow", err)
	}
}

func TestEvaluatorErrorCarriesPositionAndKind(t *testing.T) {
	src := reader.New("test.sim", []byte("10 / 0"))
	pos := reader.Position{Source: src, Begin: 3, End: 4}
	expr := &hir.BinaryExpr{
		Pos: pos, Op: hir.Div,
		Left: intLit(10, types.I32), Right: intLit(0, types.I32),
		Type: types.I32, OperandType: types.I32,
	}
	_, err := consteval.Eval(expr)
	var evalErr *consteval.Error
	if !errors.As(err, &evalErr) {
		t.Fatalf("Eval error = %T %v, want *consteval.Error", err, err)
	}
	if evalErr.Kind != consteval.ErrorDivideByZero {
		t.Fatalf("error kind = %v, want divide by zero", evalErr.Kind)
	}
	if evalErr.Pos.Source != src || evalErr.Pos.Begin != pos.Begin || evalErr.Pos.End != pos.End {
		t.Fatalf("error position = %+v, want %+v", evalErr.Pos, pos)
	}
}

func TestEvaluatorLoopStepLimit(t *testing.T) {
	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 100, MaxDepth: 16})
	expr := &hir.ForExpr{
		Infinite: true,
		Body:     &hir.Block{Type: types.UnitType},
		Type:     types.UnitType,
	}
	_, err := ev.Eval(expr)
	var evalErr *consteval.Error
	if !errors.As(err, &evalErr) || evalErr.Kind != consteval.ErrorStepLimit {
		t.Fatalf("Eval error = %v, want step limit", err)
	}
}

func TestEvaluatorCompoundAssignment(t *testing.T) {
	local := &hir.Local{Name: "x", Type: types.I8}
	expr := &hir.BlockExpr{
		Type: types.I8,
		Block: &hir.Block{
			Type: types.I8,
			Stmts: []hir.Stmt{
				&hir.LetStmt{Local: local, Init: intLit(5, types.I8)},
				&hir.ExprStmt{
					Type: types.UnitType,
					Value: &hir.AssignExpr{
						Target:     &hir.LocalRef{Local: local},
						Value:      intLit(3, types.I8),
						TargetType: types.I8,
						Compound:   &hir.CompoundAssign{Kind: hir.CompoundAssignBinary, Op: hir.Add},
					},
				},
				&hir.ExprStmt{Type: types.I8, Value: &hir.LocalRef{Local: local}},
			},
		},
	}
	value, err := consteval.Eval(expr)
	if err != nil {
		t.Fatalf("Eval compound assignment: %v", err)
	}
	if value.Kind != hir.ConstInt || value.Int != 8 {
		t.Fatalf("compound assignment result = %+v, want 8", value)
	}
}

func TestEvaluatorNilConstPlaceTargetsReturnStructuredError(t *testing.T) {
	arr := &hir.Local{Name: "a", Type: &types.Array{Length: 2, Elem: types.I32}}
	cases := []struct {
		name   string
		target hir.Expr
	}{
		{name: "nil target", target: nil},
		{name: "field missing base", target: &hir.FieldExpr{FieldIndex: 0}},
		{name: "index missing base", target: &hir.IndexExpr{Index: intLit(0, types.Usize)}},
		{name: "array index missing index", target: &hir.IndexExpr{Base: &hir.LocalRef{Local: arr}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr := &hir.AssignExpr{
				Target:     tc.target,
				Value:      intLit(5, types.I32),
				TargetType: types.I32,
			}
			_, err := consteval.Eval(expr)
			var evalErr *consteval.Error
			if !errors.As(err, &evalErr) {
				t.Fatalf("Eval error = %T %v, want *consteval.Error", err, err)
			}
		})
	}
}

func TestEvaluatorAbruptReturnInCallArgument(t *testing.T) {
	outerKey := hir.SymbolKey{Name: "outer"}
	helperKey := hir.SymbolKey{Name: "helper"}
	helperFn := &hir.Function{
		Name:   "helper",
		Params: []*hir.Param{{Local: &hir.Local{Name: "x", Type: types.I32}}},
		Result: types.I32,
	}
	outerFn := &hir.Function{
		Name:   "outer",
		Result: types.I32,
		Body: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.ReturnStmt{Value: &hir.CallExpr{
					Callee: helperKey,
					Type:   types.I32,
					Args: []hir.Expr{
						&hir.IfExpr{
							Cond: &hir.BoolLit{Value: true},
							Then: &hir.Block{
								Type: types.NeverType,
								Stmts: []hir.Stmt{
									&hir.ReturnStmt{Value: intLit(7, types.I32)},
								},
							},
							Else: intLit(1, types.I32),
							Type: types.I32,
						},
					},
				}},
			},
		},
	}
	ev := consteval.NewEvaluator(consteval.DefaultLimits)
	ev.SetFunctionResolver(func(key hir.SymbolKey) (*hir.Function, bool) {
		switch key {
		case outerKey:
			return outerFn, true
		case helperKey:
			return helperFn, true
		default:
			return nil, false
		}
	})
	value, err := ev.Eval(&hir.CallExpr{Callee: outerKey, Type: types.I32})
	if err != nil {
		t.Fatalf("Eval abrupt return in call argument: %v", err)
	}
	if value.Kind != hir.ConstInt || value.Int != 7 {
		t.Fatalf("value = %+v, want 7", value)
	}
}

func TestEvaluatorAbruptReturnInAssignmentTargetIndex(t *testing.T) {
	outerKey := hir.SymbolKey{Name: "outer"}
	arr := &hir.Local{Name: "a", Type: &types.Array{Length: 2, Elem: types.I32}}
	outerFn := &hir.Function{
		Name:   "outer",
		Result: types.I32,
		Body: &hir.Block{
			Type: types.I32,
			Stmts: []hir.Stmt{
				&hir.LetStmt{
					Local: arr,
					Init: &hir.ArrayLit{
						Type:  arr.Type,
						Elems: []hir.Expr{intLit(1, types.I32), intLit(2, types.I32)},
					},
				},
				&hir.ExprStmt{
					Type: types.UnitType,
					Value: &hir.AssignExpr{
						Target: &hir.IndexExpr{
							Base: &hir.LocalRef{Local: arr},
							Index: &hir.IfExpr{
								Cond: &hir.BoolLit{Value: true},
								Then: &hir.Block{
									Type: types.NeverType,
									Stmts: []hir.Stmt{
										&hir.ReturnStmt{Value: intLit(7, types.I32)},
									},
								},
								Else: intLit(0, types.I32),
								Type: types.I32,
							},
							Type: types.I32,
						},
						Value:      intLit(9, types.I32),
						TargetType: types.I32,
					},
				},
				&hir.ReturnStmt{Value: intLit(0, types.I32)},
			},
		},
	}
	ev := consteval.NewEvaluator(consteval.DefaultLimits)
	ev.SetFunctionResolver(func(key hir.SymbolKey) (*hir.Function, bool) {
		if key == outerKey {
			return outerFn, true
		}
		return nil, false
	})
	value, err := ev.Eval(&hir.CallExpr{Callee: outerKey, Type: types.I32})
	if err != nil {
		t.Fatalf("Eval abrupt return in assignment index: %v", err)
	}
	if value.Kind != hir.ConstInt || value.Int != 7 {
		t.Fatalf("value = %+v, want 7", value)
	}
}
