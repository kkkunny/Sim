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
	trapIntrinsic, ok := ir.FindIntrinsic("llvm.trap")
	if !ok {
		return fmt.Errorf("LLVM intrinsic llvm.trap not found")
	}

	builder := ir.NewBuilder(ctx)
	functions := make(map[string]ir.Function, len(pkg.Functions))
	llvmFunctions := make(map[string]ir.Function, len(pkg.Functions))

	// 先声明全部函数，支持任意顺序的前向调用。
	for _, fn := range pkg.Functions {
		paramTypes := make([]llvm.AnyType, len(fn.Params))
		for i, param := range fn.Params {
			t, err := scalarTypeOf(ctx, param.Local.Type)
			if err != nil {
				_ = builder.Close()
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			paramTypes[i] = t
		}
		resultType := functionResult(fn)
		var retType llvm.AnyType = ctx.Void()
		if !types.Equal(resultType, types.UnitType) {
			t, err := scalarTypeOf(ctx, resultType)
			if err != nil {
				_ = builder.Close()
				return fmt.Errorf("function %s return type: %w", fn.Name, err)
			}
			retType = t
		}
		fnType := ctx.Fn(retType, paramTypes, false)
		llvmFn := module.NewFunction(symbolName(fn.Name), fnType)
		llvmFn.SetLinkage(llvm.LinkageInternal)
		functions[fn.Name] = llvmFn
		llvmFunctions[fn.Name] = llvmFn
	}

	for _, fn := range pkg.Functions {
		llvmFn := functions[fn.Name]
		builder.MoveToEnd(llvmFn.NewBlock("entry"))

		gen := &functionGenerator{
			ctx:           ctx,
			builder:       builder,
			module:        module,
			fn:            llvmFn,
			fnHir:         fn,
			functions:     llvmFunctions,
			resultType:    functionResult(fn),
			trapIntrinsic: trapIntrinsic,
			slots:         make(map[*hir.Local]ir.Alloca),
		}
		for i, param := range fn.Params {
			llvmType, err := scalarTypeOf(ctx, param.Local.Type)
			if err != nil {
				_ = builder.Close()
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			slot := builder.Alloca(llvmType, param.Local.Name)
			gen.slots[param.Local] = slot
			builder.Store(llvmFn.ParamAs[llvm.IntT](uint(i)), slot)
		}
		if err := gen.functionBody(fn.Body); err != nil {
			_ = builder.Close()
			return fmt.Errorf("function %s: %w", fn.Name, err)
		}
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

type loopContext struct {
	breakBlock    ir.Block
	continueBlock ir.Block
	resultSlot    ir.Alloca
	resultType    types.Type
}

type functionGenerator struct {
	ctx           *llvm.Context
	builder       *ir.Builder
	module        *ir.Module
	fn            ir.Function
	fnHir         *hir.Function
	functions     map[string]ir.Function
	resultType    types.Type
	trapIntrinsic ir.Intrinsic
	slots         map[*hir.Local]ir.Alloca

	trapBlock    ir.Block
	hasTrapBlock bool
	term         bool
	loops        []loopContext
}

func functionResult(fn *hir.Function) types.Type {
	if fn.Result == nil {
		return types.UnitType
	}
	return fn.Result
}

func (g *functionGenerator) functionBody(block *hir.Block) error {
	value, hasValue, err := g.blockValue(block)
	if err != nil {
		return err
	}
	if g.term {
		return nil
	}
	if !types.Equal(g.resultType, types.UnitType) {
		if !hasValue {
			return fmt.Errorf("function body does not return %s", g.resultType)
		}
		g.builder.Ret(value)
		g.term = true
		return nil
	}
	g.builder.RetVoid()
	g.term = true
	return nil
}

func (g *functionGenerator) blockValue(block *hir.Block) (llvm.Value[llvm.IntT], bool, error) {
	stmts := block.Stmts
	for i, stmt := range stmts {
		if g.term {
			return llvm.Value[llvm.IntT]{}, false, nil
		}
		if i == len(stmts)-1 {
			switch s := stmt.(type) {
			case *hir.ExprStmt:
				return g.expr(s.Value)
			case *hir.BlockStmt:
				return g.blockValue(s.Block)
			}
		}
		if err := g.stmt(stmt); err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
	}
	return llvm.Value[llvm.IntT]{}, false, nil
}

func (g *functionGenerator) block(block *hir.Block) error {
	for _, stmt := range block.Stmts {
		if g.term {
			break
		}
		if err := g.stmt(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) stmt(stmt hir.Stmt) error {
	if g.term {
		return nil
	}
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		return g.block(s.Block)
	case *hir.ContinueStmt:
		if len(g.loops) == 0 {
			return fmt.Errorf("continue outside loop reached codegen")
		}
		loop := g.loops[len(g.loops)-1]
		g.builder.Br(loop.continueBlock)
		g.term = true
		return nil
	case *hir.BreakStmt:
		if len(g.loops) == 0 {
			return fmt.Errorf("break outside loop reached codegen")
		}
		loop := g.loops[len(g.loops)-1]
		hasResult := loop.resultType != nil && !types.Equal(loop.resultType, types.UnitType) && !types.IsNever(loop.resultType)
		if s.Value != nil {
			value, hasValue, err := g.expr(s.Value)
			if err != nil {
				return err
			}
			if g.term {
				return nil
			}
			if hasResult {
				if !hasValue {
					return fmt.Errorf("break value has no value")
				}
				g.builder.Store(value, loop.resultSlot)
			}
		} else if hasResult {
			return fmt.Errorf("infinite loop result requires break value")
		}
		g.builder.Br(loop.breakBlock)
		g.term = true
		return nil
	case *hir.ReturnStmt:
		if s.Value == nil {
			g.builder.RetVoid()
			g.term = true
			return nil
		}
		value, hasValue, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		if g.term {
			return nil
		}
		if !hasValue {
			g.builder.RetVoid()
		} else {
			g.builder.Ret(value)
		}
		g.term = true
		return nil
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
		if g.term {
			return llvm.Value[llvm.IntT]{}, false, nil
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
	case *hir.LogicalExpr:
		return g.logical(e)
	case *hir.BlockExpr:
		return g.blockValue(e.Block)
	case *hir.IfExpr:
		return g.ifExpr(e)
	case *hir.ForExpr:
		return g.forExpr(e)
	case *hir.BinaryExpr:
		left, hasLeft, err := g.expr(e.Left)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if g.term {
			return llvm.Value[llvm.IntT]{}, false, nil
		}
		if !hasLeft {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("binary expression left operand has no value")
		}
		right, hasRight, err := g.expr(e.Right)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if g.term {
			return llvm.Value[llvm.IntT]{}, false, nil
		}
		if !hasRight {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("binary expression right operand has no value")
		}
		result, err := g.binary(e, left, right)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		return result, true, nil
	case *hir.UnaryExpr:
		operand, hasOperand, err := g.expr(e.Operand)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if g.term {
			return llvm.Value[llvm.IntT]{}, false, nil
		}
		if !hasOperand {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("unary expression operand has no value")
		}
		result, err := g.unary(e, operand)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		return result, true, nil
	case *hir.CallExpr:
		if e.Type == nil {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("call to %s has no result type", e.Callee.Name)
		}
		args := make([]llvm.AnyValue, len(e.Args))
		for i, arg := range e.Args {
			value, hasValue, err := g.expr(arg)
			if err != nil {
				return llvm.Value[llvm.IntT]{}, false, err
			}
			if g.term {
				return llvm.Value[llvm.IntT]{}, false, nil
			}
			if !hasValue {
				return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("call argument %d has no value", i)
			}
			args[i] = value
		}
		callee, ok := g.functions[e.Callee.Name]
		if !ok {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("function %s has no declaration", e.Callee.Name)
		}
		if types.Equal(e.Type, types.UnitType) {
			g.builder.Call[llvm.VoidT](callee, args, "")
			return llvm.Value[llvm.IntT]{}, false, nil
		}
		call := g.builder.Call[llvm.IntT](callee, args, "")
		return call.Value, true, nil
	default:
		return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("unsupported expression %T", expr)
	}
}

func (g *functionGenerator) binary(expr *hir.BinaryExpr, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	switch expr.Op {
	case hir.Eq, hir.Ne, hir.Lt, hir.Le, hir.Gt, hir.Ge:
		return g.compare(expr, left, right)
	}
	t, ok := expr.Type.(types.Int)
	if !ok {
		return llvm.Value[llvm.IntT]{}, fmt.Errorf("operator %s is not implemented for %s", expr.Op, expr.Type)
	}
	switch expr.Op {
	case hir.Add:
		result := g.builder.Add(left, right, "")
		var overflow llvm.Value[llvm.IntT]
		if t.Signed {
			overflow = g.signedAddOverflow(t, left, right, result)
		} else {
			overflow = g.builder.ICmp(llvm.IntULT, result, left, "")
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		return result, nil
	case hir.Sub:
		result := g.builder.Sub(left, right, "")
		var overflow llvm.Value[llvm.IntT]
		if t.Signed {
			overflow = g.signedSubOverflow(t, left, right, result)
		} else {
			overflow = g.builder.ICmp(llvm.IntULT, left, right, "")
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		return result, nil
	case hir.Mul:
		result, overflow, err := g.mulWithOverflow(t, left, right)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		return result, nil
	case hir.Div, hir.Rem:
		return g.divRem(expr, left, right)
	case hir.BitAnd:
		return g.builder.And(left, right, ""), nil
	case hir.BitOr:
		return g.builder.Or(left, right, ""), nil
	case hir.BitXor:
		return g.builder.Xor(left, right, ""), nil
	case hir.Shl, hir.Shr:
		return g.shift(t, expr.Op, left, right)
	default:
		panic("unsupported binary operator " + expr.Op.String())
	}
}

func (g *functionGenerator) forExpr(expr *hir.ForExpr) (llvm.Value[llvm.IntT], bool, error) {
	if !expr.Infinite {
		endBlock := g.fn.NewBlock("for.end")
		condBlock := g.fn.NewBlock("for.cond")
		bodyBlock := g.fn.NewBlock("for.body")
		g.builder.Br(condBlock)

		g.builder.MoveToEnd(condBlock)
		g.term = false
		cond, hasCond, err := g.expr(expr.Cond)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if !hasCond {
			return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("for condition has no value")
		}
		g.builder.CondBr(cond, bodyBlock, endBlock)

		g.builder.MoveToEnd(bodyBlock)
		g.term = false
		g.loops = append(g.loops, loopContext{
			breakBlock:    endBlock,
			continueBlock: condBlock,
			resultType:    types.UnitType,
		})
		err = g.block(expr.Body)
		g.loops = g.loops[:len(g.loops)-1]
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		if !g.term {
			g.builder.Br(condBlock)
		}

		g.builder.MoveToEnd(endBlock)
		g.term = false
		return llvm.Value[llvm.IntT]{}, false, nil
	}

	endBlock := g.fn.NewBlock("for.end")
	bodyBlock := g.fn.NewBlock("for.body")
	var resultSlot ir.Alloca
	var resultLLVMType llvm.IntType
	var err error
	if !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type) {
		resultLLVMType, err = g.scalarType(expr.Type)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		resultSlot = g.builder.Alloca(resultLLVMType, "for.result")
	}
	g.builder.Br(bodyBlock)

	g.builder.MoveToEnd(bodyBlock)
	g.term = false
	g.loops = append(g.loops, loopContext{
		breakBlock:    endBlock,
		continueBlock: bodyBlock,
		resultSlot:    resultSlot,
		resultType:    expr.Type,
	})
	err = g.block(expr.Body)
	g.loops = g.loops[:len(g.loops)-1]
	if err != nil {
		return llvm.Value[llvm.IntT]{}, false, err
	}
	if !g.term {
		g.builder.Br(bodyBlock)
	}

	g.builder.MoveToEnd(endBlock)
	g.term = false
	if !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type) {
		loaded := g.builder.Load(resultSlot, resultLLVMType, "for.value")
		return loaded.Value, true, nil
	}
	return llvm.Value[llvm.IntT]{}, false, nil
}

func (g *functionGenerator) ifExpr(expr *hir.IfExpr) (llvm.Value[llvm.IntT], bool, error) {
	cond, hasCond, err := g.expr(expr.Cond)
	if err != nil {
		return llvm.Value[llvm.IntT]{}, false, err
	}
	if g.term {
		return llvm.Value[llvm.IntT]{}, false, nil
	}
	if !hasCond {
		return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("if condition has no value")
	}

	thenBlock := g.fn.NewBlock("if.then")
	var elseBlock ir.Block
	if expr.Else != nil {
		elseBlock = g.fn.NewBlock("if.else")
	}
	mergeBlock := g.fn.NewBlock("if.merge")
	if expr.Else == nil {
		elseBlock = mergeBlock
	}

	needValue := !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type)
	var resultSlot ir.Alloca
	var resultLLVMType llvm.IntType
	if needValue {
		resultLLVMType, err = g.scalarType(expr.Type)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		resultSlot = g.builder.Alloca(resultLLVMType, "if.result")
	}

	g.builder.CondBr(cond, thenBlock, elseBlock)

	g.builder.MoveToEnd(thenBlock)
	g.term = false
	thenValue, thenHas, err := g.blockValue(expr.Then)
	if err != nil {
		return llvm.Value[llvm.IntT]{}, false, err
	}
	thenTerm := g.term
	if !thenTerm {
		if needValue {
			if !thenHas {
				return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("if then branch has no value")
			}
			g.builder.Store(thenValue, resultSlot)
		}
		g.builder.Br(mergeBlock)
	}

	elseTerm := false
	if expr.Else != nil {
		g.builder.MoveToEnd(elseBlock)
		g.term = false
		elseValue, elseHas, err := g.expr(expr.Else)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, false, err
		}
		elseTerm = g.term
		if !elseTerm {
			if needValue {
				if !elseHas {
					return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("if else branch has no value")
				}
				g.builder.Store(elseValue, resultSlot)
			}
			g.builder.Br(mergeBlock)
		}
	}

	g.builder.MoveToEnd(mergeBlock)
	if thenTerm && elseTerm {
		g.builder.Unreachable()
		g.term = true
		return llvm.Value[llvm.IntT]{}, false, nil
	}
	g.term = false
	if needValue {
		loaded := g.builder.Load(resultSlot, resultLLVMType, "if.value")
		return loaded.Value, true, nil
	}
	return llvm.Value[llvm.IntT]{}, false, nil
}

func (g *functionGenerator) logical(expr *hir.LogicalExpr) (llvm.Value[llvm.IntT], bool, error) {
	left, hasLeft, err := g.expr(expr.Left)
	if err != nil {
		return llvm.Value[llvm.IntT]{}, false, err
	}
	if !hasLeft {
		return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("logical left operand has no value")
	}
	i1 := g.ctx.Int(1)
	slot := g.builder.Alloca(i1, "logical")
	g.builder.Store(left, slot)

	rhsBlock := g.fn.NewBlock("logical.rhs")
	mergeBlock := g.fn.NewBlock("logical.merge")
	if expr.Op == hir.LogicalAnd {
		g.builder.CondBr(left, rhsBlock, mergeBlock)
	} else {
		g.builder.CondBr(left, mergeBlock, rhsBlock)
	}

	g.builder.MoveToEnd(rhsBlock)
	right, hasRight, err := g.expr(expr.Right)
	if err != nil {
		return llvm.Value[llvm.IntT]{}, false, err
	}
	if !hasRight {
		return llvm.Value[llvm.IntT]{}, false, fmt.Errorf("logical right operand has no value")
	}
	g.builder.Store(right, slot)
	g.builder.Br(mergeBlock)

	g.builder.MoveToEnd(mergeBlock)
	result := g.builder.Load(slot, i1, "logical.result")
	return result.Value, true, nil
}

func (g *functionGenerator) compare(expr *hir.BinaryExpr, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	signed := false
	switch t := expr.OperandType.(type) {
	case types.Int:
		signed = t.Signed
	case types.Bool:
		signed = false
	default:
		return llvm.Value[llvm.IntT]{}, fmt.Errorf("comparison %s is not implemented for %s", expr.Op, expr.OperandType)
	}
	var pred llvm.IntPred
	switch expr.Op {
	case hir.Eq:
		pred = llvm.IntEQ
	case hir.Ne:
		pred = llvm.IntNE
	case hir.Lt:
		if signed {
			pred = llvm.IntSLT
		} else {
			pred = llvm.IntULT
		}
	case hir.Le:
		if signed {
			pred = llvm.IntSLE
		} else {
			pred = llvm.IntULE
		}
	case hir.Gt:
		if signed {
			pred = llvm.IntSGT
		} else {
			pred = llvm.IntUGT
		}
	case hir.Ge:
		if signed {
			pred = llvm.IntSGE
		} else {
			pred = llvm.IntUGE
		}
	default:
		return llvm.Value[llvm.IntT]{}, fmt.Errorf("unsupported comparison %s", expr.Op)
	}
	return g.builder.ICmp(pred, left, right, ""), nil
}

func (g *functionGenerator) unary(expr *hir.UnaryExpr, operand llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	switch expr.Op {
	case hir.Pos:
		return operand, nil
	case hir.Not:
		return g.builder.Xor(operand, g.ctx.ConstBool(true), ""), nil
	case hir.Neg:
		t, ok := expr.Type.(types.Int)
		if !ok {
			return llvm.Value[llvm.IntT]{}, fmt.Errorf("unary '-' on non-integer type %s", expr.Type)
		}
		result := g.builder.Neg(operand, "")
		var overflow llvm.Value[llvm.IntT]
		if t.Signed {
			overflow = g.builder.ICmp(llvm.IntEQ, operand, g.intConst(t, uint64(1)<<(t.Bits-1)), "")
		} else {
			overflow = g.builder.ICmp(llvm.IntNE, operand, g.intConst(t, 0), "")
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		return result, nil
	default:
		panic("unsupported unary operator " + expr.Op.String())
	}
}

func (g *functionGenerator) signedAddOverflow(t types.Int, a, b, result llvm.Value[llvm.IntT]) llvm.Value[llvm.IntT] {
	zero := g.intConst(t, 0)
	aNeg := g.builder.ICmp(llvm.IntSLT, a, zero, "")
	bNeg := g.builder.ICmp(llvm.IntSLT, b, zero, "")
	resultNeg := g.builder.ICmp(llvm.IntSLT, result, zero, "")
	sameSign := g.builder.Not(g.builder.Xor(aNeg, bNeg, ""), "")
	signDiff := g.builder.Xor(aNeg, resultNeg, "")
	return g.builder.And(sameSign, signDiff, "")
}

func (g *functionGenerator) signedSubOverflow(t types.Int, a, b, result llvm.Value[llvm.IntT]) llvm.Value[llvm.IntT] {
	zero := g.intConst(t, 0)
	aNeg := g.builder.ICmp(llvm.IntSLT, a, zero, "")
	bNeg := g.builder.ICmp(llvm.IntSLT, b, zero, "")
	resultNeg := g.builder.ICmp(llvm.IntSLT, result, zero, "")
	operandSignDiff := g.builder.Xor(aNeg, bNeg, "")
	resultSignDiff := g.builder.Xor(aNeg, resultNeg, "")
	return g.builder.And(operandSignDiff, resultSignDiff, "")
}

func (g *functionGenerator) mulWithOverflow(t types.Int, a, b llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], llvm.Value[llvm.IntT], error) {
	op := "umul"
	if t.Signed {
		op = "smul"
	}
	name := fmt.Sprintf("llvm.%s.with.overflow.i%d", op, t.Bits)
	intrinsic, ok := ir.FindIntrinsic(name)
	if !ok {
		return llvm.Value[llvm.IntT]{}, llvm.Value[llvm.IntT]{}, fmt.Errorf("LLVM intrinsic %s not found", name)
	}
	intType := g.ctx.Int(t.Bits)
	fn, ok := intrinsic.Declaration(g.module, []llvm.AnyType{intType})
	if !ok {
		return llvm.Value[llvm.IntT]{}, llvm.Value[llvm.IntT]{}, fmt.Errorf("declare LLVM intrinsic %s", name)
	}
	call := g.builder.Call[llvm.StructT](fn, []llvm.AnyValue{a.Dyn(), b.Dyn()}, "")
	result := g.builder.ExtractValue[llvm.IntT](call.Value, []uint32{0}, "")
	overflow := g.builder.ExtractValue[llvm.IntT](call.Value, []uint32{1}, "")
	return result, overflow, nil
}

func (g *functionGenerator) divRem(expr *hir.BinaryExpr, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	t, ok := expr.Type.(types.Int)
	if !ok {
		return llvm.Value[llvm.IntT]{}, fmt.Errorf("division is not implemented for %s", expr.Type)
	}
	zero := g.intConst(t, 0)
	rightZero := g.builder.ICmp(llvm.IntEQ, right, zero, "")
	if !t.Signed {
		if err := g.branchOnTrap(rightZero); err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		if expr.Op == hir.Div {
			return g.builder.UDiv(left, right, ""), nil
		}
		return g.builder.URem(left, right, ""), nil
	}

	minValue := g.intConst(t, uint64(1)<<(t.Bits-1))
	negOne := g.intConst(t, ^uint64(0))
	leftMin := g.builder.ICmp(llvm.IntEQ, left, minValue, "")
	rightNegOne := g.builder.ICmp(llvm.IntEQ, right, negOne, "")
	overflowPair := g.builder.And(leftMin, rightNegOne, "")
	if expr.Op == hir.Div {
		cond := g.builder.Or(rightZero, overflowPair, "")
		if err := g.branchOnTrap(cond); err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		return g.builder.SDiv(left, right, ""), nil
	}

	if err := g.branchOnTrap(rightZero); err != nil {
		return llvm.Value[llvm.IntT]{}, err
	}
	// LLVM 的 srem 对最小值 % -1 是未定义行为；数学结果为 0，单独规避该组合。
	safeRight := g.builder.Select(overflowPair, g.intConst(t, 1), right, "")
	rem := g.builder.SRem(left, safeRight, "")
	return g.builder.Select(overflowPair, zero, rem, ""), nil
}

func (g *functionGenerator) shift(t types.Int, op hir.BinaryOp, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	tooLarge := g.builder.ICmp(llvm.IntUGE, right, g.intConst(t, uint64(t.Bits)), "")
	if err := g.branchOnTrap(tooLarge); err != nil {
		return llvm.Value[llvm.IntT]{}, err
	}
	if op == hir.Shl {
		return g.builder.Shl(left, right, ""), nil
	}
	if t.Signed {
		return g.builder.AShr(left, right, ""), nil
	}
	return g.builder.LShr(left, right, ""), nil
}

func (g *functionGenerator) branchOnTrap(cond llvm.ValueRef[llvm.IntT]) error {
	var trapFn ir.Function
	first := !g.hasTrapBlock
	if first {
		fn, ok := g.trapIntrinsic.Declaration(g.module, nil)
		if !ok {
			return fmt.Errorf("declare llvm.trap intrinsic")
		}
		trapFn = fn
		g.trapBlock = g.fn.NewBlock("trap")
		g.hasTrapBlock = true
	}
	cont := g.fn.NewBlock("cont")
	g.builder.CondBr(cond, g.trapBlock, cont)
	if first {
		g.builder.MoveToEnd(g.trapBlock)
		g.builder.Call[llvm.VoidT](trapFn, nil, "")
		g.builder.Unreachable()
	}
	g.builder.MoveToEnd(cont)
	return nil
}

func (g *functionGenerator) intConst(t types.Int, value uint64) llvm.Value[llvm.IntT] {
	return g.ctx.ConstInt(g.ctx.Int(t.Bits), value).Value
}

func (g *functionGenerator) scalarType(t types.Type) (llvm.IntType, error) {
	return scalarTypeOf(g.ctx, t)
}

func scalarTypeOf(ctx *llvm.Context, t types.Type) (llvm.IntType, error) {
	switch t := t.(type) {
	case types.Bool:
		return ctx.Int(1), nil
	case types.Int:
		return ctx.Int(t.Bits), nil
	default:
		return llvm.IntType{}, fmt.Errorf("type %s is not a scalar value type", t)
	}
}

// symbolName 为 Sim 顶层函数生成模块内部符号名，避免与入口或宿主符号冲突。
func symbolName(name string) string {
	return "_sim_fn_" + hex.EncodeToString([]byte(name))
}
