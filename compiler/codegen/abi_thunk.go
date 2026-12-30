package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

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
		fn:      job.fn,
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
		result, hasResult, err := gen.finishABIVoidResult(job.plan, prep)
		if err != nil {
			return err
		}
		if err := gen.releaseABIStrArguments(job.sig.Params, argVals); err != nil {
			return err
		}
		if hasResult {
			s.builder.Ret(result)
		} else {
			s.builder.RetVoid()
		}
		return nil
	}
	call := s.builder.CallIndirect[llvm.DynT](raw, sig, prep.args, "")
	applyABICallAttrs(call, prep.attrs)
	result, hasResult, err := gen.finishABIValueResult(job.plan, call.Value)
	if err != nil {
		return err
	}
	if !hasResult {
		return fmt.Errorf("ABI callback wrapper result is missing")
	}
	if err := gen.releaseABIStrArguments(job.sig.Params, argVals); err != nil {
		return err
	}
	s.builder.Ret(result)
	return nil
}

// releaseABIStrArguments 释放 Sim 调用方移交给 ABI 包装层的 owned str 实参。
// ABI 目标只读取视图本身，所有权由包装层在转发返回后回收。
func (g *functionGenerator) releaseABIStrArguments(params []types.Type, args []value) error {
	for i, param := range params {
		if _, ok := param.(types.Str); !ok {
			continue
		}
		if i >= len(args) {
			continue
		}
		if err := g.releaseOwnedStringValue(args[i], fmt.Sprintf("abi.str.arg%d", i)); err != nil {
			return err
		}
	}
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
	envSlot := g.entryAlloca(envStruct, "cb.env")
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
	targetLLVM, target, err := g.shared.functionLLVM(expr.Function)
	if err != nil {
		return nil, err
	}
	if target == nil {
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
	ptr, err := functionPointer(targetLLVM)
	if err != nil {
		return nil, err
	}
	return ptr.Dyn(), nil
}
