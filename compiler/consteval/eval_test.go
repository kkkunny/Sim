package consteval_test

import (
	"math"
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func intLit(value uint64, typ types.Int) hir.Expr {
	return &hir.IntLit{Type: typ, Value: value}
}

func binary(op hir.BinaryOp, left, right hir.Expr, typ, operand types.Type) hir.Expr {
	return &hir.BinaryExpr{Op: op, Left: left, Right: right, Type: typ, OperandType: operand}
}

func TestEvalIntegerArithmetic(t *testing.T) {
	if _, err := consteval.Eval(binary(hir.Add, intLit(100, types.I8), intLit(100, types.I8), types.I8, types.I8)); err == nil {
		t.Fatal("expected overflow error for i8 100 + 100")
	}
	if _, err := consteval.Eval(binary(hir.Add, intLit(200, types.U8), intLit(100, types.U8), types.U8, types.U8)); err == nil {
		t.Fatal("expected overflow error for u8 200 + 100")
	}
	value, err := consteval.Eval(binary(hir.Sub, intLit(0, types.U8), intLit(1, types.U8), types.U8, types.U8))
	if err == nil {
		t.Fatal("expected underflow error for u8 0 - 1")
	}
	_ = value
}

func TestEvalDivisionAndShift(t *testing.T) {
	negOne := intLit(0xff, types.I8)
	if _, err := consteval.Eval(binary(hir.Div, intLit(0x80, types.I8), negOne, types.I8, types.I8)); err == nil {
		t.Fatal("expected overflow error for i8 min / -1")
	}
	rem, err := consteval.Eval(binary(hir.Rem, intLit(0x80, types.I8), negOne, types.I8, types.I8))
	if err != nil || rem.Kind != hir.ConstInt || rem.Int != 0 {
		t.Fatalf("i8 min %% -1 = %+v, %v; want 0", rem, err)
	}
	if _, err := consteval.Eval(binary(hir.Shl, intLit(1, types.I8), intLit(8, types.U8), types.I8, types.I8)); err == nil {
		t.Fatal("expected shift amount error for i8 << 8")
	}
	shifted, err := consteval.Eval(binary(hir.Shl, intLit(1, types.I8), intLit(6, types.I8), types.I8, types.I8))
	if err != nil || shifted.Int != 0x40 {
		t.Fatalf("i8 1 << 6 = %+v, %v; want 64", shifted, err)
	}
}

func TestEvalShortCircuitLogical(t *testing.T) {
	notConst := &hir.LocalRef{}
	and := &hir.LogicalExpr{Op: hir.LogicalAnd, Left: &hir.BoolLit{Value: false}, Right: notConst, Type: types.BoolType}
	value, err := consteval.Eval(and)
	if err != nil || value.Kind != hir.ConstBool || value.Bool {
		t.Fatalf("false && <non-const> = %+v, %v; want false", value, err)
	}
	or := &hir.LogicalExpr{Op: hir.LogicalOr, Left: &hir.BoolLit{Value: true}, Right: notConst, Type: types.BoolType}
	value, err = consteval.Eval(or)
	if err != nil || value.Kind != hir.ConstBool || !value.Bool {
		t.Fatalf("true || <non-const> = %+v, %v; want true", value, err)
	}
}

func TestEvalComparison(t *testing.T) {
	comparison := binary(hir.Lt, intLit(0xff, types.I8), intLit(0, types.I8), types.BoolType, types.I8)
	value, err := consteval.Eval(comparison)
	if err != nil || value.Kind != hir.ConstBool || !value.Bool {
		t.Fatalf("i8 -1 < 0 = %+v, %v; want true", value, err)
	}
}

func TestIsNegative(t *testing.T) {
	if !consteval.IsNegative(0x80, types.I8) {
		t.Fatal("i8 raw 0x80 should be negative")
	}
	if consteval.IsNegative(0x7f, types.I8) {
		t.Fatal("i8 raw 0x7f should not be negative")
	}
	if consteval.IsNegative(0xff, types.U8) {
		t.Fatal("u8 raw 0xff should not be negative")
	}
}

func TestEvalLeftShiftWrapsToIntegerWidth(t *testing.T) {
	cases := []struct {
		name  string
		left  uint64
		right uint64
		typ   types.Type
		want  uint64
	}{
		{"i8_min", 1, 7, types.I8, 0x80},
		{"u8_254", 255, 1, types.U8, 0xfe},
		{"i8_neg_one", 0xff, 1, types.I8, 0xfe},
		{"i32_sign", 1, 31, types.I32, 0x80000000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, err := consteval.Eval(binary(hir.Shl, intLit(tc.left, tc.typ.(types.Int)), intLit(tc.right, tc.typ.(types.Int)), tc.typ, tc.typ))
			if err != nil {
				t.Fatalf("shift error: %v", err)
			}
			if value.Kind != hir.ConstInt || value.Int != tc.want {
				t.Fatalf("shift = %+v, want raw %#x", value, tc.want)
			}
		})
	}
	if _, err := consteval.Eval(binary(hir.Shl, intLit(1, types.I8), intLit(8, types.I8), types.I8, types.I8)); err == nil {
		t.Fatal("expected shift range error for i8 << 8")
	}
}

func TestEvalFloatToIntegerBoundaries(t *testing.T) {
	cast := func(value float64, source types.Float, target types.Type) (hir.ConstValue, error) {
		return consteval.Eval(&hir.CastExpr{
			Value:  &hir.FloatLit{Value: value, Type: source},
			Source: source,
			Type:   target,
		})
	}
	// -2^63 是 i64 的合法最小值，应精确转换而不是报越界。
	minI64 := -float64(1 << 63)
	value, err := cast(minI64, types.F64, types.I64)
	if err != nil || value.Kind != hir.ConstInt || value.Int != 0x8000000000000000 {
		t.Fatalf("f64 -2^63 as i64 = %+v, %v; want raw 0x8000000000000000", value, err)
	}
	minI32 := -float64(1 << 31)
	value, err = cast(minI32, types.F64, types.I32)
	if err != nil || value.Kind != hir.ConstInt || value.Int != 0x80000000 {
		t.Fatalf("f64 -2^31 as i32 = %+v, %v; want raw 0x80000000", value, err)
	}
	if value, err := cast(minI64, types.F32, types.I64); err != nil || value.Int != 0x8000000000000000 {
		t.Fatalf("f32 -2^63 as i64 = %+v, %v; want raw 0x8000000000000000", value, err)
	}
	if _, err := cast(-float64(1<<63)-2048, types.F64, types.I64); err == nil {
		t.Fatal("expected overflow for f64 below i64 minimum")
	}
	if _, err := cast(256, types.F64, types.U8); err == nil {
		t.Fatal("expected overflow for f64 256 as u8")
	}
	if value, err := cast(255.9, types.F64, types.U8); err != nil || value.Int != 255 {
		t.Fatalf("f64 255.9 as u8 = %+v, %v; want 255", value, err)
	}
	if _, err := cast(math.NaN(), types.F64, types.I32); err == nil {
		t.Fatal("expected overflow for NaN to integer")
	}
	if _, err := cast(math.Inf(1), types.F64, types.I32); err == nil {
		t.Fatal("expected overflow for +Inf to integer")
	}
}
