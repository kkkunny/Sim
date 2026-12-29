package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type value = llvm.Value[llvm.DynT]

// Generate 将 LIR 降低到 module 中，并验证生成的 LLVM 模块。
// 调用方拥有 ctx 和 module，并负责在生成前把目标布局应用到 module。
func Generate(ctx *llvm.Context, module *ir.Module, program *lir.Program) error {
	if program == nil {
		return fmt.Errorf("missing LIR program")
	}
	if program.Types == nil {
		return fmt.Errorf("LIR program has no type context")
	}
	if program.Main == nil {
		return fmt.Errorf("LIR program has no main function")
	}
	layout := module.DataLayout()
	defer layout.Close()
	functionsLIR := program.Functions()
	seenSymbols := make(map[symbol.Key]bool, len(functionsLIR))
	for _, fn := range functionsLIR {
		if seenSymbols[fn.Symbol] {
			return fmt.Errorf("duplicate LIR function %s", fn.Symbol)
		}
		seenSymbols[fn.Symbol] = true
	}
	trapIntrinsic, ok := ir.FindIntrinsic("llvm.trap")
	if !ok {
		return fmt.Errorf("LLVM intrinsic llvm.trap not found")
	}
	trapFn, ok := trapIntrinsic.Declaration(module, nil)
	if !ok {
		return fmt.Errorf("declare llvm.trap intrinsic")
	}

	builder := ir.NewBuilder(ctx)
	closed := false
	defer func() {
		if !closed {
			_ = builder.Close()
		}
	}()
	shared := &sharedCodegen{
		ctx:           ctx,
		module:        module,
		builder:       builder,
		layout:        layout,
		tctx:          program.Types,
		trapIntrinsic: trapIntrinsic,
		trapFn:        trapFn,
		functions:     make(map[symbol.Key]ir.Function, len(functionsLIR)),
		lirFunctions:  make(map[symbol.Key]*lir.Function, len(functionsLIR)),
		lirGlobals:    make(map[symbol.Key]*lir.Global),
		globals:       make(map[symbol.Key]llvm.Value[llvm.PtrT]),
		adapters:      make(map[symbol.Key]ir.Function),
		abiPlans:      make(map[symbol.Key]*abiCallPlan),
		abiThunks:     make(map[symbol.Key]ir.Function),
		abiWrappers:   make(map[string]ir.Function),
	}

	for _, pkg := range program.Packages {
		for _, g := range pkg.Globals {
			shared.lirGlobals[g.Symbol] = g
		}
	}
	if err := declareGlobals(ctx, module, layout, program.Types, program, shared.globals); err != nil {
		return err
	}

	for _, fn := range functionsLIR {
		shared.lirFunctions[fn.Symbol] = fn
		abiFn := isABIFunction(fn)
		var paramTypes []llvm.AnyType
		var retType llvm.AnyType
		var plan *abiCallPlan
		if abiFn {
			var err error
			plan, err = shared.planABIForFunction(fn)
			if err != nil {
				return fmt.Errorf("function %s ABI signature: %w", fn.Symbol, err)
			}
			paramTypes = plan.paramTypes
			retType = plan.result.llvmType
		} else {
			for i, paramID := range fn.Params {
				paramType := fn.LocalType(paramID)
				t, err := llvmTypeOf(ctx, layout, program.Types, paramType)
				if err != nil {
					return fmt.Errorf("function %s parameter %d: %w", fn.Symbol, i, err)
				}
				paramTypes = append(paramTypes, t)
			}
			var err error
			retType, err = llvmTypeOf(ctx, layout, program.Types, functionResult(fn))
			if err != nil {
				return fmt.Errorf("function %s return type: %w", fn.Symbol, err)
			}
		}
		fnType := ctx.Fn(retType, paramTypes, false)
		llvmFn := module.NewFunction(functionSymbol(fn), fnType)
		if abiFn {
			llvmFn.SetLinkage(llvm.LinkageExternal)
			applyABIFunctionAttrs(ctx, llvmFn, plan)
		} else {
			llvmFn.SetLinkage(llvm.LinkageInternal)
		}
		shared.functions[fn.Symbol] = llvmFn
	}

	for _, fn := range functionsLIR {
		if fn.External {
			continue
		}
		llvmFn := shared.functions[fn.Symbol]
		gen := &functionGenerator{
			ctx:           ctx,
			builder:       builder,
			module:        module,
			fn:            llvmFn,
			fnLIR:         fn,
			shared:        shared,
			resultType:    functionResult(fn),
			trapIntrinsic: trapIntrinsic,
			slots:         make(map[lir.LocalID]ir.Alloca),
			blocks:        make(map[lir.BlockID]ir.Block),
			layout:        layout,
		}
		if isABIFunction(fn) {
			plan := shared.abiPlans[fn.Symbol]
			gen.abiPlan = plan
			if plan != nil && plan.sret {
				gen.sretPtr = llvmFn.ParamAs[llvm.PtrT](0)
			}
		}
		if err := gen.functionBody(fn); err != nil {
			return fmt.Errorf("function %s: %w", fn.Symbol, err)
		}
	}

	for len(shared.pendingAdapters) > 0 {
		job := shared.pendingAdapters[0]
		shared.pendingAdapters = shared.pendingAdapters[1:]
		if err := shared.emitAdapter(job); err != nil {
			return fmt.Errorf("function adapter %s: %w", job.target.Symbol, err)
		}
	}
	for len(shared.pendingABIThunks) > 0 {
		job := shared.pendingABIThunks[0]
		shared.pendingABIThunks = shared.pendingABIThunks[1:]
		if err := shared.emitABIThunk(job); err != nil {
			return fmt.Errorf("ABI thunk %s: %w", job.target.Symbol, err)
		}
	}
	for len(shared.pendingABIWrappers) > 0 {
		job := shared.pendingABIWrappers[0]
		shared.pendingABIWrappers = shared.pendingABIWrappers[1:]
		if err := shared.emitABIWrapper(job); err != nil {
			return fmt.Errorf("ABI callback wrapper: %w", err)
		}
	}
	if shared.pendingABINoopDrop {
		builder.MoveToEnd(shared.abiNoopDrop.NewBlock("entry"))
		builder.RetVoid()
	}

	mainFn, ok := shared.functions[program.Main.Symbol]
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

type sharedCodegen struct {
	ctx             *llvm.Context
	module          *ir.Module
	builder         *ir.Builder
	layout          *llvm.DataLayout
	tctx            *types.Context
	trapIntrinsic   ir.Intrinsic
	trapFn          ir.Function
	functions       map[symbol.Key]ir.Function
	lirFunctions    map[symbol.Key]*lir.Function
	lirGlobals      map[symbol.Key]*lir.Global
	globals         map[symbol.Key]llvm.Value[llvm.PtrT]
	adapters        map[symbol.Key]ir.Function
	pendingAdapters []adapterJob
	adapterCounter  int

	abiPlans           map[symbol.Key]*abiCallPlan
	abiThunks          map[symbol.Key]ir.Function
	pendingABIThunks   []abiThunkJob
	abiThunkCounter    int
	abiWrappers        map[string]ir.Function
	pendingABIWrappers []abiWrapperJob
	abiWrapperCounter  int
	abiNoopDrop        ir.Function
	hasABINoopDrop     bool
	pendingABINoopDrop bool

	mallocFn      ir.Function
	hasMalloc     bool
	freeFn        ir.Function
	hasFree       bool
	stringCounter int
}

func (s *sharedCodegen) mallocFunction() ir.Function {
	if !s.hasMalloc {
		fnType := s.ctx.Fn(s.ctx.Ptr(0), []llvm.AnyType{s.ctx.Int(64)}, false)
		fn := s.module.NewFunction("malloc", fnType)
		fn.SetLinkage(llvm.LinkageExternal)
		s.mallocFn = fn
		s.hasMalloc = true
	}
	return s.mallocFn
}

func (s *sharedCodegen) freeFunction() ir.Function {
	if !s.hasFree {
		fnType := s.ctx.Fn(s.ctx.Void(), []llvm.AnyType{s.ctx.Ptr(0)}, false)
		fn := s.module.NewFunction("free", fnType)
		fn.SetLinkage(llvm.LinkageExternal)
		s.freeFn = fn
		s.hasFree = true
	}
	return s.freeFn
}

type adapterJob struct {
	adapter    ir.Function
	target     *lir.Function
	targetLLVM ir.Function
}

// ensureAdapter 为普通顶层函数生成 env-first 适配 thunk，使函数值与闭包共用调用约定。
func (s *sharedCodegen) ensureAdapter(target *lir.Function) (ir.Function, error) {
	if target == nil {
		return ir.Function{}, fmt.Errorf("missing adapter target")
	}
	if fn, ok := s.adapters[target.Symbol]; ok {
		return fn, nil
	}
	targetLLVM, ok := s.functions[target.Symbol]
	if !ok {
		return ir.Function{}, fmt.Errorf("function %s has no declaration", target.Symbol)
	}
	paramTypes := make([]llvm.AnyType, 0, len(target.Params)+1)
	paramTypes = append(paramTypes, s.ctx.Ptr(0))
	for i, paramID := range target.Params {
		t, err := llvmTypeOf(s.ctx, s.layout, s.tctx, target.LocalType(paramID))
		if err != nil {
			return ir.Function{}, fmt.Errorf("parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	retType, err := llvmTypeOf(s.ctx, s.layout, s.tctx, functionResult(target))
	if err != nil {
		return ir.Function{}, fmt.Errorf("return type: %w", err)
	}
	name := fmt.Sprintf("_sim_adapter_%d", s.adapterCounter)
	s.adapterCounter++
	fn := s.module.NewFunction(name, s.ctx.Fn(retType, paramTypes, false))
	fn.SetLinkage(llvm.LinkageInternal)
	s.adapters[target.Symbol] = fn
	s.pendingAdapters = append(s.pendingAdapters, adapterJob{
		adapter: fn, target: target, targetLLVM: targetLLVM,
	})
	return fn, nil
}

func (s *sharedCodegen) emitAdapter(job adapterJob) error {
	s.builder.MoveToEnd(job.adapter.NewBlock("entry"))
	if isABIFunction(job.target) {
		plan, err := s.planABIForFunction(job.target)
		if err != nil {
			return err
		}
		for _, param := range plan.params {
			if param.kind == abiValueFunctionPtr {
				return fmt.Errorf("cannot take address of ABI function %s with function pointer parameter as Sim function value", job.target.Symbol)
			}
		}
		gen := &functionGenerator{
			ctx:     s.ctx,
			builder: s.builder,
			module:  s.module,
			shared:  s,
			layout:  s.layout,
		}
		argVals := make([]value, len(job.target.Params))
		for i := range job.target.Params {
			argVals[i] = job.adapter.Param(uint(i + 1)).Dyn()
		}
		v, hasValue, err := gen.callABIFunction(job.targetLLVM, plan, argVals, nil)
		if err != nil {
			return err
		}
		if hasValue {
			s.builder.Ret(v)
		} else {
			s.builder.RetVoid()
		}
		return nil
	}
	args := make([]llvm.AnyValue, len(job.target.Params))
	for i := range job.target.Params {
		args[i] = job.adapter.Param(uint(i + 1)).Dyn()
	}
	if types.Equal(functionResult(job.target), types.UnitType) {
		s.builder.Call[llvm.VoidT](job.targetLLVM, args, "")
		s.builder.RetVoid()
		return nil
	}
	call := s.builder.Call[llvm.DynT](job.targetLLVM, args, "")
	s.builder.Ret(call.Value)
	return nil
}

func functionPointer(fn ir.Function) (llvm.Value[llvm.PtrT], error) {
	value, err := fn.AsValue().As[llvm.PtrT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, err
	}
	return value, nil
}

func functionSymbol(fn *lir.Function) string {
	if fn.External && fn.ImportSymbol != "" {
		return fn.ImportSymbol
	}
	if fn.ExportSymbol != "" {
		return fn.ExportSymbol
	}
	return mangle.FunctionSymbolKey(fn.Symbol)
}

func declareGlobals(ctx *llvm.Context, module *ir.Module, layout *llvm.DataLayout, typeCtx *types.Context, program *lir.Program, out map[symbol.Key]llvm.Value[llvm.PtrT]) error {
	for _, pkg := range program.Packages {
		for _, global := range pkg.Globals {
			globalType, err := llvmTypeOf(ctx, layout, typeCtx, global.Type)
			if err != nil {
				return fmt.Errorf("global %s type: %w", global.Name, err)
			}
			var gv ir.Global
			if global.External {
				if existing, ok := module.GetGlobal(global.ImportSymbol); ok {
					if !existing.ValueType().Equal(globalType) {
						return fmt.Errorf("external global %s is imported with conflicting types", global.ImportSymbol)
					}
					gv = existing
				} else {
					gv = module.NewGlobal(global.ImportSymbol, globalType)
				}
				gv.SetLinkage(llvm.LinkageExternal)
				gv.SetConstant(false)
			} else {
				gv = module.NewGlobal(mangle.GlobalSymbolKey(global.Symbol), globalType)
				gv.SetLinkage(llvm.LinkageInternal)
				if global.HasInit {
					init, err := globalInitializer(ctx, global.Type, global.Init)
					if err != nil {
						return fmt.Errorf("global %s initializer: %w", global.Name, err)
					}
					gv.SetInitializer(init)
				} else {
					gv.SetInitializer(ctx.ConstZero(globalType.DynType()).Dyn())
				}
				gv.SetConstant(!global.Mutable)
			}
			out[global.Symbol] = gv.Value
		}
	}
	return nil
}

func globalInitializer(ctx *llvm.Context, typ types.Type, value lir.ConstValue) (llvm.AnyValue, error) {
	switch value.Kind {
	case lir.ConstBool:
		var n uint64
		if value.Bool {
			n = 1
		}
		return ctx.ConstInt(ctx.Int(1), n).Dyn(), nil
	case lir.ConstInt:
		intType, ok := types.Underlying(typ).(types.Int)
		if !ok {
			return nil, fmt.Errorf("integer initializer has non-integer type %s", typ)
		}
		return ctx.ConstInt(ctx.Int(intType.Bits), value.Int).Dyn(), nil
	case lir.ConstFloat:
		floatType, ok := types.Underlying(typ).(types.Float)
		if !ok {
			return nil, fmt.Errorf("float initializer has non-float type %s", typ)
		}
		return ctx.ConstFloat(floatLLVMType(ctx, floatType), value.Float).Dyn(), nil
	default:
		return nil, fmt.Errorf("unsupported global initializer kind %d", value.Kind)
	}
}
