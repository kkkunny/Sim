package analyze

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
	"github.com/kkkunny/Sim/compiler/report"
)

type constState uint8

const (
	constUnvisited constState = iota
	constEvaluating
	constDone
	constFailed
)

type constSymbol struct {
	decl         *ast.ConstDecl
	hir          *hir.Const
	state        constState
	typeResolved bool
}

func (a *Analyzer) resolveConstType(sym *constSymbol) bool {
	if sym.typeResolved {
		return sym.hir.Type != nil && sym.state != constFailed
	}
	sym.typeResolved = true
	declared := a.resolveTypeExpr(sym.decl.Type)
	if declared != nil && types.Equal(declared, types.UnitType) {
		a.reporter.Error(sym.decl.Type.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type")
		declared = nil
	}
	sym.hir.Type = declared
	if declared == nil {
		sym.state = constFailed
		return false
	}
	if sym.decl.Value == nil {
		a.reporter.Error(sym.decl.Name.Pos, report.MissingConstInitializer,
			"constant %q requires an initializer", sym.hir.Name)
		sym.state = constFailed
		return false
	}
	return true
}

func (a *Analyzer) resolveConst(sym *constSymbol) bool {
	switch sym.state {
	case constDone:
		return true
	case constFailed:
		return false
	case constEvaluating:
		a.reporter.Error(sym.hir.NamePos, report.ConstEvalError,
			"cyclic constant definition %q", sym.hir.Name)
		sym.state = constFailed
		return false
	}
	if !sym.typeResolved {
		if !a.resolveConstType(sym) {
			return false
		}
	}
	if sym.decl.Value == nil || sym.hir.Type == nil || sym.state == constFailed {
		sym.state = constFailed
		return false
	}
	errorsBefore := len(a.reporter.Diagnostics())
	sym.state = constEvaluating
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	expr, actual := a.analyzeExpr(sym.decl.Value, sym.hir.Type)
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		sym.state = constFailed
		return false
	}
	if !types.Equal(actual, sym.hir.Type) {
		if len(a.reporter.Diagnostics()) == errorsBefore {
			a.reporter.Error(sym.decl.Value.Position(), report.TypeMismatch,
				"constant %q has type %s, want %s", sym.hir.Name, actual, sym.hir.Type)
		}
		sym.state = constFailed
		return false
	}
	value, err := evalHIRConst(expr)
	if err != nil {
		a.reporter.Error(expr.Position(), report.ConstEvalError,
			"cannot evaluate constant %q: %v", sym.hir.Name, err)
		sym.state = constFailed
		return false
	}
	sym.hir.Value = value
	sym.state = constDone
	return true
}

var errConstOverflow = errors.New("arithmetic overflow or invalid range")

func intMaskBig(bits uint32) *big.Int {
	return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(bits)), big.NewInt(1))
}

func intMinBig(t types.Int) *big.Int {
	if t.Signed {
		return new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), uint(t.Bits-1)))
	}
	return big.NewInt(0)
}

func intMaxBig(t types.Int) *big.Int {
	if t.Signed {
		return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(t.Bits-1)), big.NewInt(1))
	}
	return intMaskBig(t.Bits)
}

func rawToBig(raw uint64, t types.Int) *big.Int {
	v := new(big.Int).SetUint64(raw)
	if t.Bits < 64 {
		v.And(v, intMaskBig(t.Bits))
	}
	if t.Signed {
		signBit := new(big.Int).Lsh(big.NewInt(1), uint(t.Bits-1))
		if v.Cmp(signBit) >= 0 {
			v.Sub(v, new(big.Int).Lsh(big.NewInt(1), uint(t.Bits)))
		}
	}
	return v
}

func bigToRaw(v *big.Int, t types.Int) (uint64, error) {
	if v.Cmp(intMinBig(t)) < 0 || v.Cmp(intMaxBig(t)) > 0 {
		return 0, errConstOverflow
	}
	x := new(big.Int).Set(v)
	if x.Sign() < 0 {
		x.Add(x, new(big.Int).Lsh(big.NewInt(1), uint(t.Bits)))
	}
	return x.Uint64(), nil
}

func evalIntOp(op hir.BinaryOp, t types.Int, left, right uint64) (uint64, error) {
	a := rawToBig(left, t)
	b := rawToBig(right, t)
	var res *big.Int
	switch op {
	case hir.Add:
		res = new(big.Int).Add(a, b)
	case hir.Sub:
		res = new(big.Int).Sub(a, b)
	case hir.Mul:
		res = new(big.Int).Mul(a, b)
	case hir.Div:
		if b.Sign() == 0 {
			return 0, errors.New("division by zero")
		}
		if t.Signed && a.Cmp(intMinBig(t)) == 0 && b.Cmp(big.NewInt(-1)) == 0 {
			return 0, errConstOverflow
		}
		res = new(big.Int).Quo(a, b)
	case hir.Rem:
		if b.Sign() == 0 {
			return 0, errors.New("remainder by zero")
		}
		if t.Signed && a.Cmp(intMinBig(t)) == 0 && b.Cmp(big.NewInt(-1)) == 0 {
			res = big.NewInt(0)
		} else {
			res = new(big.Int).Rem(a, b)
		}
	case hir.BitAnd:
		res = new(big.Int).And(a, b)
	case hir.BitOr:
		res = new(big.Int).Or(a, b)
	case hir.BitXor:
		res = new(big.Int).Xor(a, b)
	case hir.Shl:
		if right >= uint64(t.Bits) {
			return 0, errors.New("shift amount out of range")
		}
		res = new(big.Int).Lsh(a, uint(right))
	case hir.Shr:
		if right >= uint64(t.Bits) {
			return 0, errors.New("shift amount out of range")
		}
		if !t.Signed {
			a = new(big.Int).SetUint64(left & intMaskBig(t.Bits).Uint64())
		}
		res = new(big.Int).Rsh(a, uint(right))
	default:
		return 0, fmt.Errorf("unsupported integer operator %s", op)
	}
	return bigToRaw(res, t)
}

func evalFloat32Op(op hir.BinaryOp, a, b float32) (float32, error) {
	switch op {
	case hir.Add:
		return a + b, nil
	case hir.Sub:
		return a - b, nil
	case hir.Mul:
		return a * b, nil
	case hir.Div:
		return a / b, nil
	case hir.Rem:
		return float32(math.Mod(float64(a), float64(b))), nil
	default:
		return 0, fmt.Errorf("unsupported float operator %s", op)
	}
}

func evalFloat64Op(op hir.BinaryOp, a, b float64) (float64, error) {
	switch op {
	case hir.Add:
		return a + b, nil
	case hir.Sub:
		return a - b, nil
	case hir.Mul:
		return a * b, nil
	case hir.Div:
		return a / b, nil
	case hir.Rem:
		return math.Mod(a, b), nil
	default:
		return 0, fmt.Errorf("unsupported float operator %s", op)
	}
}

func evalHIRConst(expr hir.Expr) (hir.ConstValue, error) {
	switch e := expr.(type) {
	case *hir.IntLit:
		return hir.ConstValue{Kind: hir.ConstInt, Int: e.Value}, nil
	case *hir.BoolLit:
		return hir.ConstValue{Kind: hir.ConstBool, Bool: e.Value}, nil
	case *hir.FloatLit:
		return hir.ConstValue{Kind: hir.ConstFloat, Float: e.Value}, nil
	case *hir.StrLit:
		return hir.ConstValue{Kind: hir.ConstStr, Str: e.Value}, nil
	case *hir.ConstRef:
		return e.Const.Value, nil
	case *hir.UnaryExpr:
		v, err := evalHIRConst(e.Operand)
		if err != nil {
			return hir.ConstValue{}, err
		}
		switch e.Op {
		case hir.Pos:
			return v, nil
		case hir.Not:
			if v.Kind != hir.ConstBool {
				return hir.ConstValue{}, fmt.Errorf("logical not requires bool")
			}
			v.Bool = !v.Bool
			return v, nil
		case hir.Neg:
			switch t := e.Type.(type) {
			case types.Float:
				if v.Kind != hir.ConstFloat {
					return hir.ConstValue{}, fmt.Errorf("float negation requires float")
				}
				v.Float = -v.Float
				return v, nil
			case types.Int:
				if v.Kind != hir.ConstInt {
					return hir.ConstValue{}, fmt.Errorf("integer negation requires integer")
				}
				a := rawToBig(v.Int, t)
				if t.Signed && a.Cmp(intMinBig(t)) == 0 {
					return hir.ConstValue{}, errConstOverflow
				}
				if !t.Signed && v.Int != 0 {
					return hir.ConstValue{}, errConstOverflow
				}
				res := new(big.Int).Neg(a)
				raw, err := bigToRaw(res, t)
				if err != nil {
					return hir.ConstValue{}, err
				}
				v.Int = raw
				return v, nil
			}
		}
	case *hir.BinaryExpr:
		left, err := evalHIRConst(e.Left)
		if err != nil {
			return hir.ConstValue{}, err
		}
		right, err := evalHIRConst(e.Right)
		if err != nil {
			return hir.ConstValue{}, err
		}
		switch e.Op {
		case hir.Eq, hir.Ne, hir.Lt, hir.Le, hir.Gt, hir.Ge:
			switch t := e.OperandType.(type) {
			case types.Int:
				if left.Kind != hir.ConstInt || right.Kind != hir.ConstInt {
					return hir.ConstValue{}, fmt.Errorf("integer comparison requires integers")
				}
				cmp := rawToBig(left.Int, t).Cmp(rawToBig(right.Int, t))
				return comparisonResult(e.Op, cmp), nil
			case types.Bool:
				if left.Kind != hir.ConstBool || right.Kind != hir.ConstBool {
					return hir.ConstValue{}, fmt.Errorf("bool comparison requires bools")
				}
				cmp := 0
				if !left.Bool && right.Bool {
					cmp = -1
				} else if left.Bool && !right.Bool {
					cmp = 1
				}
				return comparisonResult(e.Op, cmp), nil
			case types.Float:
				if left.Kind != hir.ConstFloat || right.Kind != hir.ConstFloat {
					return hir.ConstValue{}, fmt.Errorf("float comparison requires floats")
				}
				a, b := left.Float, right.Float
				var result bool
				switch e.Op {
				case hir.Eq:
					result = a == b
				case hir.Ne:
					result = a != b
				case hir.Lt:
					result = a < b
				case hir.Le:
					result = a <= b
				case hir.Gt:
					result = a > b
				case hir.Ge:
					result = a >= b
				}
				return hir.ConstValue{Kind: hir.ConstBool, Bool: result}, nil
			}
		case hir.BitAnd, hir.BitOr, hir.BitXor, hir.Shl, hir.Shr:
			t, ok := e.Type.(types.Int)
			if !ok || left.Kind != hir.ConstInt || right.Kind != hir.ConstInt {
				return hir.ConstValue{}, fmt.Errorf("bitwise operation requires integers")
			}
			raw, err := evalIntOp(e.Op, t, left.Int, right.Int)
			if err != nil {
				return hir.ConstValue{}, err
			}
			return hir.ConstValue{Kind: hir.ConstInt, Int: raw}, nil
		default:
			switch t := e.Type.(type) {
			case types.Int:
				tt, ok := e.OperandType.(types.Int)
				if !ok || left.Kind != hir.ConstInt || right.Kind != hir.ConstInt {
					return hir.ConstValue{}, fmt.Errorf("integer operation requires integers")
				}
				_ = t
				raw, err := evalIntOp(e.Op, tt, left.Int, right.Int)
				if err != nil {
					return hir.ConstValue{}, err
				}
				return hir.ConstValue{Kind: hir.ConstInt, Int: raw}, nil
			case types.Float:
				ft, ok := e.OperandType.(types.Float)
				if !ok || left.Kind != hir.ConstFloat || right.Kind != hir.ConstFloat {
					return hir.ConstValue{}, fmt.Errorf("float operation requires floats")
				}
				if ft.Bits == 32 {
					v, err := evalFloat32Op(e.Op, float32(left.Float), float32(right.Float))
					if err != nil {
						return hir.ConstValue{}, err
					}
					return hir.ConstValue{Kind: hir.ConstFloat, Float: float64(v)}, nil
				}
				v, err := evalFloat64Op(e.Op, left.Float, right.Float)
				if err != nil {
					return hir.ConstValue{}, err
				}
				return hir.ConstValue{Kind: hir.ConstFloat, Float: v}, nil
			}
		}
	case *hir.LogicalExpr:
		left, err := evalHIRConst(e.Left)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if left.Kind != hir.ConstBool {
			return hir.ConstValue{}, fmt.Errorf("logical operation requires bool")
		}
		if e.Op == hir.LogicalAnd && !left.Bool {
			return hir.ConstValue{Kind: hir.ConstBool, Bool: false}, nil
		}
		if e.Op == hir.LogicalOr && left.Bool {
			return hir.ConstValue{Kind: hir.ConstBool, Bool: true}, nil
		}
		right, err := evalHIRConst(e.Right)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if right.Kind != hir.ConstBool {
			return hir.ConstValue{}, fmt.Errorf("logical operation requires bool")
		}
		if e.Op == hir.LogicalAnd {
			return hir.ConstValue{Kind: hir.ConstBool, Bool: right.Bool}, nil
		}
		return hir.ConstValue{Kind: hir.ConstBool, Bool: right.Bool}, nil
	}
	return hir.ConstValue{}, fmt.Errorf("expression is not a compile-time constant")
}

func comparisonResult(op hir.BinaryOp, cmp int) hir.ConstValue {
	var result bool
	switch op {
	case hir.Eq:
		result = cmp == 0
	case hir.Ne:
		result = cmp != 0
	case hir.Lt:
		result = cmp < 0
	case hir.Le:
		result = cmp <= 0
	case hir.Gt:
		result = cmp > 0
	case hir.Ge:
		result = cmp >= 0
	}
	return hir.ConstValue{Kind: hir.ConstBool, Bool: result}
}
