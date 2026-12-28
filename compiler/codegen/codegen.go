package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type value = llvm.Value[llvm.DynT]

// Generate 将 HIR 降低到 module 中，并验证生成的 LLVM 模块。
// 调用方拥有 ctx 和 module，并负责在生成前把目标布局应用到 module。
func Generate(ctx *llvm.Context, module *ir.Module, program *hir.Program) error {
	layout := module.DataLayout()
	defer layout.Close()
	functionsHir := programFunctions(program)
	symbols := make(map[string]bool, len(functionsHir))
	for _, fn := range functionsHir {
		sym := functionSymbol(fn)
		if symbols[sym] {
			return fmt.Errorf("duplicate function %q reached codegen", fn.Name)
		}
		symbols[sym] = true
	}
	mainHir := program.Main
	if mainHir == nil {
		return fmt.Errorf("missing main function reached codegen")
	}
	trapIntrinsic, ok := ir.FindIntrinsic("llvm.trap")
	if !ok {
		return fmt.Errorf("LLVM intrinsic llvm.trap not found")
	}

	builder := ir.NewBuilder(ctx)
	closed := false
	defer func() {
		if !closed {
			_ = builder.Close()
		}
	}()
	functions := make(map[*hir.Function]ir.Function, len(functionsHir))

	// 先声明全部函数，支持任意顺序的前向调用。
	for _, fn := range functionsHir {
		paramTypes := make([]llvm.AnyType, len(fn.Params))
		for i, param := range fn.Params {
			t, err := llvmTypeOf(ctx, layout, param.Local.Type)
			if err != nil {
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			paramTypes[i] = t
		}
		resultType := functionResult(fn)
		retType, err := llvmTypeOf(ctx, layout, resultType)
		if err != nil {
			return fmt.Errorf("function %s return type: %w", fn.Name, err)
		}
		fnType := ctx.Fn(retType, paramTypes, false)
		llvmFn := module.NewFunction(functionSymbol(fn), fnType)
		if fn.External || fn.ExportSymbol != "" {
			llvmFn.SetLinkage(llvm.LinkageExternal)
		} else {
			llvmFn.SetLinkage(llvm.LinkageInternal)
		}
		functions[fn] = llvmFn
	}

	stringCounter := 0
	for _, fn := range functionsHir {
		if fn.External {
			continue
		}
		llvmFn := functions[fn]
		builder.MoveToEnd(llvmFn.NewBlock("entry"))

		gen := &functionGenerator{
			ctx:           ctx,
			builder:       builder,
			module:        module,
			fn:            llvmFn,
			fnHir:         fn,
			functions:     functions,
			resultType:    functionResult(fn),
			trapIntrinsic: trapIntrinsic,
			slots:         make(map[*hir.Local]ir.Alloca),
			stringCounter: &stringCounter,
			layout:        layout,
		}
		for i, param := range fn.Params {
			t, err := llvmTypeOf(ctx, layout, param.Local.Type)
			if err != nil {
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			slot := builder.Alloca(t, param.Local.Name)
			gen.slots[param.Local] = slot
			builder.Store(llvmFn.Param(uint(i)).Dyn(), slot)
		}
		if err := gen.functionBody(fn.Body); err != nil {
			return fmt.Errorf("function %s: %w", fn.Name, err)
		}
	}

	mainFn, ok := functions[mainHir]
	if !ok {
		return fmt.Errorf("main function has no declaration")
	}
	i32 := ctx.Int(32)
	ptr := ctx.Ptr(0)
	entryType := ctx.Fn(i32, []llvm.AnyType{i32, ptr, ptr}, false)
	entry := module.NewFunction("main", entryType)
	builder.MoveToEnd(entry.NewBlock("entry"))
	builder.Call[llvm.VoidT](mainFn, nil, "")
	builder.Ret(ctx.ConstInt(i32, 0))

	if err := builder.Close(); err != nil {
		return err
	}
	closed = true
	return module.Verify()
}

// valueInt 是 llvm.Value[llvm.IntT] 的零值简写，用于错误返回。
type valueInt = llvm.Value[llvm.IntT]

func programFunctions(program *hir.Program) []*hir.Function {
	var functions []*hir.Function
	for _, pkg := range program.Packages {
		functions = append(functions, pkg.Functions...)
	}
	return functions
}

func functionSymbol(fn *hir.Function) string {
	if fn.External && fn.ImportSymbol != "" {
		return fn.ImportSymbol
	}
	if fn.ExportSymbol != "" {
		return fn.ExportSymbol
	}
	return mangle.FunctionSymbol(fn)
}
