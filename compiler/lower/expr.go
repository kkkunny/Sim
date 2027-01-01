package lower

import (
	"math"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

func (f *funcLowerer) lowerExpr(expr hir.Expr) (lir.Operand, bool) {
	if expr == nil || f.terminated {
		return lir.Operand{}, false
	}
	pos := expr.Position()
	switch e := expr.(type) {
	case *hir.IntLit:
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: e.Value}, e.Type), true
	case *hir.BoolLit:
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: e.Value}, types.BoolType), true
	case *hir.FloatLit:
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstFloat, Float: e.Value}, e.Type), true
	case *hir.StrLit:
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstStr, Str: e.Value}, e.Type), true
	case *hir.ConstRef:
		if e.Value.Kind == hir.ConstUnit {
			return lir.Operand{}, false
		}
		return f.lowerConstValue(e.Value, e.Type, pos)
	case *hir.FunctionValueExpr:
		ft, ok := e.Type.(*types.Function)
		if !ok {
			f.fail("function value has non-function type %s", e.Type)
		}
		return lir.FunctionOperand(e.Target, ft), true
	case *hir.GlobalRef:
		place := lir.GlobalPlace(e.Target)
		return f.loadSnapshot(place, e.Type, pos, "global"), true
	case *hir.LocalRef, *hir.CaptureRef, *hir.FieldExpr, *hir.IndexExpr, *hir.DerefExpr:
		place, typ, ok := f.lowerPlace(expr)
		if !ok {
			f.fail("expression %T is not a place", expr)
		}
		op := f.loadSnapshot(place, typ, pos, "read")
		moved := exprMovesOut(expr)
		if !moved && f.tempProjectionMovesValue(expr, place, typ) {
			moved = true
		}
		if !moved {
			f.unmarkFreshOperand(op)
		}
		f.clearMovedExpr(expr, place, moved)
		return op, true
	case *hir.FnExpr:
		return f.lowerClosure(e)
	case *hir.CallExpr:
		return f.lowerCall(e)
	case *hir.AssignExpr:
		return f.lowerAssign(e)
	case *hir.LogicalExpr:
		return f.lowerLogical(e)
	case *hir.BlockExpr:
		return f.lowerBlock(e.Block, true, true)
	case *hir.IfExpr:
		return f.lowerIf(e)
	case *hir.ForExpr:
		return f.lowerFor(e)
	case *hir.MatchExpr:
		return f.lowerMatch(e)
	case *hir.ArrayLit:
		return f.lowerArrayLit(e)
	case *hir.TupleLit:
		return f.lowerTupleLit(e)
	case *hir.StructLit:
		return f.lowerStructLit(e)
	case *hir.EnumLit:
		return f.lowerEnumLit(e)
	case *hir.BorrowExpr:
		if place, _, ok := f.lowerPlace(e.Value); ok {
			return f.materialize(&lir.Borrow{Pos: pos, Place: place, Type: e.Type}, e.Type, pos, "borrow"), true
		}
		op, has := f.lowerExpr(e.Value)
		if f.terminated {
			return lir.Operand{}, false
		}
		if !has {
			f.fail("borrow operand has no value")
		}
		local := f.newTemp(op.Type, "borrow.temp")
		place := lir.LocalPlace(local)
		f.assign(place, &lir.Use{Pos: pos, Value: op}, pos)
		if f.l.needsDrop(op.Type) {
			f.ensureTempOwner(local, op.Type, pos, nil)
		}
		return f.materialize(&lir.Borrow{Pos: pos, Place: place, Type: e.Type}, e.Type, pos, "borrow"), true
	case *hir.CastExpr:
		op, has := f.lowerExpr(e.Value)
		if f.terminated {
			return lir.Operand{}, false
		}
		if !has {
			f.fail("cast operand has no value")
		}
		rv := &lir.Cast{Pos: pos, Value: op, SourceType: e.Source, Type: e.Type}
		return f.materialize(rv, e.Type, pos, "cast"), true
	case *hir.BinaryExpr:
		return f.lowerBinary(e)
	case *hir.UnaryExpr:
		op, has := f.lowerExpr(e.Operand)
		if f.terminated {
			return lir.Operand{}, false
		}
		if !has {
			f.fail("unary operand has no value")
		}
		rv := &lir.Unary{Pos: pos, Op: lowerUnaryOp(e.Op), Operand: op, Type: e.Type}
		return f.materialize(rv, e.Type, pos, "unary"), true
	default:
		f.fail("unsupported HIR expression %T", expr)
		return lir.Operand{}, false
	}
}

// isZeroAggregateLiteral 报告聚合字面量是否完全由零值标量递归构成。
// 这类值可直接编码为单个零初始化常量，避免按字段递归生成临时量和插入指令；
// 浮点只接受正零，保证与 LLVM zeroinitializer 的位模式一致。
func isZeroAggregateLiteral(expr hir.Expr) bool {
	switch e := expr.(type) {
	case *hir.BoolLit:
		return e != nil && !e.Value
	case *hir.IntLit:
		return e != nil && e.Value == 0
	case *hir.FloatLit:
		return e != nil && e.Value == 0 && !math.Signbit(e.Value)
	case *hir.ArrayLit:
		if e == nil {
			return false
		}
		for _, elem := range e.Elems {
			if !isZeroAggregateLiteral(elem) {
				return false
			}
		}
		return true
	case *hir.TupleLit:
		if e == nil {
			return false
		}
		for _, elem := range e.Elems {
			if !isZeroAggregateLiteral(elem) {
				return false
			}
		}
		return true
	case *hir.StructLit:
		if e == nil {
			return false
		}
		for _, field := range e.Fields {
			if !isZeroAggregateLiteral(field) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (f *funcLowerer) lowerArrayLit(e *hir.ArrayLit) (lir.Operand, bool) {
	if isZeroAggregateLiteral(e) {
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstZero}, e.Type), true
	}
	pos := e.Position()
	f.pushScope()
	elems := make([]lir.Operand, len(e.Elems))
	for i, elem := range e.Elems {
		op, has := f.lowerExpr(elem)
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		if !has {
			f.popScope()
			f.fail("array element %d has no value", i)
		}
		elems[i] = op
	}
	result := f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateArray, Type: e.Type, Elems: elems}, e.Type, pos, "array")
	f.popTempScope()
	return result, true
}

func (f *funcLowerer) lowerTupleLit(e *hir.TupleLit) (lir.Operand, bool) {
	if isZeroAggregateLiteral(e) {
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstZero}, e.Type), true
	}
	pos := e.Position()
	f.pushScope()
	elems := make([]lir.Operand, len(e.Elems))
	for i, elem := range e.Elems {
		op, has := f.lowerExpr(elem)
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		if !has {
			f.popScope()
			f.fail("tuple element %d has no value", i)
		}
		elems[i] = op
	}
	result := f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateTuple, Type: e.Type, Elems: elems}, e.Type, pos, "tuple")
	f.popTempScope()
	return result, true
}

func (f *funcLowerer) lowerStructLit(e *hir.StructLit) (lir.Operand, bool) {
	if isZeroAggregateLiteral(e) {
		return lir.ConstOperand(lir.ConstValue{Kind: lir.ConstZero}, e.Type), true
	}
	pos := e.Position()
	f.pushScope()
	elems := make([]lir.Operand, len(e.Fields))
	for _, i := range structLitEvalOrder(e) {
		op, has := f.lowerExpr(e.Fields[i])
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		if !has {
			f.popScope()
			f.fail("struct field %d has no value", i)
		}
		elems[i] = op
	}
	result := f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateStruct, Type: e.Type, Elems: elems}, e.Type, pos, "struct")
	f.popTempScope()
	return result, true
}

func (f *funcLowerer) lowerEnumLit(e *hir.EnumLit) (lir.Operand, bool) {
	pos := e.Position()
	f.pushScope()
	var payload *lir.Operand
	if e.Payload != nil {
		op, has := f.lowerExpr(e.Payload)
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		if !has {
			f.popScope()
			f.fail("enum payload has no value")
		}
		payload = &op
	}
	result := f.materialize(&lir.EnumConstruct{Pos: pos, Type: e.Type, VariantIndex: e.VariantIndex, Payload: payload}, e.Type, pos, "enum")
	f.popTempScope()
	return result, true
}

func (f *funcLowerer) lowerBinary(e *hir.BinaryExpr) (lir.Operand, bool) {
	pos := e.Position()
	f.pushScope()
	left, hasLeft := f.lowerExpr(e.Left)
	if f.terminated {
		f.popScope()
		return lir.Operand{}, false
	}
	if !hasLeft {
		f.popScope()
		f.fail("binary left operand has no value")
	}
	right, hasRight := f.lowerExpr(e.Right)
	if f.terminated {
		f.popScope()
		return lir.Operand{}, false
	}
	if !hasRight {
		f.popScope()
		f.fail("binary right operand has no value")
	}
	opType := e.OperandType
	if opType == nil {
		opType = left.Type
	}
	rv := &lir.Binary{
		Pos: pos, Op: lowerBinaryOp(e.Op), Left: left, Right: right,
		Type: e.Type, OperandType: opType,
	}
	result := f.materialize(rv, e.Type, pos, "binary")
	f.popTempScope()
	return result, true
}

func (f *funcLowerer) lowerConstValue(value hir.ConstValue, typ types.Type, pos reader.Position) (lir.Operand, bool) {
	base := types.Underlying(typ)
	switch value.Kind {
	case hir.ConstInt, hir.ConstBool, hir.ConstFloat, hir.ConstStr:
		return lir.ConstOperand(convertConstValue(value), typ), true
	case hir.ConstUnit:
		return lir.Operand{}, false
	case hir.ConstTuple:
		tuple, ok := base.(*types.Tuple)
		if !ok || len(tuple.Elems) != len(value.Elems) {
			f.fail("tuple constant does not match type %s", typ)
		}
		elems := make([]lir.Operand, len(value.Elems))
		for i, elem := range value.Elems {
			op, has := f.lowerConstValue(elem, tuple.Elems[i], pos)
			if !has {
				f.fail("tuple constant element %d has no value", i)
			}
			elems[i] = op
		}
		return f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateTuple, Type: typ, Elems: elems}, typ, pos, "const.tuple"), true
	case hir.ConstArray:
		arr, ok := base.(*types.Array)
		if !ok || int(arr.Length) != len(value.Elems) {
			f.fail("array constant does not match type %s", typ)
		}
		elems := make([]lir.Operand, len(value.Elems))
		for i, elem := range value.Elems {
			op, has := f.lowerConstValue(elem, arr.Elem, pos)
			if !has {
				f.fail("array constant element %d has no value", i)
			}
			elems[i] = op
		}
		return f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateArray, Type: typ, Elems: elems}, typ, pos, "const.array"), true
	case hir.ConstStruct:
		st, ok := base.(*types.Struct)
		if !ok || len(st.Fields) != len(value.Elems) {
			f.fail("struct constant does not match type %s", typ)
		}
		elems := make([]lir.Operand, len(value.Elems))
		for i, elem := range value.Elems {
			op, has := f.lowerConstValue(elem, st.Fields[i].Type, pos)
			if !has {
				f.fail("struct constant field %d has no value", i)
			}
			elems[i] = op
		}
		return f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateStruct, Type: typ, Elems: elems}, typ, pos, "const.struct"), true
	case hir.ConstEnum:
		en, ok := base.(*types.Enum)
		if !ok || value.VariantIndex < 0 || value.VariantIndex >= len(en.Variants) {
			f.fail("enum constant does not match type %s", typ)
		}
		var payload *lir.Operand
		if len(value.Elems) > 0 {
			payloadType := en.Variants[value.VariantIndex].Type
			if payloadType == nil || len(value.Elems) != 1 {
				f.fail("enum constant payload does not match variant of %s", typ)
			}
			op, has := f.lowerConstValue(value.Elems[0], payloadType, pos)
			if !has {
				f.fail("enum constant payload has no value")
			}
			payload = &op
		}
		return f.materialize(&lir.EnumConstruct{Pos: pos, Type: typ, VariantIndex: value.VariantIndex, Payload: payload}, typ, pos, "const.enum"), true
	default:
		f.fail("unsupported constant value kind %d", value.Kind)
		return lir.Operand{}, false
	}
}

func lowerBinaryOp(op hir.BinaryOp) lir.BinaryOp {
	switch op {
	case hir.Add:
		return lir.Add
	case hir.Sub:
		return lir.Sub
	case hir.Mul:
		return lir.Mul
	case hir.Div:
		return lir.Div
	case hir.Rem:
		return lir.Rem
	case hir.Eq:
		return lir.Eq
	case hir.Ne:
		return lir.Ne
	case hir.Lt:
		return lir.Lt
	case hir.Le:
		return lir.Le
	case hir.Gt:
		return lir.Gt
	case hir.Ge:
		return lir.Ge
	case hir.BitAnd:
		return lir.BitAnd
	case hir.BitOr:
		return lir.BitOr
	case hir.BitXor:
		return lir.BitXor
	case hir.Shl:
		return lir.Shl
	case hir.Shr:
		return lir.Shr
	default:
		fail("unknown HIR binary operator %d", op)
		return 0
	}
}

func lowerUnaryOp(op hir.UnaryOp) lir.UnaryOp {
	switch op {
	case hir.Neg:
		return lir.Neg
	case hir.Pos:
		return lir.Pos
	case hir.Not:
		return lir.Not
	default:
		fail("unknown HIR unary operator %d", op)
		return 0
	}
}

func (f *funcLowerer) materialize(rv lir.Rvalue, typ types.Type, pos reader.Position, prefix string) lir.Operand {
	op := f.builder.materialize(rv, typ, pos, prefix)
	f.markFreshOperand(op)
	return op
}

func (f *funcLowerer) loadSnapshot(place lir.Place, typ types.Type, pos reader.Position, prefix string) lir.Operand {
	return f.materialize(&lir.Use{Pos: pos, Value: lir.PlaceOperand(place, typ)}, typ, pos, prefix)
}

func (f *funcLowerer) spillToPlace(op lir.Operand, pos reader.Position) lir.Place {
	if op.Kind == lir.OperandPlace {
		return op.Place
	}
	local := f.newTemp(op.Type, "spill")
	place := lir.LocalPlace(local)
	f.assign(place, &lir.Use{Pos: pos, Value: op}, pos)
	return place
}

func isABIFunctionHIR(fn *hir.Function) bool {
	return fn != nil && (fn.External || fn.ExportSymbol != "")
}

func (f *funcLowerer) lowerCall(e *hir.CallExpr) (lir.Operand, bool) {
	pos := e.Position()
	// 调用表达式拥有独立的临时作用域：实参求值产生的临时所有者（例如字段/借用基址
	// 与 ABI 调用方保留的按值实参）在调用返回后立即释放，而不是拖到外层语句结束。
	f.pushScope()
	if e.CalleeValue != nil {
		callee, hasCallee := f.lowerExpr(e.CalleeValue)
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		if !hasCallee {
			f.fail("indirect callee has no value")
		}
		f.trackTempOperandOwner(callee, pos)
		args, ok := f.lowerArgs(e.Args)
		if !ok {
			f.popScope()
			return lir.Operand{}, false
		}
		if e.CalleeType == nil {
			f.fail("indirect call has no function type")
		}
		resType := e.Type
		if resType == nil {
			resType = e.CalleeType.Result
		}
		if resType == nil {
			resType = types.UnitType
		}
		if isUnitOrNever(resType) {
			f.emit(&lir.CallIndirect{Pos: pos, Callee: callee, CalleeType: e.CalleeType, Args: args, Result: resType})
			f.emitScopeDrops(f.currentScope())
			f.popScope()
			return lir.Operand{}, false
		}
		destLocal := f.newTemp(resType, "call")
		dest := lir.LocalPlace(destLocal)
		f.emit(&lir.CallIndirect{Pos: pos, Callee: callee, CalleeType: e.CalleeType, Args: args, Dest: &dest, Result: resType})
		if f.l.needsDrop(resType) {
			f.freshTemps[destLocal] = true
		}
		f.emitScopeDrops(f.currentScope())
		f.popScope()
		return lir.PlaceOperand(dest, resType), true
	}
	if e.Callee.IsZero() {
		f.fail("direct call has no callee")
	}
	args, ok := f.lowerArgs(e.Args)
	if !ok {
		f.popScope()
		return lir.Operand{}, false
	}
	// ABI 边界的所有权规则：@import C 目标只接收视图，调用方保留所有按值实参；
	// @export 目标接管并析构非 str 按值实参，而 str 在进入 Sim 侧时深拷贝，
	// 调用方仍保留并释放原始 str。
	if callee, found := f.l.hirFuncs[e.Callee]; found && isABIFunctionHIR(callee) {
		isExport := callee.ExportSymbol != ""
		for i, arg := range args {
			if i < len(callee.Params) && callee.Params[i] != nil && callee.Params[i].Local != nil {
				if !abi.CallerRetainsByValueParam(isExport, callee.Params[i].Local.Type) {
					continue
				}
			}
			f.trackTempOperandOwner(arg, pos)
		}
	}
	resType := e.Type
	if resType == nil {
		resType = types.UnitType
	}
	if isUnitOrNever(resType) {
		f.emit(&lir.Call{Pos: pos, Callee: e.Callee, Args: args, Result: resType})
		f.emitScopeDrops(f.currentScope())
		f.popScope()
		return lir.Operand{}, false
	}
	destLocal := f.newTemp(resType, "call")
	dest := lir.LocalPlace(destLocal)
	f.emit(&lir.Call{Pos: pos, Callee: e.Callee, Args: args, Dest: &dest, Result: resType})
	if f.l.needsDrop(resType) {
		f.freshTemps[destLocal] = true
	}
	f.emitScopeDrops(f.currentScope())
	f.popScope()
	return lir.PlaceOperand(dest, resType), true
}

func (f *funcLowerer) lowerArgs(exprs []hir.Expr) ([]lir.Operand, bool) {
	args := make([]lir.Operand, len(exprs))
	for i, arg := range exprs {
		op, has := f.lowerExpr(arg)
		if f.terminated {
			return nil, false
		}
		if !has {
			f.fail("call argument %d has no value", i)
		}
		args[i] = op
	}
	return args, true
}

func structLitEvalOrder(e *hir.StructLit) []int {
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

func (f *funcLowerer) lowerAssign(e *hir.AssignExpr) (lir.Operand, bool) {
	f.pushScope()
	op, has := f.lowerAssignInner(e)
	if f.terminated {
		f.popScope()
		return op, has
	}
	f.popTempScope()
	return op, has
}

func (f *funcLowerer) lowerAssignInner(e *hir.AssignExpr) (lir.Operand, bool) {
	pos := e.Position()
	value, hasValue := f.lowerExpr(e.Value)
	if f.terminated {
		return lir.Operand{}, false
	}
	if !hasValue {
		f.fail("assignment value has no value")
	}
	// 语言求值顺序：右值先于目标 place 求值；复合赋值目标 place 只求值一次。
	target, targetType, ok := f.lowerPlace(e.Target)
	if !ok {
		f.fail("assignment target is not a place")
	}
	if f.terminated {
		return lir.Operand{}, false
	}
	if e.Compound == nil {
		f.dropPlaceOld(target, targetType, pos)
		if f.terminated {
			return lir.Operand{}, false
		}
		f.assign(target, &lir.Use{Pos: pos, Value: value}, pos)
		f.initPlaceDrop(target)
		return lir.Operand{}, false
	}
	switch e.Compound.Kind {
	case hir.CompoundAssignBinary:
		old := f.loadSnapshot(target, targetType, pos, "compound.old")
		if f.terminated {
			return lir.Operand{}, false
		}
		rv := &lir.Binary{
			Pos: pos, Op: lowerBinaryOp(e.Compound.Op), Left: old, Right: value,
			Type: e.TargetType, OperandType: targetType,
		}
		result := f.materialize(rv, e.TargetType, pos, "compound")
		if f.terminated {
			return lir.Operand{}, false
		}
		f.dropPlaceOld(target, targetType, pos)
		if f.terminated {
			return lir.Operand{}, false
		}
		f.assign(target, &lir.Use{Pos: pos, Value: result}, pos)
		f.initPlaceDrop(target)
		return lir.Operand{}, false
	case hir.CompoundAssignTrait:
		return f.lowerCompoundTraitAssign(e, target, targetType, value, pos)
	default:
		f.fail("unknown compound assignment kind %d", e.Compound.Kind)
		return lir.Operand{}, false
	}
}

func (f *funcLowerer) lowerCompoundTraitAssign(e *hir.AssignExpr, target lir.Place, targetType types.Type, rhs lir.Operand, pos reader.Position) (lir.Operand, bool) {
	compound := e.Compound
	if compound.Callee.IsZero() || compound.CalleeType == nil {
		f.fail("compound trait assignment has no resolved callee")
	}
	resultType := compound.CalleeType.Result
	if resultType == nil {
		resultType = types.UnitType
	}
	var recv lir.Operand
	movedOld := false
	switch compound.Receiver {
	case hir.ReceiverValue:
		recv = f.loadSnapshot(target, targetType, pos, "compound.old")
		if !f.l.tctx.IsCopy(targetType) {
			// 旧值按移动进入运算符方法，目标位置由结果重新初始化。
			movedOld = true
			f.clearPlaceDrop(target)
		}
	case hir.ReceiverShared, hir.ReceiverMutable:
		if len(compound.CalleeType.Params) == 0 {
			f.fail("compound operator receiver has no parameter type")
		}
		recvType := compound.CalleeType.Params[0]
		recv = f.materialize(&lir.Borrow{Pos: pos, Place: target, Type: recvType}, recvType, pos, "compound.recv")
	default:
		f.fail("compound operator has invalid receiver kind %d", compound.Receiver)
	}
	if f.terminated {
		return lir.Operand{}, false
	}
	if isUnitOrNever(resultType) {
		f.emit(&lir.Call{Pos: pos, Callee: compound.Callee, Args: []lir.Operand{recv, rhs}, Result: resultType})
		if !f.terminated {
			f.initPlaceDrop(target)
		}
		return lir.Operand{}, false
	}
	destLocal := f.newTemp(resultType, "compound")
	dest := lir.LocalPlace(destLocal)
	f.emit(&lir.Call{Pos: pos, Callee: compound.Callee, Args: []lir.Operand{recv, rhs}, Dest: &dest, Result: resultType})
	if f.terminated {
		return lir.Operand{}, false
	}
	result := lir.PlaceOperand(dest, resultType)
	if !movedOld {
		f.dropPlaceOld(target, targetType, pos)
		if f.terminated {
			return lir.Operand{}, false
		}
	}
	f.assign(target, &lir.Use{Pos: pos, Value: result}, pos)
	f.initPlaceDrop(target)
	return lir.Operand{}, false
}

func (f *funcLowerer) lowerLogical(e *hir.LogicalExpr) (lir.Operand, bool) {
	pos := e.Position()
	left, hasLeft := f.lowerExpr(e.Left)
	if f.terminated {
		return lir.Operand{}, false
	}
	if !hasLeft {
		f.fail("logical left operand has no value")
	}
	result := f.newTemp(types.BoolType, "logical")
	resultPlace := lir.LocalPlace(result)
	f.assign(resultPlace, &lir.Use{Pos: pos, Value: left}, pos)
	rhsBlock := f.newBlock("logical.rhs")
	mergeBlock := f.newBlock("logical.merge")
	if e.Op == hir.LogicalAnd {
		f.branch(left, rhsBlock, mergeBlock, pos)
	} else {
		f.branch(left, mergeBlock, rhsBlock, pos)
	}
	f.start(rhsBlock)
	f.pushScope()
	right, hasRight := f.lowerExpr(e.Right)
	if f.terminated {
		f.popScope()
		// 右操作数自身终止了控制流时，短路路径仍可到达 merge 块。
		f.start(mergeBlock)
		return lir.PlaceOperand(resultPlace, types.BoolType), true
	}
	if !hasRight {
		f.fail("logical right operand has no value")
	}
	f.emitScopeDrops(f.currentScope())
	f.popScope()
	if f.terminated {
		return lir.Operand{}, false
	}
	f.assign(resultPlace, &lir.Use{Pos: pos, Value: right}, pos)
	f.jump(mergeBlock, pos)
	f.start(mergeBlock)
	return lir.PlaceOperand(resultPlace, types.BoolType), true
}

func (f *funcLowerer) lowerIf(e *hir.IfExpr) (lir.Operand, bool) {
	pos := e.Position()
	f.pushScope()
	cond, hasCond := f.lowerExpr(e.Cond)
	if f.terminated {
		f.popScope()
		return lir.Operand{}, false
	}
	if !hasCond {
		f.fail("if condition has no value")
	}
	f.emitScopeDrops(f.currentScope())
	f.popScope()
	if f.terminated {
		return lir.Operand{}, false
	}
	needValue := !isUnitOrNever(e.Type)
	var resultLocal lir.LocalID
	if needValue {
		resultLocal = f.newTemp(e.Type, "if.result")
		if f.l.needsDrop(e.Type) {
			f.freshTemps[resultLocal] = true
		}
	}
	thenBlock := f.newBlock("if.then")
	mergeBlock := f.newBlock("if.merge")
	elseBlock := mergeBlock
	if e.Else != nil {
		elseBlock = f.newBlock("if.else")
	}
	f.branch(cond, thenBlock, elseBlock, pos)

	f.start(thenBlock)
	thenOp, thenHas := f.lowerBlock(e.Then, true, needValue)
	thenFalls := false
	if !f.terminated {
		if needValue {
			if !thenHas {
				f.fail("if then branch has no value")
			}
			f.assign(lir.LocalPlace(resultLocal), &lir.Use{Pos: pos, Value: thenOp}, pos)
		}
		f.jump(mergeBlock, pos)
		thenFalls = true
	}
	elseFalls := true
	if e.Else != nil {
		f.start(elseBlock)
		f.pushScope()
		elseOp, elseHas := f.lowerExpr(e.Else)
		if f.terminated {
			elseFalls = false
			f.popScope()
		} else {
			if needValue {
				if !elseHas {
					f.fail("if else branch has no value")
				}
				f.assign(lir.LocalPlace(resultLocal), &lir.Use{Pos: pos, Value: elseOp}, pos)
			}
			f.emitScopeDrops(f.currentScope())
			f.popScope()
			if f.terminated {
				elseFalls = false
			} else {
				f.jump(mergeBlock, pos)
			}
		}
	}
	f.start(mergeBlock)
	if !thenFalls && !elseFalls {
		f.unreachable(pos)
		return lir.Operand{}, false
	}
	if needValue {
		return lir.PlaceOperand(lir.LocalPlace(resultLocal), e.Type), true
	}
	return lir.Operand{}, false
}

func (f *funcLowerer) lowerFor(e *hir.ForExpr) (lir.Operand, bool) {
	pos := e.Position()
	if !e.Infinite {
		condBlock := f.newBlock("for.cond")
		bodyBlock := f.newBlock("for.body")
		endBlock := f.newBlock("for.end")
		f.jump(condBlock, pos)
		f.start(condBlock)
		f.pushScope()
		cond, hasCond := f.lowerExpr(e.Cond)
		if f.terminated {
			f.popScope()
			f.start(endBlock)
			return lir.Operand{}, false
		}
		if !hasCond {
			f.fail("for condition has no value")
		}
		f.emitScopeDrops(f.currentScope())
		f.popScope()
		if f.terminated {
			f.start(endBlock)
			return lir.Operand{}, false
		}
		f.branch(cond, bodyBlock, endBlock, pos)
		f.start(bodyBlock)
		scopeBase := len(f.scopes)
		f.loops = append(f.loops, &loopContext{
			breakBlock: endBlock, continueBlock: condBlock,
			resultType: types.UnitType, scopeBase: scopeBase,
		})
		f.lowerBlock(e.Body, true, false)
		f.loops = f.loops[:len(f.loops)-1]
		if !f.terminated {
			f.jump(condBlock, pos)
		}
		f.start(endBlock)
		return lir.Operand{}, false
	}
	endBlock := f.newBlock("for.end")
	bodyBlock := f.newBlock("for.body")
	needResult := !isUnitOrNever(e.Type)
	var resultLocal lir.LocalID
	if needResult {
		resultLocal = f.newTemp(e.Type, "for.result")
		if f.l.needsDrop(e.Type) {
			f.freshTemps[resultLocal] = true
		}
	}
	f.jump(bodyBlock, pos)
	f.start(bodyBlock)
	scopeBase := len(f.scopes)
	f.loops = append(f.loops, &loopContext{
		breakBlock: endBlock, continueBlock: bodyBlock,
		resultLocal: resultLocal, hasResult: needResult,
		resultType: e.Type, scopeBase: scopeBase,
	})
	f.lowerBlock(e.Body, true, false)
	f.loops = f.loops[:len(f.loops)-1]
	if !f.terminated {
		f.jump(bodyBlock, pos)
	}
	f.start(endBlock)
	if needResult {
		return lir.PlaceOperand(lir.LocalPlace(resultLocal), e.Type), true
	}
	return lir.Operand{}, false
}

func (f *funcLowerer) discardOperand(op lir.Operand, typ types.Type, pos reader.Position) {
	if typ == nil || !f.l.needsDrop(typ) {
		return
	}
	place := f.spillToPlace(op, pos)
	f.emitDropGlueCall(typ, place, pos)
}

// lowerPlace 将 HIR place 表达式降低为 LIR place。
func (f *funcLowerer) lowerPlace(expr hir.Expr) (lir.Place, types.Type, bool) {
	if expr == nil || f.terminated {
		return lir.Place{}, nil, false
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		id, ok := f.locals[e.Local]
		if !ok {
			f.fail("unknown local %s", e.Local.Name)
		}
		return lir.LocalPlace(id), e.Local.Type, true
	case *hir.GlobalRef:
		return lir.GlobalPlace(e.Target), e.Type, true
	case *hir.CaptureRef:
		place, typ := f.capturePlace(e.Capture)
		return place, typ, true
	case *hir.FieldExpr:
		var base lir.Place
		if e.AutoDeref {
			refOp, has := f.lowerExpr(e.Base)
			if f.terminated {
				return lir.Place{}, nil, false
			}
			if !has {
				f.fail("auto-deref field base has no value")
			}
			ptrType := refOp.Type
			ptrLocal := f.newTemp(ptrType, "field.ref")
			ptrPlace := lir.LocalPlace(ptrLocal)
			f.assign(ptrPlace, &lir.Use{Pos: e.Pos, Value: refOp}, e.Pos)
			base = ptrPlace.With(lir.Projection{Kind: lir.ProjDeref})
		} else {
			var ok bool
			base, _, ok = f.lowerPlaceOrTemp(e.Base)
			if !ok {
				return lir.Place{}, nil, false
			}
		}
		place := base.With(lir.Projection{Kind: lir.ProjField, Index: uint64(e.FieldIndex)})
		return place, e.Type, true
	case *hir.IndexExpr:
		base, _, ok := f.lowerPlaceOrTemp(e.Base)
		if !ok {
			return lir.Place{}, nil, false
		}
		if e.IsTuple {
			place := base.With(lir.Projection{Kind: lir.ProjTuple, Index: uint64(e.TupleIndex)})
			return place, e.Type, true
		}
		indexOp, hasIndex := f.lowerExpr(e.Index)
		if f.terminated {
			return lir.Place{}, nil, false
		}
		if !hasIndex {
			f.fail("array index has no value")
		}
		indexLocal := f.newTemp(types.Usize, "index")
		f.assign(lir.LocalPlace(indexLocal), &lir.Use{Pos: e.Pos, Value: indexOp}, e.Pos)
		place := base.With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: indexLocal})
		return place, e.Type, true
	case *hir.DerefExpr:
		ptrOp, has := f.lowerExpr(e.Value)
		if f.terminated {
			return lir.Place{}, nil, false
		}
		if !has {
			f.fail("dereference operand has no value")
		}
		ptrLocal := f.newTemp(ptrOp.Type, "deref.ptr")
		ptrPlace := lir.LocalPlace(ptrLocal)
		f.assign(ptrPlace, &lir.Use{Pos: e.Pos, Value: ptrOp}, e.Pos)
		place := ptrPlace.With(lir.Projection{Kind: lir.ProjDeref})
		return place, e.Type, true
	default:
		return lir.Place{}, nil, false
	}
}

func (f *funcLowerer) lowerPlaceOrTemp(expr hir.Expr) (lir.Place, types.Type, bool) {
	if expr == nil {
		return lir.Place{}, nil, false
	}
	if place, typ, ok := f.lowerPlace(expr); ok {
		return place, typ, true
	}
	op, has := f.lowerExpr(expr)
	if f.terminated || !has {
		return lir.Place{}, nil, false
	}
	if op.Kind == lir.OperandPlace {
		f.trackTempOperandOwnerForExpr(op, expr, expr.Position())
		return op.Place, op.Type, true
	}
	local := f.newTemp(op.Type, "base")
	place := lir.LocalPlace(local)
	f.assign(place, &lir.Use{Pos: expr.Position(), Value: op}, expr.Position())
	if f.l.needsDrop(op.Type) {
		f.ensureTempOwner(local, op.Type, expr.Position(), f.partialPathsForExpr(expr))
	}
	return place, op.Type, true
}

func exprMovesOut(expr hir.Expr) bool {
	switch e := expr.(type) {
	case *hir.LocalRef:
		return e.Move
	case *hir.CaptureRef:
		return e.Move && e.Capture != nil && e.Capture.Mode == hir.CaptureMove
	case *hir.FieldExpr:
		return e.Move
	case *hir.IndexExpr:
		return e.Move
	default:
		return false
	}
}

func (f *funcLowerer) tempProjectionMovesValue(expr hir.Expr, place lir.Place, typ types.Type) bool {
	if typ == nil || place.IsGlobal || len(place.Projs) == 0 {
		return false
	}
	if f.l.tctx.IsCopy(typ) || f.tempOwners[place.Local] == nil {
		return false
	}
	switch expr.(type) {
	case *hir.FieldExpr, *hir.IndexExpr:
		return true
	default:
		return false
	}
}

func (f *funcLowerer) clearMovedExpr(expr hir.Expr, place lir.Place, moved bool) {
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Move {
			f.clearLocalDrop(e.Local)
		}
	case *hir.CaptureRef:
		if e.Move && e.Capture != nil && e.Capture.Mode == hir.CaptureMove {
			f.clearCaptureMoveFlag(e.Capture)
		}
	case *hir.FieldExpr:
		if e.Move || moved {
			f.clearPlaceDrop(place)
		}
	case *hir.IndexExpr:
		if e.Move || moved {
			f.clearPlaceDrop(place)
		}
	}
}
