package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type value = llvm.Value[llvm.DynT]

// Generate 将 HIR 降低到 module 中，并验证生成的 LLVM 模块。
// 调用方拥有 ctx 和 module，并负责在生成前把目标布局应用到 module。
func Generate(ctx *llvm.Context, module *ir.Module, program *hir.Program) error {
	if program == nil {
		return fmt.Errorf("missing program")
	}
	if program.Types == nil {
		return fmt.Errorf("program has no type context")
	}
	if program.Symbols == nil {
		return fmt.Errorf("program has no symbol table")
	}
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
	functions := make(map[hir.SymbolKey]ir.Function, len(functionsHir))
	shared := &sharedCodegen{
		ctx:          ctx,
		module:       module,
		builder:      builder,
		layout:       layout,
		typeCtx:      program.Types,
		symbols:      program.Symbols,
		functions:    functions,
		adapters:     make(map[*hir.Function]ir.Function),
		dropImpls:    collectDropImpls(program),
		closureDrops: make(map[*hir.Function]ir.Function),
		globals:      make(map[hir.SymbolKey]llvm.Value[llvm.PtrT]),
		abiWrappers:  make(map[string]ir.Function),
		abiPlans:     make(map[*hir.Function]*abiCallPlan),
		abiThunks:    make(map[*hir.Function]ir.Function),
	}

	if err := declareGlobals(ctx, module, layout, program.Types, program, shared.globals); err != nil {
		return err
	}

	// 先声明全部函数，支持任意顺序的前向调用。
	for _, fn := range functionsHir {
		abiFn := isABIFunction(fn)
		var plan *abiCallPlan
		var paramTypes []llvm.AnyType
		var retType llvm.AnyType
		if abiFn {
			var err error
			plan, err = shared.planABIForFunction(fn)
			if err != nil {
				return fmt.Errorf("function %s ABI signature: %w", fn.Name, err)
			}
			paramTypes = plan.paramTypes
			retType = plan.result.llvmType
		} else {
			paramTypes = make([]llvm.AnyType, 0, len(fn.Params)+1)
			if fn.HiddenEnv {
				paramTypes = append(paramTypes, ctx.Ptr(0))
			}
			for i, param := range fn.Params {
				t, err := llvmTypeOf(ctx, layout, program.Types, param.Local.Type)
				if err != nil {
					return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
				}
				paramTypes = append(paramTypes, t)
			}
			var err error
			retType, err = llvmTypeOf(ctx, layout, program.Types, functionResult(fn))
			if err != nil {
				return fmt.Errorf("function %s return type: %w", fn.Name, err)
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
		functions[fn.Key()] = llvmFn
	}

	stringCounter := 0
	for _, fn := range functionsHir {
		if fn.External {
			continue
		}
		llvmFn := functions[fn.Key()]
		builder.MoveToEnd(llvmFn.NewBlock("entry"))

		gen := &functionGenerator{
			ctx:           ctx,
			builder:       builder,
			module:        module,
			fn:            llvmFn,
			fnHir:         fn,
			functions:     functions,
			shared:        shared,
			resultType:    functionResult(fn),
			trapIntrinsic: trapIntrinsic,
			slots:         make(map[*hir.Local]ir.Alloca),
			dropStates:    make(map[*hir.Local]*dropNode),
			stringCounter: &stringCounter,
			layout:        layout,
		}
		paramOffset := uint(0)
		if fn.HiddenEnv {
			gen.env = llvmFn.ParamAs[llvm.PtrT](0)
			paramOffset = 1
		}
		var abiPlan *abiCallPlan
		if isABIFunction(fn) {
			abiPlan = shared.abiPlans[fn]
			gen.abiPlan = abiPlan
			if abiPlan != nil && abiPlan.sret {
				gen.sretPtr = llvmFn.ParamAs[llvm.PtrT](0)
			}
		}
		for i, param := range fn.Params {
			t, err := llvmTypeOf(ctx, layout, program.Types, param.Local.Type)
			if err != nil {
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			slot := builder.Alloca(t, param.Local.Name)
			gen.slots[param.Local] = slot
			var paramValue value
			if abiPlan != nil && i < len(abiPlan.params) {
				paramValue, err = gen.loadABIParameter(abiPlan.params[i])
				if err != nil {
					return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
				}
			} else {
				paramValue = llvmFn.Param(uint(i) + paramOffset).Dyn()
				if isABIFunction(fn) {
					if ft, ok := param.Local.Type.(*types.Function); ok {
						paramValue, err = gen.abiRawFunctionPointerToValue(paramValue, ft)
						if err != nil {
							return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
						}
					}
				}
			}
			builder.Store(paramValue, slot)
			if err := gen.ensureLocalDrop(param.Local, slot); err != nil {
				return fmt.Errorf("function %s parameter %d: %w", fn.Name, i, err)
			}
			gen.initLocalDrop(param.Local)
		}
		if err := gen.functionBody(fn.Body); err != nil {
			return fmt.Errorf("function %s: %w", fn.Name, err)
		}
	}
	for len(shared.pendingAdapters) > 0 {
		job := shared.pendingAdapters[0]
		shared.pendingAdapters = shared.pendingAdapters[1:]
		if err := shared.emitAdapter(job); err != nil {
			return fmt.Errorf("function adapter %s: %w", job.hir.Name, err)
		}
	}
	for len(shared.pendingClosureDrops) > 0 {
		hirFn := shared.pendingClosureDrops[0]
		shared.pendingClosureDrops = shared.pendingClosureDrops[1:]
		if err := shared.emitClosureDrop(hirFn); err != nil {
			return fmt.Errorf("closure drop %s: %w", hirFn.Name, err)
		}
	}
	for len(shared.pendingABIWrappers) > 0 {
		job := shared.pendingABIWrappers[0]
		shared.pendingABIWrappers = shared.pendingABIWrappers[1:]
		if err := shared.emitABIWrapper(job); err != nil {
			return fmt.Errorf("ABI callback wrapper: %w", err)
		}
	}
	for len(shared.pendingABIThunks) > 0 {
		job := shared.pendingABIThunks[0]
		shared.pendingABIThunks = shared.pendingABIThunks[1:]
		if err := shared.emitABIThunk(job); err != nil {
			return fmt.Errorf("ABI thunk %s: %w", job.target.Name, err)
		}
	}
	if shared.pendingABINoopDrop {
		builder.MoveToEnd(shared.abiNoopDrop.NewBlock("entry"))
		builder.RetVoid()
	}

	mainFn, ok := functions[mainHir.Key()]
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

func declareGlobals(ctx *llvm.Context, module *ir.Module, layout *llvm.DataLayout, typeCtx *types.Context, program *hir.Program, out map[hir.SymbolKey]llvm.Value[llvm.PtrT]) error {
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
				gv = module.NewGlobal(mangle.GlobalSymbol(global), globalType)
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
			out[global.Key()] = gv.Value
		}
	}
	return nil
}

func globalInitializer(ctx *llvm.Context, typ types.Type, value hir.ConstValue) (llvm.AnyValue, error) {
	switch value.Kind {
	case hir.ConstBool:
		var n uint64
		if value.Bool {
			n = 1
		}
		return ctx.ConstInt(ctx.Int(1), n).Dyn(), nil
	case hir.ConstInt:
		intType, ok := types.Underlying(typ).(types.Int)
		if !ok {
			return nil, fmt.Errorf("integer initializer has non-integer type %s", typ)
		}
		return ctx.ConstInt(ctx.Int(intType.Bits), value.Int).Dyn(), nil
	case hir.ConstFloat:
		floatType, ok := types.Underlying(typ).(types.Float)
		if !ok {
			return nil, fmt.Errorf("float initializer has non-float type %s", typ)
		}
		return ctx.ConstFloat(floatLLVMType(ctx, floatType), value.Float).Dyn(), nil
	default:
		return nil, fmt.Errorf("unsupported global initializer kind %d", value.Kind)
	}
}

type adapterJob struct {
	adapter ir.Function
	target  ir.Function
	hir     *hir.Function
}

type sharedCodegen struct {
	ctx                 *llvm.Context
	module              *ir.Module
	builder             *ir.Builder
	layout              *llvm.DataLayout
	typeCtx             *types.Context
	symbols             *hir.SymbolTable
	functions           map[hir.SymbolKey]ir.Function
	adapters            map[*hir.Function]ir.Function
	globals             map[hir.SymbolKey]llvm.Value[llvm.PtrT]
	abiWrappers         map[string]ir.Function
	abiPlans            map[*hir.Function]*abiCallPlan
	abiThunks           map[*hir.Function]ir.Function
	pendingABIWrappers  []abiWrapperJob
	abiWrapperCounter   int
	pendingABIThunks    []abiThunkJob
	abiThunkCounter     int
	abiNoopDrop         ir.Function
	hasABINoopDrop      bool
	pendingABINoopDrop  bool
	pendingAdapters     []adapterJob
	adapterCounter      int
	mallocFn            ir.Function
	hasMalloc           bool
	dropImpls           []dropImpl
	closureDrops        map[*hir.Function]ir.Function
	pendingClosureDrops []*hir.Function
	dropCounter         int
	freeFn              ir.Function
	hasFree             bool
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

// ensureAdapter 为普通顶层函数生成 env-first 适配 thunk，使函数值与闭包共用调用约定。
func (s *sharedCodegen) ensureAdapter(target *hir.Function) (ir.Function, error) {
	if fn, ok := s.adapters[target]; ok {
		return fn, nil
	}
	paramTypes := make([]llvm.AnyType, 0, len(target.Params)+1)
	paramTypes = append(paramTypes, s.ctx.Ptr(0))
	for i, param := range target.Params {
		t, err := llvmTypeOf(s.ctx, s.layout, s.typeCtx, param.Local.Type)
		if err != nil {
			return ir.Function{}, fmt.Errorf("parameter %d: %w", i, err)
		}
		paramTypes = append(paramTypes, t)
	}
	retType, err := llvmTypeOf(s.ctx, s.layout, s.typeCtx, functionResult(target))
	if err != nil {
		return ir.Function{}, fmt.Errorf("return type: %w", err)
	}
	name := fmt.Sprintf("_sim_adapter_%d", s.adapterCounter)
	s.adapterCounter++
	fn := s.module.NewFunction(name, s.ctx.Fn(retType, paramTypes, false))
	fn.SetLinkage(llvm.LinkageInternal)
	s.adapters[target] = fn
	s.pendingAdapters = append(s.pendingAdapters, adapterJob{
		adapter: fn,
		target:  s.functions[target.Key()],
		hir:     target,
	})
	return fn, nil
}

func (s *sharedCodegen) emitAdapter(job adapterJob) error {
	s.builder.MoveToEnd(job.adapter.NewBlock("entry"))
	if isABIFunction(job.hir) {
		plan := s.abiPlans[job.hir]
		if plan == nil {
			var err error
			plan, err = s.planABIForFunction(job.hir)
			if err != nil {
				return err
			}
		}
		for _, param := range plan.params {
			if param.kind == abiValueFunctionPtr {
				return fmt.Errorf("cannot take address of ABI function %s with function pointer parameter as Sim function value", job.hir.Name)
			}
		}
		gen := &functionGenerator{
			ctx:       s.ctx,
			builder:   s.builder,
			module:    s.module,
			shared:    s,
			functions: s.functions,
			layout:    s.layout,
		}
		argVals := make([]value, len(job.hir.Params))
		for i := range job.hir.Params {
			argVals[i] = job.adapter.Param(uint(i + 1)).Dyn()
		}
		v, hasValue, err := gen.callABIFunction(job.target, plan, argVals, nil)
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
	args := make([]llvm.AnyValue, len(job.hir.Params))
	for i := range job.hir.Params {
		args[i] = job.adapter.Param(uint(i + 1)).Dyn()
	}
	if types.Equal(functionResult(job.hir), types.UnitType) {
		s.builder.Call[llvm.VoidT](job.target, args, "")
		s.builder.RetVoid()
		return nil
	}
	call := s.builder.Call[llvm.DynT](job.target, args, "")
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

func programFunctions(program *hir.Program) []*hir.Function {
	var functions []*hir.Function
	for _, pkg := range program.Packages {
		functions = append(functions, pkg.Functions...)
		functions = append(functions, pkg.HiddenFunctions...)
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
