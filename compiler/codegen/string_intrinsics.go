package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func (g *functionGenerator) strLLVMType() (llvm.AnyType, error) {
	return llvmTypeOf(g.ctx, g.layout, g.shared.tctx, types.StrType)
}

func (g *functionGenerator) makeString(ptr llvm.Value[llvm.PtrT], length llvm.Value[llvm.IntT]) (value, error) {
	strType, err := g.strLLVMType()
	if err != nil {
		return value{}, err
	}
	agg := g.ctx.ConstZero(strType.DynType()).Dyn()
	agg = g.builder.InsertValue[llvm.DynT](agg, ptr.Dyn(), []uint32{0}, "str.ptr")
	agg = g.builder.InsertValue[llvm.DynT](agg, length.Dyn(), []uint32{1}, "str.len")
	owned := g.ctx.ConstInt(g.ctx.Int(8), 1)
	agg = g.builder.InsertValue[llvm.DynT](agg, owned.Dyn(), []uint32{2}, "str.owned")
	return agg, nil
}

// evalStringDrop 释放拥有所有权的 str 存储；静态字面量与 ABI 视图不释放。
func (g *functionGenerator) evalStringDrop(r *lir.StringDrop) error {
	strType, err := g.strLLVMType()
	if err != nil {
		return err
	}
	freeFn, err := g.shared.runtime.FreeChecked()
	if err != nil {
		return err
	}
	ptr, err := g.placeAddress(r.Place)
	if err != nil {
		return err
	}
	i8 := g.ctx.Int(8)
	zero32 := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	two32 := g.ctx.ConstInt(g.ctx.Int(32), 2).Value
	ownedAddr := g.builder.GEP(strType, ptr, []llvm.ValueRef[llvm.IntT]{zero32, two32}, "str.owned.addr")
	ownedDyn := g.builder.Load[llvm.DynT](ownedAddr, i8.DynType(), "str.owned").Value
	owned, err := ownedDyn.As[llvm.IntT]()
	if err != nil {
		return err
	}
	unowned := g.builder.ICmp(llvm.IntEQ, owned, g.ctx.ConstInt(i8, 0), "")
	freeBlock := g.fn.NewBlock("str.drop.free")
	endBlock := g.fn.NewBlock("str.drop.end")
	g.builder.CondBr(unowned, endBlock, freeBlock)
	g.builder.MoveToEnd(freeBlock)
	g.builder.Store(g.ctx.ConstInt(i8, 0), ownedAddr)
	ptrAddr := g.builder.GEP(strType, ptr, []llvm.ValueRef[llvm.IntT]{zero32, zero32}, "str.ptr.addr")
	ptrDyn := g.builder.Load[llvm.DynT](ptrAddr, g.ctx.Ptr(0).DynType(), "str.ptr").Value
	data, err := ptrDyn.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	dataNull := g.builder.IsNull(data, "str.ptr.null")
	freePtrBlock := g.fn.NewBlock("str.drop.free.ptr")
	g.builder.CondBr(dataNull, endBlock, freePtrBlock)
	g.builder.MoveToEnd(freePtrBlock)
	g.builder.Call[llvm.VoidT](freeFn, []llvm.AnyValue{data.Dyn()}, "")
	g.builder.Br(endBlock)
	g.builder.MoveToEnd(endBlock)
	return nil
}

// releaseOwnedStringValue 释放按值持有的 owned str 存储；owned 标志为 0 时保持视图不变。
func (g *functionGenerator) releaseOwnedStringValue(v value, name string) error {
	freeFn, err := g.shared.runtime.FreeChecked()
	if err != nil {
		return err
	}
	ownedDyn := g.builder.ExtractValue[llvm.DynT](v, []uint32{2}, name+".owned")
	owned, err := ownedDyn.As[llvm.IntT]()
	if err != nil {
		return err
	}
	i8 := g.ctx.Int(8)
	unowned := g.builder.ICmp(llvm.IntEQ, owned, g.ctx.ConstInt(i8, 0), "")
	freeBlock := g.fn.NewBlock(name + ".free")
	endBlock := g.fn.NewBlock(name + ".end")
	g.builder.CondBr(unowned, endBlock, freeBlock)
	g.builder.MoveToEnd(freeBlock)
	ptrDyn := g.builder.ExtractValue[llvm.DynT](v, []uint32{0}, name+".ptr")
	ptr, err := ptrDyn.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	ptrNull := g.builder.IsNull(ptr, name+".ptr.null")
	freePtrBlock := g.fn.NewBlock(name + ".free.ptr")
	g.builder.CondBr(ptrNull, endBlock, freePtrBlock)
	g.builder.MoveToEnd(freePtrBlock)
	g.builder.Call[llvm.VoidT](freeFn, []llvm.AnyValue{ptr.Dyn()}, "")
	g.builder.Br(endBlock)
	g.builder.MoveToEnd(endBlock)
	return nil
}

// loadStringRef 从 &str 指针值加载 (ptr, len)。
func (g *functionGenerator) loadStringRef(v value) (llvm.Value[llvm.PtrT], llvm.Value[llvm.IntT], error) {
	ptr, err := v.As[llvm.PtrT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, llvm.Value[llvm.IntT]{}, err
	}
	strType, err := g.strLLVMType()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, llvm.Value[llvm.IntT]{}, err
	}
	loaded := g.builder.Load[llvm.DynT](ptr, strType.DynType(), "str.load")
	return g.stringParts(loaded.Value)
}

func (g *functionGenerator) allocBytes(n llvm.Value[llvm.IntT]) (llvm.Value[llvm.PtrT], error) {
	allocFn, err := g.shared.runtime.AllocChecked()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, err
	}
	i64 := g.ctx.Int(64)
	size := g.builder.Add(n, g.ctx.ConstInt(i64, 1), "str.size")
	return g.builder.Call[llvm.PtrT](allocFn, []llvm.AnyValue{size.Dyn()}, "str.alloc").Value, nil
}

func (g *functionGenerator) storeNul(ptr llvm.Value[llvm.PtrT], idx llvm.Value[llvm.IntT]) {
	i8 := g.ctx.Int(8)
	at := g.builder.GEP(i8, ptr, []llvm.ValueRef[llvm.IntT]{idx}, "str.end")
	g.builder.Store(g.ctx.ConstInt(i8, 0), at)
}

func (g *functionGenerator) evalStringLen(r *lir.StringLen) (value, error) {
	v, err := g.evalOperand(r.Value)
	if err != nil {
		return value{}, err
	}
	_, length, err := g.loadStringRef(v)
	if err != nil {
		return value{}, err
	}
	return length.Dyn(), nil
}

func (g *functionGenerator) cloneStringView(srcPtr llvm.Value[llvm.PtrT], length llvm.Value[llvm.IntT]) (value, error) {
	dst, err := g.allocBytes(length)
	if err != nil {
		return value{}, err
	}
	i64 := g.ctx.Int(64)
	empty := g.builder.ICmp(llvm.IntEQ, length, g.ctx.ConstInt(i64, 0), "")
	safeSrc := g.builder.Select[llvm.PtrT](empty, dst, srcPtr, "")
	g.builder.MemCpy(dst, 1, safeSrc, 1, length)
	g.storeNul(dst, length)
	return g.makeString(dst, length)
}

func (g *functionGenerator) evalStringClone(r *lir.StringClone) (value, error) {
	v, err := g.evalOperand(r.Value)
	if err != nil {
		return value{}, err
	}
	srcPtr, length, err := g.loadStringRef(v)
	if err != nil {
		return value{}, err
	}
	return g.cloneStringView(srcPtr, length)
}

func (g *functionGenerator) evalStringConcat(r *lir.StringConcat) (value, error) {
	left, err := g.evalOperand(r.Left)
	if err != nil {
		return value{}, err
	}
	right, err := g.evalOperand(r.Right)
	if err != nil {
		return value{}, err
	}
	leftPtr, leftLen, err := g.loadStringRef(left)
	if err != nil {
		return value{}, err
	}
	rightPtr, rightLen, err := g.loadStringRef(right)
	if err != nil {
		return value{}, err
	}
	total := g.builder.Add(leftLen, rightLen, "str.total")
	dst, err := g.allocBytes(total)
	if err != nil {
		return value{}, err
	}
	i64 := g.ctx.Int(64)
	i8 := g.ctx.Int(8)
	leftEmpty := g.builder.ICmp(llvm.IntEQ, leftLen, g.ctx.ConstInt(i64, 0), "")
	safeLeft := g.builder.Select[llvm.PtrT](leftEmpty, dst, leftPtr, "")
	g.builder.MemCpy(dst, 1, safeLeft, 1, leftLen)
	second := g.builder.GEP(i8, dst, []llvm.ValueRef[llvm.IntT]{leftLen}, "str.second")
	rightEmpty := g.builder.ICmp(llvm.IntEQ, rightLen, g.ctx.ConstInt(i64, 0), "")
	safeRight := g.builder.Select[llvm.PtrT](rightEmpty, second, rightPtr, "")
	g.builder.MemCpy(second, 1, safeRight, 1, rightLen)
	g.storeNul(dst, total)
	return g.makeString(dst, total)
}

func (g *functionGenerator) memcmpFunction() (ir.Function, error) {
	ptr := g.ctx.Ptr(0)
	i64 := g.ctx.Int(64)
	return g.shared.runtime.Declare("memcmp", g.ctx.Int(32), []llvm.AnyType{ptr, ptr, i64}, false)
}

func (g *functionGenerator) evalStringCompare(r *lir.StringCompare) (value, error) {
	left, err := g.evalOperand(r.Left)
	if err != nil {
		return value{}, err
	}
	right, err := g.evalOperand(r.Right)
	if err != nil {
		return value{}, err
	}
	leftPtr, leftLen, err := g.loadStringRef(left)
	if err != nil {
		return value{}, err
	}
	rightPtr, rightLen, err := g.loadStringRef(right)
	if err != nil {
		return value{}, err
	}
	memcmpFn, err := g.memcmpFunction()
	if err != nil {
		return value{}, err
	}
	i32 := g.ctx.Int(32)
	i64 := g.ctx.Int(64)
	zero := g.ctx.ConstInt(i32, 0)
	resultSlot := g.entryAlloca(i32, "str.cmp.result")
	g.builder.Store(zero, resultSlot)
	lenLt := g.builder.ICmp(llvm.IntULT, leftLen, rightLen, "")
	minLen := g.builder.Select[llvm.IntT](lenLt, leftLen, rightLen, "")
	hasBytes := g.builder.ICmp(llvm.IntNE, minLen, g.ctx.ConstInt(i64, 0), "")
	compareBlock := g.fn.NewBlock("str.memcmp.do")
	afterCompare := g.fn.NewBlock("str.memcmp.end")
	g.builder.CondBr(hasBytes, compareBlock, afterCompare)
	g.builder.MoveToEnd(compareBlock)
	call := g.builder.Call[llvm.IntT](memcmpFn, []llvm.AnyValue{leftPtr.Dyn(), rightPtr.Dyn(), minLen.Dyn()}, "str.memcmp")
	g.builder.Store(call.Value, resultSlot)
	g.builder.Br(afterCompare)
	g.builder.MoveToEnd(afterCompare)
	loadedDiff := g.builder.Load[llvm.DynT](resultSlot.Value, i32.DynType(), "str.cmp.diff").Value
	diff, err := loadedDiff.As[llvm.IntT]()
	if err != nil {
		return value{}, err
	}
	negOne := g.ctx.ConstInt(i32, ^uint64(0))
	one := g.ctx.ConstInt(i32, 1)
	isZero := g.builder.ICmp(llvm.IntEQ, diff, zero, "")
	diffLt := g.builder.ICmp(llvm.IntSLT, diff, zero, "")
	diffSign := g.builder.Select[llvm.IntT](diffLt, negOne, one, "")
	// 内容相同则按长度比较。
	lenEq := g.builder.ICmp(llvm.IntEQ, leftLen, rightLen, "")
	lenCmp := g.builder.Select[llvm.IntT](lenLt, negOne, one, "")
	lenResult := g.builder.Select[llvm.IntT](lenEq, zero, lenCmp, "")
	result := g.builder.Select[llvm.IntT](isZero, lenResult, diffSign, "")
	return result.Dyn(), nil
}

func (g *functionGenerator) evalStringByte(r *lir.StringByte) (value, error) {
	strVal, err := g.evalOperand(r.Value)
	if err != nil {
		return value{}, err
	}
	idxVal, err := g.evalOperand(r.Index)
	if err != nil {
		return value{}, err
	}
	ptr, length, err := g.loadStringRef(strVal)
	if err != nil {
		return value{}, err
	}
	idx, err := g.asInt(idxVal)
	if err != nil {
		return value{}, err
	}
	invalid := g.builder.ICmp(llvm.IntUGE, idx, length, "")
	if err := g.branchOnTrap(invalid); err != nil {
		return value{}, err
	}
	i8 := g.ctx.Int(8)
	at := g.builder.GEP(i8, ptr, []llvm.ValueRef[llvm.IntT]{idx}, "str.byte.ptr")
	loaded := g.builder.Load[llvm.DynT](at, i8.DynType(), "str.byte")
	return loaded.Value, nil
}

func (g *functionGenerator) evalStringFromByte(r *lir.StringFromByte) (value, error) {
	v, err := g.evalOperand(r.Value)
	if err != nil {
		return value{}, err
	}
	byteVal, err := g.asInt(v)
	if err != nil {
		return value{}, err
	}
	i64 := g.ctx.Int(64)
	dst, err := g.allocBytes(g.ctx.ConstInt(i64, 1).Value)
	if err != nil {
		return value{}, err
	}
	g.builder.Store(byteVal, dst)
	one := g.ctx.ConstInt(i64, 1).Value
	g.storeNul(dst, one)
	return g.makeString(dst, one)
}

func (g *functionGenerator) snprintfFunction() (ir.Function, error) {
	ptr := g.ctx.Ptr(0)
	i64 := g.ctx.Int(64)
	return g.shared.runtime.Declare("snprintf", g.ctx.Int(32), []llvm.AnyType{ptr, i64, ptr}, true)
}

func (g *functionGenerator) cStringConstant(s string) llvm.Value[llvm.PtrT] {
	if cached, ok := g.shared.cStringLiterals[s]; ok {
		return cached
	}
	arr := g.ctx.ConstString(s, true)
	name := fmt.Sprintf("_sim_fmt_%d", g.shared.stringCounter)
	g.shared.stringCounter++
	glob := g.module.NewGlobalConst(name, arr)
	glob.SetLinkage(llvm.LinkageInternal)
	ptr := glob.Value
	g.shared.cStringLiterals[s] = ptr
	return ptr
}

func (g *functionGenerator) formatToString(format string, arg llvm.AnyValue) (value, error) {
	snprintfFn, err := g.snprintfFunction()
	if err != nil {
		return value{}, err
	}
	i64 := g.ctx.Int(64)
	ptr, err := g.allocBytes(g.ctx.ConstInt(i64, 64).Value)
	if err != nil {
		return value{}, err
	}
	// allocBytes 多分配 1 字节（为通用字符串结尾），格式缓冲区仍有至少 64 字节。
	fmtPtr := g.cStringConstant(format)
	call := g.builder.Call[llvm.IntT](snprintfFn, []llvm.AnyValue{
		ptr.Dyn(), g.ctx.ConstInt(i64, 64).Dyn(), fmtPtr.Dyn(), arg,
	}, "fmt")
	result := call.Value
	length := g.builder.SExt(result, i64, "")
	return g.makeString(ptr, length)
}

func (g *functionGenerator) evalIntToStr(r *lir.IntToStr) (value, error) {
	v, err := g.evalOperand(r.Value)
	if err != nil {
		return value{}, err
	}
	format := "%lld"
	if !r.Signed {
		format = "%llu"
	}
	return g.formatToString(format, v)
}

func (g *functionGenerator) evalFloatToStr(r *lir.FloatToStr) (value, error) {
	v, err := g.evalOperand(r.Value)
	if err != nil {
		return value{}, err
	}
	return g.formatToString("%.15g", v)
}
