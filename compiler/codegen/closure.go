package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

const closureHeaderFields = 2 // drop_fn ptr + consumed i1

type closureLayout struct {
	llvmType      llvm.AnyType
	captureFields map[*hir.Capture]uint32
	moveFlags     map[*hir.Capture]uint32
}

func closureLayoutOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, fn *hir.Function) (*closureLayout, error) {
	if fn == nil || len(fn.Captures) == 0 {
		return nil, nil
	}
	result := &closureLayout{
		captureFields: make(map[*hir.Capture]uint32, len(fn.Captures)),
		moveFlags:     make(map[*hir.Capture]uint32),
	}
	fields := []llvm.AnyType{ctx.Ptr(0), ctx.Int(1)}
	for _, capture := range fn.Captures {
		var fieldType llvm.AnyType
		var err error
		switch capture.Mode {
		case hir.CaptureShared, hir.CaptureMut:
			fieldType = ctx.Ptr(0)
		default:
			fieldType, err = llvmTypeOf(ctx, layout, tctx, capture.Type)
			if err != nil {
				return nil, fmt.Errorf("capture %s: %w", capture.Name, err)
			}
		}
		result.captureFields[capture] = uint32(len(fields))
		fields = append(fields, fieldType)
	}
	for _, capture := range fn.Captures {
		if capture.Mode != hir.CaptureMove {
			continue
		}
		result.moveFlags[capture] = uint32(len(fields))
		fields = append(fields, ctx.Int(1))
	}
	result.llvmType = ctx.Struct(fields, false)
	return result, nil
}

func (s *sharedCodegen) ensureClosureDrop(fn *hir.Function) (ir.Function, error) {
	if existing, ok := s.closureDrops[fn]; ok {
		return existing, nil
	}
	name := fmt.Sprintf("_sim_drop_env_%d", s.dropCounter)
	s.dropCounter++
	fnType := s.ctx.Fn(s.ctx.Void(), []llvm.AnyType{s.ctx.Ptr(0)}, false)
	dropFn := s.module.NewFunction(name, fnType)
	dropFn.SetLinkage(llvm.LinkageInternal)
	s.closureDrops[fn] = dropFn
	s.pendingClosureDrops = append(s.pendingClosureDrops, fn)
	return dropFn, nil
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

func (s *sharedCodegen) emitClosureDrop(hirFn *hir.Function) error {
	dropDecl, ok := s.closureDrops[hirFn]
	if !ok {
		return fmt.Errorf("missing closure drop function for %s", hirFn.Name)
	}
	layoutInfo, err := closureLayoutOf(s.ctx, s.layout, s.typeCtx, hirFn)
	if err != nil {
		return err
	}
	s.builder.MoveToEnd(dropDecl.NewBlock("entry"))
	dummyCounter := 0
	gen := &functionGenerator{
		ctx:           s.ctx,
		builder:       s.builder,
		module:        s.module,
		fn:            dropDecl,
		functions:     s.functions,
		shared:        s,
		slots:         make(map[*hir.Local]ir.Alloca),
		dropStates:    make(map[*hir.Local]*dropNode),
		stringCounter: &dummyCounter,
		layout:        s.layout,
	}
	gen.term = false
	envParam := dropDecl.ParamAs[llvm.PtrT](0)
	zero := s.ctx.ConstInt(s.ctx.Int(32), 0).Value
	if layoutInfo != nil {
		for _, capture := range hirFn.Captures {
			if capture == nil || capture.Mode != hir.CaptureMove {
				continue
			}
			fieldIdx := layoutInfo.captureFields[capture]
			flagIdx, hasFlag := layoutInfo.moveFlags[capture]
			if !hasFlag {
				continue
			}
			fieldPtr := s.builder.GEP(layoutInfo.llvmType, envParam, []llvm.ValueRef[llvm.IntT]{zero, s.ctx.ConstInt(s.ctx.Int(32), uint64(fieldIdx)).Value}, "")
			flagPtr := s.builder.GEP(layoutInfo.llvmType, envParam, []llvm.ValueRef[llvm.IntT]{zero, s.ctx.ConstInt(s.ctx.Int(32), uint64(flagIdx)).Value}, "")
			loaded := s.builder.Load[llvm.DynT](flagPtr, s.ctx.Int(1).DynType(), "capture.init")
			cond, err := gen.asInt(loaded.Value)
			if err != nil {
				return err
			}
			thenBlock := gen.fn.NewBlock("drop.capture.then")
			mergeBlock := gen.fn.NewBlock("drop.capture.merge")
			s.builder.CondBr(cond, thenBlock, mergeBlock)
			s.builder.MoveToEnd(thenBlock)
			gen.term = false
			if err := gen.dropValueAt(fieldPtr, capture.Type); err != nil {
				return err
			}
			if !gen.term {
				s.builder.Br(mergeBlock)
			}
			s.builder.MoveToEnd(mergeBlock)
			gen.term = false
		}
	}
	s.builder.Call[llvm.VoidT](s.freeFunction(), []llvm.AnyValue{envParam.Dyn()}, "")
	s.builder.RetVoid()
	return nil
}

func (g *functionGenerator) closureLayout() (*closureLayout, error) {
	if g.fnHir == nil {
		return nil, nil
	}
	return closureLayoutOf(g.ctx, g.layout, g.shared.typeCtx, g.fnHir)
}

func captureRootOfHIR(expr hir.Expr) *hir.Capture {
	switch e := expr.(type) {
	case *hir.CaptureRef:
		return e.Capture
	case *hir.FieldExpr:
		if e.AutoDeref {
			return nil
		}
		return captureRootOfHIR(e.Base)
	case *hir.IndexExpr:
		return captureRootOfHIR(e.Base)
	default:
		return nil
	}
}

func (g *functionGenerator) clearCaptureMoveFlag(capture *hir.Capture) {
	if capture == nil || capture.Mode != hir.CaptureMove || g.fnHir == nil {
		return
	}
	layoutInfo, err := g.closureLayout()
	if err != nil || layoutInfo == nil {
		return
	}
	flagIdx, ok := layoutInfo.moveFlags[capture]
	if !ok {
		return
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	flagPtr := g.builder.GEP(layoutInfo.llvmType, g.env, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(flagIdx)).Value}, "")
	g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 0), flagPtr)
}

func (g *functionGenerator) clearParentCaptureMoveFlag(parent *hir.Capture) {
	if parent == nil || parent.Mode != hir.CaptureMove {
		return
	}
	g.clearCaptureMoveFlag(parent)
}

func (g *functionGenerator) clearCaptureMoveIfRoot(expr hir.Expr) {
	cap := captureRootOfHIR(expr)
	if cap == nil {
		return
	}
	// 确认当前闭包确实包含这个捕获（避免处理指向外层函数的指针）。
	if g.fnHir != nil {
		for _, own := range g.fnHir.Captures {
			if own == cap {
				g.clearCaptureMoveFlag(cap)
				return
			}
		}
	}
}

func (g *functionGenerator) loadEnvCaptureValue(capture *hir.Capture, layoutInfo *closureLayout) (value, error) {
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	fieldIdx := layoutInfo.captureFields[capture]
	fieldPtr := g.builder.GEP(layoutInfo.llvmType, g.env, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(fieldIdx)).Value}, "capture.field")
	if capture.Mode == hir.CaptureShared || capture.Mode == hir.CaptureMut {
		loadedPtr := g.builder.Load[llvm.DynT](fieldPtr, g.ctx.Ptr(0).DynType(), capture.Name+".ref")
		ptr, err := loadedPtr.Value.As[llvm.PtrT]()
		if err != nil {
			return value{}, err
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, capture.Type)
		if err != nil {
			return value{}, err
		}
		loaded := g.builder.Load[llvm.DynT](ptr, t.DynType(), capture.Name)
		return loaded.Value, nil
	}
	t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, capture.Type)
	if err != nil {
		return value{}, err
	}
	loaded := g.builder.Load[llvm.DynT](fieldPtr, t.DynType(), capture.Name)
	return loaded.Value, nil
}

func (g *functionGenerator) loadCaptureSourceValue(capture *hir.Capture) (value, error) {
	if capture.SourceLocal != nil {
		slot, ok := g.slots[capture.SourceLocal]
		if !ok {
			return value{}, fmt.Errorf("captured local %s has no stack slot", capture.SourceLocal.Name)
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, capture.Type)
		if err != nil {
			return value{}, err
		}
		loaded := g.builder.Load[llvm.DynT](slot, t.DynType(), capture.Name)
		return loaded.Value, nil
	}
	if capture.SourceCapture == nil {
		return value{}, fmt.Errorf("capture %s has no source", capture.Name)
	}
	if g.fnHir == nil || !g.fnHir.HiddenEnv {
		return value{}, fmt.Errorf("capture source env used outside closure")
	}
	parent := capture.SourceCapture
	layoutInfo, err := g.closureLayout()
	if err != nil || layoutInfo == nil {
		return value{}, fmt.Errorf("closure env layout unavailable")
	}
	if parent.Mode == hir.CaptureShared || parent.Mode == hir.CaptureMut {
		fieldIdx := layoutInfo.captureFields[parent]
		zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
		fieldPtr := g.builder.GEP(layoutInfo.llvmType, g.env, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(fieldIdx)).Value}, "capture.source")
		loadedPtr := g.builder.Load[llvm.DynT](fieldPtr, g.ctx.Ptr(0).DynType(), capture.Name+".ref")
		ptr, err := loadedPtr.Value.As[llvm.PtrT]()
		if err != nil {
			return value{}, err
		}
		t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, capture.Type)
		if err != nil {
			return value{}, err
		}
		loaded := g.builder.Load[llvm.DynT](ptr, t.DynType(), capture.Name)
		return loaded.Value, nil
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	fieldIdx := layoutInfo.captureFields[parent]
	fieldPtr := g.builder.GEP(layoutInfo.llvmType, g.env, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(fieldIdx)).Value}, "capture.source")
	t, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, capture.Type)
	if err != nil {
		return value{}, err
	}
	loaded := g.builder.Load[llvm.DynT](fieldPtr, t.DynType(), capture.Name)
	return loaded.Value, nil
}

func (g *functionGenerator) loadCaptureSourcePointer(capture *hir.Capture) (value, error) {
	if capture.SourceLocal != nil {
		slot, ok := g.slots[capture.SourceLocal]
		if !ok {
			return value{}, fmt.Errorf("captured local %s has no stack slot", capture.SourceLocal.Name)
		}
		return slot.Dyn(), nil
	}
	if capture.SourceCapture == nil {
		return value{}, fmt.Errorf("capture %s has no source", capture.Name)
	}
	if g.fnHir == nil || !g.fnHir.HiddenEnv {
		return value{}, fmt.Errorf("capture source env used outside closure")
	}
	parent := capture.SourceCapture
	layoutInfo, err := g.closureLayout()
	if err != nil || layoutInfo == nil {
		return value{}, fmt.Errorf("closure env layout unavailable")
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	fieldIdx := layoutInfo.captureFields[parent]
	fieldPtr := g.builder.GEP(layoutInfo.llvmType, g.env, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(fieldIdx)).Value}, "capture.source.ptr")
	if parent.Mode == hir.CaptureShared || parent.Mode == hir.CaptureMut {
		loaded := g.builder.Load[llvm.DynT](fieldPtr, g.ctx.Ptr(0).DynType(), capture.Name+".ref")
		return loaded.Value, nil
	}
	return fieldPtr.Dyn(), nil
}

func (g *functionGenerator) fnExpr(e *hir.FnExpr) (value, bool, error) {
	if e.Function == nil || e.Type == nil {
		return value{}, false, fmt.Errorf("closure expression is incomplete")
	}
	target, ok := g.functions[e.Function.Key()]
	if !ok {
		return value{}, false, fmt.Errorf("closure %s has no declaration", e.Function.Name)
	}
	codePtr, err := functionPointer(target)
	if err != nil {
		return value{}, false, err
	}
	var envPtr llvm.Value[llvm.PtrT]
	if len(e.Function.Captures) == 0 {
		envPtr = g.ctx.ConstNull(g.ctx.Ptr(0))
	} else {
		layoutInfo, err := closureLayoutOf(g.ctx, g.layout, g.shared.typeCtx, e.Function)
		if err != nil {
			return value{}, false, err
		}
		dropFn, err := g.shared.ensureClosureDrop(e.Function)
		if err != nil {
			return value{}, false, err
		}
		dropPtr, err := functionPointer(dropFn)
		if err != nil {
			return value{}, false, err
		}
		size := g.layout.StoreSizeOfType(layoutInfo.llvmType)
		sizeValue := g.ctx.ConstInt(g.ctx.Int(64), size)
		alloc := g.builder.Call[llvm.PtrT](g.shared.mallocFunction(), []llvm.AnyValue{sizeValue.Dyn()}, "closure.env")
		envPtr = alloc.Value
		zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
		field0 := g.builder.GEP(layoutInfo.llvmType, envPtr, []llvm.ValueRef[llvm.IntT]{zero, zero}, "")
		g.builder.Store(dropPtr.Dyn(), field0)
		field1 := g.builder.GEP(layoutInfo.llvmType, envPtr, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), 1).Value}, "")
		g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 0), field1)
		for _, capture := range e.Function.Captures {
			fieldIdx := layoutInfo.captureFields[capture]
			fieldPtr := g.builder.GEP(layoutInfo.llvmType, envPtr, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(fieldIdx)).Value}, "capture.field")
			var stored llvm.AnyValue
			switch capture.Mode {
			case hir.CaptureShared, hir.CaptureMut:
				ptrVal, err := g.loadCaptureSourcePointer(capture)
				if err != nil {
					return value{}, false, err
				}
				stored = ptrVal
			default:
				val, err := g.loadCaptureSourceValue(capture)
				if err != nil {
					return value{}, false, err
				}
				stored = val
			}
			g.builder.Store(stored, fieldPtr)
			if capture.Mode == hir.CaptureMove {
				if capture.SourceLocal != nil {
					g.clearLocalDrop(capture.SourceLocal)
				} else if capture.SourceCapture != nil {
					g.clearParentCaptureMoveFlag(capture.SourceCapture)
				}
				flagIdx, hasFlag := layoutInfo.moveFlags[capture]
				if hasFlag {
					flagPtr := g.builder.GEP(layoutInfo.llvmType, envPtr, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(flagIdx)).Value}, "")
					g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 1), flagPtr)
				}
			}
		}
	}
	pairType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, e.Type)
	if err != nil {
		return value{}, false, err
	}
	agg := g.ctx.ConstZero(pairType.DynType()).Dyn()
	agg = g.builder.InsertValue[llvm.DynT](agg, codePtr.Dyn(), []uint32{0}, "closure.code")
	agg = g.builder.InsertValue[llvm.DynT](agg, envPtr.Dyn(), []uint32{1}, "closure.env")
	return agg, true, nil
}

func (g *functionGenerator) captureRef(e *hir.CaptureRef) (value, bool, error) {
	if g.fnHir == nil || !g.fnHir.HiddenEnv {
		return value{}, false, fmt.Errorf("capture reference outside closure")
	}
	layoutInfo, err := g.closureLayout()
	if err != nil || layoutInfo == nil {
		return value{}, false, fmt.Errorf("capture reference without env layout")
	}
	if e.Capture == nil {
		return value{}, false, fmt.Errorf("capture reference without capture")
	}
	val, err := g.loadEnvCaptureValue(e.Capture, layoutInfo)
	if err != nil {
		return value{}, false, err
	}
	if e.Move && e.Capture.Mode == hir.CaptureMove {
		g.clearCaptureMoveFlag(e.Capture)
	}
	return val, true, nil
}

func (g *functionGenerator) captureAddress(e *hir.CaptureRef) (value, error) {
	if g.fnHir == nil || !g.fnHir.HiddenEnv || e.Capture == nil {
		return value{}, fmt.Errorf("capture address outside closure")
	}
	layoutInfo, err := g.closureLayout()
	if err != nil || layoutInfo == nil {
		return value{}, fmt.Errorf("capture address without env layout")
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	fieldIdx := layoutInfo.captureFields[e.Capture]
	fieldPtr := g.builder.GEP(layoutInfo.llvmType, g.env, []llvm.ValueRef[llvm.IntT]{zero, g.ctx.ConstInt(g.ctx.Int(32), uint64(fieldIdx)).Value}, "capture.field")
	if e.Capture.Mode == hir.CaptureShared || e.Capture.Mode == hir.CaptureMut {
		loaded := g.builder.Load[llvm.DynT](fieldPtr, g.ctx.Ptr(0).DynType(), e.Capture.Name+".ref")
		ptr, err := loaded.Value.As[llvm.PtrT]()
		if err != nil {
			return value{}, err
		}
		return ptr.Dyn(), nil
	}
	return fieldPtr.Dyn(), nil
}

func (g *functionGenerator) checkOnceEntry() error {
	if g.fnHir == nil || !g.fnHir.Once || !g.fnHir.HiddenEnv || len(g.fnHir.Captures) == 0 {
		return nil
	}
	headerType := g.ctx.Struct([]llvm.AnyType{g.ctx.Ptr(0), g.ctx.Int(1)}, false)
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	consumedPtr := g.builder.GEP(headerType, g.env, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
	loaded := g.builder.Load[llvm.DynT](consumedPtr, g.ctx.Int(1).DynType(), "closure.consumed")
	consumed, err := g.asInt(loaded.Value)
	if err != nil {
		return err
	}
	if err := g.branchOnTrap(consumed); err != nil {
		return err
	}
	g.builder.Store(g.ctx.ConstInt(g.ctx.Int(1), 1), consumedPtr)
	return nil
}
