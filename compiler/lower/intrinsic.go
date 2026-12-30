package lower

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/intrinsic"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
)

func (f *funcLowerer) intrinsicParam(i int) (lir.Operand, types.Type) {
	param := f.hirFn.Params[i]
	id := f.locals[param.Local]
	return lir.PlaceOperand(lir.LocalPlace(id), param.Local.Type), param.Local.Type
}

// lowerIntrinsic 为编译器内建函数生成 LIR 函数体，避免在标准库源码中引入新语法。
func (f *funcLowerer) lowerIntrinsic(fn *hir.Function) {
	pos := fn.Pos
	emitUse := func(v lir.Rvalue, typ types.Type, prefix string) lir.Operand {
		return f.materialize(v, typ, pos, prefix)
	}
	retOperand := func(op lir.Operand) {
		f.ret(&op, pos)
	}
	switch fn.Intrinsic {
	// 名称与固定签名集中声明在 compiler/intrinsic。

	case intrinsic.StrLen:
		p0, _ := f.intrinsicParam(0)
		retOperand(emitUse(&lir.StringLen{Pos: pos, Value: p0}, fn.Result, "str.len"))
	case intrinsic.StrClone:
		p0, _ := f.intrinsicParam(0)
		retOperand(emitUse(&lir.StringClone{Pos: pos, Value: p0}, fn.Result, "str.clone"))
	case intrinsic.StrConcat:
		p0, _ := f.intrinsicParam(0)
		p1, _ := f.intrinsicParam(1)
		retOperand(emitUse(&lir.StringConcat{Pos: pos, Left: p0, Right: p1}, fn.Result, "str.concat"))
	case intrinsic.StrCmp:
		p0, _ := f.intrinsicParam(0)
		p1, _ := f.intrinsicParam(1)
		retOperand(emitUse(&lir.StringCompare{Pos: pos, Left: p0, Right: p1}, fn.Result, "str.cmp"))
	case intrinsic.StrByte:
		p0, _ := f.intrinsicParam(0)
		p1, _ := f.intrinsicParam(1)
		retOperand(emitUse(&lir.StringByte{Pos: pos, Value: p0, Index: p1}, fn.Result, "str.byte"))
	case intrinsic.ByteToStr:
		p0, _ := f.intrinsicParam(0)
		retOperand(emitUse(&lir.StringFromByte{Pos: pos, Value: p0}, fn.Result, "str.frombyte"))
	case intrinsic.I64ToStr, intrinsic.U64ToStr:
		p0, _ := f.intrinsicParam(0)
		retOperand(emitUse(&lir.IntToStr{Pos: pos, Value: p0, Signed: fn.Intrinsic == intrinsic.I64ToStr}, fn.Result, "int.str"))
	case intrinsic.F64ToStr:
		p0, _ := f.intrinsicParam(0)
		retOperand(emitUse(&lir.FloatToStr{Pos: pos, Value: p0}, fn.Result, "float.str"))
	case intrinsic.OptionTake:
		if len(fn.Params) == 0 {
			f.fail("option_take intrinsic has no parameter")
		}
		param := fn.Params[0]
		id := f.locals[param.Local]
		place := lir.LocalPlace(id).With(lir.Projection{Kind: lir.ProjDeref})
		old := emitUse(&lir.Use{Pos: pos, Value: lir.PlaceOperand(place, fn.Result)}, fn.Result, "opt.old")
		none := emitUse(&lir.EnumConstruct{Pos: pos, Type: fn.Result, VariantIndex: 0}, fn.Result, "opt.none")
		f.assign(place, &lir.Use{Pos: pos, Value: none}, pos)
		retOperand(old)
	case intrinsic.ArrayWrapOptions:
		f.lowerArrayWrapOptions(fn)
	default:
		f.fail("unknown intrinsic %q", fn.Intrinsic)
	}
}

func (f *funcLowerer) lowerArrayWrapOptions(fn *hir.Function) {
	pos := fn.Pos
	if len(fn.Params) == 0 {
		f.fail("array_wrap_options intrinsic has no parameter")
	}
	param := fn.Params[0]
	paramID := f.locals[param.Local]
	arrType, ok := param.Local.Type.(*types.Array)
	if !ok {
		f.fail("array_wrap_options requires array parameter, got %s", param.Local.Type)
	}
	resultArray, ok := fn.Result.(*types.Array)
	if !ok || len(resultArray.Elem.(*types.Nominal).TypeArgs) != 1 {
		f.fail("array_wrap_options requires Option array result, got %s", fn.Result)
	}
	optionType := resultArray.Elem
	if arrType.Length == 0 {
		out := f.materialize(&lir.Aggregate{Pos: pos, Kind: lir.AggregateArray, Type: fn.Result}, fn.Result, pos, "opt.arr")
		f.ret(&out, pos)
		return
	}
	idxType := types.Usize
	idx := f.newLocal("$i", idxType)
	idxPlace := lir.LocalPlace(idx)
	f.assign(idxPlace, &lir.Use{
		Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 0}, idxType),
	}, pos)
	outLocal := f.newTemp(fn.Result, "opt.arr")
	outPlace := lir.LocalPlace(outLocal)

	condBlock := f.newBlock("wrap.cond")
	bodyBlock := f.newBlock("wrap.body")
	endBlock := f.newBlock("wrap.end")
	f.jump(condBlock, pos)
	f.start(condBlock)
	cond := f.materialize(&lir.Binary{
		Pos: pos, Op: lir.Lt, Type: types.BoolType, OperandType: idxType,
		Left:  lir.PlaceOperand(idxPlace, idxType),
		Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: arrType.Length}, idxType),
	}, types.BoolType, pos, "wrap.cmp")
	f.branch(cond, bodyBlock, endBlock, pos)

	f.start(bodyBlock)
	srcPlace := lir.LocalPlace(paramID).With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: idx})
	elem := f.materialize(&lir.Use{Pos: pos, Value: lir.PlaceOperand(srcPlace, arrType.Elem)}, arrType.Elem, pos, "wrap.elem")
	some := f.materialize(&lir.EnumConstruct{
		Pos: pos, Type: optionType, VariantIndex: 1, Payload: &elem,
	}, optionType, pos, "wrap.some")
	dstPlace := outPlace.With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: idx})
	f.assign(dstPlace, &lir.Use{Pos: pos, Value: some}, pos)
	next := f.materialize(&lir.Binary{
		Pos: pos, Op: lir.Add, Type: idxType, OperandType: idxType,
		Left:  lir.PlaceOperand(idxPlace, idxType),
		Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, idxType),
	}, idxType, pos, "wrap.next")
	f.assign(idxPlace, &lir.Use{Pos: pos, Value: next}, pos)
	f.jump(condBlock, pos)

	f.start(endBlock)
	out := f.materialize(&lir.Use{Pos: pos, Value: lir.PlaceOperand(outPlace, fn.Result)}, fn.Result, pos, "wrap.out")
	f.ret(&out, pos)
}
