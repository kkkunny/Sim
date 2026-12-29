package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) functionValueExpr(e *hir.FunctionValueExpr) (value, bool, error) {
	if e.Target.IsZero() {
		return value{}, false, fmt.Errorf("function value has no target")
	}
	if e.Type == nil {
		return value{}, false, fmt.Errorf("function value has no type")
	}
	targetFn, ok := g.shared.symbols.Function(e.Target)
	if !ok || targetFn == nil {
		return value{}, false, fmt.Errorf("function %s has no declaration", e.Target)
	}
	target, ok := g.functions[e.Target]
	if !ok {
		return value{}, false, fmt.Errorf("function %s has no declaration", e.Target)
	}
	if !targetFn.HiddenEnv {
		adapter, err := g.shared.ensureAdapter(targetFn)
		if err != nil {
			return value{}, false, err
		}
		target = adapter
	}
	codePtr, err := functionPointer(target)
	if err != nil {
		return value{}, false, err
	}
	pairType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.Type)
	if err != nil {
		return value{}, false, err
	}
	agg := g.ctx.ConstZero(pairType.DynType()).Dyn()
	agg = g.builder.InsertValue[llvm.DynT](agg, codePtr.Dyn(), []uint32{0}, "fn.code")
	env := g.ctx.ConstNull(g.ctx.Ptr(0))
	agg = g.builder.InsertValue[llvm.DynT](agg, env.Dyn(), []uint32{1}, "fn.env")
	return agg, true, nil
}

func (g *functionGenerator) callValue(e *hir.CallExpr) (value, bool, error) {
	if e.CalleeType == nil {
		return value{}, false, fmt.Errorf("indirect call has no function type")
	}
	calleeValue, hasCallee, err := g.expr(e.CalleeValue)
	if err != nil {
		return value{}, false, err
	}
	if g.term {
		return value{}, false, nil
	}
	if !hasCallee {
		return value{}, false, fmt.Errorf("call callee has no value")
	}
	codePtr := g.builder.ExtractValue[llvm.PtrT](calleeValue, []uint32{0}, "fn.code")
	envPtr := g.builder.ExtractValue[llvm.PtrT](calleeValue, []uint32{1}, "fn.env")

	paramTypes := make([]llvm.AnyType, 0, len(e.CalleeType.Params)+1)
	paramTypes = append(paramTypes, g.ctx.Ptr(0))
	for i, param := range e.CalleeType.Params {
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, param)
		if err != nil {
			return value{}, false, fmt.Errorf("parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	args := make([]llvm.AnyValue, 0, len(e.Args)+1)
	args = append(args, envPtr.Dyn())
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
		args = append(args, v)
	}
	unitResult := types.Equal(e.CalleeType.Result, types.UnitType)
	var retType llvm.AnyType
	if unitResult {
		retType = g.ctx.Void()
	} else {
		retType, err = llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.CalleeType.Result)
		if err != nil {
			return value{}, false, fmt.Errorf("return type: %w", err)
		}
	}
	sig := g.ctx.Fn(retType, paramTypes, false)
	if unitResult {
		g.builder.CallIndirect[llvm.VoidT](codePtr, sig, args, "")
		return value{}, false, nil
	}
	call := g.builder.CallIndirect[llvm.DynT](codePtr, sig, args, "")
	return call.Value, true, nil
}
