package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/go-llvm"
)

func closureEnvType(ctx *llvm.Context, layout *llvm.DataLayout, captures []*hir.Capture) (llvm.AnyType, error) {
	fields := make([]llvm.AnyType, len(captures))
	for i, capture := range captures {
		t, err := llvmTypeOf(ctx, layout, capture.Type)
		if err != nil {
			return nil, fmt.Errorf("capture %s: %w", capture.Name, err)
		}
		fields[i] = t
	}
	return ctx.Struct(fields, false), nil
}

func (g *functionGenerator) loadCaptureSource(capture *hir.Capture) (value, error) {
	if capture.SourceLocal != nil {
		slot, ok := g.slots[capture.SourceLocal]
		if !ok {
			return value{}, fmt.Errorf("captured local %s has no stack slot", capture.SourceLocal.Name)
		}
		t, err := llvmTypeOf(g.ctx, g.layout, capture.Type)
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
	envType, err := closureEnvType(g.ctx, g.layout, g.fnHir.Captures)
	if err != nil {
		return value{}, err
	}
	t, err := llvmTypeOf(g.ctx, g.layout, capture.Type)
	if err != nil {
		return value{}, err
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	index := g.ctx.ConstInt(g.ctx.Int(32), uint64(capture.SourceCapture.Index)).Value
	fieldPtr := g.builder.GEP(envType, g.env, []llvm.ValueRef[llvm.IntT]{zero, index}, "capture.source")
	loaded := g.builder.Load[llvm.DynT](fieldPtr, t.DynType(), capture.Name)
	return loaded.Value, nil
}

func (g *functionGenerator) fnExpr(e *hir.FnExpr) (value, bool, error) {
	if e.Function == nil || e.Type == nil {
		return value{}, false, fmt.Errorf("closure expression is incomplete")
	}
	target, ok := g.functions[e.Function]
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
		envType, err := closureEnvType(g.ctx, g.layout, e.Function.Captures)
		if err != nil {
			return value{}, false, err
		}
		size := g.layout.StoreSizeOfType(envType)
		sizeValue := g.ctx.ConstInt(g.ctx.Int(64), size)
		alloc := g.builder.Call[llvm.PtrT](g.shared.mallocFunction(), []llvm.AnyValue{sizeValue.Dyn()}, "closure.env")
		envPtr = alloc.Value
		zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
		for _, capture := range e.Function.Captures {
			captured, err := g.loadCaptureSource(capture)
			if err != nil {
				return value{}, false, err
			}
			index := g.ctx.ConstInt(g.ctx.Int(32), uint64(capture.Index)).Value
			fieldPtr := g.builder.GEP(envType, envPtr, []llvm.ValueRef[llvm.IntT]{zero, index}, "capture.field")
			g.builder.Store(captured, fieldPtr)
		}
	}
	pairType, err := llvmTypeOf(g.ctx, g.layout, e.Type)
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
	envType, err := closureEnvType(g.ctx, g.layout, g.fnHir.Captures)
	if err != nil {
		return value{}, false, err
	}
	t, err := llvmTypeOf(g.ctx, g.layout, e.Type)
	if err != nil {
		return value{}, false, err
	}
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	index := g.ctx.ConstInt(g.ctx.Int(32), uint64(e.Capture.Index)).Value
	fieldPtr := g.builder.GEP(envType, g.env, []llvm.ValueRef[llvm.IntT]{zero, index}, "capture.field")
	loaded := g.builder.Load[llvm.DynT](fieldPtr, t.DynType(), e.Capture.Name)
	return loaded.Value, true, nil
}
