package lower

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func (l *lowerer) closureLayout(fn *hir.Function) *closureLayout {
	if fn == nil || len(fn.Captures) == 0 {
		return nil
	}
	if layout, ok := l.closureLayouts[fn]; ok {
		return layout
	}
	layout := &closureLayout{
		fn:            fn,
		captureFields: make(map[*hir.Capture]uint64, len(fn.Captures)),
		moveFlags:     make(map[*hir.Capture]uint64),
	}
	fields := []types.StructField{
		{Name: "$drop", Type: l.rawPtrType},
		{Name: "$consumed", Type: types.BoolType},
	}
	for _, capture := range fn.Captures {
		var fieldType types.Type
		switch capture.Mode {
		case hir.CaptureShared, hir.CaptureMut:
			fieldType = &types.Ptr{Elem: capture.Type}
		default:
			fieldType = capture.Type
		}
		layout.captureFields[capture] = uint64(len(fields))
		fields = append(fields, types.StructField{Name: capture.Name, Type: fieldType})
	}
	for _, capture := range fn.Captures {
		if capture.Mode != hir.CaptureMove {
			continue
		}
		layout.moveFlags[capture] = uint64(len(fields))
		layout.moveCaptures = append(layout.moveCaptures, capture)
		fields = append(fields, types.StructField{Name: "$moved." + capture.Name, Type: types.BoolType})
	}
	layout.envStruct = l.tctx.NewStruct(fn.PackagePath, fields)
	layout.envPtrType = &types.Ptr{Elem: layout.envStruct}
	layout.dropSymbol = symbol.Key{
		PackagePath: fn.PackagePath,
		Name:        "$envdrop$" + fn.Name,
	}
	l.closureLayouts[fn] = layout
	l.envDrops = append(l.envDrops, layout)
	return layout
}

func (f *funcLowerer) capturePlace(capture *hir.Capture) (lir.Place, types.Type) {
	if capture == nil || f.layout == nil || f.layout.captureFields == nil {
		f.fail("capture reference without closure layout")
	}
	idx, ok := f.layout.captureFields[capture]
	if !ok {
		f.fail("unknown capture %s", capture.Name)
	}
	base := lir.LocalPlace(f.envParam).With(lir.Projection{Kind: lir.ProjDeref})
	place := base.With(lir.Projection{Kind: lir.ProjField, Index: idx})
	if capture.Mode == hir.CaptureShared || capture.Mode == hir.CaptureMut {
		place = place.With(lir.Projection{Kind: lir.ProjDeref})
	}
	return place, capture.Type
}

func (f *funcLowerer) clearCaptureMoveFlag(capture *hir.Capture) {
	if capture == nil || capture.Mode != hir.CaptureMove || f.layout == nil {
		return
	}
	idx, ok := f.layout.moveFlags[capture]
	if !ok {
		return
	}
	base := lir.LocalPlace(f.envParam).With(lir.Projection{Kind: lir.ProjDeref})
	flagPlace := base.With(lir.Projection{Kind: lir.ProjField, Index: idx})
	f.assign(flagPlace, &lir.Use{
		Pos:   f.hirFn.Pos,
		Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
	}, f.hirFn.Pos)
}

func (f *funcLowerer) captureSourcePlace(capture *hir.Capture) (lir.Place, types.Type) {
	if capture.SourceLocal != nil {
		return f.localPlace(capture.SourceLocal), f.localType(capture.SourceLocal)
	}
	if capture.SourceCapture != nil {
		return f.capturePlace(capture.SourceCapture)
	}
	f.fail("capture %s has no source", capture.Name)
	return lir.Place{}, nil
}

func (f *funcLowerer) lowerClosure(e *hir.FnExpr) (lir.Operand, bool) {
	pos := e.Position()
	if e.Function == nil || e.Type == nil {
		f.fail("closure expression is incomplete")
	}
	closureType, ok := e.Type.(*types.Function)
	if !ok {
		f.fail("closure expression has non-function type %s", e.Type)
	}
	layout := f.l.closureLayout(e.Function)
	var envOperand lir.Operand
	if layout == nil {
		envOperand = lir.ConstOperand(lir.ConstValue{Kind: lir.ConstNull}, f.l.rawPtrType)
	} else {
		fields := make([]lir.Operand, len(layout.envStruct.Fields))
		dropFnAddr := f.materialize(&lir.FnAddr{Pos: pos, Target: layout.dropSymbol, Type: f.l.rawPtrType}, f.l.rawPtrType, pos, "env.drop")
		fields[0] = dropFnAddr
		fields[1] = lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType)
		for _, capture := range e.Function.Captures {
			idx := layout.captureFields[capture]
			srcPlace, srcType := f.captureSourcePlace(capture)
			switch capture.Mode {
			case hir.CaptureShared, hir.CaptureMut:
				ptrType := &types.Ptr{Elem: capture.Type}
				fields[idx] = f.materialize(&lir.AddrOf{Pos: pos, Place: srcPlace, Type: ptrType}, ptrType, pos, "cap.ptr")
			default:
				fields[idx] = f.loadSnapshot(srcPlace, srcType, pos, "cap.value")
			}
		}
		for _, capture := range e.Function.Captures {
			if capture.Mode != hir.CaptureMove {
				continue
			}
			idx, ok := layout.moveFlags[capture]
			if !ok {
				f.fail("missing move flag for capture %s", capture.Name)
			}
			fields[idx] = lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType)
		}
		envValue := f.materialize(&lir.Aggregate{
			Pos: pos, Kind: lir.AggregateStruct, Type: layout.envStruct, Elems: fields,
		}, layout.envStruct, pos, "env.value")
		envPtr := f.materialize(&lir.HeapAlloc{
			Pos: pos, Value: envValue, ElemType: layout.envStruct, Type: layout.envPtrType,
		}, layout.envPtrType, pos, "env.ptr")
		envOperand = envPtr
		for _, capture := range e.Function.Captures {
			if capture.Mode != hir.CaptureMove {
				continue
			}
			if capture.SourceLocal != nil {
				f.clearLocalDrop(capture.SourceLocal)
			} else if capture.SourceCapture != nil {
				f.clearCaptureMoveFlag(capture.SourceCapture)
			}
		}
	}
	pair := f.materialize(&lir.ClosureValue{
		Pos: pos, Target: e.Function.Key(), Env: envOperand, Type: closureType,
	}, e.Type, pos, "closure")
	return pair, true
}

func (f *funcLowerer) emitOnceCheck(pos reader.Position) {
	if f.layout == nil {
		return
	}
	base := lir.LocalPlace(f.envParam).With(lir.Projection{Kind: lir.ProjDeref})
	consumedPlace := base.With(lir.Projection{Kind: lir.ProjField, Index: 1})
	trapBlock := f.newBlock("once.trap")
	okBlock := f.newBlock("once.ok")
	f.branch(lir.PlaceOperand(consumedPlace, types.BoolType), trapBlock, okBlock, pos)
	f.start(trapBlock)
	f.trap(pos)
	f.start(okBlock)
	f.assign(consumedPlace, &lir.Use{
		Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType),
	}, pos)
}

func (l *lowerer) emitEnvDrop(layout *closureLayout) {
	if layout == nil {
		return
	}
	pkg := l.packageFor(layout.fn.PackagePath)
	lf := &lir.Function{
		Symbol: layout.dropSymbol,
		Name:   layout.dropSymbol.Name,
		Pos:    layout.fn.Pos,
		Result: types.UnitType,
	}
	pkg.Functions = append(pkg.Functions, lf)
	b := newBuilder(l, lf)
	param := b.newLocal("$env", layout.envPtrType)
	lf.Params = []lir.LocalID{param}
	entry := b.newBlock("entry")
	b.start(entry)
	base := lir.LocalPlace(param).With(lir.Projection{Kind: lir.ProjDeref})
	pos := layout.fn.Pos
	for _, capture := range layout.moveCaptures {
		flagIdx, ok := layout.moveFlags[capture]
		if !ok {
			b.fail("missing env move flag for %s", capture.Name)
		}
		fieldIdx, ok := layout.captureFields[capture]
		if !ok {
			b.fail("missing env capture field for %s", capture.Name)
		}
		flagPlace := base.With(lir.Projection{Kind: lir.ProjField, Index: flagIdx})
		fieldPlace := base.With(lir.Projection{Kind: lir.ProjField, Index: fieldIdx})
		thenBlock := b.newBlock("envdrop.then")
		mergeBlock := b.newBlock("envdrop.merge")
		b.branch(lir.PlaceOperand(flagPlace, types.BoolType), thenBlock, mergeBlock, pos)
		b.start(thenBlock)
		b.dropGlueCall(l, capture.Type, fieldPlace, pos)
		if !b.terminated {
			b.jump(mergeBlock, pos)
		}
		b.start(mergeBlock)
	}
	b.emit(&lir.HeapFree{Pos: pos, Pointer: lir.PlaceOperand(lir.LocalPlace(param), layout.envPtrType)})
	b.ret(nil, pos)
	b.finish()
}
