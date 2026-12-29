package lower

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

type dropPathKind uint8

const (
	dropPathField dropPathKind = iota + 1
	dropPathTuple
	dropPathArray
)

type dropStep struct {
	kind  dropPathKind
	index uint64
}

type dropChild struct {
	transparent bool
	step        dropStep
	node        *dropNode
}

type dropNode struct {
	typ         types.Type
	method      symbol.Key
	hasMethod   bool
	enumPayload bool
	wholeArray  bool
	funcValue   bool
	flag        lir.LocalID
	hasFlag     bool
	children    []dropChild
}

func (f *funcLowerer) newDropFlag(name string) lir.LocalID {
	id := f.newLocal(name+".drop", types.BoolType)
	f.assign(lir.LocalPlace(id), &lir.Use{
		Pos:   f.hirFn.Pos,
		Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
	}, f.hirFn.Pos)
	return id
}

func (f *funcLowerer) buildDropNode(typ types.Type, name string) *dropNode {
	if typ == nil || !f.l.needsDrop(typ) {
		return nil
	}
	node := &dropNode{typ: typ}
	if method, ok := f.l.dropMethodFor(typ); ok {
		node.method = method
		node.hasMethod = true
		node.flag = f.newDropFlag(name)
		node.hasFlag = true
	}
	switch t := typ.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			break
		}
		switch u := t.Underlying.(type) {
		case *types.Struct:
			for i, field := range u.Fields {
				if !f.l.needsDrop(field.Type) {
					continue
				}
				child := f.buildDropNode(field.Type, fmt.Sprintf("%s.f%d", name, i))
				if child != nil {
					node.children = append(node.children, dropChild{
						step: dropStep{kind: dropPathField, index: uint64(i)}, node: child,
					})
				}
			}
		case *types.Enum:
			if enumPayloadNeedsDrop(f.l, u) {
				if !node.hasFlag {
					node.flag = f.newDropFlag(name)
					node.hasFlag = true
				}
				node.enumPayload = true
			}
		default:
			if f.l.needsDrop(u) {
				if child := f.buildDropNode(u, name+".new"); child != nil {
					node.children = append(node.children, dropChild{transparent: true, node: child})
				}
			}
		}
	case *types.Struct:
		for i, field := range t.Fields {
			if !f.l.needsDrop(field.Type) {
				continue
			}
			if child := f.buildDropNode(field.Type, fmt.Sprintf("%s.f%d", name, i)); child != nil {
				node.children = append(node.children, dropChild{
					step: dropStep{kind: dropPathField, index: uint64(i)}, node: child,
				})
			}
		}
	case *types.Tuple:
		for i, elem := range t.Elems {
			if !f.l.needsDrop(elem) {
				continue
			}
			if child := f.buildDropNode(elem, fmt.Sprintf("%s.t%d", name, i)); child != nil {
				node.children = append(node.children, dropChild{
					step: dropStep{kind: dropPathTuple, index: uint64(i)}, node: child,
				})
			}
		}
	case *types.Array:
		if t.Length > 0 && f.l.needsDrop(t.Elem) {
			if t.Length <= 256 {
				for i := uint64(0); i < t.Length; i++ {
					if child := f.buildDropNode(t.Elem, fmt.Sprintf("%s.a%d", name, i)); child != nil {
						node.children = append(node.children, dropChild{
							step: dropStep{kind: dropPathArray, index: i}, node: child,
						})
					}
				}
			} else {
				node.flag = f.newDropFlag(name)
				node.hasFlag = true
				node.wholeArray = true
			}
		}
	case *types.Enum:
		if enumPayloadNeedsDrop(f.l, t) {
			if !node.hasFlag {
				node.flag = f.newDropFlag(name)
				node.hasFlag = true
			}
			node.enumPayload = true
		}
	case *types.Function:
		node.flag = f.newDropFlag(name)
		node.hasFlag = true
		node.funcValue = true
	}
	if !node.hasFlag && len(node.children) == 0 && !node.hasMethod {
		return nil
	}
	return node
}

func enumPayloadNeedsDrop(l *lowerer, e *types.Enum) bool {
	if e == nil {
		return false
	}
	for _, variant := range e.Variants {
		if variant.Type != nil && l.needsDrop(variant.Type) {
			return true
		}
	}
	return false
}

func enumTypeOf(t types.Type) *types.Enum {
	if t == nil {
		return nil
	}
	switch t := t.(type) {
	case *types.Nominal:
		if t.Underlying != nil {
			return enumTypeOf(t.Underlying)
		}
	case *types.Enum:
		return t
	}
	return nil
}

func (f *funcLowerer) ensureLocalDrop(local *hir.Local) {
	if local == nil || local.Type == nil || !f.l.needsDrop(local.Type) {
		return
	}
	if f.dropTrees[local] != nil {
		return
	}
	f.dropTrees[local] = f.buildDropNode(local.Type, local.Name)
}

func (f *funcLowerer) setNodeFlags(node *dropNode, initialized bool) {
	if node == nil || f.terminated {
		return
	}
	if node.hasFlag {
		f.assign(lir.LocalPlace(node.flag), &lir.Use{
			Pos:   f.hirFn.Pos,
			Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: initialized}, types.BoolType),
		}, f.hirFn.Pos)
	}
	for _, child := range node.children {
		f.setNodeFlags(child.node, initialized)
	}
}

func (f *funcLowerer) initLocalDrop(local *hir.Local) {
	f.setNodeFlags(f.dropTrees[local], true)
}

func (f *funcLowerer) clearLocalDrop(local *hir.Local) {
	f.setNodeFlags(f.dropTrees[local], false)
}

func (f *funcLowerer) dropLocal(local *hir.Local) {
	if local == nil || f.terminated {
		return
	}
	node := f.dropTrees[local]
	if node == nil {
		return
	}
	f.dropNodeAt(f.localPlace(local), node)
}

func (f *funcLowerer) dropNodeAt(place lir.Place, node *dropNode) {
	if node == nil || f.terminated {
		return
	}
	pos := f.hirFn.Pos
	if node.hasFlag {
		thenBlock := f.newBlock("drop.then")
		mergeBlock := f.newBlock("drop.merge")
		flagOp := lir.PlaceOperand(lir.LocalPlace(node.flag), types.BoolType)
		f.branch(flagOp, thenBlock, mergeBlock, pos)
		f.start(thenBlock)
		f.assign(lir.LocalPlace(node.flag), &lir.Use{
			Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
		}, pos)
		if node.hasMethod {
			f.dropMethodCall(node.method, place, node.typ, pos)
		}
		if node.enumPayload {
			if en := enumTypeOf(node.typ); en != nil {
				f.emitDropGlueCall(en, place, pos)
			}
		}
		if node.wholeArray {
			f.emitDropGlueCall(node.typ, place, pos)
		}
		if node.funcValue {
			f.emitDropGlueCall(node.typ, place, pos)
		}
		if !f.terminated {
			f.jump(mergeBlock, pos)
		}
		f.start(mergeBlock)
	}
	for _, child := range node.children {
		if f.terminated {
			return
		}
		childPlace := place
		if !child.transparent {
			switch child.step.kind {
			case dropPathField:
				childPlace = childPlace.With(lir.Projection{Kind: lir.ProjField, Index: child.step.index})
			case dropPathTuple:
				childPlace = childPlace.With(lir.Projection{Kind: lir.ProjTuple, Index: child.step.index})
			case dropPathArray:
				childPlace = childPlace.With(lir.Projection{Kind: lir.ProjArrayConst, Index: child.step.index})
			}
		}
		f.dropNodeAt(childPlace, child.node)
	}
}

func (f *funcLowerer) dropMethodCall(method symbol.Key, place lir.Place, typ types.Type, pos reader.Position) {
	refType := &types.Ref{Elem: typ, Mutable: true}
	f.dropMethodCallB(method, place, refType, pos)
}

func (f *funcLowerer) dropMethodCallB(method symbol.Key, place lir.Place, refType types.Type, pos reader.Position) {
	if f.terminated {
		return
	}
	arg := f.materialize(&lir.Borrow{Pos: pos, Place: place, Type: refType}, refType, pos, "drop.this")
	f.emit(&lir.Call{Pos: pos, Callee: method, Args: []lir.Operand{arg}, Result: types.UnitType})
}

func (f *funcLowerer) emitDropGlueCall(typ types.Type, place lir.Place, pos reader.Position) {
	f.builder.dropGlueCall(f.l, typ, place, pos)
}

func (b *builder) dropGlueCall(l *lowerer, typ types.Type, place lir.Place, pos reader.Position) {
	if typ == nil || !l.needsDrop(typ) || b.terminated {
		return
	}
	sym, ok := l.ensureDropGlue(b.fn.Symbol.PackagePath, typ)
	if !ok {
		return
	}
	placeType, err := l.out.PlaceType(b.fn, place)
	if err != nil {
		b.fail("drop place type: %v", err)
	}
	ptrType := &types.Ptr{Elem: placeType}
	addr := b.materialize(&lir.AddrOf{Pos: pos, Place: place, Type: ptrType}, ptrType, pos, "drop.addr")
	wantPtr := &types.Ptr{Elem: typ}
	if !types.Equal(placeType, typ) {
		addr = b.materialize(&lir.Cast{
			Pos: pos, Value: addr, SourceType: ptrType, Type: wantPtr,
		}, wantPtr, pos, "drop.cast")
	}
	b.emit(&lir.Call{Pos: pos, Callee: sym, Args: []lir.Operand{addr}, Result: types.UnitType})
}

func (b *builder) dropMethodCallGenerated(l *lowerer, method symbol.Key, place lir.Place, typ types.Type, pos reader.Position) {
	refType := &types.Ref{Elem: typ, Mutable: true}
	arg := b.materialize(&lir.Borrow{Pos: pos, Place: place, Type: refType}, refType, pos, "drop.this")
	b.emit(&lir.Call{Pos: pos, Callee: method, Args: []lir.Operand{arg}, Result: types.UnitType})
}

func (l *lowerer) emitDropGlue(typ types.Type, sym symbol.Key) {
	pkg := l.packageFor(sym.PackagePath)
	lf := &lir.Function{
		Symbol: sym,
		Name:   sym.Name,
		Pos:    reader.Position{},
		Result: types.UnitType,
	}
	pkg.Functions = append(pkg.Functions, lf)
	b := newBuilder(l, lf)
	paramType := &types.Ptr{Elem: typ}
	param := b.newLocal("$self", paramType)
	lf.Params = []lir.LocalID{param}
	entry := b.newBlock("entry")
	b.start(entry)
	valuePlace := lir.LocalPlace(param).With(lir.Projection{Kind: lir.ProjDeref})
	b.emitDropGlueBody(l, typ, valuePlace)
	if !b.terminated {
		b.ret(nil, lf.Pos)
	}
	b.finish()
}

func (b *builder) emitDropGlueBody(l *lowerer, typ types.Type, place lir.Place) {
	pos := b.fn.Pos
	if method, ok := l.dropMethodFor(typ); ok {
		b.dropMethodCallGenerated(l, method, place, typ, pos)
	}
	switch t := typ.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			return
		}
		if l.needsDrop(t.Underlying) {
			b.dropGlueCall(l, t.Underlying, place, pos)
		}
	case *types.Struct:
		for i, field := range t.Fields {
			if !l.needsDrop(field.Type) {
				continue
			}
			child := place.With(lir.Projection{Kind: lir.ProjField, Index: uint64(i)})
			b.dropGlueCall(l, field.Type, child, pos)
		}
	case *types.Tuple:
		for i, elem := range t.Elems {
			if !l.needsDrop(elem) {
				continue
			}
			child := place.With(lir.Projection{Kind: lir.ProjTuple, Index: uint64(i)})
			b.dropGlueCall(l, elem, child, pos)
		}
	case *types.Array:
		if t.Length == 0 || !l.needsDrop(t.Elem) {
			return
		}
		idxType := types.Usize
		idx := b.newLocal("$i", idxType)
		idxPlace := lir.LocalPlace(idx)
		b.assign(idxPlace, &lir.Use{
			Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 0}, idxType),
		}, pos)
		condBlock := b.newBlock("drop.arr.cond")
		bodyBlock := b.newBlock("drop.arr.body")
		endBlock := b.newBlock("drop.arr.end")
		b.jump(condBlock, pos)
		b.start(condBlock)
		cond := b.materialize(&lir.Binary{
			Pos: pos, Op: lir.Lt, Type: types.BoolType, OperandType: idxType,
			Left:  lir.PlaceOperand(idxPlace, idxType),
			Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: t.Length}, idxType),
		}, types.BoolType, pos, "arr.cmp")
		b.branch(cond, bodyBlock, endBlock, pos)
		b.start(bodyBlock)
		child := place.With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: idx})
		b.dropGlueCall(l, t.Elem, child, pos)
		next := b.materialize(&lir.Binary{
			Pos: pos, Op: lir.Add, Type: idxType, OperandType: idxType,
			Left:  lir.PlaceOperand(idxPlace, idxType),
			Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, idxType),
		}, idxType, pos, "arr.next")
		b.assign(idxPlace, &lir.Use{Pos: pos, Value: next}, pos)
		b.jump(condBlock, pos)
		b.start(endBlock)
	case *types.Enum:
		if !enumPayloadNeedsDrop(l, t) {
			return
		}
		if len(t.Variants) == 1 {
			v := t.Variants[0]
			if v.Type != nil && l.needsDrop(v.Type) {
				child := place.With(lir.Projection{Kind: lir.ProjVariantPayload, Index: 0})
				b.dropGlueCall(l, v.Type, child, pos)
			}
			return
		}
		tagType := types.Int{Bits: t.TagBits, Signed: false}
		tagPlace := place.With(lir.Projection{Kind: lir.ProjEnumTag})
		endBlock := b.newBlock("drop.enum.end")
		for i, variant := range t.Variants {
			if variant.Type == nil || !l.needsDrop(variant.Type) {
				continue
			}
			caseBlock := b.newBlock("drop.enum.case")
			nextBlock := b.newBlock("drop.enum.next")
			cond := b.materialize(&lir.Binary{
				Pos: pos, Op: lir.Eq, Type: types.BoolType, OperandType: tagType,
				Left:  lir.PlaceOperand(tagPlace, tagType),
				Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: variant.Discriminant}, tagType),
			}, types.BoolType, pos, "enum.tag")
			b.branch(cond, caseBlock, nextBlock, pos)
			b.start(caseBlock)
			child := place.With(lir.Projection{Kind: lir.ProjVariantPayload, Index: uint64(i)})
			b.dropGlueCall(l, variant.Type, child, pos)
			if !b.terminated {
				b.jump(endBlock, pos)
			}
			b.start(nextBlock)
		}
		b.jump(endBlock, pos)
		b.start(endBlock)
	case *types.Function:
		if b.terminated {
			return
		}
		envPlace := place.With(lir.Projection{Kind: lir.ProjFnEnv})
		envOp := b.materialize(&lir.Use{Pos: pos, Value: lir.PlaceOperand(envPlace, l.rawPtrType)}, l.rawPtrType, pos, "env")
		isNull := b.materialize(&lir.Unary{Pos: pos, Op: lir.IsNull, Operand: envOp, Type: types.BoolType}, types.BoolType, pos, "env.null")
		thenBlock := b.newBlock("drop.env.then")
		endBlock := b.newBlock("drop.env.end")
		b.branch(isNull, endBlock, thenBlock, pos)
		b.start(thenBlock)
		headerPtr := &types.Ptr{Elem: l.headerStruct}
		castEnv := b.materialize(&lir.Cast{
			Pos: pos, Value: envOp, SourceType: l.rawPtrType, Type: headerPtr,
		}, headerPtr, pos, "env.hdr")
		hdrPlace := castEnv.Place.With(lir.Projection{Kind: lir.ProjDeref})
		dropFnPlace := hdrPlace.With(lir.Projection{Kind: lir.ProjField, Index: 0})
		dropFnOp := b.materialize(&lir.Use{Pos: pos, Value: lir.PlaceOperand(dropFnPlace, l.rawPtrType)}, l.rawPtrType, pos, "env.dropfn")
		b.emit(&lir.CallRaw{Pos: pos, Callee: dropFnOp, Args: []lir.Operand{envOp}, Result: types.UnitType})
		b.jump(endBlock, pos)
		b.start(endBlock)
	}
}

func (f *funcLowerer) resolveLocalPlaceHIR(expr hir.Expr) (*hir.Local, []dropStep, bool) {
	if expr == nil {
		return nil, nil, false
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local == nil {
			return nil, nil, false
		}
		return e.Local, nil, true
	case *hir.FieldExpr:
		if e.AutoDeref {
			return nil, nil, false
		}
		local, steps, ok := f.resolveLocalPlaceHIR(e.Base)
		if !ok {
			return nil, nil, false
		}
		steps = append(steps, dropStep{kind: dropPathField, index: uint64(e.FieldIndex)})
		return local, steps, true
	case *hir.IndexExpr:
		local, steps, ok := f.resolveLocalPlaceHIR(e.Base)
		if !ok {
			return nil, nil, false
		}
		if e.IsTuple {
			steps = append(steps, dropStep{kind: dropPathTuple, index: uint64(e.TupleIndex)})
			return local, steps, true
		}
		value, err := consteval.Eval(e.Index)
		if err != nil || value.Kind != hir.ConstInt {
			return nil, nil, false
		}
		steps = append(steps, dropStep{kind: dropPathArray, index: value.Int})
		return local, steps, true
	default:
		return nil, nil, false
	}
}

func findDropNode(node *dropNode, steps []dropStep) *dropNode {
	if node == nil {
		return nil
	}
	if len(steps) == 0 {
		return node
	}
	step := steps[0]
	for _, child := range node.children {
		if child.transparent {
			if found := findDropNode(child.node, steps); found != nil {
				return found
			}
			continue
		}
		if child.step == step {
			return findDropNode(child.node, steps[1:])
		}
	}
	return nil
}

func (f *funcLowerer) placeDropNode(expr hir.Expr) (*hir.Local, []dropStep, *dropNode, bool) {
	local, steps, ok := f.resolveLocalPlaceHIR(expr)
	if !ok {
		return nil, nil, nil, false
	}
	node := findDropNode(f.dropTrees[local], steps)
	if node == nil {
		return local, steps, nil, false
	}
	return local, steps, node, true
}

func (f *funcLowerer) clearPlaceDrop(expr hir.Expr) {
	if _, _, node, ok := f.placeDropNode(expr); ok {
		f.setNodeFlags(node, false)
	}
}

func (f *funcLowerer) initPlaceDrop(expr hir.Expr) {
	if _, _, node, ok := f.placeDropNode(expr); ok {
		f.setNodeFlags(node, true)
	}
}

func (f *funcLowerer) dropPlaceOld(place lir.Place, expr hir.Expr, typ types.Type, pos reader.Position) {
	if typ == nil || !f.l.needsDrop(typ) {
		return
	}
	if _, _, node, ok := f.placeDropNode(expr); ok {
		f.dropNodeAt(place, node)
		return
	}
	if _, _, ok := f.resolveLocalPlaceHIR(expr); ok {
		return
	}
	f.emitDropGlueCall(typ, place, pos)
}
