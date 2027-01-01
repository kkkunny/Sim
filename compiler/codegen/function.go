package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

// entryAlloca 在函数入口块开头分配临时栈槽，避免在循环体内反复执行 alloca。
func (g *functionGenerator) entryAlloca(t llvm.AnyType, name string) ir.Alloca {
	entry, ok := g.fn.EntryBlock()
	if !ok {
		return g.builder.Alloca(t, name)
	}
	saved := g.builder.SaveInsertPoint()
	defer g.builder.RestoreInsertPoint(saved)
	if first, ok := entry.FirstInst(); ok {
		g.builder.MoveBefore(first)
	} else {
		g.builder.MoveToEnd(entry)
	}
	return g.builder.Alloca(t, name)
}

func (g *functionGenerator) functionBody(fn *lir.Function) error {
	if len(fn.Blocks) == 0 {
		return fmt.Errorf("function has no LIR blocks")
	}
	for _, block := range fn.Blocks {
		g.blocks[block.ID] = g.fn.NewBlock(block.Name)
	}
	entry := g.blocks[fn.Blocks[0].ID]
	g.builder.MoveToEnd(entry)
	for _, local := range fn.Locals {
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, local.Type)
		if err != nil {
			return fmt.Errorf("local %s type: %w", local.Name, err)
		}
		if t.Equal(g.ctx.Void()) {
			return fmt.Errorf("local %s has void type", local.Name)
		}
		slot := g.builder.Alloca(t, local.Name)
		g.slots[local.ID] = slot
	}
	for i, paramID := range fn.Params {
		slot, ok := g.slots[paramID]
		if !ok {
			return fmt.Errorf("parameter local %d has no stack slot", paramID)
		}
		var paramValue value
		if g.abiPlan != nil {
			if i >= len(g.abiPlan.params) {
				return fmt.Errorf("missing ABI parameter plan %d", i)
			}
			v, err := g.loadABIParameter(g.abiPlan.params[i])
			if err != nil {
				return fmt.Errorf("ABI parameter %d: %w", i, err)
			}
			paramValue = v
		} else {
			paramValue = g.fn.Param(uint(i)).Dyn()
		}
		g.builder.Store(paramValue, slot)
	}

	for _, block := range fn.Blocks {
		llvmBlock, ok := g.blocks[block.ID]
		if !ok {
			return fmt.Errorf("missing LLVM block for %d", block.ID)
		}
		g.builder.MoveToEnd(llvmBlock)
		for _, inst := range block.Insts {
			if err := g.emitInst(inst); err != nil {
				return fmt.Errorf("block %s: %w", block.Name, err)
			}
		}
		if block.Term == nil {
			return fmt.Errorf("block %s has no terminator", block.Name)
		}
		if err := g.emitTerm(block.Term); err != nil {
			return fmt.Errorf("block %s terminator: %w", block.Name, err)
		}
	}
	return nil
}

func (g *functionGenerator) emitInst(inst lir.Inst) error {
	if isNilLIRValue(inst) {
		return fmt.Errorf("nil instruction")
	}
	switch i := inst.(type) {
	case *lir.Assign:
		v, err := g.evalRvalue(i.Value)
		if err != nil {
			return err
		}
		ptr, err := g.placeAddress(i.Dest)
		if err != nil {
			return err
		}
		g.builder.Store(v, ptr)
		return nil
	case *lir.Call:
		return g.emitCall(i)
	case *lir.CallIndirect:
		return g.emitCallIndirect(i)
	case *lir.CallRaw:
		return g.emitCallRaw(i)
	case *lir.HeapFree:
		v, err := g.evalOperand(i.Pointer)
		if err != nil {
			return err
		}
		ptr, err := v.As[llvm.PtrT]()
		if err != nil {
			return err
		}
		freeFn, err := g.shared.runtime.FreeChecked()
		if err != nil {
			return err
		}
		g.builder.Call[llvm.VoidT](freeFn, []llvm.AnyValue{ptr.Dyn()}, "")
		return nil
	case *lir.StringDrop:
		return g.evalStringDrop(i)
	default:
		return fmt.Errorf("unsupported LIR instruction %T", inst)
	}
}

func (g *functionGenerator) emitTerm(term lir.Terminator) error {
	if isNilLIRValue(term) {
		return fmt.Errorf("nil terminator")
	}
	switch t := term.(type) {
	case *lir.Goto:
		target, ok := g.blocks[t.Target]
		if !ok {
			return fmt.Errorf("unknown target block %d", t.Target)
		}
		g.builder.Br(target)
		return nil
	case *lir.Branch:
		condVal, err := g.evalOperand(t.Cond)
		if err != nil {
			return err
		}
		cond, err := g.asInt(condVal)
		if err != nil {
			return err
		}
		thenBlock, ok := g.blocks[t.Then]
		if !ok {
			return fmt.Errorf("unknown then block %d", t.Then)
		}
		elseBlock, ok := g.blocks[t.Else]
		if !ok {
			return fmt.Errorf("unknown else block %d", t.Else)
		}
		g.builder.CondBr(cond, thenBlock, elseBlock)
		return nil
	case *lir.Return:
		var v value
		hasValue := false
		if t.Value != nil {
			evaluated, err := g.evalOperand(*t.Value)
			if err != nil {
				return err
			}
			v = evaluated
			hasValue = true
		}
		if g.abiPlan != nil {
			if g.abiPlan.sret {
				if hasValue {
					g.builder.Store(v, g.sretPtr)
				}
				g.builder.RetVoid()
				return nil
			}
			if g.abiPlan.result.kind == abiValueStructReg {
				if !hasValue {
					return fmt.Errorf("ABI struct result has no value")
				}
				packed, err := g.packABIStructResult(v, g.abiPlan)
				if err != nil {
					return err
				}
				g.builder.Ret(packed)
				return nil
			}
			if !hasValue || g.abiPlan.result.kind == abiValueVoid {
				g.builder.RetVoid()
				return nil
			}
			g.builder.Ret(v)
			return nil
		}
		if !hasValue || isUnitType(g.resultType) {
			g.builder.RetVoid()
			return nil
		}
		g.builder.Ret(v)
		return nil
	case *lir.Trap:
		g.builder.Call[llvm.VoidT](g.shared.trapFn, nil, "")
		g.builder.Unreachable()
		return nil
	case *lir.Unreachable:
		g.builder.Unreachable()
		return nil
	default:
		return fmt.Errorf("unsupported LIR terminator %T", term)
	}
}

func (g *functionGenerator) emitCall(call *lir.Call) error {
	targetLLVM, target, err := g.shared.functionLLVM(call.Callee)
	if err != nil {
		return err
	}
	if target == nil {
		return fmt.Errorf("function %s has no LIR declaration", call.Callee)
	}
	if isABIFunction(target) {
		plan, err := g.shared.planABIForFunction(target)
		if err != nil {
			return err
		}
		argVals := make([]value, len(call.Args))
		rawFnArgs := make(map[int]llvm.AnyValue)
		for i, arg := range call.Args {
			if i < len(plan.params) && plan.params[i].kind == abiValueFunctionPtr {
				raw, err := g.abiFunctionPointerArgument(arg)
				if err != nil {
					return err
				}
				rawFnArgs[i] = raw
				continue
			}
			v, err := g.evalOperand(arg)
			if err != nil {
				return err
			}
			argVals[i] = v
		}
		result, hasValue, err := g.callABIFunction(targetLLVM, plan, argVals, rawFnArgs)
		if err != nil {
			return err
		}
		if call.Dest != nil {
			if !hasValue {
				return fmt.Errorf("call to %s has no value", call.Callee)
			}
			ptr, err := g.placeAddress(*call.Dest)
			if err != nil {
				return err
			}
			g.builder.Store(result, ptr)
		}
		return nil
	}
	args := make([]llvm.AnyValue, len(call.Args))
	for i, arg := range call.Args {
		v, err := g.evalOperand(arg)
		if err != nil {
			return err
		}
		args[i] = v
	}
	if isUnitType(functionResult(target)) {
		g.builder.Call[llvm.VoidT](targetLLVM, args, "")
		return nil
	}
	res := g.builder.Call[llvm.DynT](targetLLVM, args, "")
	if call.Dest != nil {
		ptr, err := g.placeAddress(*call.Dest)
		if err != nil {
			return err
		}
		g.builder.Store(res.Value, ptr)
	}
	return nil
}

func (g *functionGenerator) emitCallIndirect(call *lir.CallIndirect) error {
	if call.CalleeType == nil {
		return fmt.Errorf("indirect call has no function type")
	}
	calleeVal, err := g.evalOperand(call.Callee)
	if err != nil {
		return err
	}
	codePtr := g.builder.ExtractValue[llvm.PtrT](calleeVal, []uint32{0}, "fn.code")
	envPtr := g.builder.ExtractValue[llvm.PtrT](calleeVal, []uint32{1}, "fn.env")
	paramTypes := make([]llvm.AnyType, 0, len(call.CalleeType.Params)+1)
	paramTypes = append(paramTypes, g.ctx.Ptr(0))
	for i, param := range call.CalleeType.Params {
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, param)
		if err != nil {
			return fmt.Errorf("parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	args := make([]llvm.AnyValue, 0, len(call.Args)+1)
	args = append(args, envPtr.Dyn())
	for _, arg := range call.Args {
		v, err := g.evalOperand(arg)
		if err != nil {
			return err
		}
		args = append(args, v)
	}
	unitResult := isUnitType(call.CalleeType.Result)
	var retType llvm.AnyType
	if unitResult {
		retType = g.ctx.Void()
	} else {
		retType, err = llvmTypeOf(g.ctx, g.layout, g.shared.tctx, call.CalleeType.Result)
		if err != nil {
			return fmt.Errorf("return type: %w", err)
		}
	}
	sig := g.ctx.Fn(retType, paramTypes, false)
	if unitResult {
		g.builder.CallIndirect[llvm.VoidT](codePtr, sig, args, "")
		return nil
	}
	res := g.builder.CallIndirect[llvm.DynT](codePtr, sig, args, "")
	if call.Dest != nil {
		ptr, err := g.placeAddress(*call.Dest)
		if err != nil {
			return err
		}
		g.builder.Store(res.Value, ptr)
	}
	return nil
}

func (g *functionGenerator) emitCallRaw(call *lir.CallRaw) error {
	calleeVal, err := g.evalOperand(call.Callee)
	if err != nil {
		return err
	}
	calleePtr, err := calleeVal.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	args := make([]llvm.AnyValue, len(call.Args))
	paramTypes := make([]llvm.AnyType, len(call.Args))
	for i, arg := range call.Args {
		v, err := g.evalOperand(arg)
		if err != nil {
			return err
		}
		args[i] = v
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, arg.Type)
		if err != nil {
			return err
		}
		paramTypes[i] = t
	}
	unitResult := isUnitType(call.Result)
	var retType llvm.AnyType
	if unitResult {
		retType = g.ctx.Void()
	} else {
		retType, err = llvmTypeOf(g.ctx, g.layout, g.shared.tctx, call.Result)
		if err != nil {
			return err
		}
	}
	sig := g.ctx.Fn(retType, paramTypes, false)
	if unitResult {
		g.builder.CallIndirect[llvm.VoidT](calleePtr, sig, args, "")
		return nil
	}
	res := g.builder.CallIndirect[llvm.DynT](calleePtr, sig, args, "")
	if call.Dest != nil {
		ptr, err := g.placeAddress(*call.Dest)
		if err != nil {
			return err
		}
		g.builder.Store(res.Value, ptr)
	}
	return nil
}

func isUnitType(t types.Type) bool {
	return t == nil || types.Equal(t, types.UnitType) || types.IsNever(t)
}

func (g *functionGenerator) branchOnTrap(cond llvm.ValueRef[llvm.IntT]) error {
	first := !g.hasTrapBlock
	if first {
		g.trapBlock = g.fn.NewBlock("trap")
		g.hasTrapBlock = true
	}
	cont := g.fn.NewBlock("cont")
	g.builder.CondBr(cond, g.trapBlock, cont)
	if first {
		g.builder.MoveToEnd(g.trapBlock)
		g.builder.Call[llvm.VoidT](g.shared.trapFn, nil, "")
		g.builder.Unreachable()
	}
	g.builder.MoveToEnd(cont)
	return nil
}

func (g *functionGenerator) asInt(v value) (llvm.Value[llvm.IntT], error) {
	return v.As[llvm.IntT]()
}

func (g *functionGenerator) asFloat(v value) (llvm.Value[llvm.FloatT], error) {
	return v.As[llvm.FloatT]()
}

func (g *functionGenerator) strLiteral(s string) (value, bool, error) {
	i64 := g.ctx.Int(64)
	var ptr llvm.Value[llvm.PtrT]
	if len(s) == 0 {
		// 空字面量也指向有效非空字节，避免后续底层 C 内存操作收到空指针。
		ptr = g.cStringConstant("")
	} else if cached, ok := g.shared.stringLiterals[s]; ok {
		ptr = cached
	} else {
		arr := g.ctx.ConstString(s, false)
		id := g.shared.stringCounter
		g.shared.stringCounter++
		glob := g.module.NewGlobalConst(fmt.Sprintf("_sim_str_%d", id), arr)
		glob.SetLinkage(llvm.LinkageInternal)
		ptr = glob.Value
		g.shared.stringLiterals[s] = ptr
	}
	lenVal := g.ctx.ConstInt(i64, uint64(len(s)))
	owned := g.ctx.ConstInt(g.ctx.Int(8), 0)
	st := g.ctx.ConstStruct(false, ptr.Dyn(), lenVal.Dyn(), owned.Dyn())
	return st.Dyn(), true, nil
}
