package codegen

import (
	"encoding/hex"
	"fmt"
	"math"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
)

type value = llvm.Value[llvm.DynT]

// Generate 将 HIR 降低到 module 中，并验证生成的 LLVM 模块。
// 调用方拥有 ctx 和 module，并负责在生成前把目标布局应用到 module。
func Generate(ctx *llvm.Context, module *ir.Module, pkg *hir.Package) error {
	symbols := make(map[string]bool, len(pkg.Functions))
	for _, fn := range pkg.Functions {
		sym := functionSymbolName(fn)
		if symbols[sym] {
			return fmt.Errorf("duplicate function %q reached codegen", fn.Name)
		}
		symbols[sym] = true
	}
	var mainHir *hir.Function
	if pkg.Main != nil {
		mainHir = pkg.Main
	} else {
		for _, fn := range pkg.Functions {
			if fn.Name == "main" {
				mainHir = fn
				break
			}
		}
	}
	if mainHir == nil {
		return fmt.Errorf("missing main function reached codegen")
	}
	trapIntrinsic, ok := ir.FindIntrinsic("llvm.trap")
	if !ok {
		return fmt.Errorf("LLVM intrinsic llvm.trap not found")
	}

	builder := ir.NewBuilder(ctx)
	functions := make(map[*hir.Function]ir.Function, len(pkg.Functions))

	// 先声明全部函数，支持任意顺序的前向调用。
	for _, fn := range pkg.Functions {
		paramTypes := make([]llvm.AnyType, len(fn.Params))
		for i, param := range fn.Params {
			t, err := llvmTypeOf(ctx, param.Local.Type)
			if err != nil {
				_ = builder.Close()
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			paramTypes[i] = t
		}
		resultType := functionResult(fn)
		retType, err := llvmTypeOf(ctx, resultType)
		if err != nil {
			_ = builder.Close()
			return fmt.Errorf("function %s return type: %w", fn.Name, err)
		}
		fnType := ctx.Fn(retType, paramTypes, false)
		llvmFn := module.NewFunction(functionSymbolName(fn), fnType)
		llvmFn.SetLinkage(llvm.LinkageInternal)
		functions[fn] = llvmFn
	}

	stringCounter := 0
	for _, fn := range pkg.Functions {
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
		}
		for i, param := range fn.Params {
			t, err := llvmTypeOf(ctx, param.Local.Type)
			if err != nil {
				_ = builder.Close()
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			slot := builder.Alloca(t, param.Local.Name)
			gen.slots[param.Local] = slot
			builder.Store(llvmFn.Param(uint(i)).Dyn(), slot)
		}
		if err := gen.functionBody(fn.Body); err != nil {
			_ = builder.Close()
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
	functions     map[*hir.Function]ir.Function
	resultType    types.Type
	trapIntrinsic ir.Intrinsic
	slots         map[*hir.Local]ir.Alloca

	trapBlock     ir.Block
	hasTrapBlock  bool
	term          bool
	loops         []loopContext
	stringCounter *int
}

func functionResult(fn *hir.Function) types.Type {
	if fn.Result == nil {
		return types.UnitType
	}
	return fn.Result
}

func floatLLVMType(ctx *llvm.Context, t types.Float) llvm.FloatType {
	if t.Bits == 32 {
		return ctx.Float(llvm.FloatSingle)
	}
	return ctx.Float(llvm.FloatDouble)
}

func llvmTypeOf(ctx *llvm.Context, t types.Type) (llvm.AnyType, error) {
	switch t := t.(type) {
	case types.Bool:
		return ctx.Int(1), nil
	case types.Int:
		return ctx.Int(t.Bits), nil
	case types.Float:
		return floatLLVMType(ctx, t), nil
	case types.Str:
		return ctx.Struct([]llvm.AnyType{ctx.Ptr(0), ctx.Int(64)}, false), nil
	case *types.Tuple:
		elems := make([]llvm.AnyType, len(t.Elems))
		for i, elem := range t.Elems {
			elemType, err := llvmTypeOf(ctx, elem)
			if err != nil {
				return nil, err
			}
			elems[i] = elemType
		}
		return ctx.Struct(elems, false), nil
	case *types.Array:
		elem, err := llvmTypeOf(ctx, t.Elem)
		if err != nil {
			return nil, err
		}
		return ctx.Array(elem, t.Length), nil
	case *types.Nominal:
		return llvmTypeOf(ctx, t.Underlying)
	case types.Unit:
		return ctx.Void(), nil
	default:
		return nil, fmt.Errorf("unsupported value type %s", t)
	}
}

func mustLLVMTypes(ctx *llvm.Context, ts []types.Type) []llvm.AnyType {
	result := make([]llvm.AnyType, len(ts))
	for i, t := range ts {
		// llvmTypeOf has already been validated for tuple literals by the analyzer;
		// this helper is only used for simple element types.
		v, err := llvmTypeOf(ctx, t)
		if err != nil {
			panic(err)
		}
		result[i] = v
	}
	return result
}

func (g *functionGenerator) constValue(c *hir.Const) (value, bool, error) {
	switch c.Value.Kind {
	case hir.ConstInt:
		t, ok := types.Underlying(c.Type).(types.Int)
		if !ok {
			return value{}, false, fmt.Errorf("integer constant %s has non-integer type %s", c.Name, c.Type)
		}
		return g.ctx.ConstInt(g.ctx.Int(t.Bits), c.Value.Int).Dyn(), true, nil
	case hir.ConstBool:
		var n uint64
		if c.Value.Bool {
			n = 1
		}
		return g.ctx.ConstInt(g.ctx.Int(1), n).Dyn(), true, nil
	case hir.ConstFloat:
		t, ok := types.Underlying(c.Type).(types.Float)
		if !ok {
			return value{}, false, fmt.Errorf("float constant %s has non-float type %s", c.Name, c.Type)
		}
		return g.ctx.ConstFloat(floatLLVMType(g.ctx, t), c.Value.Float).Dyn(), true, nil
	case hir.ConstStr:
		return g.strLiteral(c.Value.Str)
	default:
		return value{}, false, fmt.Errorf("constant %s has unsupported value", c.Name)
	}
}

func (g *functionGenerator) strLiteral(s string) (value, bool, error) {
	ptrType := g.ctx.Ptr(0)
	i64 := g.ctx.Int(64)
	var ptr llvm.Value[llvm.PtrT]
	if len(s) == 0 {
		ptr = g.ctx.ConstNull(ptrType)
	} else {
		arr := g.ctx.ConstString(s, false)
		id := *g.stringCounter
		*g.stringCounter++
		glob := g.module.NewGlobalConst(fmt.Sprintf("_sim_str_%d", id), arr)
		glob.SetLinkage(llvm.LinkageInternal)
		ptr = glob.Value
	}
	lenVal := g.ctx.ConstInt(i64, uint64(len(s)))
	st := g.ctx.ConstStruct(false, ptr.Dyn(), lenVal.Dyn())
	return st.Dyn(), true, nil
}

func (g *functionGenerator) asInt(v value) (llvm.Value[llvm.IntT], error) {
	return v.As[llvm.IntT]()
}

func (g *functionGenerator) asFloat(v value) (llvm.Value[llvm.FloatT], error) {
	return v.As[llvm.FloatT]()
}

func (g *functionGenerator) functionBody(block *hir.Block) error {
	v, hasValue, err := g.blockValue(block)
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
		g.builder.Ret(v)
		g.term = true
		return nil
	}
	g.builder.RetVoid()
	g.term = true
	return nil
}

func (g *functionGenerator) blockValue(block *hir.Block) (value, bool, error) {
	stmts := block.Stmts
	for i, stmt := range stmts {
		if g.term {
			return value{}, false, nil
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
			return value{}, false, err
		}
	}
	return value{}, false, nil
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
			v, hasValue, err := g.expr(s.Value)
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
				g.builder.Store(v, loop.resultSlot)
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
		v, hasValue, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		if g.term {
			return nil
		}
		if !hasValue {
			g.builder.RetVoid()
		} else {
			g.builder.Ret(v)
		}
		g.term = true
		return nil
	case *hir.LetStmt:
		llvmType, err := llvmTypeOf(g.ctx, s.Local.Type)
		if err != nil {
			return err
		}
		v, hasValue, err := g.expr(s.Init)
		if err != nil {
			return err
		}
		if g.term {
			return nil
		}
		if !hasValue {
			return fmt.Errorf("local %s initializer has no value", s.Local.Name)
		}
		slot := g.builder.Alloca(llvmType, s.Local.Name)
		g.slots[s.Local] = slot
		g.builder.Store(v, slot)
		return nil
	case *hir.ExprStmt:
		_, _, err := g.expr(s.Value)
		return err
	default:
		return fmt.Errorf("unsupported statement %T", stmt)
	}
}

func (g *functionGenerator) expr(expr hir.Expr) (value, bool, error) {
	switch e := expr.(type) {
	case *hir.IntLit:
		i := g.ctx.Int(e.Type.Bits)
		return g.ctx.ConstInt(i, e.Value).Dyn(), true, nil
	case *hir.BoolLit:
		var v uint64
		if e.Value {
			v = 1
		}
		return g.ctx.ConstInt(g.ctx.Int(1), v).Dyn(), true, nil
	case *hir.FloatLit:
		ft := floatLLVMType(g.ctx, e.Type)
		return g.ctx.ConstFloat(ft, e.Value).Dyn(), true, nil
	case *hir.StrLit:
		return g.strLiteral(e.Value)
	case *hir.ConstRef:
		return g.constValue(e.Const)
	case *hir.LocalRef:
		slot, ok := g.slots[e.Local]
		if !ok {
			return value{}, false, fmt.Errorf("local %s has no stack slot", e.Local.Name)
		}
		t, err := llvmTypeOf(g.ctx, e.Local.Type)
		if err != nil {
			return value{}, false, err
		}
		loaded := g.builder.Load[llvm.DynT](slot, t.DynType(), e.Local.Name)
		return loaded.Value, true, nil
	case *hir.CallExpr:
		if e.Type == nil {
			return value{}, false, fmt.Errorf("call to %s has no result type", e.Callee.Name)
		}
		args := make([]llvm.AnyValue, len(e.Args))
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
			args[i] = v
		}
		callee, ok := g.functions[e.Callee]
		if !ok {
			return value{}, false, fmt.Errorf("function %s has no declaration", e.Callee.Name)
		}
		if types.Equal(e.Type, types.UnitType) {
			g.builder.Call[llvm.VoidT](callee, args, "")
			return value{}, false, nil
		}
		call := g.builder.Call[llvm.DynT](callee, args, "")
		return call.Value, true, nil
	case *hir.AssignExpr:
		v, hasValue, err := g.expr(e.Value)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasValue {
			return value{}, false, fmt.Errorf("assignment value has no value")
		}
		if e.Target == nil {
			return value{}, false, fmt.Errorf("assignment has no target")
		}
		slot, ok := g.slots[e.Target]
		if !ok {
			return value{}, false, fmt.Errorf("local %s has no stack slot", e.Target.Name)
		}
		g.builder.Store(v, slot)
		return value{}, false, nil
	case *hir.LogicalExpr:
		return g.logical(e)
	case *hir.BlockExpr:
		return g.blockValue(e.Block)
	case *hir.IfExpr:
		return g.ifExpr(e)
	case *hir.ForExpr:
		return g.forExpr(e)
	case *hir.ArrayLit:
		arrType, ok := e.Type.(*types.Array)
		if !ok {
			return value{}, false, fmt.Errorf("array literal has non-array type %s", e.Type)
		}
		elemLLVM, err := llvmTypeOf(g.ctx, arrType.Elem)
		if err != nil {
			return value{}, false, err
		}
		llvmArr := g.ctx.Array(elemLLVM, arrType.Length)
		if len(e.Elems) == 0 {
			return g.ctx.ConstZero(llvmArr).Dyn(), true, nil
		}
		agg := g.ctx.ConstZero(llvmArr).Dyn()
		for i, elemExpr := range e.Elems {
			v, hasValue, err := g.expr(elemExpr)
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			if !hasValue {
				return value{}, false, fmt.Errorf("array element %d has no value", i)
			}
			agg = g.builder.InsertValue[llvm.DynT](agg, v, []uint32{uint32(i)}, "")
		}
		return agg, true, nil
	case *hir.IndexExpr:
		base, hasBase, err := g.expr(e.Base)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasBase {
			return value{}, false, fmt.Errorf("index base has no value")
		}
		if e.IsTuple {
			result := g.builder.ExtractValue[llvm.DynT](base, []uint32{uint32(e.TupleIndex)}, "")
			return result, true, nil
		}
		arrayType, ok := e.BaseType.(*types.Array)
		if !ok {
			return value{}, false, fmt.Errorf("unsupported index base type %s", e.BaseType)
		}
		indexDyn, hasIndex, err := g.expr(e.Index)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasIndex {
			return value{}, false, fmt.Errorf("index expression has no value")
		}
		index, err := g.asInt(indexDyn)
		if err != nil {
			return value{}, false, err
		}
		indexType := g.ctx.Int(types.Usize.Bits)
		lengthConst := g.ctx.ConstInt(indexType, arrayType.Length).Value
		outOfBounds := g.builder.ICmp(llvm.IntUGE, index, lengthConst, "")
		if err := g.branchOnTrap(outOfBounds); err != nil {
			return value{}, false, err
		}
		elemLLVM, err := llvmTypeOf(g.ctx, arrayType.Elem)
		if err != nil {
			return value{}, false, err
		}
		llvmArr := g.ctx.Array(elemLLVM, arrayType.Length)
		slot := g.builder.Alloca(llvmArr, "index.base")
		g.builder.Store(base, slot)
		zero := g.ctx.ConstInt(g.ctx.Int(64), 0).Value
		ptr := g.builder.GEP(llvmArr, slot, []llvm.ValueRef[llvm.IntT]{zero, index}, "")
		loaded := g.builder.Load[llvm.DynT](ptr, elemLLVM.DynType(), "")
		return loaded.Value, true, nil
	case *hir.TupleLit:
		tt, ok := e.Type.(*types.Tuple)
		if !ok {
			return value{}, false, fmt.Errorf("tuple literal has non-tuple type %s", e.Type)
		}
		structType := g.ctx.Struct(mustLLVMTypes(g.ctx, tt.Elems), false)
		if len(e.Elems) == 0 {
			return g.ctx.ConstStruct(false).Dyn(), true, nil
		}
		agg := g.ctx.ConstZero(structType).Dyn()
		for i, elem := range e.Elems {
			v, hasValue, err := g.expr(elem)
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			if !hasValue {
				return value{}, false, fmt.Errorf("tuple element %d has no value", i)
			}
			agg = g.builder.InsertValue[llvm.DynT](agg, v, []uint32{uint32(i)}, "")
		}
		return agg, true, nil
	case *hir.CastExpr:
		operand, hasOperand, err := g.expr(e.Value)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasOperand {
			return value{}, false, fmt.Errorf("cast operand has no value")
		}
		result, err := g.cast(e, operand)
		if err != nil {
			return value{}, false, err
		}
		return result, true, nil
	case *hir.BinaryExpr:
		left, hasLeft, err := g.expr(e.Left)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasLeft {
			return value{}, false, fmt.Errorf("binary expression left operand has no value")
		}
		right, hasRight, err := g.expr(e.Right)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasRight {
			return value{}, false, fmt.Errorf("binary expression right operand has no value")
		}
		result, err := g.binary(e, left, right)
		if err != nil {
			return value{}, false, err
		}
		return result, true, nil
	case *hir.UnaryExpr:
		operand, hasOperand, err := g.expr(e.Operand)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasOperand {
			return value{}, false, fmt.Errorf("unary expression operand has no value")
		}
		result, err := g.unary(e, operand)
		if err != nil {
			return value{}, false, err
		}
		return result, true, nil
	default:
		return value{}, false, fmt.Errorf("unsupported expression %T", expr)
	}
}

func (g *functionGenerator) binary(expr *hir.BinaryExpr, left, right value) (value, error) {
	switch expr.Op {
	case hir.Eq, hir.Ne, hir.Lt, hir.Le, hir.Gt, hir.Ge:
		return g.compare(expr, left, right)
	}
	if expr.Op == hir.BitAnd || expr.Op == hir.BitOr || expr.Op == hir.BitXor || expr.Op == hir.Shl || expr.Op == hir.Shr {
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		t, ok := expr.Type.(types.Int)
		if !ok {
			return value{}, fmt.Errorf("bitwise operator %s requires integer result", expr.Op)
		}
		switch expr.Op {
		case hir.BitAnd:
			return g.builder.And(l, r, "").Dyn(), nil
		case hir.BitOr:
			return g.builder.Or(l, r, "").Dyn(), nil
		case hir.BitXor:
			return g.builder.Xor(l, r, "").Dyn(), nil
		case hir.Shl, hir.Shr:
			result, err := g.shift(t, expr.Op, l, r)
			if err != nil {
				return value{}, err
			}
			return result.Dyn(), nil
		}
	}
	switch t := expr.Type.(type) {
	case types.Float:
		l, err := g.asFloat(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asFloat(right)
		if err != nil {
			return value{}, err
		}
		switch expr.Op {
		case hir.Add:
			return g.builder.FAdd(l, r, "").Dyn(), nil
		case hir.Sub:
			return g.builder.FSub(l, r, "").Dyn(), nil
		case hir.Mul:
			return g.builder.FMul(l, r, "").Dyn(), nil
		case hir.Div:
			return g.builder.FDiv(l, r, "").Dyn(), nil
		case hir.Rem:
			return g.builder.FRem(l, r, "").Dyn(), nil
		}
	case types.Int:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		result, err := g.intBinary(expr, t, l, r)
		if err != nil {
			return value{}, err
		}
		return result.Dyn(), nil
	}
	return value{}, fmt.Errorf("operator %s is not implemented for %s", expr.Op, expr.Type)
}

func (g *functionGenerator) cast(expr *hir.CastExpr, operand value) (value, error) {
	srcBase := types.Underlying(expr.Source)
	dstBase := types.Underlying(expr.Type)
	if types.Equal(srcBase, dstBase) {
		return operand, nil
	}
	switch src := srcBase.(type) {
	case types.Int:
		switch dst := dstBase.(type) {
		case types.Int:
			v, err := g.asInt(operand)
			if err != nil {
				return value{}, err
			}
			if dst.Bits == src.Bits {
				return v.Dyn(), nil
			}
			targetInt := g.ctx.Int(dst.Bits)
			if dst.Bits < src.Bits {
				return g.builder.Trunc(v, targetInt, "").Dyn(), nil
			}
			if src.Signed {
				return g.builder.SExt(v, targetInt, "").Dyn(), nil
			}
			return g.builder.ZExt(v, targetInt, "").Dyn(), nil
		case types.Float:
			v, err := g.asInt(operand)
			if err != nil {
				return value{}, err
			}
			targetFloat := floatLLVMType(g.ctx, dst)
			if src.Signed {
				return g.builder.SIToFP(v, targetFloat, "").Dyn(), nil
			}
			return g.builder.UIToFP(v, targetFloat, "").Dyn(), nil
		}
	case types.Float:
		switch dst := dstBase.(type) {
		case types.Float:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			if dst.Bits == src.Bits {
				return v.Dyn(), nil
			}
			targetFloat := floatLLVMType(g.ctx, dst)
			if dst.Bits < src.Bits {
				return g.builder.FPTrunc(v, targetFloat, "").Dyn(), nil
			}
			return g.builder.FPExt(v, targetFloat, "").Dyn(), nil
		case types.Int:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			srcFloat := floatLLVMType(g.ctx, src)
			lower := -math.Ldexp(1, int(dst.Bits-1)) - 1
			if dst.Signed && dst.Bits == 64 {
				lower = -math.Ldexp(1, 63)
			}
			upper := math.Ldexp(1, int(dst.Bits)-1)
			if !dst.Signed {
				lower = -1
				upper = math.Ldexp(1, int(dst.Bits))
			}
			lowerConst := g.ctx.ConstFloat(srcFloat, lower).Value
			upperConst := g.ctx.ConstFloat(srcFloat, upper).Value
			lowerOK := g.builder.FCmp(llvm.FloatOGT, v, lowerConst, "")
			upperOK := g.builder.FCmp(llvm.FloatOLT, v, upperConst, "")
			valid := g.builder.And(lowerOK, upperOK, "")
			invalid := g.builder.Xor(valid, g.ctx.ConstBool(true), "")
			if err := g.branchOnTrap(invalid); err != nil {
				return value{}, err
			}
			targetInt := g.ctx.Int(dst.Bits)
			if dst.Signed {
				return g.builder.FPToSI(v, targetInt, "").Dyn(), nil
			}
			return g.builder.FPToUI(v, targetInt, "").Dyn(), nil
		}
	}
	return value{}, fmt.Errorf("unsupported cast from %s to %s", expr.Source, expr.Type)
}

func (g *functionGenerator) intBinary(expr *hir.BinaryExpr, t types.Int, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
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
			return valueInt{}, err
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
			return valueInt{}, err
		}
		return result, nil
	case hir.Mul:
		result, overflow, err := g.mulWithOverflow(t, left, right)
		if err != nil {
			return valueInt{}, err
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return valueInt{}, err
		}
		return result, nil
	case hir.Div, hir.Rem:
		return g.divRem(expr, t, left, right)
	default:
		return valueInt{}, fmt.Errorf("unsupported integer operator %s", expr.Op)
	}
}

func (g *functionGenerator) compare(expr *hir.BinaryExpr, left, right value) (value, error) {
	switch t := expr.OperandType.(type) {
	case types.Int:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		pred := intComparePredicate(expr.Op, t.Signed)
		return g.builder.ICmp(pred, l, r, "").Dyn(), nil
	case types.Bool:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		pred := intComparePredicate(expr.Op, false)
		return g.builder.ICmp(pred, l, r, "").Dyn(), nil
	case types.Float:
		l, err := g.asFloat(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asFloat(right)
		if err != nil {
			return value{}, err
		}
		pred, err := floatComparePredicate(expr.Op)
		if err != nil {
			return value{}, err
		}
		return g.builder.FCmp(pred, l, r, "").Dyn(), nil
	default:
		return value{}, fmt.Errorf("comparison %s is not implemented for %s", expr.Op, expr.OperandType)
	}
}

func intComparePredicate(op hir.BinaryOp, signed bool) llvm.IntPred {
	switch op {
	case hir.Eq:
		return llvm.IntEQ
	case hir.Ne:
		return llvm.IntNE
	case hir.Lt:
		if signed {
			return llvm.IntSLT
		}
		return llvm.IntULT
	case hir.Le:
		if signed {
			return llvm.IntSLE
		}
		return llvm.IntULE
	case hir.Gt:
		if signed {
			return llvm.IntSGT
		}
		return llvm.IntUGT
	case hir.Ge:
		if signed {
			return llvm.IntSGE
		}
		return llvm.IntUGE
	default:
		panic("not a comparison operator")
	}
}

func floatComparePredicate(op hir.BinaryOp) (llvm.FloatPred, error) {
	switch op {
	case hir.Eq:
		return llvm.FloatOEQ, nil
	case hir.Ne:
		return llvm.FloatUNE, nil
	case hir.Lt:
		return llvm.FloatOLT, nil
	case hir.Le:
		return llvm.FloatOLE, nil
	case hir.Gt:
		return llvm.FloatOGT, nil
	case hir.Ge:
		return llvm.FloatOGE, nil
	default:
		return 0, fmt.Errorf("unsupported float comparison %s", op)
	}
}

func (g *functionGenerator) unary(expr *hir.UnaryExpr, operand value) (value, error) {
	switch expr.Op {
	case hir.Pos:
		return operand, nil
	case hir.Not:
		v, err := g.asInt(operand)
		if err != nil {
			return value{}, err
		}
		return g.builder.Xor(v, g.ctx.ConstBool(true), "").Dyn(), nil
	case hir.Neg:
		switch expr.Type.(type) {
		case types.Float:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			return g.builder.FNeg(v, "").Dyn(), nil
		case types.Int:
			t := expr.Type.(types.Int)
			v, err := g.asInt(operand)
			if err != nil {
				return value{}, err
			}
			result := g.builder.Neg(v, "")
			var overflow llvm.Value[llvm.IntT]
			if t.Signed {
				overflow = g.builder.ICmp(llvm.IntEQ, v, g.intConst(t, uint64(1)<<(t.Bits-1)), "")
			} else {
				overflow = g.builder.ICmp(llvm.IntNE, v, g.intConst(t, 0), "")
			}
			if err := g.branchOnTrap(overflow); err != nil {
				return value{}, err
			}
			return result.Dyn(), nil
		}
	}
	return value{}, fmt.Errorf("unsupported unary operator %s on %s", expr.Op, expr.Type)
}

func (g *functionGenerator) ifExpr(expr *hir.IfExpr) (value, bool, error) {
	condDyn, hasCond, err := g.expr(expr.Cond)
	if err != nil {
		return value{}, false, err
	}
	if g.term {
		return value{}, false, nil
	}
	if !hasCond {
		return value{}, false, fmt.Errorf("if condition has no value")
	}
	cond, err := g.asInt(condDyn)
	if err != nil {
		return value{}, false, err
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
	var resultLLVMType llvm.AnyType
	if needValue {
		resultLLVMType, err = llvmTypeOf(g.ctx, expr.Type)
		if err != nil {
			return value{}, false, err
		}
		resultSlot = g.builder.Alloca(resultLLVMType, "if.result")
	}

	g.builder.CondBr(cond, thenBlock, elseBlock)

	g.builder.MoveToEnd(thenBlock)
	g.term = false
	thenValue, thenHas, err := g.blockValue(expr.Then)
	if err != nil {
		return value{}, false, err
	}
	thenTerm := g.term
	if !thenTerm {
		if needValue {
			if !thenHas {
				return value{}, false, fmt.Errorf("if then branch has no value")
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
			return value{}, false, err
		}
		elseTerm = g.term
		if !elseTerm {
			if needValue {
				if !elseHas {
					return value{}, false, fmt.Errorf("if else branch has no value")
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
		return value{}, false, nil
	}
	g.term = false
	if needValue {
		loaded := g.builder.Load[llvm.DynT](resultSlot, resultLLVMType.DynType(), "if.value")
		return loaded.Value, true, nil
	}
	return value{}, false, nil
}

func (g *functionGenerator) forExpr(expr *hir.ForExpr) (value, bool, error) {
	if !expr.Infinite {
		endBlock := g.fn.NewBlock("for.end")
		condBlock := g.fn.NewBlock("for.cond")
		bodyBlock := g.fn.NewBlock("for.body")
		g.builder.Br(condBlock)

		g.builder.MoveToEnd(condBlock)
		g.term = false
		condDyn, hasCond, err := g.expr(expr.Cond)
		if err != nil {
			return value{}, false, err
		}
		if !hasCond {
			return value{}, false, fmt.Errorf("for condition has no value")
		}
		cond, err := g.asInt(condDyn)
		if err != nil {
			return value{}, false, err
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
			return value{}, false, err
		}
		if !g.term {
			g.builder.Br(condBlock)
		}

		g.builder.MoveToEnd(endBlock)
		g.term = false
		return value{}, false, nil
	}

	endBlock := g.fn.NewBlock("for.end")
	bodyBlock := g.fn.NewBlock("for.body")
	var resultSlot ir.Alloca
	var resultLLVMType llvm.AnyType
	var err error
	if !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type) {
		resultLLVMType, err = llvmTypeOf(g.ctx, expr.Type)
		if err != nil {
			return value{}, false, err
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
		return value{}, false, err
	}
	if !g.term {
		g.builder.Br(bodyBlock)
	}

	g.builder.MoveToEnd(endBlock)
	g.term = false
	if !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type) {
		loaded := g.builder.Load[llvm.DynT](resultSlot, resultLLVMType.DynType(), "for.value")
		return loaded.Value, true, nil
	}
	return value{}, false, nil
}

func (g *functionGenerator) logical(expr *hir.LogicalExpr) (value, bool, error) {
	leftDyn, hasLeft, err := g.expr(expr.Left)
	if err != nil {
		return value{}, false, err
	}
	if !hasLeft {
		return value{}, false, fmt.Errorf("logical left operand has no value")
	}
	left, err := g.asInt(leftDyn)
	if err != nil {
		return value{}, false, err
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
	rightDyn, hasRight, err := g.expr(expr.Right)
	if err != nil {
		return value{}, false, err
	}
	if !hasRight {
		return value{}, false, fmt.Errorf("logical right operand has no value")
	}
	right, err := g.asInt(rightDyn)
	if err != nil {
		return value{}, false, err
	}
	g.builder.Store(right, slot)
	g.builder.Br(mergeBlock)

	g.builder.MoveToEnd(mergeBlock)
	result := g.builder.Load[llvm.DynT](slot, i1.DynType(), "logical.result")
	return result.Value, true, nil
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
		return valueInt{}, valueInt{}, fmt.Errorf("LLVM intrinsic %s not found", name)
	}
	intType := g.ctx.Int(t.Bits)
	fn, ok := intrinsic.Declaration(g.module, []llvm.AnyType{intType})
	if !ok {
		return valueInt{}, valueInt{}, fmt.Errorf("declare LLVM intrinsic %s", name)
	}
	call := g.builder.Call[llvm.StructT](fn, []llvm.AnyValue{a.Dyn(), b.Dyn()}, "")
	result := g.builder.ExtractValue[llvm.IntT](call.Value, []uint32{0}, "")
	overflow := g.builder.ExtractValue[llvm.IntT](call.Value, []uint32{1}, "")
	return result, overflow, nil
}

func (g *functionGenerator) divRem(expr *hir.BinaryExpr, t types.Int, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	zero := g.intConst(t, 0)
	rightZero := g.builder.ICmp(llvm.IntEQ, right, zero, "")
	if !t.Signed {
		if err := g.branchOnTrap(rightZero); err != nil {
			return valueInt{}, err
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
			return valueInt{}, err
		}
		return g.builder.SDiv(left, right, ""), nil
	}

	if err := g.branchOnTrap(rightZero); err != nil {
		return valueInt{}, err
	}
	safeRight := g.builder.Select(overflowPair, g.intConst(t, 1), right, "")
	rem := g.builder.SRem(left, safeRight, "")
	return g.builder.Select(overflowPair, zero, rem, ""), nil
}

func (g *functionGenerator) shift(t types.Int, op hir.BinaryOp, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	tooLarge := g.builder.ICmp(llvm.IntUGE, right, g.intConst(t, uint64(t.Bits)), "")
	if err := g.branchOnTrap(tooLarge); err != nil {
		return valueInt{}, err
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

func (g *functionGenerator) intConst(t types.Int, v uint64) llvm.Value[llvm.IntT] {
	return g.ctx.ConstInt(g.ctx.Int(t.Bits), v).Value
}

// valueInt 是 llvm.Value[llvm.IntT] 的零值简写，用于错误返回。
type valueInt = llvm.Value[llvm.IntT]

// symbolName 为 Sim 顶层函数生成模块内部符号名，避免与入口或宿主符号冲突。
func symbolName(name string) string {
	return "_sim_fn_" + hex.EncodeToString([]byte(name))
}

func functionSymbolName(fn *hir.Function) string {
	if fn.PackagePath == "" {
		return symbolName(fn.Name)
	}
	return symbolName(fn.PackagePath + "::" + fn.Name)
}
