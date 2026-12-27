package codegen

import (
	"encoding/hex"
	"fmt"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/hir"
)

// Generate 将 HIR 降低到 module 中，并验证生成的 LLVM 模块。
// 调用方拥有 ctx 和 module，并负责在生成前把目标布局应用到 module。
func Generate(ctx *llvm.Context, module *ir.Module, pkg *hir.Package) error {
	names := make(map[string]bool, len(pkg.Functions))
	for _, fn := range pkg.Functions {
		if names[fn.Name] {
			return fmt.Errorf("duplicate function %q reached codegen", fn.Name)
		}
		names[fn.Name] = true
	}
	if !names["main"] {
		return fmt.Errorf("missing main function reached codegen")
	}

	builder := ir.NewBuilder(ctx)
	voidFnType := ctx.Fn(ctx.Void(), nil, false)
	functions := make(map[string]ir.Function, len(pkg.Functions))

	for _, fn := range pkg.Functions {
		llvmFn := module.NewFunction(symbolName(fn.Name), voidFnType)
		llvmFn.SetLinkage(llvm.LinkageInternal)
		builder.MoveToEnd(llvmFn.NewBlock("entry"))
		builder.RetVoid()
		functions[fn.Name] = llvmFn
	}

	mainFn := functions["main"]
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
	return module.Verify()
}

// symbolName 为 Sim 顶层函数生成模块内部符号名，避免与入口或宿主符号冲突。
func symbolName(name string) string {
	return "_sim_fn_" + hex.EncodeToString([]byte(name))
}
