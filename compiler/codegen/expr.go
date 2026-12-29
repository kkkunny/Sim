package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) expr(expr hir.Expr) (value, bool, error) {
	switch e := expr.(type) {
	case *hir.IntLit:
		i := g.ctx.Int(e.Type.Bits)
		return g.ctx.ConstInt(i, e.Value).Dyn(), true, nil
	case *hir.BoolLit:
		var v uint64
		if e.Value {
			v = 1
		}
		return g.ctx.ConstInt(g.ctx.Int(1), v).Dyn(), true, nil
	case *hir.FloatLit:
		ft := floatLLVMType(g.ctx, e.Type)
		return g.ctx.ConstFloat(ft, e.Value).Dyn(), true, nil
	case *hir.StrLit:
		return g.strLiteral(e.Value)
	case *hir.ConstRef:
		return g.constValue(e)
	case *hir.GlobalRef:
		ptr, ok := g.shared.globals[e.Target]
		if !ok {
			return value{}, false, fmt.Errorf("global %s has no declaration", e.Target)
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.Type)
		if err != nil {
			return value{}, false, err
		}
		loaded := g.builder.Load[llvm.DynT](ptr, t.DynType(), e.Target.Name)
		return loaded.Value, true, nil
	case *hir.LocalRef:
		slot, ok := g.slots[e.Local]
		if !ok {
			return value{}, false, fmt.Errorf("local %s has no stack slot", e.Local.Name)
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.Local.Type)
		if err != nil {
			return value{}, false, err
		}
		// Copy 类型读取栈槽得到独立的 LLVM 值（聚合类型按位 load），源槽保持可用；
		// 非 Copy 类型的移动由前端所有权分析标记（LocalRef.Move）并静态作废源位置，
		// 这里只需生成一次值读取，不需要运行期所有权标记。
		loaded := g.builder.Load[llvm.DynT](slot, t.DynType(), e.Local.Name)
		if e.Move {
			g.clearLocalDrop(e.Local)
		}
		return loaded.Value, true, nil
	case *hir.FunctionValueExpr:
		return g.functionValueExpr(e)
	case *hir.FnExpr:
		return g.fnExpr(e)
	case *hir.CaptureRef:
		return g.captureRef(e)
	case *hir.CallExpr:
		if e.CalleeValue != nil {
			return g.callValue(e)
		}
		if e.Callee.IsZero() {
			return value{}, false, fmt.Errorf("call has no callee")
		}
		if e.Type == nil {
			return value{}, false, fmt.Errorf("call to %s has no result type", e.Callee)
		}
		target, ok := g.shared.symbols.Function(e.Callee)
		if !ok || target == nil {
			return value{}, false, fmt.Errorf("function %s has no declaration", e.Callee)
		}
		callee, ok := g.functions[e.Callee]
		if !ok {
			return value{}, false, fmt.Errorf("function %s has no declaration", e.Callee)
		}
		if isABIFunction(target) {
			plan, ok := g.shared.abiPlans[target]
			if !ok || plan == nil {
				var err error
				plan, err = g.shared.planABIForFunction(target)
				if err != nil {
					return value{}, false, err
				}
			}
			argVals := make([]value, len(e.Args))
			rawFnArgs := make(map[int]llvm.AnyValue)
			for i, arg := range e.Args {
				if i < len(plan.params) && plan.params[i].kind == abiValueFunctionPtr {
					raw, err := g.abiFunctionPointerArgument(arg)
					if err != nil {
						return value{}, false, err
					}
					rawFnArgs[i] = raw
					continue
				}
				v, hasValue, err := g.expr(arg)
				if err != nil {
					return value{}, false, err
				}
				if g.term {
					return value{}, false, nil
				}
				if !hasValue {
					return value{}, false, fmt.Errorf("call argument %d has no value", i)
				}
				argVals[i] = v
			}
			return g.callABIFunction(callee, plan, argVals, rawFnArgs)
		}
		args := make([]llvm.AnyValue, len(e.Args))
		for i, arg := range e.Args {
			v, hasValue, err := g.expr(arg)
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			if !hasValue {
				return value{}, false, fmt.Errorf("call argument %d has no value", i)
			}
			args[i] = v
		}
		if types.Equal(e.Type, types.UnitType) {
			g.builder.Call[llvm.VoidT](callee, args, "")
			return value{}, false, nil
		}
		call := g.builder.Call[llvm.DynT](callee, args, "")
		return call.Value, true, nil
	case *hir.AssignExpr:
		v, hasValue, err := g.expr(e.Value)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasValue {
			return value{}, false, fmt.Errorf("assignment value has no value")
		}
		if e.Target == nil {
			return value{}, false, fmt.Errorf("assignment has no target")
		}
		ptr, err := g.addressOf(e.Target)
		if err != nil {
			return value{}, false, err
		}
		ptrVal, err := ptr.As[llvm.PtrT]()
		if err != nil {
			return value{}, false, err
		}
		if err := g.dropPlaceOld(ptrVal, e.Target, e.TargetType); err != nil {
			return value{}, false, err
		}
		g.builder.Store(v, ptrVal)
		g.initPlaceDrop(e.Target)
		if e.Restored != nil {
			g.initLocalDrop(e.Restored)
		}
		return value{}, false, nil
	case *hir.LogicalExpr:
		return g.logical(e)
	case *hir.BlockExpr:
		return g.blockValue(e.Block)
	case *hir.IfExpr:
		return g.ifExpr(e)
	case *hir.ForExpr:
		return g.forExpr(e)
	case *hir.MatchExpr:
		return g.matchExpr(e)
	case *hir.ArrayLit:
		arrType, ok := e.Type.(*types.Array)
		if !ok {
			return value{}, false, fmt.Errorf("array literal has non-array type %s", e.Type)
		}
		elemLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, arrType.Elem)
		if err != nil {
			return value{}, false, err
		}
		llvmArr := g.ctx.Array(elemLLVM, arrType.Length)
		if len(e.Elems) == 0 {
			return g.ctx.ConstZero(llvmArr).Dyn(), true, nil
		}
		agg := g.ctx.ConstZero(llvmArr).Dyn()
		for i, elemExpr := range e.Elems {
			v, hasValue, err := g.expr(elemExpr)
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			if !hasValue {
				return value{}, false, fmt.Errorf("array element %d has no value", i)
			}
			agg = g.builder.InsertValue[llvm.DynT](agg, v, []uint32{uint32(i)}, "")
		}
		return agg, true, nil
	case *hir.IndexExpr:
		base, hasBase, err := g.expr(e.Base)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasBase {
			return value{}, false, fmt.Errorf("index base has no value")
		}
		if e.IsTuple {
			result := g.builder.ExtractValue[llvm.DynT](base, []uint32{uint32(e.TupleIndex)}, "")
			if e.Move {
				g.clearPlaceDrop(e)
			}
			return result, true, nil
		}
		arrayType, ok := e.BaseType.(*types.Array)
		if !ok {
			return value{}, false, fmt.Errorf("unsupported index base type %s", e.BaseType)
		}
		indexDyn, hasIndex, err := g.expr(e.Index)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasIndex {
			return value{}, false, fmt.Errorf("index expression has no value")
		}
		index, err := g.asInt(indexDyn)
		if err != nil {
			return value{}, false, err
		}
		indexType := g.ctx.Int(types.Usize.Bits)
		lengthConst := g.ctx.ConstInt(indexType, arrayType.Length).Value
		outOfBounds := g.builder.ICmp(llvm.IntUGE, index, lengthConst, "")
		if err := g.branchOnTrap(outOfBounds); err != nil {
			return value{}, false, err
		}
		elemLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, arrayType.Elem)
		if err != nil {
			return value{}, false, err
		}
		llvmArr := g.ctx.Array(elemLLVM, arrayType.Length)
		slot := g.builder.Alloca(llvmArr, "index.base")
		g.builder.Store(base, slot)
		zero := g.ctx.ConstInt(g.ctx.Int(64), 0).Value
		ptr := g.builder.GEP(llvmArr, slot, []llvm.ValueRef[llvm.IntT]{zero, index}, "")
		loaded := g.builder.Load[llvm.DynT](ptr, elemLLVM.DynType(), "")
		if e.Move {
			g.clearPlaceDrop(e)
		}
		return loaded.Value, true, nil
	case *hir.TupleLit:
		tt, ok := e.Type.(*types.Tuple)
		if !ok {
			return value{}, false, fmt.Errorf("tuple literal has non-tuple type %s", e.Type)
		}
		elemTypes, err := llvmTypes(g.ctx, g.layout, g.shared.typeCtx, tt.Elems)
		if err != nil {
			return value{}, false, err
		}
		structType := g.ctx.Struct(elemTypes, false)
		if len(e.Elems) == 0 {
			return g.ctx.ConstStruct(false).Dyn(), true, nil
		}
		agg := g.ctx.ConstZero(structType).Dyn()
		for i, elem := range e.Elems {
			v, hasValue, err := g.expr(elem)
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			if !hasValue {
				return value{}, false, fmt.Errorf("tuple element %d has no value", i)
			}
			agg = g.builder.InsertValue[llvm.DynT](agg, v, []uint32{uint32(i)}, "")
		}
		return agg, true, nil
	case *hir.StructLit:
		_, st, ok := types.AsStruct(e.Type)
		if !ok {
			return value{}, false, fmt.Errorf("struct literal has non-struct type %s", e.Type)
		}
		if len(e.Fields) != len(st.Fields) {
			return value{}, false, fmt.Errorf("struct literal %s has %d field value(s), want %d",
				e.Type, len(e.Fields), len(st.Fields))
		}
		fieldTypes, err := llvmTypes(g.ctx, g.layout, g.shared.typeCtx, structFieldTypes(st))
		if err != nil {
			return value{}, false, err
		}
		structType := g.ctx.Struct(fieldTypes, false)
		if len(e.Fields) == 0 {
			return g.ctx.ConstZero(structType).Dyn(), true, nil
		}
		agg := g.ctx.ConstZero(structType).Dyn()
		for i, field := range e.Fields {
			v, hasValue, err := g.expr(field)
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			if !hasValue {
				return value{}, false, fmt.Errorf("struct field %s has no value", st.Fields[i].Name)
			}
			agg = g.builder.InsertValue[llvm.DynT](agg, v, []uint32{uint32(i)}, "")
		}
		return agg, true, nil
	case *hir.EnumLit:
		return g.enumLit(e)
	case *hir.FieldExpr:
		base, hasBase, err := g.expr(e.Base)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasBase {
			return value{}, false, fmt.Errorf("field access base has no value")
		}
		if e.AutoDeref {
			ref, ok := e.BaseType.(*types.Ref)
			if !ok {
				return value{}, false, fmt.Errorf("auto-deref field base is not a reference")
			}
			structLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, ref.Elem)
			if err != nil {
				return value{}, false, err
			}
			zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
			idx := g.ctx.ConstInt(g.ctx.Int(32), uint64(e.FieldIndex)).Value
			basePtr, err := base.As[llvm.PtrT]()
			if err != nil {
				return value{}, false, err
			}
			fieldPtr := g.builder.GEP(structLLVM, basePtr, []llvm.ValueRef[llvm.IntT]{zero, idx}, "")
			fieldLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.Type)
			if err != nil {
				return value{}, false, err
			}
			loaded := g.builder.Load[llvm.DynT](fieldPtr, fieldLLVM.DynType(), "")
			return loaded.Value, true, nil
		}
		result := g.builder.ExtractValue[llvm.DynT](base, []uint32{uint32(e.FieldIndex)}, "")
		if e.Move {
			g.clearPlaceDrop(e)
			g.clearCaptureMoveIfRoot(e)
		}
		return result, true, nil
	case *hir.BorrowExpr:
		ptr, err := g.addressOf(e.Value)
		if err != nil {
			return value{}, false, err
		}
		return ptr, true, nil
	case *hir.DerefExpr:
		addr, err := g.addressOf(e)
		if err != nil {
			return value{}, false, err
		}
		ptr, err := addr.As[llvm.PtrT]()
		if err != nil {
			return value{}, false, err
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.Type)
		if err != nil {
			return value{}, false, err
		}
		loaded := g.builder.Load[llvm.DynT](ptr, t.DynType(), "")
		return loaded.Value, true, nil
	case *hir.CastExpr:
		operand, hasOperand, err := g.expr(e.Value)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasOperand {
			return value{}, false, fmt.Errorf("cast operand has no value")
		}
		result, err := g.cast(e, operand)
		if err != nil {
			return value{}, false, err
		}
		return result, true, nil
	case *hir.BinaryExpr:
		left, hasLeft, err := g.expr(e.Left)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasLeft {
			return value{}, false, fmt.Errorf("binary expression left operand has no value")
		}
		right, hasRight, err := g.expr(e.Right)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasRight {
			return value{}, false, fmt.Errorf("binary expression right operand has no value")
		}
		result, err := g.binary(e, left, right)
		if err != nil {
			return value{}, false, err
		}
		return result, true, nil
	case *hir.UnaryExpr:
		operand, hasOperand, err := g.expr(e.Operand)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasOperand {
			return value{}, false, fmt.Errorf("unary expression operand has no value")
		}
		result, err := g.unary(e, operand)
		if err != nil {
			return value{}, false, err
		}
		return result, true, nil
	default:
		return value{}, false, fmt.Errorf("unsupported expression %T", expr)
	}
}

func structFieldTypes(st *types.Struct) []types.Type {
	result := make([]types.Type, len(st.Fields))
	for i, field := range st.Fields {
		result[i] = field.Type
	}
	return result
}

func (g *functionGenerator) addressOf(place hir.Expr) (value, error) {
	switch p := place.(type) {
	case *hir.GlobalRef:
		ptr, ok := g.shared.globals[p.Target]
		if !ok {
			return value{}, fmt.Errorf("global %s has no declaration", p.Target)
		}
		return ptr.Dyn(), nil
	case *hir.LocalRef:
		slot, ok := g.slots[p.Local]
		if !ok {
			return value{}, fmt.Errorf("local %s has no stack slot", p.Local.Name)
		}
		return slot.Dyn(), nil
	case *hir.CaptureRef:
		return g.captureAddress(p)
	case *hir.FieldExpr:
		var basePtr value
		if p.AutoDeref {
			ref, ok := p.BaseType.(*types.Ref)
			if !ok {
				return value{}, fmt.Errorf("auto-deref field base is not a reference")
			}
			base, hasBase, err := g.expr(p.Base)
			if err != nil {
				return value{}, err
			}
			if !hasBase {
				return value{}, fmt.Errorf("field access base has no value")
			}
			basePtr = base
			_ = ref
		} else {
			ptr, err := g.addressOf(p.Base)
			if err != nil {
				return value{}, err
			}
			basePtr = ptr
		}
		baseType := p.BaseType
		if ref, ok := baseType.(*types.Ref); ok && p.AutoDeref {
			baseType = ref.Elem
		}
		structLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, baseType)
		if err != nil {
			return value{}, err
		}
		zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
		idx := g.ctx.ConstInt(g.ctx.Int(32), uint64(p.FieldIndex)).Value
		ptrVal, err := basePtr.As[llvm.PtrT]()
		if err != nil {
			return value{}, err
		}
		fieldPtr := g.builder.GEP(structLLVM, ptrVal, []llvm.ValueRef[llvm.IntT]{zero, idx}, "")
		return fieldPtr.Dyn(), nil
	case *hir.IndexExpr:
		base, err := g.addressOf(p.Base)
		if err != nil {
			return value{}, err
		}
		basePtr, err := base.As[llvm.PtrT]()
		if err != nil {
			return value{}, err
		}
		if p.IsTuple {
			tupleLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, p.BaseType)
			if err != nil {
				return value{}, err
			}
			zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
			idx := g.ctx.ConstInt(g.ctx.Int(32), uint64(p.TupleIndex)).Value
			ptr := g.builder.GEP(tupleLLVM, basePtr, []llvm.ValueRef[llvm.IntT]{zero, idx}, "")
			return ptr.Dyn(), nil
		}
		arrayType, ok := p.BaseType.(*types.Array)
		if !ok {
			return value{}, fmt.Errorf("unsupported index place base type %s", p.BaseType)
		}
		indexDyn, hasIndex, err := g.expr(p.Index)
		if err != nil {
			return value{}, err
		}
		if g.term {
			return value{}, nil
		}
		if !hasIndex {
			return value{}, fmt.Errorf("index expression has no value")
		}
		index, err := g.asInt(indexDyn)
		if err != nil {
			return value{}, err
		}
		indexType := g.ctx.Int(types.Usize.Bits)
		lengthConst := g.ctx.ConstInt(indexType, arrayType.Length).Value
		outOfBounds := g.builder.ICmp(llvm.IntUGE, index, lengthConst, "")
		if err := g.branchOnTrap(outOfBounds); err != nil {
			return value{}, err
		}
		elemLLVM, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, arrayType.Elem)
		if err != nil {
			return value{}, err
		}
		llvmArr := g.ctx.Array(elemLLVM, arrayType.Length)
		zero := g.ctx.ConstInt(indexType, 0).Value
		ptr := g.builder.GEP(llvmArr, basePtr, []llvm.ValueRef[llvm.IntT]{zero, index}, "")
		return ptr.Dyn(), nil
	case *hir.DerefExpr:
		ref, hasRef, err := g.expr(p.Value)
		if err != nil {
			return value{}, err
		}
		if g.term {
			return value{}, nil
		}
		if !hasRef {
			return value{}, fmt.Errorf("dereference operand has no value")
		}
		ptr, err := ref.As[llvm.PtrT]()
		if err != nil {
			return value{}, err
		}
		return ptr.Dyn(), nil
	default:
		return value{}, fmt.Errorf("unsupported borrow place %T", place)
	}
}
