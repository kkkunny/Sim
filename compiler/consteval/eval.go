// Package consteval 提供独立的编译期常量求值器。
// 求值器不依赖分析器状态：入口显式携带步数/递归深度限制，
// 错误携带源码位置与结构化类别，便于后续 const 函数与类型级计算复用。
package consteval

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

type ErrorKind uint8

const (
	ErrorNotConstant ErrorKind = iota + 1
	ErrorType
	ErrorOverflow
	ErrorDivideByZero
	ErrorShiftRange
	ErrorStepLimit
	ErrorDepthLimit
	ErrorUnsupported
)

type Error struct {
	Pos  reader.Position
	Kind ErrorKind
	Msg  string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Msg
}

// Limits 限制一次编译期求值消耗的步数与表达式递归深度。
type Limits struct {
	MaxSteps uint64
	MaxDepth uint32
}

var DefaultLimits = Limits{MaxSteps: 1_000_000, MaxDepth: 256}

// Evaluator 是一个可复用的编译期求值器；后续可扩展纯函数调用与环境。
type Evaluator struct {
	limits Limits
	steps  uint64
	depth  uint32
	scopes []map[*hir.Local]hir.ConstValue
}

func NewEvaluator(limits Limits) *Evaluator {
	if limits.MaxSteps == 0 {
		limits.MaxSteps = DefaultLimits.MaxSteps
	}
	if limits.MaxDepth == 0 {
		limits.MaxDepth = DefaultLimits.MaxDepth
	}
	return &Evaluator{limits: limits}
}

// Eval 使用默认预算求值一个纯 HIR 常量表达式。
func Eval(expr hir.Expr) (hir.ConstValue, error) {
	return NewEvaluator(DefaultLimits).Eval(expr)
}

func (ev *Evaluator) Eval(expr hir.Expr) (hir.ConstValue, error) {
	ev.steps = ev.limits.MaxSteps
	ev.depth = 0
	ev.scopes = []map[*hir.Local]hir.ConstValue{{}}
	return ev.evalExpr(expr)
}

func (ev *Evaluator) fail(pos reader.Position, kind ErrorKind, format string, args ...any) error {
	return &Error{Pos: pos, Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

func (ev *Evaluator) step(pos reader.Position) error {
	if ev.steps == 0 {
		return ev.fail(pos, ErrorStepLimit, "compile-time evaluation exceeded step limit")
	}
	ev.steps--
	return nil
}

func (ev *Evaluator) pushScope() {
	ev.scopes = append(ev.scopes, make(map[*hir.Local]hir.ConstValue))
}

func (ev *Evaluator) popScope() {
	ev.scopes = ev.scopes[:len(ev.scopes)-1]
}

func (ev *Evaluator) lookupLocal(local *hir.Local) (hir.ConstValue, bool) {
	if local == nil {
		return hir.ConstValue{}, false
	}
	for i := len(ev.scopes) - 1; i >= 0; i-- {
		if v, ok := ev.scopes[i][local]; ok {
			return v, true
		}
	}
	return hir.ConstValue{}, false
}

func (ev *Evaluator) bindLocal(local *hir.Local, value hir.ConstValue) {
	if local == nil || len(ev.scopes) == 0 {
		return
	}
	ev.scopes[len(ev.scopes)-1][local] = value
}

func (ev *Evaluator) evalExpr(expr hir.Expr) (hir.ConstValue, error) {
	if expr == nil {
		return hir.ConstValue{}, errors.New("nil expression")
	}
	pos := expr.Position()
	if err := ev.step(pos); err != nil {
		return hir.ConstValue{}, err
	}
	if ev.depth >= ev.limits.MaxDepth {
		return hir.ConstValue{}, ev.fail(pos, ErrorDepthLimit, "compile-time evaluation exceeded nesting limit")
	}
	ev.depth++
	defer func() { ev.depth-- }()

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
		if e.Value.Kind == 0 {
			return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "constant has no evaluated value")
		}
		return e.Value, nil
	case *hir.LocalRef:
		if value, ok := ev.lookupLocal(e.Local); ok {
			return value, nil
		}
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "local `%s` is not a compile-time value", localName(e.Local))
	case *hir.UnaryExpr:
		value, err := ev.evalExpr(e.Operand)
		if err != nil {
			return hir.ConstValue{}, err
		}
		return ev.evalUnary(e, value)
	case *hir.BinaryExpr:
		left, err := ev.evalExpr(e.Left)
		if err != nil {
			return hir.ConstValue{}, err
		}
		right, err := ev.evalExpr(e.Right)
		if err != nil {
			return hir.ConstValue{}, err
		}
		return ev.evalBinary(e, left, right)
	case *hir.LogicalExpr:
		left, err := ev.evalExpr(e.Left)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if left.Kind != hir.ConstBool {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "logical operation requires bool")
		}
		if e.Op == hir.LogicalAnd && !left.Bool {
			return hir.ConstValue{Kind: hir.ConstBool, Bool: false}, nil
		}
		if e.Op == hir.LogicalOr && left.Bool {
			return hir.ConstValue{Kind: hir.ConstBool, Bool: true}, nil
		}
		right, err := ev.evalExpr(e.Right)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if right.Kind != hir.ConstBool {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "logical operation requires bool")
		}
		return hir.ConstValue{Kind: hir.ConstBool, Bool: right.Bool}, nil
	case *hir.CastExpr:
		value, err := ev.evalExpr(e.Value)
		if err != nil {
			return hir.ConstValue{}, err
		}
		return ev.evalCast(pos, e.Source, e.Type, value)
	case *hir.BlockExpr:
		value, has, err := ev.evalBlock(e.Block, true)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if !has {
			return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "block does not produce a compile-time value")
		}
		return value, nil
	case *hir.IfExpr:
		cond, err := ev.evalExpr(e.Cond)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if cond.Kind != hir.ConstBool {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "if condition requires bool")
		}
		if cond.Bool {
			value, has, err := ev.evalBlock(e.Then, true)
			if err != nil {
				return hir.ConstValue{}, err
			}
			if !has {
				return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "if branch does not produce a compile-time value")
			}
			return value, nil
		}
		if e.Else == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "if expression has no else branch")
		}
		return ev.evalExpr(e.Else)
	default:
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "expression %T cannot be evaluated at compile time", expr)
	}
}

func localName(local *hir.Local) string {
	if local == nil {
		return "<nil>"
	}
	return local.Name
}

func (ev *Evaluator) evalBlock(block *hir.Block, wantValue bool) (hir.ConstValue, bool, error) {
	if block == nil {
		return hir.ConstValue{}, false, nil
	}
	ev.pushScope()
	defer ev.popScope()
	stmts := block.Stmts
	for i, stmt := range stmts {
		isTail := wantValue && i == len(stmts)-1
		switch s := stmt.(type) {
		case *hir.BlockStmt:
			if isTail {
				return ev.evalBlock(s.Block, true)
			}
			if _, _, err := ev.evalBlock(s.Block, false); err != nil {
				return hir.ConstValue{}, false, err
			}
		case *hir.LetStmt:
			value, err := ev.evalExpr(s.Init)
			if err != nil {
				return hir.ConstValue{}, false, err
			}
			ev.bindLocal(s.Local, value)
			if isTail {
				return hir.ConstValue{}, false, nil
			}
		case *hir.ExprStmt:
			value, err := ev.evalExpr(s.Value)
			if err != nil {
				return hir.ConstValue{}, false, err
			}
			if isTail {
				return value, true, nil
			}
		case *hir.DiscardStmt:
			if _, err := ev.evalExpr(s.Value); err != nil {
				return hir.ConstValue{}, false, err
			}
		default:
			if isTail {
				return hir.ConstValue{}, false, ev.fail(stmt.Position(), ErrorUnsupported, "statement %T cannot be evaluated at compile time", stmt)
			}
		}
	}
	return hir.ConstValue{}, false, nil
}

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

// IsNegative 按类型 t 解释二补码原始值并报告是否为负
func IsNegative(raw uint64, t types.Int) bool {
	return rawToBig(raw, t).Sign() < 0
}

var (
	errConstOverflow = errors.New("arithmetic overflow or invalid range")
	errDivideByZero  = errors.New("division by zero")
	errRemainderZero = errors.New("remainder by zero")
	errShiftRange    = errors.New("shift amount out of range")
)

func classify(err error) ErrorKind {
	switch {
	case errors.Is(err, errConstOverflow):
		return ErrorOverflow
	case errors.Is(err, errDivideByZero), errors.Is(err, errRemainderZero):
		return ErrorDivideByZero
	case errors.Is(err, errShiftRange):
		return ErrorShiftRange
	default:
		return ErrorType
	}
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
			return 0, errDivideByZero
		}
		if t.Signed && a.Cmp(intMinBig(t)) == 0 && b.Cmp(big.NewInt(-1)) == 0 {
			return 0, errConstOverflow
		}
		res = new(big.Int).Quo(a, b)
	case hir.Rem:
		if b.Sign() == 0 {
			return 0, errRemainderZero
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
			return 0, errShiftRange
		}
		res = new(big.Int).Lsh(a, uint(right))
	case hir.Shr:
		if right >= uint64(t.Bits) {
			return 0, errShiftRange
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

func (ev *Evaluator) evalUnary(e *hir.UnaryExpr, v hir.ConstValue) (hir.ConstValue, error) {
	pos := e.Position()
	switch e.Op {
	case hir.Pos:
		return v, nil
	case hir.Not:
		if v.Kind != hir.ConstBool {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "logical not requires bool")
		}
		v.Bool = !v.Bool
		return v, nil
	case hir.Neg:
		switch t := types.Underlying(e.Type).(type) {
		case types.Float:
			if v.Kind != hir.ConstFloat {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "float negation requires float")
			}
			v.Float = -v.Float
			return v, nil
		case types.Int:
			if v.Kind != hir.ConstInt {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "integer negation requires integer")
			}
			a := rawToBig(v.Int, t)
			if t.Signed && a.Cmp(intMinBig(t)) == 0 {
				return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "%v", errConstOverflow)
			}
			if !t.Signed && v.Int != 0 {
				return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "%v", errConstOverflow)
			}
			raw, err := bigToRaw(new(big.Int).Neg(a), t)
			if err != nil {
				return hir.ConstValue{}, ev.fail(pos, classify(err), "%v", err)
			}
			v.Int = raw
			return v, nil
		}
	}
	return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "unsupported unary operator %s", e.Op)
}

func (ev *Evaluator) evalBinary(e *hir.BinaryExpr, left, right hir.ConstValue) (hir.ConstValue, error) {
	pos := e.Position()
	switch e.Op {
	case hir.Eq, hir.Ne, hir.Lt, hir.Le, hir.Gt, hir.Ge:
		switch t := types.Underlying(e.OperandType).(type) {
		case types.Int:
			if left.Kind != hir.ConstInt || right.Kind != hir.ConstInt {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "integer comparison requires integers")
			}
			cmp := rawToBig(left.Int, t).Cmp(rawToBig(right.Int, t))
			return comparisonResult(e.Op, cmp), nil
		case types.Bool:
			if left.Kind != hir.ConstBool || right.Kind != hir.ConstBool {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "bool comparison requires bools")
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
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "float comparison requires floats")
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
		default:
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "unsupported constant comparison type %s", e.OperandType)
		}
	case hir.BitAnd, hir.BitOr, hir.BitXor, hir.Shl, hir.Shr:
		t, ok := types.Underlying(e.Type).(types.Int)
		if !ok || left.Kind != hir.ConstInt || right.Kind != hir.ConstInt {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "bitwise operation requires integers")
		}
		raw, err := evalIntOp(e.Op, t, left.Int, right.Int)
		if err != nil {
			return hir.ConstValue{}, ev.fail(pos, classify(err), "%v", err)
		}
		return hir.ConstValue{Kind: hir.ConstInt, Int: raw}, nil
	default:
		switch t := types.Underlying(e.Type).(type) {
		case types.Int:
			tt, ok := types.Underlying(e.OperandType).(types.Int)
			if !ok || left.Kind != hir.ConstInt || right.Kind != hir.ConstInt {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "integer operation requires integers")
			}
			_ = t
			raw, err := evalIntOp(e.Op, tt, left.Int, right.Int)
			if err != nil {
				return hir.ConstValue{}, ev.fail(pos, classify(err), "%v", err)
			}
			return hir.ConstValue{Kind: hir.ConstInt, Int: raw}, nil
		case types.Float:
			ft, ok := types.Underlying(e.OperandType).(types.Float)
			if !ok || left.Kind != hir.ConstFloat || right.Kind != hir.ConstFloat {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "float operation requires floats")
			}
			if ft.Bits == 32 {
				v, err := evalFloat32Op(e.Op, float32(left.Float), float32(right.Float))
				if err != nil {
					return hir.ConstValue{}, ev.fail(pos, ErrorType, "%v", err)
				}
				return hir.ConstValue{Kind: hir.ConstFloat, Float: float64(v)}, nil
			}
			v, err := evalFloat64Op(e.Op, left.Float, right.Float)
			if err != nil {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "%v", err)
			}
			return hir.ConstValue{Kind: hir.ConstFloat, Float: v}, nil
		default:
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "unsupported binary operation on %s", e.Type)
		}
	}
}

func (ev *Evaluator) evalCast(pos reader.Position, source, target types.Type, value hir.ConstValue) (hir.ConstValue, error) {
	srcBase := types.Underlying(source)
	dstBase := types.Underlying(target)
	if types.Equal(srcBase, dstBase) {
		return value, nil
	}
	switch dst := dstBase.(type) {
	case types.Int:
		switch src := srcBase.(type) {
		case types.Int:
			if value.Kind != hir.ConstInt {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "integer cast requires integer")
			}
			v := rawToBig(value.Int, src)
			if dst.Bits < 64 {
				v.And(v, intMaskBig(dst.Bits))
			}
			v.And(v, intMaskBig(dst.Bits))
			return hir.ConstValue{Kind: hir.ConstInt, Int: v.Uint64()}, nil
		case types.Float:
			if value.Kind != hir.ConstFloat {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "float to integer cast requires float")
			}
			d := value.Float
			if src.Bits == 32 {
				d = float64(float32(d))
			}
			lower := -math.Ldexp(1, int(dst.Bits-1))
			if dst.Signed && dst.Bits == 64 {
				lower = -math.Ldexp(1, 63)
			} else if dst.Signed {
				lower = -math.Ldexp(1, int(dst.Bits-1)) - 1
			}
			upper := math.Ldexp(1, int(dst.Bits)-1)
			if !dst.Signed {
				lower = -1
				upper = math.Ldexp(1, int(dst.Bits))
			}
			if !(d > lower && d < upper) {
				return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "float value out of range for %s", target)
			}
			truncated := math.Trunc(d)
			if dst.Signed {
				v := new(big.Int)
				if truncated < 0 {
					v.SetInt64(int64(truncated))
				} else {
					v.SetUint64(uint64(truncated))
				}
				raw, err := bigToRaw(v, dst)
				if err != nil {
					return hir.ConstValue{}, ev.fail(pos, classify(err), "%v", err)
				}
				return hir.ConstValue{Kind: hir.ConstInt, Int: raw}, nil
			}
			return hir.ConstValue{Kind: hir.ConstInt, Int: uint64(truncated)}, nil
		}
	case types.Float:
		switch src := srcBase.(type) {
		case types.Int:
			if value.Kind != hir.ConstInt {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "integer to float cast requires integer")
			}
			if src.Signed {
				v := rawToBig(value.Int, src)
				f := new(big.Float).SetInt(v)
				f64, _ := f.Float64()
				if dst.Bits == 32 {
					f64 = float64(float32(f64))
				}
				return hir.ConstValue{Kind: hir.ConstFloat, Float: f64}, nil
			}
			f := new(big.Float).SetUint64(value.Int)
			f64, _ := f.Float64()
			if dst.Bits == 32 {
				f64 = float64(float32(f64))
			}
			return hir.ConstValue{Kind: hir.ConstFloat, Float: f64}, nil
		case types.Float:
			if value.Kind != hir.ConstFloat {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "float cast requires float")
			}
			f := value.Float
			if src.Bits == 32 {
				f = float64(float32(f))
			}
			if dst.Bits == 32 {
				f = float64(float32(f))
			}
			return hir.ConstValue{Kind: hir.ConstFloat, Float: f}, nil
		}
	}
	return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "unsupported cast from %s to %s", source, target)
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
