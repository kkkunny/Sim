package lower

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

type matchSource struct {
	root     *dropNode
	steps    []dropStep
	local    lir.LocalID
	hasLocal bool
	cleared  bool
}

func (s *matchSource) withStep(step dropStep) *matchSource {
	if s == nil {
		return nil
	}
	copied := *s
	copied.steps = append(append([]dropStep(nil), s.steps...), step)
	return &copied
}

func (s *matchSource) clearedCopy() *matchSource {
	if s == nil {
		return nil
	}
	copied := *s
	copied.cleared = true
	return &copied
}

func isMatchPlaceExpr(expr hir.Expr) bool {
	switch e := expr.(type) {
	case *hir.LocalRef:
		return e.Local != nil
	case *hir.GlobalRef, *hir.CaptureRef, *hir.FieldExpr, *hir.IndexExpr, *hir.DerefExpr:
		return true
	default:
		return false
	}
}

func (f *funcLowerer) patternMovesValue(pattern hir.Pattern, typ types.Type) bool {
	return patternMovesValue(f.l.tctx, pattern, typ)
}

func patternMovesValue(tctx *types.Context, pattern hir.Pattern, typ types.Type) bool {
	if pattern == nil || typ == nil || tctx.IsCopy(typ) {
		return false
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		return true
	case *hir.TuplePattern:
		tuple, ok := typ.(*types.Tuple)
		if !ok {
			return false
		}
		for i, elem := range p.Elems {
			if i < len(tuple.Elems) && patternMovesValue(tctx, elem, tuple.Elems[i]) {
				return true
			}
		}
		return false
	case *hir.VariantPattern:
		if p.Payload == nil {
			return false
		}
		_, en, ok := types.AsEnum(p.EnumType)
		if !ok || p.VariantIndex < 0 || p.VariantIndex >= len(en.Variants) {
			return false
		}
		variant := en.Variants[p.VariantIndex]
		if variant.Type == nil {
			return false
		}
		return patternMovesValue(tctx, p.Payload, variant.Type)
	default:
		return false
	}
}

// matchPatternNeedsPartialDrop 报告该匹配模式是否会清除 source 所在 place 的
// 子路径（而不是整个 place）。顶层变体/绑定模式只清除整个 source；顶层元组模式
// 会逐个清除子路径；带投影的 source 只要发生整体清除也属于根局部量的部分路径。
func matchPatternNeedsPartialDrop(tctx *types.Context, pattern hir.Pattern, typ types.Type, projected bool) bool {
	if !patternMovesValue(tctx, pattern, typ) {
		return false
	}
	if projected {
		return true
	}
	_, isTuple := pattern.(*hir.TuplePattern)
	return isTuple
}

func (f *funcLowerer) clearMatchSource(src *matchSource) {
	if src == nil || src.cleared || src.root == nil {
		return
	}
	if len(src.steps) > 0 && src.root.wholeGlue && src.hasLocal {
		src.root = f.expandCollapsedDrop(src.local, src.root)
	}
	f.clearDropNodePath(src.root, src.steps, nil)
}

type residualDrop struct {
	place lir.Place
	typ   types.Type
	pos   reader.Position
}

type matchCommit struct {
	bindings  []*hir.Local
	clears    []*matchSource
	residuals []residualDrop
}

func (c *matchCommit) addBinding(local *hir.Local) {
	if local != nil {
		c.bindings = append(c.bindings, local)
	}
}

func (c *matchCommit) addClear(src *matchSource) {
	if src == nil || src.cleared || src.root == nil {
		return
	}
	c.clears = append(c.clears, src)
}

func (f *funcLowerer) commitMatchArm(commit *matchCommit) {
	if commit == nil {
		return
	}
	for _, local := range commit.bindings {
		f.initLocalDrop(local)
	}
	for _, src := range commit.clears {
		f.clearMatchSource(src)
	}
	if len(commit.residuals) > 0 {
		// 未绑定子值在分支作用域清理阶段析构，而不是在分支体执行前提前 Drop；
		// 这样分支体可观察到这些值仍存活，且 trap/提前终止路径不会错误触发 Drop。
		f.currentScope().residuals = append(f.currentScope().residuals, commit.residuals...)
	}
}

// appendResidualDrops 收集已整体清除容器 Drop 状态后仍需析构的未绑定子值。
// 绑定模式把值移入局部量，不在此处处理；通配/字面量等未移动子值整体析构。
func (f *funcLowerer) appendResidualDrops(out *[]residualDrop, pattern hir.Pattern, typ types.Type, place lir.Place, pos reader.Position) {
	if pattern == nil || typ == nil || f.l.tctx.IsCopy(typ) || !f.l.needsDrop(typ) {
		return
	}
	if !f.patternMovesValue(pattern, typ) {
		*out = append(*out, residualDrop{place: place, typ: typ, pos: pos})
		return
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		return
	case *hir.TuplePattern:
		tuple, ok := typ.(*types.Tuple)
		if !ok {
			return
		}
		for i, elem := range p.Elems {
			if i >= len(tuple.Elems) {
				continue
			}
			child := place.With(lir.Projection{Kind: lir.ProjTuple, Index: uint64(i)})
			f.appendResidualDrops(out, elem, tuple.Elems[i], child, pos)
		}
	case *hir.VariantPattern:
		_, en, ok := types.AsEnum(p.EnumType)
		if !ok || p.VariantIndex < 0 || p.VariantIndex >= len(en.Variants) {
			return
		}
		variant := en.Variants[p.VariantIndex]
		if variant.Type == nil || p.Payload == nil {
			return
		}
		child := place.With(lir.Projection{Kind: lir.ProjVariantPayload, Index: uint64(p.VariantIndex)})
		f.appendResidualDrops(out, p.Payload, variant.Type, child, pos)
	}
}

// matchTempNeedsPartialDrop 报告临时 scrutinee 的 match 是否会按字段路径清除
// 部分 drop 状态。顶层元组模式移动绑定会清除子路径，需要完整字段标志树；
// 顶层绑定/通配/字面量/变体模式只清除整值，可由折叠根标志处理。
func matchTempNeedsPartialDrop(e *hir.MatchExpr, f *funcLowerer, typ types.Type) bool {
	if e == nil {
		return false
	}
	for _, arm := range e.Arms {
		if arm == nil {
			continue
		}
		if matchPatternNeedsPartialDrop(f.l.tctx, arm.Pattern, typ, false) {
			return true
		}
	}
	return false
}

func (f *funcLowerer) lowerMatch(e *hir.MatchExpr) (lir.Operand, bool) {
	pos := e.Position()
	scrutineeType := e.ScrutineeType
	needValue := !isUnitOrNever(e.Type)
	var resultLocal lir.LocalID
	if needValue {
		resultLocal = f.newTemp(e.Type, "match.result")
		if f.l.needsDrop(e.Type) {
			f.freshTemps[resultLocal] = true
		}
	}

	// match 表达式拥有独立的临时作用域：scrutinee 求值产生的临时所有者与
	// 临时 scrutinee 本身都在匹配结束后释放，而不是拖到外层作用域退出。
	f.pushScope()
	var basePlace lir.Place
	var source *matchSource
	var tempLocal *hir.Local
	if isMatchPlaceExpr(e.Scrutinee) {
		place, _, ok := f.lowerPlace(e.Scrutinee)
		if !ok {
			f.fail("match place scrutinee is not a place")
		}
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		basePlace = place
		if root, steps, ok := f.placeDropRoot(place); ok && root != nil {
			source = &matchSource{root: root, steps: steps, local: place.Local, hasLocal: true}
		}
	} else {
		op, has := f.lowerExpr(e.Scrutinee)
		if f.terminated {
			f.popScope()
			return lir.Operand{}, false
		}
		if !has {
			f.fail("match scrutinee has no value")
		}
		localID := f.newTemp(scrutineeType, "match.scrutinee")
		place := lir.LocalPlace(localID)
		f.assign(place, &lir.Use{Pos: pos, Value: op}, pos)
		basePlace = place
		if f.l.needsDrop(scrutineeType) {
			tempLocal = &hir.Local{Name: "$match", Pos: pos, Type: scrutineeType}
			f.locals[tempLocal] = localID
			if matchTempNeedsPartialDrop(e, f, scrutineeType) {
				if f.forcePartialDropLocals == nil {
					f.forcePartialDropLocals = make(map[*hir.Local]bool)
				}
				f.forcePartialDropLocals[tempLocal] = true
			}
			f.ensureLocalDrop(tempLocal)
			f.initLocalDrop(tempLocal)
			source = &matchSource{root: f.dropTrees[tempLocal], local: localID, hasLocal: true}
			f.addLocalToScope(tempLocal)
		}
	}

	endBlock := f.newBlock("match.end")
	anyFallthrough := false
	for _, arm := range e.Arms {
		failBlock := f.newBlock("match.next")
		successBlock := f.newBlock("match.arm")
		f.pushScope()
		commit := &matchCommit{}
		f.matchPattern(arm.Pattern, basePlace, scrutineeType, source, commit, failBlock, successBlock, pos)
		f.start(successBlock)
		f.commitMatchArm(commit)
		armOp, armHas := f.lowerExpr(arm.Value)
		if !f.terminated {
			if needValue {
				if !armHas {
					f.fail("match arm has no value")
				}
				f.assign(lir.LocalPlace(resultLocal), &lir.Use{Pos: pos, Value: armOp}, pos)
			}
			f.emitScopeDrops(f.currentScope())
			f.popScope()
			if !f.terminated {
				f.jump(endBlock, pos)
				anyFallthrough = true
			}
		} else {
			f.popScope()
		}
		f.start(failBlock)
	}
	f.trap(pos)

	f.start(endBlock)
	if !anyFallthrough {
		f.unreachable(pos)
		f.popScope()
		return lir.Operand{}, false
	}
	f.emitScopeDrops(f.currentScope())
	f.popScope()
	if needValue {
		return lir.PlaceOperand(lir.LocalPlace(resultLocal), e.Type), true
	}
	return lir.Operand{}, false
}

// matchPattern 从当前块开始生成模式测试，并把控制流终结到 success 或 fail。
// 调用前当前块未终结；调用返回时当前块已被终结（f.terminated == true）。
func (f *funcLowerer) matchPattern(pattern hir.Pattern, place lir.Place, typ types.Type, source *matchSource, commit *matchCommit, fail, success lir.BlockID, pos reader.Position) {
	switch p := pattern.(type) {
	case *hir.WildcardPattern:
		f.jump(success, pos)
	case *hir.BindingPattern:
		local := p.Local
		if local == nil {
			f.fail("binding pattern without local")
		}
		localType := local.Type
		if localType == nil {
			localType = typ
		}
		id := f.newLocal(local.Name, localType)
		f.locals[local] = id
		f.assign(lir.LocalPlace(id), &lir.Use{Pos: pos, Value: lir.PlaceOperand(place, typ)}, pos)
		f.ensureLocalDrop(local)
		f.addLocalToScope(local)
		commit.addBinding(local)
		if !f.l.tctx.IsCopy(localType) {
			commit.addClear(source)
		}
		f.jump(success, pos)
	case *hir.LiteralPattern:
		switch p.Kind {
		case hir.PatternStr:
			typ := p.Type
			if typ == nil {
				typ = types.StrType
			}
			cond := f.materialize(&lir.StringEqual{
				Pos: pos, Left: lir.PlaceOperand(place, typ),
				Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstStr, Str: p.Str}, typ),
			}, types.BoolType, pos, "pat.str")
			f.branch(cond, success, fail, pos)
		case hir.PatternInt:
			t, ok := p.Type.(types.Int)
			if !ok {
				f.fail("integer pattern has non-integer type %s", p.Type)
			}
			cond := f.materialize(&lir.Binary{
				Pos: pos, Op: lir.Eq, Type: types.BoolType, OperandType: t,
				Left:  lir.PlaceOperand(place, typ),
				Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: p.Int}, t),
			}, types.BoolType, pos, "pat.int")
			f.branch(cond, success, fail, pos)
		case hir.PatternFloat:
			t, ok := p.Type.(types.Float)
			if !ok {
				f.fail("float pattern has non-float type %s", p.Type)
			}
			cond := f.materialize(&lir.Binary{
				Pos: pos, Op: lir.Eq, Type: types.BoolType, OperandType: t,
				Left:  lir.PlaceOperand(place, typ),
				Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstFloat, Float: p.Float}, t),
			}, types.BoolType, pos, "pat.float")
			f.branch(cond, success, fail, pos)
		case hir.PatternBool:
			cond := f.materialize(&lir.Binary{
				Pos: pos, Op: lir.Eq, Type: types.BoolType, OperandType: types.BoolType,
				Left:  lir.PlaceOperand(place, typ),
				Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: p.Bool}, types.BoolType),
			}, types.BoolType, pos, "pat.bool")
			f.branch(cond, success, fail, pos)
		default:
			f.fail("unsupported literal pattern kind %d", p.Kind)
		}
	case *hir.TuplePattern:
		tuple, ok := typ.(*types.Tuple)
		if !ok {
			f.fail("tuple pattern matched non-tuple type %s", typ)
		}
		if len(p.Elems) == 0 {
			f.jump(success, pos)
			return
		}
		for i, elem := range p.Elems {
			nextSuccess := success
			if i < len(p.Elems)-1 {
				nextSuccess = f.newBlock("match.pat")
			}
			childPlace := place.With(lir.Projection{Kind: lir.ProjTuple, Index: uint64(i)})
			var childSource *matchSource
			if source != nil {
				childSource = source.withStep(dropStep{kind: dropPathTuple, index: uint64(i)})
			}
			f.matchPattern(elem, childPlace, tuple.Elems[i], childSource, commit, fail, nextSuccess, pos)
			if i < len(p.Elems)-1 {
				f.start(nextSuccess)
			}
		}
	case *hir.VariantPattern:
		_, en, ok := types.AsEnum(p.EnumType)
		if !ok {
			f.fail("variant pattern has non-enum type %s", p.EnumType)
		}
		if p.VariantIndex < 0 || p.VariantIndex >= len(en.Variants) {
			f.fail("variant pattern has invalid variant index %d", p.VariantIndex)
		}
		variant := en.Variants[p.VariantIndex]
		if len(en.Variants) == 1 {
			if variant.Type == nil {
				f.jump(success, pos)
				return
			}
			if p.Payload == nil {
				f.fail("variant pattern %s is missing payload", variant.Name)
			}
			childPlace := place.With(lir.Projection{Kind: lir.ProjVariantPayload, Index: 0})
			childSource := source
			if f.patternMovesValue(p.Payload, variant.Type) {
				commit.addClear(source)
				if source == nil || !source.cleared {
					f.appendResidualDrops(&commit.residuals, p.Payload, variant.Type, childPlace, pos)
				}
				childSource = source.clearedCopy()
			}
			f.matchPattern(p.Payload, childPlace, variant.Type, childSource, commit, fail, success, pos)
			return
		}
		tagType := types.Int{Bits: en.TagBits, Signed: false}
		tagPlace := place.With(lir.Projection{Kind: lir.ProjEnumTag})
		cond := f.materialize(&lir.Binary{
			Pos: pos, Op: lir.Eq, Type: types.BoolType, OperandType: tagType,
			Left:  lir.PlaceOperand(tagPlace, tagType),
			Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: variant.Discriminant}, tagType),
		}, types.BoolType, pos, "pat.tag")
		okBlock := f.newBlock("match.pat")
		f.branch(cond, okBlock, fail, pos)
		f.start(okBlock)
		if variant.Type == nil {
			f.jump(success, pos)
			return
		}
		if p.Payload == nil {
			f.fail("variant pattern %s is missing payload", variant.Name)
		}
		childPlace := place.With(lir.Projection{Kind: lir.ProjVariantPayload, Index: uint64(p.VariantIndex)})
		childSource := source
		if f.patternMovesValue(p.Payload, variant.Type) {
			commit.addClear(source)
			if source == nil || !source.cleared {
				f.appendResidualDrops(&commit.residuals, p.Payload, variant.Type, childPlace, pos)
			}
			childSource = source.clearedCopy()
		}
		f.matchPattern(p.Payload, childPlace, variant.Type, childSource, commit, fail, success, pos)
	default:
		f.fail("unsupported pattern %T", pattern)
	}
}
