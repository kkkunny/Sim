package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func isABIFunction(fn *lir.Function) bool {
	return fn != nil && (fn.External || fn.ExportSymbol != "")
}

// abiLLVMTypeOf 返回非 @repr(c) struct 值在 C ABI 边界上的 LLVM 表示。
func abiLLVMTypeOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type) (llvm.AnyType, error) {
	switch t := t.(type) {
	case *types.Function:
		return ctx.Ptr(0), nil
	default:
		return llvmTypeOf(ctx, layout, tctx, t)
	}
}

type abiValueKind uint8

const (
	abiValueScalar abiValueKind = iota
	abiValueFunctionPtr
	abiValueStructReg
	abiValueStructMem
	abiValueStr
	abiValueVoid
)

type abiStructPiece struct {
	llvmType llvm.AnyType
}

type abiStructInfo struct {
	llvmType llvm.AnyType
	size     uint64
	align    uint32
	memory   bool
	pieces   []abiStructPiece
}

type abiParamPlan struct {
	typ       types.Type
	kind      abiValueKind
	structInf *abiStructInfo
	llvmTypes []llvm.AnyType
	start     int
}

type abiResultPlan struct {
	typ       types.Type
	kind      abiValueKind
	structInf *abiStructInfo
	llvmType  llvm.AnyType
}

type abiCallPlan struct {
	params     []abiParamPlan
	paramTypes []llvm.AnyType
	result     abiResultPlan
	sret       bool
}

func isReprCStructType(tctx *types.Context, t types.Type) bool {
	return tctx.IsReprC(t)
}

type abiPieceState struct {
	class     uint8 // 0 none, 1 SSE, 2 INTEGER
	usedEnd   int
	sseDouble bool
	sseFloats int
}

func (s *abiPieceState) mergeInteger(end int) {
	if s.class < 2 {
		s.class = 2
	}
	if end > s.usedEnd {
		s.usedEnd = end
	}
}

func (s *abiPieceState) mergeSSE(end int, isDouble bool) {
	if s.class == 0 {
		s.class = 1
	}
	if s.class == 1 {
		if isDouble {
			s.sseDouble = true
			s.sseFloats = 1
		} else {
			s.sseFloats++
		}
	}
	if end > s.usedEnd {
		s.usedEnd = end
	}
}

func abiStructInfoOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type) (*abiStructInfo, error) {
	if !isReprCStructType(tctx, t) {
		return nil, nil
	}
	llvmType, err := llvmTypeOf(ctx, layout, tctx, t)
	if err != nil {
		return nil, err
	}
	size := layout.ABISizeOfType(llvmType)
	align := layout.ABIAlignOfType(llvmType)
	if align == 0 {
		align = 1
	}
	info := &abiStructInfo{llvmType: llvmType, size: size, align: align}
	if size == 0 || size > 16 {
		info.memory = true
		return info, nil
	}
	nPieces := int((size + 7) / 8)
	states := make([]abiPieceState, nPieces)
	if err := classifyStruct(ctx, layout, tctx, t, 0, states); err != nil {
		return nil, err
	}
	for _, state := range states {
		var pieceType llvm.AnyType
		switch state.class {
		case 1:
			if state.sseDouble {
				pieceType = ctx.Float(llvm.FloatDouble)
			} else if state.sseFloats >= 2 {
				pieceType = ctx.Vec(ctx.Float(llvm.FloatSingle), 2)
			} else {
				pieceType = ctx.Float(llvm.FloatSingle)
			}
		case 2:
			switch {
			case state.usedEnd <= 1:
				pieceType = ctx.Int(8)
			case state.usedEnd <= 2:
				pieceType = ctx.Int(16)
			case state.usedEnd <= 4:
				pieceType = ctx.Int(32)
			default:
				pieceType = ctx.Int(64)
			}
		default:
			pieceType = ctx.Int(8)
		}
		info.pieces = append(info.pieces, abiStructPiece{llvmType: pieceType})
	}
	return info, nil
}

func classifyStruct(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type, base uint64, states []abiPieceState) error {
	n, ok := t.(*types.Nominal)
	if !ok || !tctx.IsReprC(t) {
		return fmt.Errorf("type %s is not a @repr(c) struct", t)
	}
	st, ok := n.Underlying.(*types.Struct)
	if !ok {
		return fmt.Errorf("type %s is not a struct", t)
	}
	structLLVM, err := llvmTypeOf(ctx, layout, tctx, t)
	if err != nil {
		return err
	}
	for i, field := range st.Fields {
		fieldOff := base + layout.OffsetOfElement(structLLVM, uint32(i))
		if isReprCStructType(tctx, field.Type) {
			if err := classifyStruct(ctx, layout, tctx, field.Type, fieldOff, states); err != nil {
				return err
			}
			continue
		}
		fieldLLVM, err := llvmTypeOf(ctx, layout, tctx, field.Type)
		if err != nil {
			return err
		}
		fieldSize := layout.StoreSizeOfType(fieldLLVM)
		if fieldSize == 0 {
			fieldSize = 1
		}
		switch ft := field.Type.(type) {
		case types.Float:
			classifyFieldRange(fieldOff, fieldSize, states, true, ft.Bits == 64)
		case types.Bool, types.Int:
			classifyFieldRange(fieldOff, fieldSize, states, false, false)
		case *types.Nominal:
			if tctx.IsOpaque(ft) {
				classifyFieldRange(fieldOff, fieldSize, states, false, false)
			} else {
				return fmt.Errorf("@repr(c) field type %s has no x86-64 ABI classification", field.Type)
			}
		default:
			return fmt.Errorf("@repr(c) field type %s has no x86-64 ABI classification", field.Type)
		}
	}
	return nil
}

func classifyFieldRange(off, size uint64, states []abiPieceState, sse, isDouble bool) {
	startPiece := int(off / 8)
	end := off + size
	for piece := startPiece; piece < len(states); piece++ {
		pieceStart := uint64(piece * 8)
		if pieceStart >= end {
			break
		}
		endInPiece := end - pieceStart
		if endInPiece > 8 {
			endInPiece = 8
		}
		if sse {
			states[piece].mergeSSE(int(endInPiece), isDouble)
		} else {
			states[piece].mergeInteger(int(endInPiece))
		}
	}
}

func abiPlanForTypes(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, params []types.Type, result types.Type) (*abiCallPlan, error) {
	plan := &abiCallPlan{}
	for _, param := range params {
		pp := abiParamPlan{typ: param}
		if info, err := abiStructInfoOf(ctx, layout, tctx, param); err != nil {
			return nil, err
		} else if info != nil {
			pp.structInf = info
			if info.memory {
				pp.kind = abiValueStructMem
				pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0)}
			} else {
				pp.kind = abiValueStructReg
				for _, piece := range info.pieces {
					pp.llvmTypes = append(pp.llvmTypes, piece.llvmType)
				}
			}
		} else if _, ok := param.(*types.Function); ok {
			pp.kind = abiValueFunctionPtr
			pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0)}
		} else if _, ok := param.(types.Str); ok {
			pp.kind = abiValueStr
			pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0), ctx.Int(64)}
		} else {
			pp.kind = abiValueScalar
			lt, err := abiLLVMTypeOf(ctx, layout, tctx, param)
			if err != nil {
				return nil, err
			}
			pp.llvmTypes = []llvm.AnyType{lt}
		}
		plan.params = append(plan.params, pp)
	}

	rp := abiResultPlan{typ: result}
	if info, err := abiStructInfoOf(ctx, layout, tctx, result); err != nil {
		return nil, err
	} else if info != nil {
		rp.structInf = info
		if info.memory {
			rp.kind = abiValueStructMem
			rp.llvmType = ctx.Void()
			plan.sret = true
		} else {
			rp.kind = abiValueStructReg
			if len(info.pieces) == 1 {
				rp.llvmType = info.pieces[0].llvmType
			} else {
				pieceTypes := make([]llvm.AnyType, len(info.pieces))
				for i, piece := range info.pieces {
					pieceTypes[i] = piece.llvmType
				}
				rp.llvmType = ctx.Struct(pieceTypes, false)
			}
		}
	} else if types.Equal(result, types.UnitType) {
		rp.kind = abiValueVoid
		rp.llvmType = ctx.Void()
	} else {
		rp.kind = abiValueScalar
		lt, err := abiLLVMTypeOf(ctx, layout, tctx, result)
		if err != nil {
			return nil, err
		}
		rp.llvmType = lt
	}
	plan.result = rp

	idx := 0
	if plan.sret {
		plan.paramTypes = append(plan.paramTypes, ctx.Ptr(0))
		idx++
	}
	for i := range plan.params {
		plan.params[i].start = idx
		plan.paramTypes = append(plan.paramTypes, plan.params[i].llvmTypes...)
		idx += len(plan.params[i].llvmTypes)
	}
	return plan, nil
}

func (s *sharedCodegen) planABI(params []types.Type, result types.Type) (*abiCallPlan, error) {
	return abiPlanForTypes(s.ctx, s.layout, s.tctx, params, result)
}

func (s *sharedCodegen) planABIForFunction(fn *lir.Function) (*abiCallPlan, error) {
	if fn == nil {
		return nil, fmt.Errorf("missing ABI function")
	}
	if plan, ok := s.abiPlans[fn.Symbol]; ok {
		return plan, nil
	}
	params := make([]types.Type, len(fn.Params))
	for i, paramID := range fn.Params {
		params[i] = fn.LocalType(paramID)
	}
	plan, err := s.planABI(params, functionResult(fn))
	if err != nil {
		return nil, err
	}
	s.abiPlans[fn.Symbol] = plan
	return plan, nil
}

func applyABIFunctionAttrs(ctx *llvm.Context, fn ir.Function, plan *abiCallPlan) {
	if plan == nil {
		return
	}
	if plan.sret {
		info := plan.result.structInf
		fn.AddAttr(llvm.AttrParam(0), ctx.SRetAttr(info.llvmType))
		fn.AddAttr(llvm.AttrParam(0), ctx.AlignAttr(info.align))
	}
	for _, param := range plan.params {
		if param.kind != abiValueStructMem {
			continue
		}
		info := param.structInf
		fn.AddAttr(llvm.AttrParam(uint(param.start)), ctx.ByValAttr(info.llvmType))
		fn.AddAttr(llvm.AttrParam(uint(param.start)), ctx.AlignAttr(info.align))
	}
}

type abiPreparedCall struct {
	args     []llvm.AnyValue
	attrs    map[uint][]llvm.Attribute
	sretSlot *ir.Alloca
}

func (g *functionGenerator) abiPaddedTemp(name string) (llvm.ArrayType, ir.Alloca) {
	arrType := g.ctx.Array(g.ctx.Int(64), 2)
	slot := g.builder.Alloca(arrType, name)
	return arrType, slot
}

func (g *functionGenerator) abiStructValueToPieces(v value, info *abiStructInfo, name string) ([]llvm.AnyValue, error) {
	arrType, slot := g.abiPaddedTemp(name)
	zero64 := g.ctx.ConstInt(g.ctx.Int(64), 0).Value
	g.builder.Store(g.ctx.ConstZero(arrType).Dyn(), slot)
	g.builder.Store(v, slot)
	result := make([]llvm.AnyValue, len(info.pieces))
	for i, piece := range info.pieces {
		idx := g.ctx.ConstInt(g.ctx.Int(64), uint64(i)).Value
		ptr := g.builder.GEP(arrType, slot, []llvm.ValueRef[llvm.IntT]{zero64, idx}, "")
		loaded := g.builder.Load[llvm.DynT](ptr, piece.llvmType.DynType(), "")
		result[i] = loaded.Value
	}
	return result, nil
}

func (g *functionGenerator) abiPiecesToStructValue(pieces []llvm.AnyValue, info *abiStructInfo, name string) (value, error) {
	arrType, slot := g.abiPaddedTemp(name)
	zero64 := g.ctx.ConstInt(g.ctx.Int(64), 0).Value
	g.builder.Store(g.ctx.ConstZero(arrType).Dyn(), slot)
	for i, piece := range pieces {
		idx := g.ctx.ConstInt(g.ctx.Int(64), uint64(i)).Value
		ptr := g.builder.GEP(arrType, slot, []llvm.ValueRef[llvm.IntT]{zero64, idx}, "")
		g.builder.Store(piece, ptr)
	}
	loaded := g.builder.Load[llvm.DynT](slot, info.llvmType.DynType(), "")
	return loaded.Value, nil
}

func (g *functionGenerator) prepareABICall(plan *abiCallPlan, argVals []value, rawFnArgs map[int]llvm.AnyValue) (*abiPreparedCall, error) {
	prep := &abiPreparedCall{attrs: make(map[uint][]llvm.Attribute)}
	if plan.sret {
		info := plan.result.structInf
		slot := g.builder.Alloca(info.llvmType, "abi.sret")
		prep.sretSlot = &slot
		prep.args = append(prep.args, slot.Dyn())
		prep.attrs[0] = []llvm.Attribute{
			g.ctx.SRetAttr(info.llvmType),
			g.ctx.AlignAttr(info.align),
		}
	}
	for i, param := range plan.params {
		switch param.kind {
		case abiValueStructReg:
			pieces, err := g.abiStructValueToPieces(argVals[i], param.structInf, "abi.piece")
			if err != nil {
				return nil, err
			}
			prep.args = append(prep.args, pieces...)
		case abiValueStructMem:
			info := param.structInf
			slot := g.builder.Alloca(info.llvmType, "abi.byval")
			g.builder.Store(argVals[i], slot)
			prep.args = append(prep.args, slot.Dyn())
			prep.attrs[uint(param.start)] = []llvm.Attribute{
				g.ctx.ByValAttr(info.llvmType),
				g.ctx.AlignAttr(info.align),
			}
		case abiValueFunctionPtr:
			if raw, ok := rawFnArgs[i]; ok {
				prep.args = append(prep.args, raw)
			} else {
				return nil, fmt.Errorf("ABI function pointer argument %d has no raw function pointer", i)
			}
		case abiValueStr:
			ptrPart := g.builder.ExtractValue[llvm.DynT](argVals[i], []uint32{0}, "str.view.ptr")
			lenPart := g.builder.ExtractValue[llvm.DynT](argVals[i], []uint32{1}, "str.view.len")
			prep.args = append(prep.args, ptrPart, lenPart)
		default:
			prep.args = append(prep.args, argVals[i])
		}
	}
	return prep, nil
}

func applyABICallAttrs[T llvm.Kind](call ir.Call[T], attrs map[uint][]llvm.Attribute) {
	for idx, list := range attrs {
		for _, attr := range list {
			call.AddAttr(llvm.AttrParam(idx), attr)
		}
	}
}

func (g *functionGenerator) finishABIVoidResult(plan *abiCallPlan, prep *abiPreparedCall) (value, bool, error) {
	if plan.result.kind == abiValueStructMem {
		info := plan.result.structInf
		loaded := g.builder.Load[llvm.DynT](prep.sretSlot, info.llvmType.DynType(), "")
		return loaded.Value, true, nil
	}
	return value{}, false, nil
}

func (g *functionGenerator) finishABIValueResult(plan *abiCallPlan, callResult value) (value, bool, error) {
	if plan.result.kind != abiValueStructReg {
		return callResult, true, nil
	}
	info := plan.result.structInf
	var pieces []llvm.AnyValue
	if len(info.pieces) == 1 {
		pieces = []llvm.AnyValue{callResult}
	} else {
		pieces = make([]llvm.AnyValue, len(info.pieces))
		for i := range info.pieces {
			pieces[i] = g.builder.ExtractValue[llvm.DynT](callResult, []uint32{uint32(i)}, "")
		}
	}
	v, err := g.abiPiecesToStructValue(pieces, info, "abi.result")
	if err != nil {
		return value{}, false, err
	}
	return v, true, nil
}

func (g *functionGenerator) packABIStructResult(v value, plan *abiCallPlan) (llvm.AnyValue, error) {
	info := plan.result.structInf
	pieces, err := g.abiStructValueToPieces(v, info, "abi.ret.piece")
	if err != nil {
		return nil, err
	}
	if len(pieces) == 1 {
		return pieces[0], nil
	}
	pieceTypes := make([]llvm.AnyType, len(info.pieces))
	for i, piece := range info.pieces {
		pieceTypes[i] = piece.llvmType
	}
	structType := g.ctx.Struct(pieceTypes, false)
	agg := g.ctx.ConstZero(structType).Dyn()
	for i, piece := range pieces {
		agg = g.builder.InsertValue[llvm.DynT](agg, piece, []uint32{uint32(i)}, "")
	}
	return agg, nil
}

func (g *functionGenerator) loadABIParameter(plan abiParamPlan) (value, error) {
	switch plan.kind {
	case abiValueStructReg:
		pieces := make([]llvm.AnyValue, len(plan.llvmTypes))
		for i := range plan.llvmTypes {
			pieces[i] = g.fn.Param(uint(plan.start + i)).Dyn()
		}
		return g.abiPiecesToStructValue(pieces, plan.structInf, "abi.param")
	case abiValueStructMem:
		ptr := g.fn.ParamAs[llvm.PtrT](uint(plan.start))
		loaded := g.builder.Load[llvm.DynT](ptr, plan.structInf.llvmType.DynType(), "abi.byval")
		return loaded.Value, nil
	case abiValueFunctionPtr:
		raw := g.fn.Param(uint(plan.start)).Dyn()
		ft, ok := plan.typ.(*types.Function)
		if !ok {
			return value{}, fmt.Errorf("ABI function pointer parameter has type %s", plan.typ)
		}
		return g.abiRawFunctionPointerToValue(raw, ft)
	case abiValueStr:
		ptrPart := g.fn.Param(uint(plan.start)).Dyn()
		lenPart := g.fn.Param(uint(plan.start + 1)).Dyn()
		strType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, types.StrType)
		if err != nil {
			return value{}, err
		}
		agg := g.ctx.ConstZero(strType.DynType()).Dyn()
		agg = g.builder.InsertValue[llvm.DynT](agg, ptrPart, []uint32{0}, "str.view.ptr")
		agg = g.builder.InsertValue[llvm.DynT](agg, lenPart, []uint32{1}, "str.view.len")
		return agg, nil
	default:
		return g.fn.Param(uint(plan.start)).Dyn(), nil
	}
}

func (g *functionGenerator) callABIFunction(callee ir.Function, plan *abiCallPlan, argVals []value, rawFnArgs map[int]llvm.AnyValue) (value, bool, error) {
	prep, err := g.prepareABICall(plan, argVals, rawFnArgs)
	if err != nil {
		return value{}, false, err
	}
	if plan.result.kind == abiValueVoid || plan.result.kind == abiValueStructMem {
		call := g.builder.Call[llvm.VoidT](callee, prep.args, "")
		applyABICallAttrs(call, prep.attrs)
		return g.finishABIVoidResult(plan, prep)
	}
	call := g.builder.Call[llvm.DynT](callee, prep.args, "")
	applyABICallAttrs(call, prep.attrs)
	return g.finishABIValueResult(plan, call.Value)
}

type abiWrapperJob struct {
	fn   ir.Function
	sig  *types.Function
	plan *abiCallPlan
}

type abiThunkJob struct {
	fn     ir.Function
	target *lir.Function
	plan   *abiCallPlan
}

func (s *sharedCodegen) ensureABIThunk(target *lir.Function) (ir.Function, error) {
	if fn, ok := s.abiThunks[target.Symbol]; ok {
		return fn, nil
	}
	params := make([]types.Type, len(target.Params))
	for i, paramID := range target.Params {
		params[i] = target.LocalType(paramID)
	}
	plan, err := s.planABI(params, functionResult(target))
	if err != nil {
		return ir.Function{}, err
	}
	name := fmt.Sprintf("_sim_abi_thunk_%d", s.abiThunkCounter)
	s.abiThunkCounter++
	fn := s.module.NewFunction(name, s.ctx.Fn(plan.result.llvmType, plan.paramTypes, false))
	fn.SetLinkage(llvm.LinkageInternal)
	applyABIFunctionAttrs(s.ctx, fn, plan)
	s.abiThunks[target.Symbol] = fn
	s.pendingABIThunks = append(s.pendingABIThunks, abiThunkJob{fn: fn, target: target, plan: plan})
	return fn, nil
}

func (s *sharedCodegen) emitABIThunk(job abiThunkJob) error {
	s.builder.MoveToEnd(job.fn.NewBlock("entry"))
	gen := &functionGenerator{
		ctx:     s.ctx,
		builder: s.builder,
		module:  s.module,
		fn:      job.fn,
		shared:  s,
		layout:  s.layout,
	}
	args := make([]llvm.AnyValue, len(job.plan.params))
	for i, param := range job.plan.params {
		v, err := gen.loadABIParameter(param)
		if err != nil {
			return err
		}
		args[i] = v
	}
	callee, ok := s.functions[job.target.Symbol]
	if !ok {
		return fmt.Errorf("ABI thunk target %s has no declaration", job.target.Name)
	}
	if types.Equal(functionResult(job.target), types.UnitType) {
		s.builder.Call[llvm.VoidT](callee, args, "")
		s.builder.RetVoid()
		return nil
	}
	call := s.builder.Call[llvm.DynT](callee, args, "")
	if job.plan.sret {
		s.builder.Store(call.Value, job.fn.ParamAs[llvm.PtrT](0))
		s.builder.RetVoid()
		return nil
	}
	if job.plan.result.kind == abiValueStructReg {
		packed, err := gen.packABIStructResult(call.Value, job.plan)
		if err != nil {
			return err
		}
		s.builder.Ret(packed)
		return nil
	}
	s.builder.Ret(call.Value)
	return nil
}

func (s *sharedCodegen) ensureABINoopDrop() ir.Function {
	if !s.hasABINoopDrop {
		fnType := s.ctx.Fn(s.ctx.Void(), []llvm.AnyType{s.ctx.Ptr(0)}, false)
		fn := s.module.NewFunction("_sim_abi_cb_noop_drop", fnType)
		fn.SetLinkage(llvm.LinkageInternal)
		s.abiNoopDrop = fn
		s.hasABINoopDrop = true
		s.pendingABINoopDrop = true
	}
	return s.abiNoopDrop
}

func abiCallbackEnvType(ctx *llvm.Context) llvm.AnyType {
	return ctx.Struct([]llvm.AnyType{ctx.Ptr(0), ctx.Ptr(0)}, false)
}

// ensureABIWrapper 生成 env-first 的 Sim 函数值适配体，用于把 C 函数指针包装为 Sim 函数值。
func (s *sharedCodegen) ensureABIWrapper(sig *types.Function) (ir.Function, error) {
	if sig == nil {
		return ir.Function{}, fmt.Errorf("missing ABI callback signature")
	}
	key := sig.String()
	if fn, ok := s.abiWrappers[key]; ok {
		return fn, nil
	}
	plan, err := s.planABI(sig.Params, sig.Result)
	if err != nil {
		return ir.Function{}, err
	}
	paramTypes := make([]llvm.AnyType, 0, len(sig.Params)+1)
	paramTypes = append(paramTypes, s.ctx.Ptr(0))
	for i, param := range sig.Params {
		t, err := llvmTypeOf(s.ctx, s.layout, s.tctx, param)
		if err != nil {
			return ir.Function{}, fmt.Errorf("callback parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	retType, err := llvmTypeOf(s.ctx, s.layout, s.tctx, sig.Result)
	if err != nil {
		return ir.Function{}, fmt.Errorf("callback return type: %w", err)
	}
	name := fmt.Sprintf("_sim_abi_cb_%d", s.abiWrapperCounter)
	s.abiWrapperCounter++
	fn := s.module.NewFunction(name, s.ctx.Fn(retType, paramTypes, false))
	fn.SetLinkage(llvm.LinkageInternal)
	s.abiWrappers[key] = fn
	s.pendingABIWrappers = append(s.pendingABIWrappers, abiWrapperJob{fn: fn, sig: sig, plan: plan})
	return fn, nil
}

func (s *sharedCodegen) emitABIWrapper(job abiWrapperJob) error {
	s.builder.MoveToEnd(job.fn.NewBlock("entry"))
	gen := &functionGenerator{
		ctx:     s.ctx,
		builder: s.builder,
		module:  s.module,
		shared:  s,
		layout:  s.layout,
	}
	argVals := make([]value, len(job.sig.Params))
	for i := range job.sig.Params {
		argVals[i] = job.fn.Param(uint(i + 1)).Dyn()
	}
	prep, err := gen.prepareABICall(job.plan, argVals, nil)
	if err != nil {
		return err
	}
	envStruct := abiCallbackEnvType(s.ctx)
	zero := s.ctx.ConstInt(s.ctx.Int(32), 0).Value
	one := s.ctx.ConstInt(s.ctx.Int(32), 1).Value
	rawField := s.builder.GEP(envStruct, job.fn.ParamAs[llvm.PtrT](0), []llvm.ValueRef[llvm.IntT]{zero, one}, "cb.raw.addr")
	loaded := s.builder.Load[llvm.DynT](rawField, s.ctx.Ptr(0).DynType(), "cb.raw")
	raw, err := loaded.Value.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	sig := s.ctx.Fn(job.plan.result.llvmType, job.plan.paramTypes, false)
	if job.plan.result.kind == abiValueVoid || job.plan.result.kind == abiValueStructMem {
		call := s.builder.CallIndirect[llvm.VoidT](raw, sig, prep.args, "")
		applyABICallAttrs(call, prep.attrs)
		_, _, err := gen.finishABIVoidResult(job.plan, prep)
		if err != nil {
			return err
		}
		s.builder.RetVoid()
		return nil
	}
	call := s.builder.CallIndirect[llvm.DynT](raw, sig, prep.args, "")
	applyABICallAttrs(call, prep.attrs)
	result, _, err := gen.finishABIValueResult(job.plan, call.Value)
	if err != nil {
		return err
	}
	s.builder.Ret(result)
	return nil
}

// abiRawFunctionPointerToValue 把 C 函数指针参数包装成 Sim 函数值。
// 函数值第二节存放栈上的 {noop drop, raw C pointer} 环境块；wrapper 从该环境块读取原始指针，
// 析构路径调用 noop drop，不把原始 C 函数指针误当作闭包头。
func (g *functionGenerator) abiRawFunctionPointerToValue(raw value, sig *types.Function) (value, error) {
	wrapper, err := g.shared.ensureABIWrapper(sig)
	if err != nil {
		return value{}, err
	}
	codePtr, err := functionPointer(wrapper)
	if err != nil {
		return value{}, err
	}
	noopDrop, err := functionPointer(g.shared.ensureABINoopDrop())
	if err != nil {
		return value{}, err
	}
	envStruct := abiCallbackEnvType(g.ctx)
	envSlot := g.builder.Alloca(envStruct, "cb.env")
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	dropField := g.builder.GEP(envStruct, envSlot, []llvm.ValueRef[llvm.IntT]{zero, zero}, "")
	g.builder.Store(noopDrop.Dyn(), dropField)
	rawField := g.builder.GEP(envStruct, envSlot, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
	rawPtr, err := raw.As[llvm.PtrT]()
	if err != nil {
		return value{}, err
	}
	g.builder.Store(rawPtr.Dyn(), rawField)
	pairType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, sig)
	if err != nil {
		return value{}, err
	}
	agg := g.ctx.ConstZero(pairType.DynType()).Dyn()
	agg = g.builder.InsertValue[llvm.DynT](agg, codePtr.Dyn(), []uint32{0}, "cb.code")
	agg = g.builder.InsertValue[llvm.DynT](agg, envSlot.Dyn(), []uint32{1}, "cb.env.ptr")
	return agg, nil
}

// abiFunctionPointerArgument 把命名函数还原为原始 C 函数指针，用于 ABI 函数调用实参。
func (g *functionGenerator) abiFunctionPointerArgument(expr lir.Operand) (llvm.AnyValue, error) {
	if expr.Kind != lir.OperandFunction || expr.Function.IsZero() {
		return nil, fmt.Errorf("ABI function pointer argument is not a named function")
	}
	target, ok := g.shared.lirFunctions[expr.Function]
	if !ok || target == nil {
		return nil, fmt.Errorf("function %s has no declaration", expr.Function)
	}
	if !isABIFunction(target) {
		thunk, err := g.shared.ensureABIThunk(target)
		if err != nil {
			return nil, err
		}
		ptr, err := functionPointer(thunk)
		if err != nil {
			return nil, err
		}
		return ptr.Dyn(), nil
	}
	targetLLVM, ok := g.shared.functions[expr.Function]
	if !ok {
		return nil, fmt.Errorf("function %s has no declaration", expr.Function)
	}
	ptr, err := functionPointer(targetLLVM)
	if err != nil {
		return nil, err
	}
	return ptr.Dyn(), nil
}
