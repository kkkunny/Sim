package lower

import (
	"fmt"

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
	kind       dropPathKind
	index      uint64
	indexLocal lir.LocalID
	dynamic    bool
}

type dropIndex struct {
	value   uint64
	local   lir.LocalID
	dynamic bool
}

type dropFlag struct {
	local    lir.LocalID
	isEnv    bool
	envField uint64
	dims     []uint64
}

func dropFlagType(tctx *types.Context, dims []uint64) types.Type {
	typ := types.Type(types.BoolType)
	for i := len(dims) - 1; i >= 0; i-- {
		typ = tctx.Array(dims[i], typ)
	}
	return typ
}

type dropChild struct {
	transparent bool
	step        dropStep
	node        *dropNode
}

type dropArray struct {
	length uint64
	elem   *dropNode
}

type dropNode struct {
	typ         types.Type
	method      symbol.Key
	hasMethod   bool
	enumPayload bool
	funcValue   bool
	strValue    bool
	wholeGlue   bool
	flag        dropFlag
	hasFlag     bool
	children    []dropChild
	array       *dropArray
}

func (f *funcLowerer) newDropFlag(name string, dims []uint64) dropFlag {
	typ := dropFlagType(f.l.tctx, dims)
	id := f.newLocal(name+".drop", typ)
	flag := dropFlag{local: id, dims: append([]uint64(nil), dims...)}
	f.dropFlagLocals = append(f.dropFlagLocals, flag)
	return flag
}

func appendDropDim(dims []uint64, dim uint64) []uint64 {
	out := make([]uint64, len(dims)+1)
	copy(out, dims)
	out[len(dims)] = dim
	return out
}

const maxDropTreeNodes = 4096

type dropNodeBuilder struct {
	l           *lowerer
	alloc       func(name string, dims []uint64) dropFlag
	partialCopy map[string]bool
	nodeCount   int
}

func (f *funcLowerer) buildDropNode(typ types.Type, name string, dims []uint64) *dropNode {
	b := &dropNodeBuilder{l: f.l, alloc: f.newDropFlag, partialCopy: f.l.partialCopyAggregates(f.hirFn)}
	return b.build(typ, name, dims, false)
}

func (f *funcLowerer) buildCollapsedDropNode(typ types.Type, name string, dims []uint64) *dropNode {
	if typ == nil || !f.l.needsDrop(typ) {
		return nil
	}
	return &dropNode{
		typ:       typ,
		wholeGlue: true,
		flag:      f.newDropFlag(name, dims),
		hasFlag:   true,
	}
}

type partialDropTargets struct {
	locals   map[*hir.Local]bool
	captures map[*hir.Capture]bool
}

func (l *lowerer) partialDropTargets(fn *hir.Function) *partialDropTargets {
	if fn == nil {
		return &partialDropTargets{}
	}
	if cached, ok := l.partialDropCache[fn]; ok {
		return cached
	}
	targets := &partialDropTargets{
		locals:   make(map[*hir.Local]bool),
		captures: make(map[*hir.Capture]bool),
	}
	rootPlace := func(expr hir.Expr) (local *hir.Local, capture *hir.Capture, projected bool) {
		cur := expr
		for cur != nil {
			switch e := cur.(type) {
			case *hir.FieldExpr:
				if e == nil {
					return nil, nil, false
				}
				projected = true
				cur = e.Base
			case *hir.IndexExpr:
				if e == nil {
					return nil, nil, false
				}
				projected = true
				cur = e.Base
			default:
				switch root := cur.(type) {
				case *hir.LocalRef:
					if root != nil {
						local = root.Local
					}
				case *hir.CaptureRef:
					if root != nil {
						capture = root.Capture
					}
				}
				return local, capture, projected
			}
		}
		return nil, nil, false
	}
	markPlaceRoot := func(expr hir.Expr, requireProjection bool) {
		local, capture, projected := rootPlace(expr)
		if requireProjection && !projected {
			return
		}
		if local != nil {
			targets.locals[local] = true
		}
		if capture != nil {
			targets.captures[capture] = true
		}
	}
	hir.WalkFunction(fn, hir.Visitor{Expr: func(expr hir.Expr) {
		switch e := expr.(type) {
		case *hir.FieldExpr:
			if e != nil && e.Move {
				markPlaceRoot(e, true)
			}
		case *hir.IndexExpr:
			if e != nil && e.Move {
				markPlaceRoot(e, true)
			}
		case *hir.AssignExpr:
			if e != nil && e.Target != nil {
				markPlaceRoot(e.Target, true)
			}
		case *hir.MatchExpr:
			if e == nil || e.Scrutinee == nil {
				return
			}
			local, capture, projected := rootPlace(e.Scrutinee)
			if local == nil && capture == nil {
				return
			}
			for _, arm := range e.Arms {
				if arm == nil {
					continue
				}
				if matchPatternNeedsPartialDrop(l.tctx, arm.Pattern, e.ScrutineeType, projected) {
					if local != nil {
						targets.locals[local] = true
					}
					if capture != nil {
						targets.captures[capture] = true
					}
					break
				}
			}
		}
	}})
	l.partialDropCache[fn] = targets
	return targets
}

func (f *funcLowerer) canCollapseLocalDrop(local *hir.Local) bool {
	if local == nil || local.Type == nil || !f.l.needsDrop(local.Type) {
		return false
	}
	if _, ok := f.l.dropMethodFor(local.Type); ok {
		return false
	}
	if f.forcePartialDropLocals[local] {
		return false
	}
	if f.l.partialDropTargets(f.hirFn).locals[local] {
		return false
	}
	return true
}

func isCopyAggregate(tctx *types.Context, typ types.Type) bool {
	if typ == nil || !tctx.IsCopy(typ) {
		return false
	}
	switch types.Underlying(typ).(type) {
	case *types.Array, *types.Tuple, *types.Struct:
		return true
	default:
		return false
	}
}

func (b *dropNodeBuilder) canCollapseCopy(typ types.Type) bool {
	if !isCopyAggregate(b.l.tctx, typ) {
		return false
	}
	if b.partialCopy[types.Key(typ)] {
		return false
	}
	if u := types.Underlying(typ); u != nil && b.partialCopy[types.Key(u)] {
		return false
	}
	return true
}

// partialCopyAggregates 收集函数体中可能被部分写入的 Copy 聚合类型。
// 没有部分写入的 Copy 聚合字段只需一个整字段初始化标志即可保持语义，
// 避免为每个元素生成 bool[N] 掩码与遍历循环。
func (l *lowerer) partialCopyAggregates(fn *hir.Function) map[string]bool {
	if fn == nil {
		return nil
	}
	if cached, ok := l.partialCopyCache[fn]; ok {
		return cached
	}
	blocked := make(map[string]bool)
	hir.WalkFunction(fn, hir.Visitor{Expr: func(expr hir.Expr) {
		assign, ok := expr.(*hir.AssignExpr)
		if !ok || assign == nil {
			return
		}
		l.markPartialCopyTarget(assign.Target, blocked)
	}})
	l.partialCopyCache[fn] = blocked
	return blocked
}

func (l *lowerer) markPartialCopyTarget(expr hir.Expr, blocked map[string]bool) {
	mark := func(t types.Type) {
		if !isCopyAggregate(l.tctx, t) {
			return
		}
		blocked[types.Key(t)] = true
		if u := types.Underlying(t); u != nil {
			blocked[types.Key(u)] = true
		}
	}
	for expr != nil {
		switch e := expr.(type) {
		case *hir.FieldExpr:
			mark(e.BaseType)
			expr = e.Base
		case *hir.IndexExpr:
			mark(e.BaseType)
			expr = e.Base
		default:
			return
		}
	}
}

func (b *dropNodeBuilder) build(typ types.Type, name string, dims []uint64, trackInit bool) *dropNode {
	if typ == nil {
		return nil
	}
	hasDrop := b.l.needsDrop(typ)
	if !hasDrop && !trackInit {
		return nil
	}
	b.nodeCount++
	if b.nodeCount > maxDropTreeNodes {
		fail("drop state expansion for %T exceeds %d nodes", typ, maxDropTreeNodes)
	}
	node := &dropNode{typ: typ}
	if method, ok := b.l.dropMethodFor(typ); ok {
		node.method = method
		node.hasMethod = true
		node.flag = b.alloc(name, dims)
		node.hasFlag = true
	}
	effectiveTrack := trackInit || node.hasMethod
	if !hasDrop && !node.hasFlag {
		node.flag = b.alloc(name, dims)
		node.hasFlag = true
	}
	if trackInit && !hasDrop && b.canCollapseCopy(typ) {
		return node
	}
	addFieldChild := func(fieldType types.Type, childName string, index uint64) {
		fieldHasDrop := b.l.needsDrop(fieldType)
		if !fieldHasDrop && !effectiveTrack {
			return
		}
		child := b.build(fieldType, childName, dims, effectiveTrack)
		if child != nil {
			node.children = append(node.children, dropChild{
				step: dropStep{kind: dropPathField, index: index}, node: child,
			})
		}
	}
	switch t := typ.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			break
		}
		switch u := t.Underlying.(type) {
		case *types.Struct:
			for i, field := range u.Fields {
				addFieldChild(field.Type, fmt.Sprintf("%s.f%d", name, i), uint64(i))
			}
		case *types.Enum:
			if enumPayloadNeedsDrop(b.l, u) {
				if !node.hasFlag {
					node.flag = b.alloc(name, dims)
					node.hasFlag = true
				}
				node.enumPayload = true
			}
		default:
			if b.l.needsDrop(u) || effectiveTrack {
				if child := b.build(u, name+".new", dims, effectiveTrack); child != nil {
					node.children = append(node.children, dropChild{transparent: true, node: child})
				}
			}
		}
	case *types.Struct:
		for i, field := range t.Fields {
			addFieldChild(field.Type, fmt.Sprintf("%s.f%d", name, i), uint64(i))
		}
	case *types.Tuple:
		for i, elem := range t.Elems {
			if !b.l.needsDrop(elem) && !effectiveTrack {
				continue
			}
			if child := b.build(elem, fmt.Sprintf("%s.t%d", name, i), dims, effectiveTrack); child != nil {
				node.children = append(node.children, dropChild{
					step: dropStep{kind: dropPathTuple, index: uint64(i)}, node: child,
				})
			}
		}
	case *types.Array:
		if t.Length > 0 && (b.l.needsDrop(t.Elem) || effectiveTrack) {
			elem := b.build(t.Elem, name+"[]", appendDropDim(dims, t.Length), effectiveTrack)
			if elem != nil {
				node.array = &dropArray{length: t.Length, elem: elem}
			}
		}
	case *types.Enum:
		if enumPayloadNeedsDrop(b.l, t) {
			if !node.hasFlag {
				node.flag = b.alloc(name, dims)
				node.hasFlag = true
			}
			node.enumPayload = true
		}
	case *types.Function:
		node.flag = b.alloc(name, dims)
		node.hasFlag = true
		node.funcValue = true
	case types.Str:
		node.flag = b.alloc(name, dims)
		node.hasFlag = true
		node.strValue = true
	}
	if !node.hasFlag && len(node.children) == 0 && node.array == nil && !node.hasMethod {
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
	id, ok := f.locals[local]
	if !ok {
		f.fail("unknown local %s while building drop state", local.Name)
	}
	var node *dropNode
	if f.canCollapseLocalDrop(local) {
		node = f.buildCollapsedDropNode(local.Type, local.Name, nil)
	} else {
		node = f.buildDropNode(local.Type, local.Name, nil)
	}
	f.dropTrees[local] = node
	if node != nil {
		f.dropRoots[id] = node
	}
}

func (f *funcLowerer) dropFlagPlace(flag dropFlag, indices []dropIndex) lir.Place {
	if len(indices) != len(flag.dims) {
		f.fail("drop flag index depth %d does not match %d array dimensions", len(indices), len(flag.dims))
	}
	var place lir.Place
	if flag.isEnv {
		if f.layout == nil {
			f.fail("env drop flag used without closure layout")
		}
		place = lir.LocalPlace(f.envParam).
			With(lir.Projection{Kind: lir.ProjDeref}).
			With(lir.Projection{Kind: lir.ProjField, Index: flag.envField})
	} else {
		place = lir.LocalPlace(flag.local)
	}
	for _, idx := range indices {
		if idx.dynamic {
			place = place.With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: idx.local})
		} else {
			place = place.With(lir.Projection{Kind: lir.ProjArrayConst, Index: idx.value})
		}
	}
	return place
}

func (f *funcLowerer) setNodeFlags(node *dropNode, initialized bool) {
	f.setNodeFlagsAt(node, initialized, nil)
}

func (f *funcLowerer) setNodeFlagsAt(node *dropNode, initialized bool, indices []dropIndex) {
	if node == nil || f.terminated {
		return
	}
	pos := f.hirFn.Pos
	if node.hasFlag {
		flagPlace := f.dropFlagPlace(node.flag, indices)
		f.assign(flagPlace, &lir.Use{
			Pos:   pos,
			Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: initialized}, types.BoolType),
		}, pos)
	}
	for _, child := range node.children {
		if f.terminated {
			return
		}
		f.setNodeFlagsAt(child.node, initialized, indices)
	}
	if node.array != nil && !f.terminated {
		f.emitIndexedLoop(node.array.length, pos, func(idx lir.LocalID) {
			next := appendDropIndex(indices, dropIndex{local: idx, dynamic: true})
			f.setNodeFlagsAt(node.array.elem, initialized, next)
		})
	}
}

func (f *funcLowerer) emitDropFlagInitializers(pos reader.Position) {
	for _, flag := range f.dropFlagLocals {
		if flag.isEnv {
			continue
		}
		f.initializeDropFlag(flag, nil, pos)
	}
}

func (f *funcLowerer) initializeDropFlag(flag dropFlag, indices []dropIndex, pos reader.Position) {
	if len(indices) == len(flag.dims) {
		f.assign(f.dropFlagPlace(flag, indices), &lir.Use{
			Pos:   pos,
			Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
		}, pos)
		return
	}
	dim := flag.dims[len(indices)]
	f.emitIndexedLoop(dim, pos, func(idx lir.LocalID) {
		f.initializeDropFlag(flag, appendDropIndex(indices, dropIndex{local: idx, dynamic: true}), pos)
	})
}

func appendDropIndex(indices []dropIndex, index dropIndex) []dropIndex {
	out := make([]dropIndex, len(indices)+1)
	copy(out, indices)
	out[len(indices)] = index
	return out
}

func (f *funcLowerer) emitIndexedLoop(length uint64, pos reader.Position, body func(idx lir.LocalID)) {
	if length == 0 || f.terminated {
		return
	}
	idxType := types.Usize
	idx := f.newTemp(idxType, "loop.idx")
	idxPlace := lir.LocalPlace(idx)
	f.assign(idxPlace, &lir.Use{
		Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 0}, idxType),
	}, pos)
	condBlock := f.newBlock("drop.loop.cond")
	bodyBlock := f.newBlock("drop.loop.body")
	endBlock := f.newBlock("drop.loop.end")
	f.jump(condBlock, pos)
	f.start(condBlock)
	cond := f.materialize(&lir.Binary{
		Pos: pos, Op: lir.Lt, Type: types.BoolType, OperandType: idxType,
		Left:  lir.PlaceOperand(idxPlace, idxType),
		Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: length}, idxType),
	}, types.BoolType, pos, "drop.cmp")
	f.branch(cond, bodyBlock, endBlock, pos)
	f.start(bodyBlock)
	body(idx)
	if !f.terminated {
		next := f.materialize(&lir.Binary{
			Pos: pos, Op: lir.Add, Type: idxType, OperandType: idxType,
			Left:  lir.PlaceOperand(idxPlace, idxType),
			Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, idxType),
		}, idxType, pos, "drop.next")
		f.assign(idxPlace, &lir.Use{Pos: pos, Value: next}, pos)
		f.jump(condBlock, pos)
	}
	f.start(endBlock)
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
	f.dropNodeAt(f.localPlace(local), node, nil)
}

func (f *funcLowerer) dropNodeAt(place lir.Place, node *dropNode, indices []dropIndex) {
	if node == nil || f.terminated {
		return
	}
	pos := f.hirFn.Pos
	if node.hasFlag {
		thenBlock := f.newBlock("drop.then")
		mergeBlock := f.newBlock("drop.merge")
		flagOp := lir.PlaceOperand(f.dropFlagPlace(node.flag, indices), types.BoolType)
		f.branch(flagOp, thenBlock, mergeBlock, pos)
		f.start(thenBlock)
		f.assign(f.dropFlagPlace(node.flag, indices), &lir.Use{
			Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
		}, pos)
		if node.wholeGlue {
			f.emitDropGlueCall(node.typ, place, pos)
		} else {
			if node.hasMethod {
				if nodeHasTrackedChildren(node) {
					cond := f.emitNodeChildrenInitialized(node, indices, pos)
					callBlock := f.newBlock("drop.method")
					skipBlock := f.newBlock("drop.method.skip")
					f.branch(cond, callBlock, skipBlock, pos)
					f.start(callBlock)
					f.dropMethodCall(node.method, place, node.typ, pos)
					if !f.terminated {
						f.jump(skipBlock, pos)
					}
					f.start(skipBlock)
				} else {
					f.dropMethodCall(node.method, place, node.typ, pos)
				}
			}
			if node.enumPayload && !f.terminated {
				if en := enumTypeOf(node.typ); en != nil {
					f.emitDropGlueCall(en, place, pos)
				}
			}
			if (node.funcValue || node.strValue) && !f.terminated {
				f.emitDropGlueCall(node.typ, place, pos)
			}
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
		f.dropNodeAt(childPlace, child.node, indices)
	}
	if node.array != nil && !f.terminated {
		f.emitIndexedLoop(node.array.length, pos, func(idx lir.LocalID) {
			childPlace := place.With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: idx})
			next := appendDropIndex(indices, dropIndex{local: idx, dynamic: true})
			f.dropNodeAt(childPlace, node.array.elem, next)
		})
	}
}

func nodeHasTrackedChildren(node *dropNode) bool {
	if node == nil {
		return false
	}
	if len(node.children) > 0 || node.array != nil {
		return true
	}
	return false
}

// emitNodeChildrenInitialized 生成运行时检查：node 的所有子孙 drop flag 均为 true。
func (f *funcLowerer) emitNodeChildrenInitialized(node *dropNode, indices []dropIndex, pos reader.Position) lir.Operand {
	result := f.newTemp(types.BoolType, "drop.init")
	resultPlace := lir.LocalPlace(result)
	f.assign(resultPlace, &lir.Use{
		Pos:   pos,
		Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType),
	}, pos)
	for _, child := range node.children {
		f.emitNodeInitCheck(resultPlace, child.node, indices, pos)
	}
	if node.array != nil {
		f.emitIndexedLoop(node.array.length, pos, func(idx lir.LocalID) {
			next := appendDropIndex(indices, dropIndex{local: idx, dynamic: true})
			f.emitNodeInitCheck(resultPlace, node.array.elem, next, pos)
		})
	}
	return lir.PlaceOperand(resultPlace, types.BoolType)
}

func (f *funcLowerer) emitNodeInitCheck(result lir.Place, node *dropNode, indices []dropIndex, pos reader.Position) {
	if node == nil || f.terminated {
		return
	}
	if node.hasFlag {
		// 带标志的节点维护“整个子树均已初始化”的摘要不变量：
		// 全量置位/清除、部分清除沿路径向上清除祖先摘要以及部分初始化回溯
		// 都会同步更新该标志，因此直接检查摘要即可跳过后代遍历。
		continueBlock := f.newBlock("drop.init.next")
		falseBlock := f.newBlock("drop.init.false")
		flagOp := lir.PlaceOperand(f.dropFlagPlace(node.flag, indices), types.BoolType)
		f.branch(flagOp, continueBlock, falseBlock, pos)
		f.start(falseBlock)
		f.assign(result, &lir.Use{
			Pos:   pos,
			Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
		}, pos)
		f.jump(continueBlock, pos)
		f.start(continueBlock)
		return
	}
	for _, child := range node.children {
		f.emitNodeInitCheck(result, child.node, indices, pos)
	}
	if node.array != nil {
		f.emitIndexedLoop(node.array.length, pos, func(idx lir.LocalID) {
			next := appendDropIndex(indices, dropIndex{local: idx, dynamic: true})
			f.emitNodeInitCheck(result, node.array.elem, next, pos)
		})
	}
}

func (f *funcLowerer) dropMethodCall(method symbol.Key, place lir.Place, typ types.Type, pos reader.Position) {
	refType := f.l.tctx.Ref(typ, true)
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
	refType := l.tctx.Ref(typ, true)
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
	case types.Str:
		if !b.terminated {
			b.emit(&lir.StringDrop{Pos: pos, Place: place})
		}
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

func dropStepFromProjection(proj lir.Projection) (dropStep, bool) {
	switch proj.Kind {
	case lir.ProjField:
		return dropStep{kind: dropPathField, index: proj.Index}, true
	case lir.ProjTuple:
		return dropStep{kind: dropPathTuple, index: proj.Index}, true
	case lir.ProjArrayConst:
		return dropStep{kind: dropPathArray, index: proj.Index}, true
	case lir.ProjArrayDynamic:
		return dropStep{kind: dropPathArray, indexLocal: proj.IndexLocal, dynamic: true}, true
	default:
		return dropStep{}, false
	}
}

func (f *funcLowerer) dropPlaceStepsFromProjections(projs []lir.Projection) ([]dropStep, bool) {
	steps := make([]dropStep, 0, len(projs))
	for _, proj := range projs {
		step, ok := dropStepFromProjection(proj)
		if !ok {
			return nil, false
		}
		steps = append(steps, step)
	}
	return steps, true
}

func findDropNode(node *dropNode, steps []dropStep) (*dropNode, []dropIndex) {
	return findDropNodeAt(node, steps, nil)
}

func findDropNodeAt(node *dropNode, steps []dropStep, indices []dropIndex) (*dropNode, []dropIndex) {
	if node == nil {
		return nil, nil
	}
	if len(steps) == 0 {
		return node, indices
	}
	step := steps[0]
	if node.array != nil && step.kind == dropPathArray {
		idx := dropIndex{value: step.index}
		if step.dynamic {
			idx = dropIndex{local: step.indexLocal, dynamic: true}
		}
		return findDropNodeAt(node.array.elem, steps[1:], appendDropIndex(indices, idx))
	}
	for _, child := range node.children {
		if child.transparent {
			if found, foundIndices := findDropNodeAt(child.node, steps, indices); found != nil {
				return found, foundIndices
			}
			continue
		}
		if child.step.kind == step.kind && child.step.index == step.index {
			return findDropNodeAt(child.node, steps[1:], indices)
		}
	}
	return nil, nil
}

// expandCollapsedDrop 在不应出现部分路径操作时拒绝折叠根节点：所有可能进行
// 部分 move/赋值/match 清理的局部量在建立 drop 状态前就已被标记为展开树。
func (f *funcLowerer) expandCollapsedDrop(localID lir.LocalID, root *dropNode) *dropNode {
	if root == nil || !root.wholeGlue {
		return root
	}
	f.fail("internal lowering error: partial drop operation on collapsed root for %T", root.typ)
	return root
}

func (f *funcLowerer) placeDropRoot(place lir.Place) (*dropNode, []dropStep, bool) {
	if place.IsGlobal {
		return nil, nil, false
	}
	root := f.dropRoots[place.Local]
	if root == nil {
		return nil, nil, false
	}
	projs := place.Projs
	if place.Local == f.envParam && len(projs) > 0 && projs[0].Kind == lir.ProjDeref {
		projs = projs[1:]
	}
	steps, ok := f.dropPlaceStepsFromProjections(projs)
	if !ok {
		return nil, nil, false
	}
	return root, steps, true
}

func (f *funcLowerer) clearPlaceDrop(place lir.Place) {
	if root, steps, ok := f.placeDropRoot(place); ok {
		if len(steps) > 0 && root.wholeGlue {
			root = f.expandCollapsedDrop(place.Local, root)
		}
		f.clearDropNodePath(root, steps, nil)
	}
}

// clearDropNodePath 清除路径终点子树的所有初始化标志，并沿路径向上清除祖先的
// “整个子树已初始化”摘要标志，确保部分移动/部分清除不会留下仍为 true 的祖先摘要。
func (f *funcLowerer) clearDropNodePath(node *dropNode, steps []dropStep, indices []dropIndex) bool {
	if node == nil || f.terminated {
		return false
	}
	if len(steps) == 0 {
		f.setNodeFlagsAt(node, false, indices)
		return true
	}
	step := steps[0]
	found := false
	if node.array != nil && step.kind == dropPathArray {
		idx := dropIndex{value: step.index}
		if step.dynamic {
			idx = dropIndex{local: step.indexLocal, dynamic: true}
		}
		if f.clearDropNodePath(node.array.elem, steps[1:], appendDropIndex(indices, idx)) {
			found = true
		}
	} else {
		for _, child := range node.children {
			if f.terminated {
				break
			}
			if child.transparent {
				if f.clearDropNodePath(child.node, steps, indices) {
					found = true
					break
				}
				continue
			}
			if child.step.kind == step.kind && child.step.index == step.index {
				if f.clearDropNodePath(child.node, steps[1:], indices) {
					found = true
				}
				break
			}
		}
	}
	if !found {
		return false
	}
	if node.hasFlag && !f.terminated {
		f.assign(f.dropFlagPlace(node.flag, indices), &lir.Use{
			Pos:   f.hirFn.Pos,
			Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: false}, types.BoolType),
		}, f.hirFn.Pos)
	}
	return true
}

func (f *funcLowerer) initPlaceDrop(place lir.Place) {
	if root, steps, ok := f.placeDropRoot(place); ok {
		if len(steps) > 0 && root.wholeGlue {
			root = f.expandCollapsedDrop(place.Local, root)
		}
		f.initNodePath(root, steps, nil)
	}
}

// initNodePath 初始化路径终点子树，并沿路径重新使能祖先自身的 Drop 状态标志，
// 使整体移动后逐字段重新初始化能够恢复父类型的自定义 Drop。
func (f *funcLowerer) initNodePath(node *dropNode, steps []dropStep, indices []dropIndex) bool {
	if node == nil || f.terminated {
		return false
	}
	if len(steps) == 0 {
		f.setNodeFlagsAt(node, true, indices)
		return true
	}
	step := steps[0]
	found := false
	if node.array != nil && step.kind == dropPathArray {
		idx := dropIndex{value: step.index}
		if step.dynamic {
			idx = dropIndex{local: step.indexLocal, dynamic: true}
		}
		if f.initNodePath(node.array.elem, steps[1:], appendDropIndex(indices, idx)) {
			found = true
		}
	} else {
		for _, child := range node.children {
			if child.transparent {
				if f.initNodePath(child.node, steps, indices) {
					found = true
					break
				}
				continue
			}
			if child.step.kind == step.kind && child.step.index == step.index {
				if f.initNodePath(child.node, steps[1:], indices) {
					found = true
				}
				break
			}
		}
	}
	if !found {
		return false
	}
	if node.hasFlag && !f.terminated {
		// 祖先自身的自定义 Drop 只有在其完整字段集合均重新初始化后才恢复；
		// 携带自定义 Drop 的节点为其所有字段（含 Copy 字段）建立初始化标志，
		// 因此这里通过运行时检查整个子树标志来避免过早恢复父 Drop。
		var value lir.Operand
		if nodeHasTrackedChildren(node) {
			value = f.emitNodeChildrenInitialized(node, indices, f.hirFn.Pos)
		} else {
			value = lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType)
		}
		flagPlace := f.dropFlagPlace(node.flag, indices)
		f.assign(flagPlace, &lir.Use{
			Pos:   f.hirFn.Pos,
			Value: value,
		}, f.hirFn.Pos)
	}
	return true
}

func (f *funcLowerer) dropPlaceOld(place lir.Place, typ types.Type, pos reader.Position) {
	if typ == nil || !f.l.needsDrop(typ) {
		return
	}
	if root, steps, ok := f.placeDropRoot(place); ok {
		if len(steps) > 0 && root.wholeGlue {
			root = f.expandCollapsedDrop(place.Local, root)
		}
		if node, indices := findDropNode(root, steps); node != nil {
			f.dropNodeAt(place, node, indices)
		}
		return
	}
	f.emitDropGlueCall(typ, place, pos)
}

// ensureTempOwner 为需要 Drop 的临时值建立合成所有者，并加入当前作用域，
// 使被用作 place 基址或间接 callee 的临时值不会被泄漏。
func (f *funcLowerer) ensureTempOwner(local lir.LocalID, typ types.Type, pos reader.Position) *hir.Local {
	if typ == nil || !f.l.needsDrop(typ) {
		return nil
	}
	if owner, ok := f.tempOwners[local]; ok {
		return owner
	}
	if f.dropRoots[local] != nil {
		return nil
	}
	owner := &hir.Local{Name: "$temp", Pos: pos, Type: typ}
	f.locals[owner] = local
	f.tempOwners[local] = owner
	if f.forcePartialDropLocals == nil {
		f.forcePartialDropLocals = make(map[*hir.Local]bool)
	}
	f.forcePartialDropLocals[owner] = true
	f.ensureLocalDrop(owner)
	f.initLocalDrop(owner)
	f.addLocalToScope(owner)
	return owner
}

// trackTempOperandOwner 只接管尚由 freshTemps 标记的全新右值临时量。
func (f *funcLowerer) trackTempOperandOwner(op lir.Operand, pos reader.Position) {
	if op.Kind != lir.OperandPlace || op.Place.IsGlobal {
		return
	}
	if !f.freshTemps[op.Place.Local] {
		return
	}
	f.ensureTempOwner(op.Place.Local, op.Type, pos)
	delete(f.freshTemps, op.Place.Local)
}

func (f *funcLowerer) markFreshOperand(op lir.Operand) {
	if op.Kind == lir.OperandPlace && !op.Place.IsGlobal && f.l.needsDrop(op.Type) {
		f.freshTemps[op.Place.Local] = true
	}
}

func (f *funcLowerer) unmarkFreshOperand(op lir.Operand) {
	if op.Kind == lir.OperandPlace && !op.Place.IsGlobal {
		delete(f.freshTemps, op.Place.Local)
	}
}
