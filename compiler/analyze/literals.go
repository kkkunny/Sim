package analyze

import (
	"math"
	"math/big"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func integerLiteralValue(tok token.Token, target types.Int) (uint64, bool) {
	if tok.Lit.IntOverflow || !intValueFits(tok.Lit.Int, target) {
		return 0, false
	}
	return tok.Lit.Int, true
}

// negativeIntegerLiteralValue 处理直接加负号的整数字面量，允许有符号类型的最小负数，
// 返回按目标位宽截断后的二补码表示。
func negativeIntegerLiteralValue(tok token.Token, target types.Int) (uint64, bool) {
	if tok.Lit.IntOverflow {
		return 0, false
	}
	magnitude := tok.Lit.Int
	if magnitude == 0 {
		return 0, true
	}
	if !target.Signed {
		return 0, false
	}
	var maxMagnitude uint64
	if target.Bits == 64 {
		maxMagnitude = uint64(1) << 63
	} else {
		maxMagnitude = uint64(1) << (target.Bits - 1)
	}
	if magnitude > maxMagnitude {
		return 0, false
	}
	raw := ^magnitude + 1
	if target.Bits < 64 {
		raw &= (uint64(1) << target.Bits) - 1
	}
	return raw, true
}

func floatLiteralValue(tok token.Token, target types.Float) (float64, bool) {
	if target.Bits == 32 {
		return float64(tok.Lit.Float32), !tok.Lit.Float32Overflow
	}
	return tok.Lit.Float64, !tok.Lit.Float64Overflow
}

// integerToFloatLiteral 将整数字面量精确转换为目标浮点值；只有目标浮点类型能
// 无损表示该整数时才成功。
func integerToFloatLiteral(value uint64, negative bool, target types.Float) (float64, bool) {
	var f float64
	if target.Bits == 32 {
		f32 := float32(value)
		if math.IsInf(float64(f32), 0) {
			return 0, false
		}
		f = float64(f32)
	} else {
		f = float64(value)
		if math.IsInf(f, 0) {
			return 0, false
		}
	}
	if negative {
		f = -f
	}
	exact := new(big.Rat).SetInt(new(big.Int).SetUint64(value))
	if negative {
		exact.Neg(exact)
	}
	got := new(big.Rat).SetFloat64(f)
	if got == nil || got.Cmp(exact) != 0 {
		return 0, false
	}
	return f, true
}

func intValueFits(value uint64, target types.Int) bool {
	if target.Signed {
		var maxValue uint64
		if target.Bits == 64 {
			maxValue = math.MaxInt64
		} else {
			maxValue = (uint64(1) << (target.Bits - 1)) - 1
		}
		return value <= maxValue
	}
	if target.Bits < 64 {
		return value <= (uint64(1)<<target.Bits)-1
	}
	return true
}

// isAdaptableLiteralExpr 报告表达式是否由字面量/字面量聚合递归构成，
// 可在泛型实参推断完成后按具体期望类型重新分析以完成字面量适配。
func isAdaptableLiteralExpr(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.IntegerLit, *ast.FloatLit, *ast.CharLit, *ast.StringLit, *ast.BoolLit:
		return true
	case *ast.GroupExpr:
		return isAdaptableLiteralExpr(e.Value)
	case *ast.UnaryExpr:
		return isLiteralOnlyNumericExpr(expr)
	case *ast.BinaryExpr:
		return isLiteralOnlyNumericExpr(expr)
	case *ast.ArrayLit:
		for _, elem := range e.Elems {
			if !isAdaptableLiteralExpr(elem) {
				return false
			}
		}
		return true
	case *ast.TupleLit:
		for _, elem := range e.Elems {
			if !isAdaptableLiteralExpr(elem) {
				return false
			}
		}
		return true
	case *ast.StructLit:
		for _, field := range e.Fields {
			if !isAdaptableLiteralExpr(field.Value) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
