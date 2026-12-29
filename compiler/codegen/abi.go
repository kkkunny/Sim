package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func isABIFunction(fn *hir.Function) bool {
	return fn != nil && (fn.External || fn.ExportSymbol != "")
}

// abiLLVMTypeOf 返回类型在 C ABI 边界上的 LLVM 表示。
func abiLLVMTypeOf(ctx *llvm.Context, layout *llvm.DataLayout, t types.Type) (llvm.AnyType, error) {
	switch t := t.(type) {
	case *types.Function:
		return ctx.Ptr(0), nil
	default:
		return llvmTypeOf(ctx, layout, t)
	}
}

type abiWrapperJob struct {
	fn  ir.Function
	sig *types.Function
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

// ensureABIWrapper 生成 env-first 的 Sim 函数值适配体，用于把 C 函数指针包装为 Sim 函数值：
// wrapper(env, args...) 以 env 作为原始 C 函数指针按 C ABI 调用。
func (s *sharedCodegen) ensureABIWrapper(sig *types.Function) (ir.Function, error) {
	if sig == nil {
		return ir.Function{}, fmt.Errorf("missing ABI callback signature")
	}
	key := sig.String()
	if fn, ok := s.abiWrappers[key]; ok {
		return fn, nil
	}
	paramTypes := make([]llvm.AnyType, 0, len(sig.Params)+1)
	paramTypes = append(paramTypes, s.ctx.Ptr(0))
	for i, param := range sig.Params {
		t, err := llvmTypeOf(s.ctx, s.layout, param)
		if err != nil {
			return ir.Function{}, fmt.Errorf("callback parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	retType, err := llvmTypeOf(s.ctx, s.layout, sig.Result)
	if err != nil {
		return ir.Function{}, fmt.Errorf("callback return type: %w", err)
	}
	name := fmt.Sprintf("_sim_abi_cb_%d", s.abiWrapperCounter)
	s.abiWrapperCounter++
	fn := s.module.NewFunction(name, s.ctx.Fn(retType, paramTypes, false))
	fn.SetLinkage(llvm.LinkageInternal)
	s.abiWrappers[key] = fn
	s.pendingABIWrappers = append(s.pendingABIWrappers, abiWrapperJob{fn: fn, sig: sig})
	return fn, nil
}

func (s *sharedCodegen) emitABIWrapper(job abiWrapperJob) error {
	s.builder.MoveToEnd(job.fn.NewBlock("entry"))
	paramTypes := make([]llvm.AnyType, len(job.sig.Params))
	args := make([]llvm.AnyValue, len(job.sig.Params))
	for i, param := range job.sig.Params {
		t, err := abiLLVMTypeOf(s.ctx, s.layout, param)
		if err != nil {
			return err
		}
		paramTypes[i] = t
		args[i] = job.fn.Param(uint(i + 1)).Dyn()
	}
	retType, err := abiLLVMTypeOf(s.ctx, s.layout, job.sig.Result)
	if err != nil {
		return err
	}
	sig := s.ctx.Fn(retType, paramTypes, false)
	envStruct := abiCallbackEnvType(s.ctx)
	zero := s.ctx.ConstInt(s.ctx.Int(32), 0).Value
	one := s.ctx.ConstInt(s.ctx.Int(32), 1).Value
	rawField := s.builder.GEP(envStruct, job.fn.ParamAs[llvm.PtrT](0), []llvm.ValueRef[llvm.IntT]{zero, one}, "cb.raw.addr")
	loaded := s.builder.Load[llvm.DynT](rawField, s.ctx.Ptr(0).DynType(), "cb.raw")
	raw, err := loaded.Value.As[llvm.PtrT]()
	if err != nil {
		return err
	}
	if types.Equal(job.sig.Result, types.UnitType) {
		s.builder.CallIndirect[llvm.VoidT](raw, sig, args, "")
		s.builder.RetVoid()
		return nil
	}
	call := s.builder.CallIndirect[llvm.DynT](raw, sig, args, "")
	s.builder.Ret(call.Value)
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
	pairType, err := llvmTypeOf(g.ctx, g.layout, sig)
	if err != nil {
		return value{}, err
	}
	agg := g.ctx.ConstZero(pairType.DynType()).Dyn()
	agg = g.builder.InsertValue[llvm.DynT](agg, codePtr.Dyn(), []uint32{0}, "cb.code")
	agg = g.builder.InsertValue[llvm.DynT](agg, envSlot.Dyn(), []uint32{1}, "cb.env.ptr")
	return agg, nil
}

// abiFunctionPointerArgument 把命名函数还原为原始 C 函数指针，用于 ABI 函数调用实参。
func (g *functionGenerator) abiFunctionPointerArgument(expr hir.Expr) (llvm.AnyValue, error) {
	fv, ok := expr.(*hir.FunctionValueExpr)
	if !ok || fv.Function == nil {
		return nil, fmt.Errorf("ABI function pointer argument is not a named function")
	}
	target, ok := g.functions[fv.Function]
	if !ok {
		return nil, fmt.Errorf("function %s has no declaration", fv.Function.Name)
	}
	ptr, err := functionPointer(target)
	if err != nil {
		return nil, err
	}
	return ptr.Dyn(), nil
}
