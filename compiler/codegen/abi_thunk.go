package codegen

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/Sim/compiler/symbol"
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
	// Thunk 名称由目标函数稳定符号派生；按包生成模块时使用 linkonce_odr，
	// 使不同模块为同一目标生成的 thunk 在链接后具有同一地址，供回调所有权检查识别。
	name := "_sim_abi_thunk_" + strings.TrimPrefix(mangle.FunctionSymbolKey(target.Symbol), "_sim_fn_")
	fn := s.module.NewFunction(name, s.ctx.Fn(plan.result.llvmType, plan.paramTypes, false))
	if s.externalSimSymbols {
		fn.SetLinkage(llvm.LinkageLinkOnceODR)
	} else {
		fn.SetLinkage(llvm.LinkageInternal)
	}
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
	callee, _, err := s.functionLLVM(job.target.Symbol)
	if err != nil {
		return fmt.Errorf("ABI thunk target %s: %w", job.target.Name, err)
	}
	if isUnitType(functionResult(job.target)) {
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

func (s *sharedCodegen) ensureABICallbackEnvDrop() ir.Function {
	if !s.hasABICallbackEnvDrop {
		fnType := s.ctx.Fn(s.ctx.Void(), []llvm.AnyType{s.ctx.Ptr(0)}, false)
		fn := s.module.NewFunction("_sim_abi_cb_env_drop", fnType)
		fn.SetLinkage(llvm.LinkageInternal)
		s.abiCallbackEnvDrop = fn
		s.hasABICallbackEnvDrop = true
		s.pendingABICallbackEnvDrop = true
	}
	return s.abiCallbackEnvDrop
}

func abiCallbackEnvType(ctx *llvm.Context) llvm.AnyType {
	return ctx.Struct([]llvm.AnyType{ctx.Ptr(0), ctx.Ptr(0)}, false)
}

// ensureABIWrapper 生成 env-first 的 Sim 函数值适配体，用于把 C 函数指针包装为 Sim 函数值。
func (s *sharedCodegen) ensureABIWrapper(sig *types.Function) (ir.Function, error) {
	if sig == nil {
		return ir.Function{}, fmt.Errorf("missing ABI callback signature")
	}
	key := types.Key(sig)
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
		if err := gen.releaseABIWrapperParams(job.sig, argVals, raw); err != nil {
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
	if err := gen.releaseABIWrapperParams(job.sig, argVals, raw); err != nil {
		return err
	}
	s.builder.Ret(result)
	return nil
}

// releaseABIWrapperParams 释放 Sim 调用方移交给原始 C 回调包装层的按值实参。
// 原始指针若指向编译器生成的 Sim ABI 目标（@export 函数或 Sim 函数指针 thunk），
// 非 str 按值参数由该目标自己析构，包装层只回收原始 str；指向外部 C 函数时包装层
// 负责释放所有 Sim 拥有的按值实参。
func (g *functionGenerator) releaseABIWrapperParams(sig *types.Function, args []value, raw llvm.Value[llvm.PtrT]) error {
	needsCheck, err := g.abiWrapperNeedsTargetOwnershipCheck(sig.Params)
	if err != nil {
		return err
	}
	if !needsCheck {
		return g.releaseABIParams(sig.Params, args, false)
	}
	ownsNonStr, checked, err := g.abiRawTargetOwnsNonStr(raw, sig)
	if err != nil {
		return err
	}
	if !checked {
		return g.releaseABIParams(sig.Params, args, false)
	}
	ownsBlock := g.fn.NewBlock("abi.release.owned")
	releaseBlock := g.fn.NewBlock("abi.release")
	endBlock := g.fn.NewBlock("abi.release.end")
	g.builder.CondBr(ownsNonStr, ownsBlock, releaseBlock)
	g.builder.MoveToEnd(ownsBlock)
	if err := g.releaseABIParams(sig.Params, args, true); err != nil {
		return err
	}
	g.builder.Br(endBlock)
	g.builder.MoveToEnd(releaseBlock)
	if err := g.releaseABIParams(sig.Params, args, false); err != nil {
		return err
	}
	g.builder.Br(endBlock)
	g.builder.MoveToEnd(endBlock)
	return nil
}

func (g *functionGenerator) abiWrapperNeedsTargetOwnershipCheck(params []types.Type) (bool, error) {
	for _, param := range params {
		if abi.IsStrParamType(param) {
			continue
		}
		if _, ok := g.shared.program.DropGlue(param); ok {
			return true, nil
		}
		if g.shared.program.RequiresDrop(param) {
			return false, fmt.Errorf("internal error: missing drop glue for ABI cleanup parameter type %s", param)
		}
	}
	return false, nil
}

type abiOwnsPredicate struct {
	fn  ir.Function
	has bool
}

// collectABICallbackTargets 收集确实作为 ABI 函数指针实参传入的 Sim 函数符号，
// 避免为签名相同但从未跨 ABI 传递的函数生成 thunk 与所有权比较。
func collectABICallbackTargets(program *lir.Program) map[symbol.Key]bool {
	targets := make(map[symbol.Key]bool)
	if program == nil {
		return targets
	}
	funcs := make(map[symbol.Key]*lir.Function)
	for _, pkg := range program.Packages {
		if pkg == nil {
			continue
		}
		for _, fn := range pkg.Functions {
			if fn != nil {
				funcs[fn.Symbol] = fn
			}
		}
	}
	for _, fn := range funcs {
		if fn == nil {
			continue
		}
		for _, block := range fn.Blocks {
			if block == nil {
				continue
			}
			for _, inst := range block.Insts {
				call, ok := inst.(*lir.Call)
				if !ok {
					continue
				}
				callee := funcs[call.Callee]
				if !isABIFunction(callee) {
					continue
				}
				for i, arg := range call.Args {
					if i >= len(callee.Params) {
						break
					}
					if _, ok := callee.LocalType(callee.Params[i]).(*types.Function); !ok {
						continue
					}
					if arg.Kind == lir.OperandFunction && !arg.Function.IsZero() {
						targets[arg.Function] = true
					}
				}
			}
		}
	}
	return targets
}

func (s *sharedCodegen) abiOwnershipCandidates(sig *types.Function) ([]llvm.Value[llvm.PtrT], error) {
	var candidates []llvm.Value[llvm.PtrT]
	seen := make(map[symbol.Key]bool)
	for _, fn := range s.program.Functions() {
		if fn == nil || fn.External || fn.HasEnv {
			continue
		}
		if !abiFunctionSignatureEqual(fn, sig) {
			continue
		}
		if fn.ExportSymbol == "" && !s.abiCallbackTargets[fn.Symbol] {
			continue
		}
		if seen[fn.Symbol] {
			continue
		}
		seen[fn.Symbol] = true
		if fn.ExportSymbol != "" {
			llvmFn, _, err := s.functionLLVM(fn.Symbol)
			if err != nil {
				return nil, err
			}
			ptr, err := functionPointer(llvmFn)
			if err != nil {
				return nil, err
			}
			candidates = append(candidates, ptr)
			continue
		}
		// 普通 Sim 函数作为 C 回调时通过确定性 linkonce_odr ABI thunk 暴露；
		// 在当前模块也生成同符号 thunk，确保跨包传入的原始函数指针可被识别。
		thunk, err := s.ensureABIThunk(fn)
		if err != nil {
			return nil, err
		}
		ptr, err := functionPointer(thunk)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, ptr)
	}
	return candidates, nil
}

// ensureABIOwnershipPredicate 按模块+函数签名缓存所有权判定函数，
// 避免每个包装层重复扫描程序函数或重复构建比较链。
func (s *sharedCodegen) ensureABIOwnershipPredicate(sig *types.Function) (ir.Function, bool, error) {
	if sig == nil {
		return ir.Function{}, false, nil
	}
	key := types.Key(sig)
	if pred, ok := s.abiOwnsPredicates[key]; ok {
		return pred.fn, pred.has, nil
	}
	candidates, err := s.abiOwnershipCandidates(sig)
	if err != nil {
		return ir.Function{}, false, err
	}
	if len(candidates) == 0 {
		s.abiOwnsPredicates[key] = abiOwnsPredicate{has: false}
		return ir.Function{}, false, nil
	}
	name := fmt.Sprintf("_sim_abi_owns_%d", s.abiOwnsCounter)
	s.abiOwnsCounter++
	fnType := s.ctx.Fn(s.ctx.Int(1), []llvm.AnyType{s.ctx.Ptr(0)}, false)
	fn := s.module.NewFunction(name, fnType)
	fn.SetLinkage(llvm.LinkageInternal)
	saved := s.builder.SaveInsertPoint()
	s.builder.MoveToEnd(fn.NewBlock("entry"))
	raw := fn.Param(0).Dyn()
	var owns llvm.Value[llvm.IntT]
	for i, candidate := range candidates {
		match := s.builder.ICmp(llvm.IntEQ, raw, candidate.Dyn(), "")
		if i == 0 {
			owns = match
		} else {
			owns = s.builder.Or(owns, match, "")
		}
	}
	s.builder.Ret(owns)
	s.builder.RestoreInsertPoint(saved)
	s.abiOwnsPredicates[key] = abiOwnsPredicate{fn: fn, has: true}
	return fn, true, nil
}

func (g *functionGenerator) abiRawTargetOwnsNonStr(raw llvm.Value[llvm.PtrT], sig *types.Function) (llvm.Value[llvm.IntT], bool, error) {
	pred, has, err := g.shared.ensureABIOwnershipPredicate(sig)
	if err != nil || !has {
		return llvm.Value[llvm.IntT]{}, false, err
	}
	call := g.builder.Call[llvm.IntT](pred, []llvm.AnyValue{raw.Dyn()}, "abi.owns")
	return call.Value, true, nil
}

func abiFunctionSignatureEqual(fn *lir.Function, sig *types.Function) bool {
	if fn == nil || sig == nil || len(fn.Params) != len(sig.Params) {
		return false
	}
	for i, id := range fn.Params {
		if !types.Equal(fn.LocalType(id), sig.Params[i]) {
			return false
		}
	}
	return types.Equal(functionResult(fn), sig.Result)
}

// releaseABIParams 在 ABI 适配/包装层转发返回后释放仍由 Sim 调用方拥有的按值实参。
// @import C 目标与原始 C 回调不接管所有权；@export 目标自己释放非 str 按值参数，
// 而 str 目标只接收并析构深拷贝，原始值仍由调用方释放。
func (g *functionGenerator) releaseABIParams(params []types.Type, args []value, targetIsExport bool) error {
	for i := len(params) - 1; i >= 0; i-- {
		if i >= len(args) {
			continue
		}
		param := params[i]
		if !abi.CallerRetainsByValueParam(targetIsExport, param) {
			continue
		}
		if err := g.releaseABIParamValue(param, args[i], fmt.Sprintf("abi.arg%d", i)); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) releaseABIParamValue(param types.Type, v value, name string) error {
	if abi.IsStrParamType(param) {
		return g.releaseOwnedStringValue(v, name)
	}
	sym, ok := g.shared.program.DropGlue(param)
	if !ok {
		if g.shared.program.RequiresDrop(param) {
			return fmt.Errorf("internal error: missing drop glue for ABI cleanup parameter type %s", param)
		}
		return nil
	}
	dropFn, _, err := g.shared.functionLLVM(sym)
	if err != nil {
		return err
	}
	llvmType, err := llvmTypeOf(g.ctx, g.layout, g.shared.tctx, param)
	if err != nil {
		return err
	}
	slot := g.entryAlloca(llvmType, name+".slot")
	g.builder.Store(v, slot)
	g.builder.Call[llvm.VoidT](dropFn, []llvm.AnyValue{slot.Dyn()}, "")
	return nil
}

// abiRawFunctionPointerToValue 把 C 函数指针参数包装成 Sim 函数值。
// 函数值第二节指向堆上的 {env drop, raw C pointer} 环境块，可安全逃逸到 ABI 调用返回之后；
// 析构路径调用 env drop 释放堆环境，wrapper 从该环境块读取原始 C 函数指针。
func (g *functionGenerator) abiRawFunctionPointerToValue(raw value, sig *types.Function) (value, error) {
	wrapper, err := g.shared.ensureABIWrapper(sig)
	if err != nil {
		return value{}, err
	}
	codePtr, err := functionPointer(wrapper)
	if err != nil {
		return value{}, err
	}
	envDrop, err := functionPointer(g.shared.ensureABICallbackEnvDrop())
	if err != nil {
		return value{}, err
	}
	allocFn, err := g.shared.runtime.AllocChecked()
	if err != nil {
		return value{}, err
	}
	envStruct := abiCallbackEnvType(g.ctx)
	sizeValue := g.ctx.ConstInt(g.ctx.Int(64), g.layout.StoreSizeOfType(envStruct))
	envPtr := g.builder.Call[llvm.PtrT](allocFn, []llvm.AnyValue{sizeValue.Dyn()}, "cb.env.alloc").Value
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	dropField := g.builder.GEP(envStruct, envPtr, []llvm.ValueRef[llvm.IntT]{zero, zero}, "cb.env.drop.addr")
	g.builder.Store(envDrop.Dyn(), dropField)
	rawField := g.builder.GEP(envStruct, envPtr, []llvm.ValueRef[llvm.IntT]{zero, one}, "cb.env.raw.addr")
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
	agg = g.builder.InsertValue[llvm.DynT](agg, envPtr.Dyn(), []uint32{1}, "cb.env.ptr")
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
