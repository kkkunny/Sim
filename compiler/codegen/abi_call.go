package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type abiPreparedCall struct {
	args     []llvm.AnyValue
	attrs    map[uint][]llvm.Attribute
	sretSlot *ir.Alloca
}

func (g *functionGenerator) abiPaddedTemp(name string) (llvm.ArrayType, ir.Alloca) {
	arrType := g.ctx.Array(g.ctx.Int(64), 2)
	slot := g.entryAlloca(arrType, name)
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
		slot := g.entryAlloca(info.llvmType, "abi.sret")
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
			slot := g.entryAlloca(info.llvmType, "abi.byval")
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
