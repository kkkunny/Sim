package codegen

import (
	"encoding/hex"
	"fmt"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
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

		gen := &functionGenerator{
			ctx:     ctx,
			builder: builder,
			slots:   make(map[*hir.Local]ir.Alloca),
		}
		if err := gen.block(fn.Body); err != nil {
			_ = builder.Close()
			return fmt.Errorf("function %s: %w", fn.Name, err)
		}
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

type functionGenerator struct {
	ctx     *llvm.Context
	builder *ir.Builder
	slots   map[*hir.Local]ir.Alloca
}

func (g *functionGenerator) block(block *hir.Block) error {
	for _, stmt := range block.Stmts {
		if err := g.stmt(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) stmt(stmt hir.Stmt) error {
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		return g.block(s.Block)
	case *hir.LetStmt:
		llvmType, err := g.scalarType(s.Local.Type)
		if err != nil {
			return err
		}
		value, hasValue, err := g.expr(s.Init)
		if err != nil {
			return err
		}
		if !hasValue {
			return fmt.Errorf("local %s initializer has no value", s.Local.Name)
		}
		slot := g.builder.Alloca(llvmType, s.Local.Name)
		g.slots[s.Local] = slot
		g.builder.Store(value, slot)
		return nil
	case *hir.ExprStmt:
		_, _, err := g.expr(s.Value)
		return err
	default:
		return fmt.Errorf("unsupported statement %T", stmt)
	}
}

func (g *functionGenerator) expr(expr hir.Expr) (llvm.Value[llvm.IntT], bool, error) {
	switch e := expr.(type) {
	case *hir.IntLit:
		i := g.ctx.Int(e.Type.Bits)
		return g.ctx.ConstInt(i, e.Value).Value, true, nil
	case *hir.BoolLit:
		i1 := g.ctx.Int(1)
		var value uint64
		if e.Value {
			value = 1
		}
		return g.ctx.ConstInt(i1, value).Value, true, nil
	case *hir.LocalRef:
		slot, ok := g.slots[e.Local]
		if !ok {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("local %s has no stack slot", e.Local.Name)
		}
		llvmType, err := g.scalarType(e.Local.Type)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		loaded := g.builder.Load(slot, llvmType, e.Local.Name)
		return loaded.Value, true, nil
	case *hir.AssignExpr:
		value, hasValue, err := g.expr(e.Value)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if !hasValue {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("assignment value has no value")
		}
		if e.Target == nil {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("assignment has no target")
		}
		slot, ok := g.slots[e.Target]
		if !ok {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("local %s has no stack slot", e.Target.Name)
		}
		g.builder.Store(value, slot)
		return llvm.Value[llvm.IntT]{}, false, nil
	case *hir.BinaryExpr:
		left, hasLeft, err := g.expr(e.Left)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if !hasLeft {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("binary expression left operand has no value")
		}
		right, hasRight, err := g.expr(e.Right)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if !hasRight {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("binary expression right operand has no value")
		}
		return g.binary(e, left, right), true, nil
	default:
		return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("unsupported expression %T", expr)
	}
}

func (g *functionGenerator) binary(expr *hir.BinaryExpr, left, right llvm.Value[llvm.IntT]) llvm.Value[llvm.IntT] {
	switch expr.Op {
	case hir.Add:
		return g.builder.Add(left, right, "")
	case hir.Sub:
		return g.builder.Sub(left, right, "")
	case hir.Mul:
		return g.builder.Mul(left, right, "")
	case hir.Div:
		if expr.Type.Signed {
			return g.builder.SDiv(left, right, "")
		}
		return g.builder.UDiv(left, right, "")
	case hir.Rem:
		if expr.Type.Signed {
			return g.builder.SRem(left, right, "")
		}
		return g.builder.URem(left, right, "")
	default:
		panic("unsupported binary operator " + expr.Op.String())
	}
}

func (g *functionGenerator) scalarType(t types.Type) (llvm.IntType, error) {
	switch t := t.(type) {
	case types.Bool:
		return g.ctx.Int(1), nil
	case types.Int:
		return g.ctx.Int(t.Bits), nil
	default:
		return llvm.IntType{}, fmt.Errorf("type %s is not a scalar value type", t)
	}
}

// symbolName 为 Sim 顶层函数生成模块内部符号名，避免与入口或宿主符号冲突。
func symbolName(name string) string {
	return "_sim_fn_" + hex.EncodeToString([]byte(name))
}
