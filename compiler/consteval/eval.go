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
	ErrorRecursion
	ErrorExternal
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

// FunctionResolver 按符号查找纯函数定义；供 const 求值中的函数调用使用。
type FunctionResolver func(key hir.SymbolKey) (*hir.Function, bool)

// Evaluator 是一个可复用的编译期求值器，支持纯函数调用与聚合常量构造。
type Evaluator struct {
	limits      Limits
	steps       uint64
	depth       uint32
	scopes      []map[*hir.Local]hir.ConstValue
	resolveFunc FunctionResolver
	activeCalls map[hir.SymbolKey]bool

	returning   bool
	returnValue hir.ConstValue
	breaking    bool
	breakValue  hir.ConstValue
	continuing  bool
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

// SetFunctionResolver 设置纯函数定义解析器，允许在求值中调用本语言函数。
func (ev *Evaluator) SetFunctionResolver(resolver FunctionResolver) {
	ev.resolveFunc = resolver
}

// Eval 使用默认预算求值一个纯 HIR 常量表达式。
func Eval(expr hir.Expr) (hir.ConstValue, error) {
	return NewEvaluator(DefaultLimits).Eval(expr)
}

func (ev *Evaluator) Eval(expr hir.Expr) (hir.ConstValue, error) {
	ev.steps = ev.limits.MaxSteps
	ev.depth = 0
	ev.scopes = []map[*hir.Local]hir.ConstValue{{}}
	ev.activeCalls = make(map[hir.SymbolKey]bool)
	ev.returning = false
	ev.breaking = false
	ev.continuing = false
	return ev.evalExpr(expr)
}

func (ev *Evaluator) abrupt() bool {
	return ev.returning || ev.breaking || ev.continuing
}

// cloneConstValue 复制常量值并为每个聚合节点计入步数预算，避免大型聚合的
// 读取/赋值/绑定通过深拷贝绕过 MaxSteps 限制。
func (ev *Evaluator) cloneConstValue(pos reader.Position, v hir.ConstValue) (hir.ConstValue, error) {
	return ev.cloneConstValueDepth(pos, v, 0)
}

func (ev *Evaluator) cloneConstValueDepth(pos reader.Position, v hir.ConstValue, depth uint32) (hir.ConstValue, error) {
	if depth >= ev.limits.MaxDepth {
		return hir.ConstValue{}, ev.fail(pos, ErrorDepthLimit, "compile-time evaluation exceeded nesting limit")
	}
	if err := ev.step(pos); err != nil {
		return hir.ConstValue{}, err
	}
	if len(v.Elems) > 0 {
		elems := make([]hir.ConstValue, len(v.Elems))
		for i, elem := range v.Elems {
			cloned, err := ev.cloneConstValueDepth(pos, elem, depth+1)
			if err != nil {
				return hir.ConstValue{}, err
			}
			elems[i] = cloned
		}
		v.Elems = elems
	}
	return v, nil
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

func (ev *Evaluator) lookupLocalRaw(local *hir.Local) (hir.ConstValue, bool) {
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

func (ev *Evaluator) lookupLocal(local *hir.Local, pos reader.Position) (hir.ConstValue, bool, error) {
	v, ok := ev.lookupLocalRaw(local)
	if !ok {
		return hir.ConstValue{}, false, nil
	}
	cloned, err := ev.cloneConstValue(pos, v)
	if err != nil {
		return hir.ConstValue{}, false, err
	}
	return cloned, true, nil
}

// setLocalRaw 直接把调用方移交所有权的值写入已存在的局部变量，不再复制。
func (ev *Evaluator) setLocalRaw(local *hir.Local, value hir.ConstValue) bool {
	if local == nil {
		return false
	}
	for i := len(ev.scopes) - 1; i >= 0; i-- {
		if _, ok := ev.scopes[i][local]; ok {
			ev.scopes[i][local] = value
			return true
		}
	}
	return false
}

func (ev *Evaluator) bindLocal(local *hir.Local, value hir.ConstValue, pos reader.Position) error {
	if local == nil || len(ev.scopes) == 0 {
		return nil
	}
	cloned, err := ev.cloneConstValue(pos, value)
	if err != nil {
		return err
	}
	ev.scopes[len(ev.scopes)-1][local] = cloned
	return nil
}

// bindLocalRaw 把已经移交所有权的值直接绑定到当前作用域，不再复制。
func (ev *Evaluator) bindLocalRaw(local *hir.Local, value hir.ConstValue) bool {
	if local == nil || len(ev.scopes) == 0 {
		return false
	}
	ev.scopes[len(ev.scopes)-1][local] = value
	return true
}

func (ev *Evaluator) setLocal(local *hir.Local, value hir.ConstValue, pos reader.Position) (bool, error) {
	if local == nil {
		return false, nil
	}
	cloned, err := ev.cloneConstValue(pos, value)
	if err != nil {
		return false, err
	}
	for i := len(ev.scopes) - 1; i >= 0; i-- {
		if _, ok := ev.scopes[i][local]; ok {
			ev.scopes[i][local] = cloned
			return true, nil
		}
	}
	return false, nil
}

func (ev *Evaluator) evalExpr(expr hir.Expr) (hir.ConstValue, error) {
	if expr == nil {
		return hir.ConstValue{}, ev.fail(reader.Position{}, ErrorUnsupported, "expression is missing")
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
	if ev.abrupt() {
		return hir.ConstValue{}, nil
	}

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
		return ev.cloneConstValue(pos, e.Value)
	case *hir.GlobalRef:
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "global variable `%s` is not a compile-time value", e.Target.Name)
	case *hir.LocalRef:
		if value, ok, err := ev.lookupLocal(e.Local, pos); err != nil {
			return hir.ConstValue{}, err
		} else if ok {
			return value, nil
		}
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "local `%s` is not a compile-time value", localName(e.Local))
	case *hir.UnaryExpr:
		if e.Operand == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "unary operand is missing")
		}
		value, err := ev.evalExpr(e.Operand)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		return ev.evalUnary(e, value)
	case *hir.BinaryExpr:
		if e.Left == nil || e.Right == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "binary operand is missing")
		}
		left, err := ev.evalExpr(e.Left)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		right, err := ev.evalExpr(e.Right)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		return ev.evalBinary(e, left, right)
	case *hir.LogicalExpr:
		if e.Left == nil || e.Right == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "logical operand is missing")
		}
		left, err := ev.evalExpr(e.Left)
		if err != nil || ev.abrupt() {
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
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		if right.Kind != hir.ConstBool {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "logical operation requires bool")
		}
		return hir.ConstValue{Kind: hir.ConstBool, Bool: right.Bool}, nil
	case *hir.CastExpr:
		if e.Value == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "cast value is missing")
		}
		value, err := ev.evalExpr(e.Value)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		return ev.evalCast(pos, e.Source, e.Type, value)
	case *hir.BlockExpr:
		if e.Block == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "block expression has no body")
		}
		wantValue := !types.Equal(e.Type, types.UnitType)
		value, has, err := ev.evalBlock(e.Block, wantValue)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		if !wantValue {
			return hir.ConstValue{Kind: hir.ConstUnit}, nil
		}
		if !has {
			return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "block does not produce a compile-time value")
		}
		return value, nil
	case *hir.IfExpr:
		return ev.evalIf(e)
	case *hir.ForExpr:
		return ev.evalFor(e)
	case *hir.MatchExpr:
		return ev.evalMatch(e)
	case *hir.ArrayLit:
		elems := make([]hir.ConstValue, len(e.Elems))
		for i, elem := range e.Elems {
			if elem == nil {
				return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "array element is missing")
			}
			value, err := ev.evalExpr(elem)
			if err != nil || ev.abrupt() {
				return hir.ConstValue{}, err
			}
			elems[i] = value
		}
		return hir.ConstValue{Kind: hir.ConstArray, Elems: elems}, nil
	case *hir.TupleLit:
		elems := make([]hir.ConstValue, len(e.Elems))
		for i, elem := range e.Elems {
			if elem == nil {
				return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "tuple element is missing")
			}
			value, err := ev.evalExpr(elem)
			if err != nil || ev.abrupt() {
				return hir.ConstValue{}, err
			}
			elems[i] = value
		}
		return hir.ConstValue{Kind: hir.ConstTuple, Elems: elems}, nil
	case *hir.StructLit:
		elems := make([]hir.ConstValue, len(e.Fields))
		for _, i := range structEvalOrder(e) {
			if i < 0 || i >= len(e.Fields) || e.Fields[i] == nil {
				return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "struct field value is missing")
			}
			value, err := ev.evalExpr(e.Fields[i])
			if err != nil || ev.abrupt() {
				return hir.ConstValue{}, err
			}
			elems[i] = value
		}
		return hir.ConstValue{Kind: hir.ConstStruct, Elems: elems}, nil
	case *hir.EnumLit:
		var elems []hir.ConstValue
		if e.Payload != nil {
			value, err := ev.evalExpr(e.Payload)
			if err != nil || ev.abrupt() {
				return hir.ConstValue{}, err
			}
			elems = []hir.ConstValue{value}
		}
		return hir.ConstValue{Kind: hir.ConstEnum, VariantIndex: e.VariantIndex, Elems: elems}, nil
	case *hir.FieldExpr:
		value, err := ev.evalFieldRaw(e)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		return ev.cloneConstValue(pos, value)
	case *hir.IndexExpr:
		value, err := ev.evalIndexRaw(e)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		return ev.cloneConstValue(pos, value)
	case *hir.CallExpr:
		return ev.evalCall(e)
	case *hir.AssignExpr:
		return ev.evalAssign(e)
	case *hir.FunctionValueExpr, *hir.FnExpr, *hir.CaptureRef, *hir.BorrowExpr, *hir.DerefExpr:
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "expression %T is not supported in compile-time evaluation", expr)
	default:
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "expression %T cannot be evaluated at compile time", expr)
	}
}

// evalAggregateRaw 读取 place 表达式的原始聚合值而不复制根聚合；调用方只对
// 最终选中的子值复制一次并计费。
func (ev *Evaluator) evalAggregateRaw(expr hir.Expr) (hir.ConstValue, bool, error) {
	if expr == nil {
		return hir.ConstValue{}, false, nil
	}
	pos := expr.Position()
	if err := ev.step(pos); err != nil {
		return hir.ConstValue{}, false, err
	}
	if ev.depth >= ev.limits.MaxDepth {
		return hir.ConstValue{}, false, ev.fail(pos, ErrorDepthLimit, "compile-time evaluation exceeded nesting limit")
	}
	ev.depth++
	defer func() { ev.depth-- }()
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local == nil {
			return hir.ConstValue{}, false, nil
		}
		value, ok := ev.lookupLocalRaw(e.Local)
		return value, ok, nil
	case *hir.FieldExpr:
		value, err := ev.evalFieldRaw(e)
		return value, true, err
	case *hir.IndexExpr:
		value, err := ev.evalIndexRaw(e)
		return value, true, err
	default:
		return hir.ConstValue{}, false, nil
	}
}

func (ev *Evaluator) evalFieldRaw(e *hir.FieldExpr) (hir.ConstValue, error) {
	pos := e.Position()
	if e.Base == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "field access base is missing")
	}
	base, raw, err := ev.evalAggregateRaw(e.Base)
	if err != nil || ev.abrupt() {
		return hir.ConstValue{}, err
	}
	if !raw {
		base, err = ev.evalExpr(e.Base)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
	}
	if base.Kind != hir.ConstStruct {
		return hir.ConstValue{}, ev.fail(pos, ErrorType, "field access requires a struct value")
	}
	if e.FieldIndex < 0 || e.FieldIndex >= len(base.Elems) {
		return hir.ConstValue{}, ev.fail(pos, ErrorType, "field index %d is out of range", e.FieldIndex)
	}
	return base.Elems[e.FieldIndex], nil
}

func (ev *Evaluator) evalIndexRaw(e *hir.IndexExpr) (hir.ConstValue, error) {
	pos := e.Position()
	if e.Base == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "index base is missing")
	}
	if !e.IsTuple && e.Index == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "array index expression is missing")
	}
	base, raw, err := ev.evalAggregateRaw(e.Base)
	if err != nil || ev.abrupt() {
		return hir.ConstValue{}, err
	}
	if !raw {
		base, err = ev.evalExpr(e.Base)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
	}
	idx := e.TupleIndex
	if !e.IsTuple {
		indexValue, err := ev.evalExpr(e.Index)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		if indexValue.Kind != hir.ConstInt {
			return hir.ConstValue{}, ev.fail(pos, ErrorType, "array index must be an integer")
		}
		idx = int(indexValue.Int)
		if uint64(idx) != indexValue.Int {
			return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "array index is out of range")
		}
	}
	if idx < 0 || idx >= len(base.Elems) {
		return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "index %d is out of range", idx)
	}
	return base.Elems[idx], nil
}

func (ev *Evaluator) evalIf(e *hir.IfExpr) (hir.ConstValue, error) {
	pos := e.Position()
	if e.Cond == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "if condition is missing")
	}
	if e.Then == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "if then-branch is missing")
	}
	wantValue := !types.Equal(e.Type, types.UnitType)
	if wantValue && e.Else == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "if expression is missing else branch")
	}
	cond, err := ev.evalExpr(e.Cond)
	if err != nil || ev.abrupt() {
		return hir.ConstValue{}, err
	}
	if cond.Kind != hir.ConstBool {
		return hir.ConstValue{}, ev.fail(pos, ErrorType, "if condition requires bool")
	}
	if e.Else == nil {
		if cond.Bool {
			if _, _, err := ev.evalBlock(e.Then, false); err != nil {
				return hir.ConstValue{}, err
			}
		}
		return hir.ConstValue{Kind: hir.ConstUnit}, nil
	}
	if cond.Bool {
		if wantValue {
			value, has, err := ev.evalBlock(e.Then, true)
			if err != nil || ev.abrupt() {
				return hir.ConstValue{}, err
			}
			if !has {
				return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "if branch does not produce a compile-time value")
			}
			return value, nil
		}
		if _, _, err := ev.evalBlock(e.Then, false); err != nil {
			return hir.ConstValue{}, err
		}
		if ev.abrupt() {
			return hir.ConstValue{}, nil
		}
		return hir.ConstValue{Kind: hir.ConstUnit}, nil
	}
	if wantValue {
		return ev.evalExpr(e.Else)
	}
	if _, err := ev.evalExpr(e.Else); err != nil {
		return hir.ConstValue{}, err
	}
	if ev.abrupt() {
		return hir.ConstValue{}, nil
	}
	return hir.ConstValue{Kind: hir.ConstUnit}, nil
}

func (ev *Evaluator) evalFor(e *hir.ForExpr) (hir.ConstValue, error) {
	if !e.Infinite && e.Cond == nil {
		return hir.ConstValue{}, ev.fail(e.Position(), ErrorUnsupported, "for condition is missing")
	}
	if e.Body == nil {
		return hir.ConstValue{}, ev.fail(e.Position(), ErrorUnsupported, "for body is missing")
	}
	for {
		if err := ev.step(e.Position()); err != nil {
			return hir.ConstValue{}, err
		}
		if !e.Infinite {
			cond, err := ev.evalExpr(e.Cond)
			if err != nil || ev.abrupt() {
				return hir.ConstValue{}, err
			}
			if cond.Kind != hir.ConstBool {
				return hir.ConstValue{}, ev.fail(e.Cond.Position(), ErrorType, "for condition requires bool")
			}
			if !cond.Bool {
				return hir.ConstValue{Kind: hir.ConstUnit}, nil
			}
		}
		if _, _, err := ev.evalBlock(e.Body, false); err != nil {
			return hir.ConstValue{}, err
		}
		if ev.returning {
			return hir.ConstValue{}, nil
		}
		if ev.breaking {
			value := ev.breakValue
			ev.breaking = false
			ev.breakValue = hir.ConstValue{}
			if e.Infinite && value.Kind != hir.ConstUnit {
				return value, nil
			}
			return hir.ConstValue{Kind: hir.ConstUnit}, nil
		}
		if ev.continuing {
			ev.continuing = false
			continue
		}
	}
}

func (ev *Evaluator) evalMatch(e *hir.MatchExpr) (hir.ConstValue, error) {
	pos := e.Position()
	if e.Scrutinee == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "match scrutinee is missing")
	}
	scrutinee, err := ev.evalExpr(e.Scrutinee)
	if err != nil || ev.abrupt() {
		return hir.ConstValue{}, err
	}
	for _, arm := range e.Arms {
		if arm == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "match arm is missing")
		}
		if arm.Pattern == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "match arm pattern is missing")
		}
		bindings, matched, err := ev.matchPattern(arm.Pattern, scrutinee)
		if err != nil {
			return hir.ConstValue{}, err
		}
		if !matched {
			continue
		}
		if arm.Value == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "match arm value is missing")
		}
		ev.pushScope()
		for local, value := range bindings {
			ev.bindLocalRaw(local, value)
		}
		value, err := ev.evalExpr(arm.Value)
		ev.popScope()
		return value, err
	}
	return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "match expression has no matching arm")
}

func (ev *Evaluator) matchPattern(pattern hir.Pattern, value hir.ConstValue) (map[*hir.Local]hir.ConstValue, bool, error) {
	bindings := make(map[*hir.Local]hir.ConstValue)
	matched, err := ev.matchPatternInto(pattern, value, bindings)
	return bindings, matched, err
}

func (ev *Evaluator) matchPatternInto(pattern hir.Pattern, value hir.ConstValue, bindings map[*hir.Local]hir.ConstValue) (bool, error) {
	if pattern == nil {
		return false, ev.fail(reader.Position{}, ErrorUnsupported, "pattern is missing")
	}
	switch p := pattern.(type) {
	case *hir.WildcardPattern:
		return true, nil
	case *hir.BindingPattern:
		if p.Local != nil {
			cloned, err := ev.cloneConstValue(p.Position(), value)
			if err != nil {
				return false, err
			}
			bindings[p.Local] = cloned
		}
		return true, nil
	case *hir.LiteralPattern:
		switch p.Kind {
		case hir.PatternInt:
			return value.Kind == hir.ConstInt && value.Int == p.Int, nil
		case hir.PatternFloat:
			return value.Kind == hir.ConstFloat && value.Float == p.Float, nil
		case hir.PatternStr:
			return value.Kind == hir.ConstStr && value.Str == p.Str, nil
		case hir.PatternBool:
			return value.Kind == hir.ConstBool && value.Bool == p.Bool, nil
		default:
			return false, ev.fail(p.Position(), ErrorUnsupported, "unsupported literal pattern")
		}
	case *hir.TuplePattern:
		if value.Kind != hir.ConstTuple || len(value.Elems) != len(p.Elems) {
			return false, nil
		}
		for i, elem := range p.Elems {
			ok, err := ev.matchPatternInto(elem, value.Elems[i], bindings)
			if err != nil || !ok {
				return ok, err
			}
		}
		return true, nil
	case *hir.VariantPattern:
		if value.Kind != hir.ConstEnum || value.VariantIndex != p.VariantIndex {
			return false, nil
		}
		if p.Payload == nil {
			return len(value.Elems) == 0, nil
		}
		if len(value.Elems) == 0 {
			return false, nil
		}
		return ev.matchPatternInto(p.Payload, value.Elems[0], bindings)
	default:
		return false, ev.fail(pattern.Position(), ErrorUnsupported, "unsupported pattern %T", pattern)
	}
}

func structEvalOrder(e *hir.StructLit) []int {
	if e == nil {
		return nil
	}
	if len(e.EvalOrder) == len(e.Fields) {
		return e.EvalOrder
	}
	order := make([]int, len(e.Fields))
	for i := range order {
		order[i] = i
	}
	return order
}

type constPlaceStep struct {
	kind  uint8
	index int
}

const (
	constPlaceField uint8 = iota + 1
	constPlaceArray
	constPlaceTuple
)

func (ev *Evaluator) evalAssign(e *hir.AssignExpr) (hir.ConstValue, error) {
	if e.Value == nil {
		return hir.ConstValue{}, ev.fail(e.Position(), ErrorUnsupported, "assignment value is missing")
	}
	value, err := ev.evalExpr(e.Value)
	if err != nil || ev.abrupt() {
		return hir.ConstValue{}, err
	}
	// 赋值先求值右值，再求值目标 place；复合赋值只对目标 place 求值一次。
	rootLocal, steps, err := ev.resolveConstPlace(e.Target, e.Position())
	if err != nil || ev.abrupt() {
		return hir.ConstValue{}, err
	}
	if e.Compound == nil {
		if err := ev.writeConstPlace(rootLocal, steps, value, e.Target.Position()); err != nil {
			return hir.ConstValue{}, err
		}
		return hir.ConstValue{Kind: hir.ConstUnit}, nil
	}
	old, err := ev.readConstPlace(rootLocal, steps, e.Target.Position())
	if err != nil {
		return hir.ConstValue{}, err
	}
	var result hir.ConstValue
	switch e.Compound.Kind {
	case hir.CompoundAssignBinary:
		bin := &hir.BinaryExpr{Pos: e.Position(), Op: e.Compound.Op, Type: e.TargetType, OperandType: e.TargetType}
		result, err = ev.evalBinary(bin, old, value)
		if err != nil {
			return hir.ConstValue{}, err
		}
	case hir.CompoundAssignTrait:
		if e.Compound.Receiver != hir.ReceiverValue {
			return hir.ConstValue{}, ev.fail(e.Position(), ErrorUnsupported, "borrowed receiver is not supported in compound constant assignment")
		}
		call := &hir.CallExpr{
			Pos:        e.Position(),
			Callee:     e.Compound.Callee,
			CalleeType: e.Compound.CalleeType,
			Args:       []hir.Expr{e.Target, e.Value},
		}
		if e.Compound.CalleeType != nil {
			call.Type = e.Compound.CalleeType.Result
		}
		result, err = ev.invokeCallValues(call, []hir.ConstValue{old, value})
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
	default:
		return hir.ConstValue{}, ev.fail(e.Position(), ErrorUnsupported, "unsupported compound assignment kind %d", e.Compound.Kind)
	}
	if err := ev.writeConstPlace(rootLocal, steps, result, e.Target.Position()); err != nil {
		return hir.ConstValue{}, err
	}
	return hir.ConstValue{Kind: hir.ConstUnit}, nil
}

func (ev *Evaluator) resolveConstPlace(target hir.Expr, fallback reader.Position) (*hir.Local, []constPlaceStep, error) {
	if target == nil {
		return nil, nil, ev.fail(fallback, ErrorUnsupported, "assignment target is missing")
	}
	pos := target.Position()
	if err := ev.step(pos); err != nil {
		return nil, nil, err
	}
	if ev.depth >= ev.limits.MaxDepth {
		return nil, nil, ev.fail(pos, ErrorDepthLimit, "compile-time evaluation exceeded nesting limit")
	}
	ev.depth++
	defer func() { ev.depth-- }()
	switch t := target.(type) {
	case *hir.LocalRef:
		if t.Local == nil {
			return nil, nil, ev.fail(t.Position(), ErrorNotConstant, "assignment target is not a compile-time local")
		}
		return t.Local, nil, nil
	case *hir.FieldExpr:
		if t.Base == nil {
			return nil, nil, ev.fail(t.Position(), ErrorUnsupported, "field assignment target is missing a base expression")
		}
		root, steps, err := ev.resolveConstPlace(t.Base, t.Position())
		if err != nil || ev.abrupt() {
			return nil, nil, err
		}
		return root, append(steps, constPlaceStep{kind: constPlaceField, index: t.FieldIndex}), nil
	case *hir.IndexExpr:
		if t.Base == nil {
			return nil, nil, ev.fail(t.Position(), ErrorUnsupported, "index assignment target is missing a base expression")
		}
		root, steps, err := ev.resolveConstPlace(t.Base, t.Position())
		if err != nil || ev.abrupt() {
			return nil, nil, err
		}
		if t.IsTuple {
			return root, append(steps, constPlaceStep{kind: constPlaceTuple, index: t.TupleIndex}), nil
		}
		if t.Index == nil {
			return nil, nil, ev.fail(t.Position(), ErrorUnsupported, "array assignment target is missing an index expression")
		}
		indexValue, err := ev.evalExpr(t.Index)
		if err != nil || ev.abrupt() {
			return nil, nil, err
		}
		if indexValue.Kind != hir.ConstInt || uint64(int(indexValue.Int)) != indexValue.Int {
			return nil, nil, ev.fail(t.Position(), ErrorType, "array index must be an integer in range")
		}
		return root, append(steps, constPlaceStep{kind: constPlaceArray, index: int(indexValue.Int)}), nil
	default:
		return nil, nil, ev.fail(target.Position(), ErrorUnsupported, "assignment target %T is not supported in compile-time evaluation", target)
	}
}

func constPlaceValueContainer(value *hir.ConstValue, step constPlaceStep, pos reader.Position) (*[]hir.ConstValue, error) {
	switch step.kind {
	case constPlaceField:
		if value.Kind != hir.ConstStruct {
			return nil, &Error{Pos: pos, Kind: ErrorType, Msg: "field assignment requires a struct value"}
		}
	case constPlaceArray:
		if value.Kind != hir.ConstArray {
			return nil, &Error{Pos: pos, Kind: ErrorType, Msg: "array index assignment requires an array value"}
		}
	case constPlaceTuple:
		if value.Kind != hir.ConstTuple {
			return nil, &Error{Pos: pos, Kind: ErrorType, Msg: "tuple index assignment requires a tuple value"}
		}
	}
	if step.index < 0 || step.index >= len(value.Elems) {
		return nil, &Error{Pos: pos, Kind: ErrorOverflow, Msg: fmt.Sprintf("index %d is out of range", step.index)}
	}
	return &value.Elems, nil
}

func (ev *Evaluator) readConstPlace(local *hir.Local, steps []constPlaceStep, pos reader.Position) (hir.ConstValue, error) {
	value, ok := ev.lookupLocalRaw(local)
	if !ok {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "assignment target `%s` is not a compile-time local", localName(local))
	}
	depth := ev.depth
	for _, step := range steps {
		if err := ev.step(pos); err != nil {
			return hir.ConstValue{}, err
		}
		if depth >= ev.limits.MaxDepth {
			return hir.ConstValue{}, ev.fail(pos, ErrorDepthLimit, "compile-time evaluation exceeded nesting limit")
		}
		depth++
		elems, err := constPlaceValueContainer(&value, step, pos)
		if err != nil {
			return hir.ConstValue{}, err
		}
		value = (*elems)[step.index]
	}
	// 读取边界只复制最终结果一次，避免根值与子值被重复计费/复制。
	return ev.cloneConstValue(pos, value)
}

func (ev *Evaluator) writeConstPlace(local *hir.Local, steps []constPlaceStep, value hir.ConstValue, pos reader.Position) error {
	if len(steps) == 0 {
		if !ev.setLocalRaw(local, value) {
			return ev.fail(pos, ErrorNotConstant, "assignment target `%s` is not a compile-time local", localName(local))
		}
		return nil
	}
	root, ok := ev.lookupLocalRaw(local)
	if !ok {
		return ev.fail(pos, ErrorNotConstant, "assignment target `%s` is not a compile-time local", localName(local))
	}
	clonedRoot, err := ev.cloneConstValue(pos, root)
	if err != nil {
		return err
	}
	cur := &clonedRoot
	depth := ev.depth
	for _, step := range steps {
		if err := ev.step(pos); err != nil {
			return err
		}
		if depth >= ev.limits.MaxDepth {
			return ev.fail(pos, ErrorDepthLimit, "compile-time evaluation exceeded nesting limit")
		}
		depth++
		elems, err := constPlaceValueContainer(cur, step, pos)
		if err != nil {
			return err
		}
		cur = &(*elems)[step.index]
	}
	*cur = value
	if !ev.setLocalRaw(local, clonedRoot) {
		return ev.fail(pos, ErrorNotConstant, "assignment target `%s` is not a compile-time local", localName(local))
	}
	return nil
}

func (ev *Evaluator) evalCall(e *hir.CallExpr) (hir.ConstValue, error) {
	pos := e.Position()
	if e.CalleeValue != nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "calling function values is not supported in compile-time evaluation")
	}
	if e.Callee.IsZero() {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "call has no resolved function")
	}
	if ev.resolveFunc == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "function `%s` cannot be called at compile time", e.Callee.Name)
	}
	fn, ok := ev.resolveFunc(e.Callee)
	if !ok || fn == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "function `%s` cannot be resolved at compile time", e.Callee.Name)
	}
	if len(e.Args) != len(fn.Params) {
		return hir.ConstValue{}, ev.fail(pos, ErrorType, "function `%s` expects %d argument(s), found %d", e.Callee.Name, len(fn.Params), len(e.Args))
	}
	args := make([]hir.ConstValue, len(e.Args))
	for i, argExpr := range e.Args {
		if argExpr == nil {
			return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "call argument is missing")
		}
		if err := ev.step(argExpr.Position()); err != nil {
			return hir.ConstValue{}, err
		}
		value, err := ev.evalExpr(argExpr)
		if err != nil || ev.abrupt() {
			return hir.ConstValue{}, err
		}
		args[i] = value
	}
	return ev.invokeResolvedCall(e, fn, args)
}

func (ev *Evaluator) invokeCallValues(e *hir.CallExpr, args []hir.ConstValue) (hir.ConstValue, error) {
	pos := e.Position()
	if e.CalleeValue != nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorUnsupported, "calling function values is not supported in compile-time evaluation")
	}
	if e.Callee.IsZero() {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "call has no resolved function")
	}
	if ev.resolveFunc == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "function `%s` cannot be called at compile time", e.Callee.Name)
	}
	fn, ok := ev.resolveFunc(e.Callee)
	if !ok || fn == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "function `%s` cannot be resolved at compile time", e.Callee.Name)
	}
	if len(args) != len(fn.Params) {
		return hir.ConstValue{}, ev.fail(pos, ErrorType, "function `%s` expects %d argument(s), found %d", e.Callee.Name, len(fn.Params), len(args))
	}
	return ev.invokeResolvedCall(e, fn, args)
}

func (ev *Evaluator) invokeResolvedCall(e *hir.CallExpr, fn *hir.Function, args []hir.ConstValue) (hir.ConstValue, error) {
	pos := e.Position()
	if fn.External {
		return hir.ConstValue{}, ev.fail(pos, ErrorExternal, "external function `%s` cannot be called at compile time", e.Callee.Name)
	}
	if fn.Body == nil {
		return hir.ConstValue{}, ev.fail(pos, ErrorNotConstant, "function `%s` has no body available for compile-time evaluation", e.Callee.Name)
	}
	if ev.activeCalls[e.Callee] {
		return hir.ConstValue{}, ev.fail(pos, ErrorRecursion, "recursive compile-time call to `%s` is not allowed", e.Callee.Name)
	}

	savedReturning, savedReturnValue := ev.returning, ev.returnValue
	savedBreaking, savedBreakValue := ev.breaking, ev.breakValue
	savedContinuing := ev.continuing
	ev.returning, ev.breakValue, ev.continuing = false, hir.ConstValue{}, false
	ev.breaking = false
	ev.activeCalls[e.Callee] = true
	ev.pushScope()
	for i, param := range fn.Params {
		if param != nil && param.Local != nil {
			ev.bindLocalRaw(param.Local, args[i])
		}
	}
	_, _, err := ev.evalBlock(fn.Body, false)
	ev.popScope()
	delete(ev.activeCalls, e.Callee)
	result := hir.ConstValue{Kind: hir.ConstUnit}
	if err == nil {
		if ev.returning {
			result = ev.returnValue
		} else if ev.breaking || ev.continuing {
			err = ev.fail(pos, ErrorUnsupported, "loop control escaped function `%s`", e.Callee.Name)
		} else if !types.Equal(fn.Result, types.UnitType) {
			err = ev.fail(pos, ErrorNotConstant, "function `%s` did not return a value", e.Callee.Name)
		}
	}
	ev.returning, ev.returnValue = savedReturning, savedReturnValue
	ev.breaking, ev.breakValue = savedBreaking, savedBreakValue
	ev.continuing = savedContinuing
	if err != nil {
		return hir.ConstValue{}, err
	}
	return result, nil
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
		if ev.abrupt() {
			return hir.ConstValue{}, false, nil
		}
		if stmt == nil {
			return hir.ConstValue{}, false, ev.fail(block.Pos, ErrorUnsupported, "statement is missing")
		}
		isTail := wantValue && i == len(stmts)-1
		switch s := stmt.(type) {
		case *hir.BlockStmt:
			if s.Block == nil {
				return hir.ConstValue{}, false, ev.fail(block.Pos, ErrorUnsupported, "block statement body is missing")
			}
			value, has, err := ev.evalBlock(s.Block, isTail)
			if err != nil {
				return hir.ConstValue{}, false, err
			}
			if ev.abrupt() {
				return hir.ConstValue{}, false, nil
			}
			if isTail {
				return value, has, nil
			}
		case *hir.LetStmt:
			if s.Local == nil {
				return hir.ConstValue{}, false, ev.fail(s.Position(), ErrorUnsupported, "let binding target is missing")
			}
			if s.Init == nil {
				return hir.ConstValue{}, false, ev.fail(s.Position(), ErrorUnsupported, "let initializer is missing")
			}
			value, err := ev.evalExpr(s.Init)
			if err != nil {
				return hir.ConstValue{}, false, err
			}
			if ev.abrupt() {
				return hir.ConstValue{}, false, nil
			}
			ev.bindLocalRaw(s.Local, value)
			if isTail {
				return hir.ConstValue{}, false, nil
			}
		case *hir.ExprStmt:
			if s.Value == nil {
				return hir.ConstValue{}, false, ev.fail(s.Position(), ErrorUnsupported, "expression statement value is missing")
			}
			value, err := ev.evalExpr(s.Value)
			if err != nil {
				return hir.ConstValue{}, false, err
			}
			if ev.abrupt() {
				return hir.ConstValue{}, false, nil
			}
			if isTail {
				return value, true, nil
			}
		case *hir.DiscardStmt:
			if s.Value == nil {
				return hir.ConstValue{}, false, ev.fail(s.Position(), ErrorUnsupported, "discard statement value is missing")
			}
			if _, err := ev.evalExpr(s.Value); err != nil {
				return hir.ConstValue{}, false, err
			}
			if ev.abrupt() {
				return hir.ConstValue{}, false, nil
			}
		case *hir.ReturnStmt:
			value := hir.ConstValue{Kind: hir.ConstUnit}
			if s.Value != nil {
				var err error
				value, err = ev.evalExpr(s.Value)
				if err != nil {
					return hir.ConstValue{}, false, err
				}
				if ev.abrupt() {
					return hir.ConstValue{}, false, nil
				}
			}
			ev.returning = true
			ev.returnValue = value
			return hir.ConstValue{}, false, nil
		case *hir.BreakStmt:
			value := hir.ConstValue{Kind: hir.ConstUnit}
			if s.Value != nil {
				var err error
				value, err = ev.evalExpr(s.Value)
				if err != nil {
					return hir.ConstValue{}, false, err
				}
				if ev.abrupt() {
					return hir.ConstValue{}, false, nil
				}
			}
			ev.breaking = true
			ev.breakValue = value
			return hir.ConstValue{}, false, nil
		case *hir.ContinueStmt:
			ev.continuing = true
			return hir.ConstValue{}, false, nil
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
		// 左移按操作数位宽截断（与运行期补码语义一致），不按有符号范围报溢出。
		mask := ^uint64(0)
		if t.Bits < 64 {
			mask = (uint64(1) << uint(t.Bits)) - 1
		}
		return ((left & mask) << uint(right)) & mask, nil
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
		case types.MetaType:
			if left.Kind != hir.ConstType || right.Kind != hir.ConstType || left.Type == nil || right.Type == nil {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "type comparison requires type values")
			}
			if e.Op != hir.Eq && e.Op != hir.Ne {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "type values only support equality comparison")
			}
			equal := types.Equal(left.Type, right.Type)
			if e.Op == hir.Ne {
				equal = !equal
			}
			return hir.ConstValue{Kind: hir.ConstBool, Bool: equal}, nil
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
			if math.IsNaN(d) || math.IsInf(d, 0) {
				return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "float value out of range for %s", target)
			}
			truncated := math.Trunc(d)
			if dst.Signed {
				lower := -math.Ldexp(1, int(dst.Bits-1))
				upper := math.Ldexp(1, int(dst.Bits-1))
				if truncated < lower || truncated >= upper {
					return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "float value out of range for %s", target)
				}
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
			upper := math.Ldexp(1, int(dst.Bits))
			if truncated < 0 || truncated >= upper {
				return hir.ConstValue{}, ev.fail(pos, ErrorOverflow, "float value out of range for %s", target)
			}
			return hir.ConstValue{Kind: hir.ConstInt, Int: uint64(truncated)}, nil
		}
	case types.Float:
		switch src := srcBase.(type) {
		case types.Int:
			if value.Kind != hir.ConstInt {
				return hir.ConstValue{}, ev.fail(pos, ErrorType, "integer to float cast requires integer")
			}
			// 直接从精确整数按目标尾数精度做一次最近偶数舍入，
			// 避免经由 float64 中转导致 f32 双重舍入。
			v := rawToBig(value.Int, src)
			prec := uint(53)
			if dst.Bits == 32 {
				prec = 24
			}
			f := new(big.Float).SetMode(big.ToNearestEven).SetPrec(prec).SetInt(v)
			if dst.Bits == 32 {
				f32, _ := f.Float32()
				return hir.ConstValue{Kind: hir.ConstFloat, Float: float64(f32)}, nil
			}
			f64, _ := f.Float64()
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
