package lower

import (
	"fmt"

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
		moveRoots:     make(map[*hir.Capture]*dropNode),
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
	builder := &dropNodeBuilder{
		l:           l,
		partialCopy: l.partialCopyAggregates(fn),
		alloc: func(name string, dims []uint64) dropFlag {
			idx := uint64(len(fields))
			flag := dropFlag{
				isEnv:    true,
				envField: idx,
				dims:     append([]uint64(nil), dims...),
			}
			fields = append(fields, types.StructField{
				Name: fmt.Sprintf("$dropflag.%d", idx),
				Type: dropFlagType(l.tctx, dims),
			})
			layout.envFlagFields = append(layout.envFlagFields, flag)
			return flag
		},
	}
	partialCaptures := l.partialDropTargets(fn).captures
	for _, capture := range fn.Captures {
		if capture.Mode != hir.CaptureMove {
			continue
		}
		layout.moveCaptures = append(layout.moveCaptures, capture)
		var root *dropNode
		if l.needsDrop(capture.Type) && !partialCaptures[capture] {
			if _, hasMethod := l.dropMethodFor(capture.Type); !hasMethod {
				root = &dropNode{
					typ:       capture.Type,
					wholeGlue: true,
					flag:      builder.alloc("$env."+capture.Name, nil),
					hasFlag:   true,
				}
			}
		}
		if root == nil {
			root = builder.build(capture.Type, "$env."+capture.Name, nil, false)
		}
		if root != nil {
			layout.moveRoots[capture] = root
		}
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
	root := f.layout.moveRoots[capture]
	if root == nil {
		return
	}
	f.setNodeFlags(root, false)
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

func boolFlagConstValue(dims []uint64, value bool) lir.ConstValue {
	if len(dims) == 0 {
		return lir.ConstValue{Kind: lir.ConstBool, Bool: value}
	}
	elem := boolFlagConstValue(dims[1:], value)
	elems := make([]lir.ConstValue, dims[0])
	for i := range elems {
		elems[i] = elem
	}
	return lir.ConstValue{Kind: lir.ConstArray, Elems: elems}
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
		for _, flag := range layout.envFlagFields {
			fields[flag.envField] = lir.ConstOperand(
				boolFlagConstValue(flag.dims, true),
				dropFlagType(f.l.tctx, flag.dims),
			)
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
	fl := &funcLowerer{
		builder:                newBuilder(l, lf),
		l:                      l,
		hirFn:                  layout.fn,
		locals:                 make(map[*hir.Local]lir.LocalID),
		dropTrees:              make(map[*hir.Local]*dropNode),
		dropRoots:              make(map[lir.LocalID]*dropNode),
		forcePartialDropLocals: make(map[*hir.Local]bool),
		tempOwners:             make(map[lir.LocalID]*hir.Local),
		freshTemps:             make(map[lir.LocalID]bool),
		layout:                 layout,
	}
	param := fl.newLocal("$env", layout.envPtrType)
	lf.Params = []lir.LocalID{param}
	fl.envParam = param
	entry := fl.newBlock("entry")
	fl.start(entry)
	base := lir.LocalPlace(param).With(lir.Projection{Kind: lir.ProjDeref})
	pos := layout.fn.Pos
	for _, capture := range layout.moveCaptures {
		root := layout.moveRoots[capture]
		if root == nil {
			continue
		}
		fieldIdx, ok := layout.captureFields[capture]
		if !ok {
			fl.fail("missing env capture field for %s", capture.Name)
		}
		fieldPlace := base.With(lir.Projection{Kind: lir.ProjField, Index: fieldIdx})
		fl.dropNodeAt(fieldPlace, root, nil)
	}
	if !fl.terminated {
		fl.emit(&lir.HeapFree{Pos: pos, Pointer: lir.PlaceOperand(lir.LocalPlace(param), layout.envPtrType)})
		fl.ret(nil, pos)
	}
	fl.finish()
}
