package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) evalOperand(op lir.Operand) (value, error) {
	switch op.Kind {
	case lir.OperandConst:
		return g.constOperandValue(op)
	case lir.OperandPlace:
		addr, err := g.placeAddress(op.Place)
		if err != nil {
			return value{}, err
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, op.Type)
		if err != nil {
			return value{}, err
		}
		if t.Equal(g.ctx.Void()) {
			return value{}, fmt.Errorf("load from void place")
		}
		loaded := g.builder.Load[llvm.DynT](addr, t.DynType(), "")
		return loaded.Value, nil
	case lir.OperandFunction:
		return g.functionOperandValue(op)
	default:
		return value{}, fmt.Errorf("unsupported LIR operand kind %d", op.Kind)
	}
}

func (g *functionGenerator) constOperandValue(op lir.Operand) (value, error) {
	switch op.Const.Kind {
	case lir.ConstInt:
		t, ok := types.Underlying(op.Type).(types.Int)
		if !ok {
			return value{}, fmt.Errorf("integer constant has non-integer type %s", op.Type)
		}
		return g.ctx.ConstInt(g.ctx.Int(t.Bits), op.Const.Int).Dyn(), nil
	case lir.ConstBool:
		var n uint64
		if op.Const.Bool {
			n = 1
		}
		return g.ctx.ConstInt(g.ctx.Int(1), n).Dyn(), nil
	case lir.ConstFloat:
		t, ok := types.Underlying(op.Type).(types.Float)
		if !ok {
			return value{}, fmt.Errorf("float constant has non-float type %s", op.Type)
		}
		return g.ctx.ConstFloat(floatLLVMType(g.ctx, t), op.Const.Float).Dyn(), nil
	case lir.ConstStr:
		v, _, err := g.strLiteral(op.Const.Str)
		return v, err
	case lir.ConstNull:
		return g.ctx.ConstNull(g.ctx.Ptr(0)).Dyn(), nil
	default:
		return value{}, fmt.Errorf("unsupported constant kind %d", op.Const.Kind)
	}
}

func (g *functionGenerator) evalRvalue(rv lir.Rvalue) (value, error) {
	switch r := rv.(type) {
	case *lir.Use:
		return g.evalOperand(r.Value)
	case *lir.Binary:
		left, err := g.evalOperand(r.Left)
		if err != nil {
			return value{}, err
		}
		right, err := g.evalOperand(r.Right)
		if err != nil {
			return value{}, err
		}
		return g.binaryOp(r.Op, r.OperandType, r.Type, left, right)
	case *lir.Unary:
		operand, err := g.evalOperand(r.Operand)
		if err != nil {
			return value{}, err
		}
		return g.unaryOp(r.Op, r.Type, operand)
	case *lir.Cast:
		operand, err := g.evalOperand(r.Value)
		if err != nil {
			return value{}, err
		}
		return g.castValue(r.SourceType, r.Type, operand)
	case *lir.Aggregate:
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, r.Type)
		if err != nil {
			return value{}, err
		}
		if len(r.Elems) == 0 {
			return g.ctx.ConstZero(t.DynType()).Dyn(), nil
		}
		agg := g.ctx.ConstZero(t.DynType()).Dyn()
		for i, elem := range r.Elems {
			v, err := g.evalOperand(elem)
			if err != nil {
				return value{}, err
			}
			agg = g.builder.InsertValue[llvm.DynT](agg, v, []uint32{uint32(i)}, "")
		}
		return agg, nil
	case *lir.EnumConstruct:
		return g.enumConstruct(r)
	case *lir.Borrow:
		ptr, err := g.placeAddress(r.Place)
		if err != nil {
			return value{}, err
		}
		return ptr.Dyn(), nil
	case *lir.AddrOf:
		ptr, err := g.placeAddress(r.Place)
		if err != nil {
			return value{}, err
		}
		return ptr.Dyn(), nil
	case *lir.FnAddr:
		target, _, err := g.shared.functionLLVM(r.Target)
		if err != nil {
			return value{}, err
		}
		ptr, err := functionPointer(target)
		if err != nil {
			return value{}, err
		}
		return ptr.Dyn(), nil
	case *lir.ClosureValue:
		target, _, err := g.shared.functionLLVM(r.Target)
		if err != nil {
			return value{}, err
		}
		codePtr, err := functionPointer(target)
		if err != nil {
			return value{}, err
		}
		envVal, err := g.evalOperand(r.Env)
		if err != nil {
			return value{}, err
		}
		pairType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, r.Type)
		if err != nil {
			return value{}, err
		}
		agg := g.ctx.ConstZero(pairType.DynType()).Dyn()
		agg = g.builder.InsertValue[llvm.DynT](agg, codePtr.Dyn(), []uint32{0}, "closure.code")
		agg = g.builder.InsertValue[llvm.DynT](agg, envVal, []uint32{1}, "closure.env")
		return agg, nil
	case *lir.HeapAlloc:
		v, err := g.evalOperand(r.Value)
		if err != nil {
			return value{}, err
		}
		elemType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, r.ElemType)
		if err != nil {
			return value{}, err
		}
		size := g.layout.StoreSizeOfType(elemType)
		sizeValue := g.ctx.ConstInt(g.ctx.Int(64), size)
		alloc := g.builder.Call[llvm.PtrT](g.shared.runtime.Alloc(), []llvm.AnyValue{sizeValue.Dyn()}, "heap.alloc")
		g.builder.Store(v, alloc.Value)
		return alloc.Value.Dyn(), nil
	case *lir.StringEqual:
		left, err := g.evalOperand(r.Left)
		if err != nil {
			return value{}, err
		}
		right, err := g.evalOperand(r.Right)
		if err != nil {
			return value{}, err
		}
		return g.stringEqualValue(left, right)
	case *lir.StringLen:
		return g.evalStringLen(r)
	case *lir.StringClone:
		return g.evalStringClone(r)
	case *lir.StringConcat:
		return g.evalStringConcat(r)
	case *lir.StringCompare:
		return g.evalStringCompare(r)
	case *lir.StringByte:
		return g.evalStringByte(r)
	case *lir.StringFromByte:
		return g.evalStringFromByte(r)
	case *lir.IntToStr:
		return g.evalIntToStr(r)
	case *lir.FloatToStr:
		return g.evalFloatToStr(r)
	case *lir.OptionTake:
		addr, err := g.placeAddress(r.Place)
		if err != nil {
			return value{}, err
		}
		optType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, r.Type)
		if err != nil {
			return value{}, err
		}
		loaded := g.builder.Load[llvm.DynT](addr, optType.DynType(), "opt.old")
		none, err := g.enumConstruct(&lir.EnumConstruct{Pos: r.Pos, Type: r.Type, VariantIndex: 0})
		if err != nil {
			return value{}, err
		}
		g.builder.Store(none, addr)
		return loaded.Value, nil
	case *lir.ArrayWrapOptions:
		return value{}, fmt.Errorf("ArrayWrapOptions should be lowered in intrinsic body")
	default:
		return value{}, fmt.Errorf("unsupported LIR rvalue %T", rv)
	}
}

func (g *functionGenerator) enumConstruct(r *lir.EnumConstruct) (value, error) {
	_, en, ok := types.AsEnum(r.Type)
	if !ok {
		return value{}, fmt.Errorf("enum literal has non-enum type %s", r.Type)
	}
	if r.VariantIndex < 0 || r.VariantIndex >= len(en.Variants) {
		return value{}, fmt.Errorf("enum literal %s has invalid variant index %d", r.Type, r.VariantIndex)
	}
	variant := en.Variants[r.VariantIndex]
	info, err := enumLLVMInfoOf(g.ctx, g.layout, g.shared.tctx, en)
	if err != nil {
		return value{}, err
	}
	var payload value
	hasPayload := false
	if r.Payload != nil {
		v, err := g.evalOperand(*r.Payload)
		if err != nil {
			return value{}, err
		}
		payload = v
		hasPayload = true
	}
	switch len(en.Variants) {
	case 0:
		return value{}, fmt.Errorf("empty enum %s cannot be constructed", r.Type)
	case 1:
		if variant.Type == nil {
			return g.ctx.ConstZero(info.llvmType.DynType()).Dyn(), nil
		}
		if !hasPayload {
			return value{}, fmt.Errorf("enum variant %s requires a payload", variant.Name)
		}
		return payload, nil
	}
	if variant.Type != nil && !hasPayload {
		return value{}, fmt.Errorf("enum variant %s requires a payload", variant.Name)
	}
	slot := g.builder.Alloca(info.llvmType, "enum.tmp")
	g.builder.Store(g.ctx.ConstZero(info.llvmType.DynType()).Dyn(), slot)
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	tag := g.ctx.ConstInt(g.ctx.Int(en.TagBits), variant.Discriminant)
	tagPtr := g.builder.GEP(info.llvmType, slot.Value, []llvm.ValueRef[llvm.IntT]{zero, zero}, "")
	g.builder.Store(tag, tagPtr)
	if variant.Type != nil && info.hasUnion {
		payloadPtr := g.builder.GEP(info.llvmType, slot.Value, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
		g.builder.Store(payload, payloadPtr)
	}
	loaded := g.builder.Load[llvm.DynT](slot.Value, info.llvmType.DynType(), "")
	return loaded.Value, nil
}

func (g *functionGenerator) functionOperandValue(op lir.Operand) (value, error) {
	ft, ok := op.Type.(*types.Function)
	if !ok {
		return value{}, fmt.Errorf("function operand has non-function type %s", op.Type)
	}
	targetLLVM, target, err := g.shared.functionLLVM(op.Function)
	if err != nil {
		return value{}, err
	}
	if target == nil {
		return value{}, fmt.Errorf("function %s has no LIR declaration", op.Function)
	}
	if !target.HasEnv {
		adapter, err := g.shared.ensureAdapter(target)
		if err != nil {
			return value{}, err
		}
		targetLLVM = adapter
	}
	codePtr, err := functionPointer(targetLLVM)
	if err != nil {
		return value{}, err
	}
	pairType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, ft)
	if err != nil {
		return value{}, err
	}
	agg := g.ctx.ConstZero(pairType.DynType()).Dyn()
	agg = g.builder.InsertValue[llvm.DynT](agg, codePtr.Dyn(), []uint32{0}, "fn.code")
	env := g.ctx.ConstNull(g.ctx.Ptr(0))
	agg = g.builder.InsertValue[llvm.DynT](agg, env.Dyn(), []uint32{1}, "fn.env")
	return agg, nil
}

func (g *functionGenerator) placeAddress(place lir.Place) (llvm.Value[llvm.PtrT], error) {
	var curPtr llvm.Value[llvm.PtrT]
	var curType types.Type
	if place.IsGlobal {
		ptr, gobj, err := g.shared.globalPtr(place.Global)
		if err != nil {
			return llvm.Value[llvm.PtrT]{}, err
		}
		curPtr = ptr
		curType = gobj.Type
	} else {
		slot, ok := g.slots[place.Local]
		if !ok {
			return llvm.Value[llvm.PtrT]{}, fmt.Errorf("local %d has no stack slot", place.Local)
		}
		curPtr = slot.Value
		curType = g.fnLIR.LocalType(place.Local)
		if curType == nil {
			return llvm.Value[llvm.PtrT]{}, fmt.Errorf("local %d has no type", place.Local)
		}
	}
	zero32 := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one32 := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	for _, proj := range place.Projs {
		switch proj.Kind {
		case lir.ProjDeref:
			loaded := g.builder.Load[llvm.DynT](curPtr, g.ctx.Ptr(0).DynType(), "deref")
			ptr, err := loaded.Value.As[llvm.PtrT]()
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			curPtr = ptr
			switch t := curType.(type) {
			case *types.Ref:
				if t.Elem == nil {
					return llvm.Value[llvm.PtrT]{}, fmt.Errorf("deref reference without element type")
				}
				curType = t.Elem
			case *types.Ptr:
				if t.Elem == nil {
					return llvm.Value[llvm.PtrT]{}, fmt.Errorf("deref untyped pointer")
				}
				curType = t.Elem
			default:
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("deref non-pointer type %s", curType)
			}
		case lir.ProjField:
			_, st, ok := types.AsStruct(curType)
			if !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("field projection on non-struct %s", curType)
			}
			if proj.Index >= uint64(len(st.Fields)) {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("field index %d out of range for %s", proj.Index, curType)
			}
			container, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, curType)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			idx := g.ctx.ConstInt(g.ctx.Int(32), proj.Index).Value
			curPtr = g.builder.GEP(container, curPtr, []llvm.ValueRef[llvm.IntT]{zero32, idx}, "")
			curType = st.Fields[proj.Index].Type
		case lir.ProjTuple:
			tuple, ok := curType.(*types.Tuple)
			if !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("tuple projection on non-tuple %s", curType)
			}
			if proj.Index >= uint64(len(tuple.Elems)) {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("tuple index %d out of range for %s", proj.Index, curType)
			}
			container, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, curType)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			idx := g.ctx.ConstInt(g.ctx.Int(32), proj.Index).Value
			curPtr = g.builder.GEP(container, curPtr, []llvm.ValueRef[llvm.IntT]{zero32, idx}, "")
			curType = tuple.Elems[proj.Index]
		case lir.ProjArrayConst:
			arr, ok := types.Underlying(curType).(*types.Array)
			if !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("array projection on non-array %s", curType)
			}
			if proj.Index >= arr.Length {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("array index %d out of range for %s", proj.Index, curType)
			}
			container, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, curType)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			zero64 := g.ctx.ConstInt(g.ctx.Int(64), 0).Value
			idx := g.ctx.ConstInt(g.ctx.Int(64), proj.Index).Value
			curPtr = g.builder.GEP(container, curPtr, []llvm.ValueRef[llvm.IntT]{zero64, idx}, "")
			curType = arr.Elem
		case lir.ProjArrayDynamic:
			arr, ok := types.Underlying(curType).(*types.Array)
			if !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("array projection on non-array %s", curType)
			}
			indexType := g.ctx.Int(types.Usize.Bits)
			indexVal, err := g.evalOperand(lir.PlaceOperand(lir.LocalPlace(proj.IndexLocal), types.Usize))
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			index, err := g.asInt(indexVal)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			lengthConst := g.ctx.ConstInt(indexType, arr.Length).Value
			outOfBounds := g.builder.ICmp(llvm.IntUGE, index, lengthConst, "")
			if err := g.branchOnTrap(outOfBounds); err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			container, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, curType)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			zero := g.ctx.ConstInt(indexType, 0).Value
			curPtr = g.builder.GEP(container, curPtr, []llvm.ValueRef[llvm.IntT]{zero, index}, "")
			curType = arr.Elem
		case lir.ProjVariantPayload:
			_, en, ok := types.AsEnum(curType)
			if !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("variant payload projection on non-enum %s", curType)
			}
			if proj.Index >= uint64(len(en.Variants)) {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("variant index %d out of range for %s", proj.Index, curType)
			}
			variant := en.Variants[proj.Index]
			if variant.Type == nil {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("variant %d of %s has no payload", proj.Index, curType)
			}
			if len(en.Variants) > 1 {
				info, err := enumLLVMInfoOf(g.ctx, g.layout, g.shared.tctx, en)
				if err != nil {
					return llvm.Value[llvm.PtrT]{}, err
				}
				if info.hasUnion {
					curPtr = g.builder.GEP(info.llvmType, curPtr, []llvm.ValueRef[llvm.IntT]{zero32, one32}, "")
				}
			}
			curType = variant.Type
		case lir.ProjEnumTag:
			_, en, ok := types.AsEnum(curType)
			if !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("enum tag projection on non-enum %s", curType)
			}
			if len(en.Variants) <= 1 {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("enum %s has no tag", curType)
			}
			info, err := enumLLVMInfoOf(g.ctx, g.layout, g.shared.tctx, en)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			curPtr = g.builder.GEP(info.llvmType, curPtr, []llvm.ValueRef[llvm.IntT]{zero32, zero32}, "")
			curType = types.Int{Bits: en.TagBits, Signed: false}
		case lir.ProjFnCode, lir.ProjFnEnv:
			if _, ok := types.Underlying(curType).(*types.Function); !ok {
				return llvm.Value[llvm.PtrT]{}, fmt.Errorf("function projection on non-function %s", curType)
			}
			pairType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, curType)
			if err != nil {
				return llvm.Value[llvm.PtrT]{}, err
			}
			field := zero32
			if proj.Kind == lir.ProjFnEnv {
				field = one32
			}
			curPtr = g.builder.GEP(pairType, curPtr, []llvm.ValueRef[llvm.IntT]{zero32, field}, "")
			curType = &types.Ptr{}
		default:
			return llvm.Value[llvm.PtrT]{}, fmt.Errorf("unknown projection kind %d", proj.Kind)
		}
	}
	return curPtr, nil
}

func (g *functionGenerator) stringParts(v value) (llvm.Value[llvm.PtrT], llvm.Value[llvm.IntT], error) {
	ptrDyn := g.builder.ExtractValue[llvm.DynT](v, []uint32{0}, "")
	ptr, err := ptrDyn.As[llvm.PtrT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, llvm.Value[llvm.IntT]{}, err
	}
	lenDyn := g.builder.ExtractValue[llvm.DynT](v, []uint32{1}, "")
	length, err := lenDyn.As[llvm.IntT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, llvm.Value[llvm.IntT]{}, err
	}
	return ptr, length, nil
}

func (g *functionGenerator) stringEqualValue(left, right value) (value, error) {
	leftPtr, leftLen, err := g.stringParts(left)
	if err != nil {
		return value{}, err
	}
	rightPtr, rightLen, err := g.stringParts(right)
	if err != nil {
		return value{}, err
	}
	i64 := g.ctx.Int(64)
	i8 := g.ctx.Int(8)
	resultSlot := g.builder.Alloca(g.ctx.Int(1), "str.eq.result")
	g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 0), resultSlot)
	idxSlot := g.builder.Alloca(i64, "str.eq.idx")
	g.builder.Store(g.ctx.ConstInt(i64, 0), idxSlot)

	lenEqual := g.builder.ICmp(llvm.IntEQ, leftLen, rightLen, "")
	loopBlock := g.fn.NewBlock("str.eq.loop")
	bodyBlock := g.fn.NewBlock("str.eq.body")
	successBlock := g.fn.NewBlock("str.eq.ok")
	endBlock := g.fn.NewBlock("str.eq.end")
	g.builder.CondBr(lenEqual, loopBlock, endBlock)

	g.builder.MoveToEnd(loopBlock)
	loadedIdx := g.builder.Load[llvm.DynT](idxSlot.Value, i64.DynType(), "")
	idx, err := loadedIdx.Value.As[llvm.IntT]()
	if err != nil {
		return value{}, err
	}
	inRange := g.builder.ICmp(llvm.IntULT, idx, rightLen, "")
	g.builder.CondBr(inRange, bodyBlock, successBlock)

	g.builder.MoveToEnd(bodyBlock)
	leftBytePtr := g.builder.GEP(i8, leftPtr, []llvm.ValueRef[llvm.IntT]{idx}, "")
	rightBytePtr := g.builder.GEP(i8, rightPtr, []llvm.ValueRef[llvm.IntT]{idx}, "")
	leftByteDyn := g.builder.Load[llvm.DynT](leftBytePtr, i8.DynType(), "").Value
	leftByte, err := leftByteDyn.As[llvm.IntT]()
	if err != nil {
		return value{}, err
	}
	rightByteDyn := g.builder.Load[llvm.DynT](rightBytePtr, i8.DynType(), "").Value
	rightByte, err := rightByteDyn.As[llvm.IntT]()
	if err != nil {
		return value{}, err
	}
	byteEqual := g.builder.ICmp(llvm.IntEQ, leftByte, rightByte, "")
	matchBlock := g.fn.NewBlock("str.eq.match")
	g.builder.CondBr(byteEqual, matchBlock, endBlock)

	g.builder.MoveToEnd(matchBlock)
	next := g.builder.Add(idx, g.ctx.ConstInt(i64, 1), "")
	g.builder.Store(next, idxSlot.Value)
	g.builder.Br(loopBlock)

	g.builder.MoveToEnd(successBlock)
	g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 1), resultSlot.Value)
	g.builder.Br(endBlock)

	g.builder.MoveToEnd(endBlock)
	loaded := g.builder.Load[llvm.DynT](resultSlot.Value, g.ctx.Int(1).DynType(), "")
	return loaded.Value, nil
}
