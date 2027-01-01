package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// resetLocalCopyMarkers 清除本包声明的具体名义类型的 Copy marker，使后续
// 最小不动点接纳过程从干净状态重新写入。
func (a *Analyzer) resetLocalCopyMarkers() {
	// 本包声明的名义类型先恢复为非 Copy；从依赖包导入的类型已在各自分析阶段完成验证。
	for _, sym := range a.typeOrder {
		if sym != nil && sym.nominal != nil {
			info := a.typeCtx.NominalInfo(sym.nominal)
			info.Copy = false
			a.typeCtx.SetNominalInfo(sym.nominal, info)
		}
	}
	// 具体 Copy impl 的目标也可能是泛型类型的具体实例（如 Box::<i32>），
	// 同样清除预标记，交由具体 impl 最小不动点重新接纳。
	for _, impl := range a.pendingCopyChecks {
		if impl == nil {
			continue
		}
		if n, ok := impl.SelfType.(*types.Nominal); ok && n != nil {
			info := a.typeCtx.NominalInfo(n)
			if info.Copy {
				info.Copy = false
				a.typeCtx.SetNominalInfo(n, info)
			}
		}
	}
}

// markConcreteCopyImpls 仅预先标记无 where 约束且结构完整的本包具体 Copy impl。
// 带约束的具体 Copy impl 必须等 checkConcreteImpls 的最小不动点接纳，不能在这里
// 提前写入 marker 作为自己的见证。
func (a *Analyzer) markConcreteCopyImpls() {
	candidates := make([]*types.Nominal, 0, len(a.pendingCopyChecks))
	seen := make(map[*types.Nominal]bool, len(a.pendingCopyChecks))
	for _, impl := range a.pendingCopyChecks {
		if impl == nil || a.isValidationOnlyImplHidden(impl) {
			continue
		}
		if len(a.concreteImplWhere[impl]) > 0 {
			continue
		}
		n, ok := impl.SelfType.(*types.Nominal)
		if !ok || a.typeIsDrop(n) || seen[n] {
			continue
		}
		seen[n] = true
		candidates = append(candidates, n)
	}

	changed := true
	for changed {
		changed = false
		for _, n := range candidates {
			info := a.typeCtx.NominalInfo(n)
			if info.Copy || !copyNominalComplete(a.typeCtx, n) {
				continue
			}
			info.Copy = true
			a.typeCtx.SetNominalInfo(n, info)
			changed = true
		}
	}
}

// premarkConcreteCopyImpls 在泛型 Copy impl 校验前先标记无约束且结构完整的
// 具体 Copy 实现，使泛型字段引用稍后声明的具体 Copy 类型时不受阶段顺序影响。
func (a *Analyzer) premarkConcreteCopyImpls() {
	a.resetLocalCopyMarkers()
	a.markConcreteCopyImpls()
}

// checkCopyImpls 报告未通过接纳的具体 Copy impl 的结构性错误（Copy marker 本身
// 由 checkConcreteImpls 的最小不动点写入）。
func (a *Analyzer) checkCopyImpls() {
	if a.genericImplStore != nil {
		for _, gi := range a.genericImplStore.impls {
			if gi == nil || gi.inherent || gi.trait == nil || !gi.copyAccepted || !isCopyTrait(gi.trait.Key()) {
				continue
			}
			a.applyConcreteGenericCopyMarker(gi)
		}
	}
	for _, impl := range a.pendingCopyChecks {
		if impl == nil || a.isValidationOnlyImplHidden(impl) {
			continue
		}
		n, ok := impl.SelfType.(*types.Nominal)
		if !ok {
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: Copy can only be implemented for a nominal type",
				impl.SelfType,
			).WithHelp("implement Copy for a type declared in this package"))
			continue
		}
		if a.typeIsDrop(n) || a.typeCtx.IsCopy(n) {
			continue
		}
		a.reportCopyViolations(impl, n)
	}
}

// copyNominalComplete 检查一个名义类型的直接声明的全部字段/变体负载/底层类型是否
// 都是 Copy。对 struct/enum 必须检查直接字段；对新类型必须要求其底层类型本身是 Copy，
// 不能穿过新类型继续展开（新类型不继承底层的 trait 实现）。
func copyNominalComplete(ctx *types.Context, n *types.Nominal) bool {
	if n == nil || n.Underlying == nil {
		return false
	}
	switch u := n.Underlying.(type) {
	case *types.Struct:
		for _, field := range u.Fields {
			if !ctx.IsCopy(field.Type) {
				return false
			}
		}
		return true
	case *types.Enum:
		for _, variant := range u.Variants {
			if variant.Type != nil && !ctx.IsCopy(variant.Type) {
				return false
			}
		}
		return true
	default:
		return ctx.IsCopy(u)
	}
}

func (a *Analyzer) reportCopyViolations(impl *hir.TraitImpl, n *types.Nominal) {
	switch u := n.Underlying.(type) {
	case *types.Struct:
		for _, field := range u.Fields {
			if !a.typeCtx.IsCopy(field.Type) {
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.NotCopy,
					"type `%s` cannot implement Copy: field `%s` has non-Copy type `%s`",
					impl.SelfType, field.Name, field.Type,
				).WithHelp("make every field Copy, or do not implement Copy"))
			}
		}
	case *types.Enum:
		for _, variant := range u.Variants {
			if variant.Type == nil || a.typeCtx.IsCopy(variant.Type) {
				continue
			}
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: variant `%s` has non-Copy payload type `%s`",
				impl.SelfType, variant.Name, variant.Type,
			).WithHelp("make every variant payload Copy, or do not implement Copy"))
		}
	case nil:
		a.reporter.Report(report.NewError(
			impl.TargetPos, report.NotCopy,
			"type `%s` cannot implement Copy: it has no concrete representation",
			impl.SelfType,
		).WithHelp("implement Copy only for concrete nominal types"))
	default:
		if !a.typeCtx.IsCopy(u) {
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: underlying type `%s` is not Copy",
				impl.SelfType, u,
			).WithHelp("implement Copy only for types whose fields, payloads, and elements are Copy"))
		}
	}
}

// isCopyUnderAssumptions 在给定验证假设上下文中判定 Copy 语义：类型上下文的
// 全局 Copy 标记之外，还允许仅在该假设下成立的泛型 Copy 实现参与判定，
// 从而不用把验证期结论写回全局类型属性。
type assumptionEvalState struct {
	visiting map[string]bool
	cycleHit bool
}

func newAssumptionEvalState() *assumptionEvalState {
	return &assumptionEvalState{visiting: make(map[string]bool)}
}

func (a *Analyzer) isCopyUnderAssumptions(t types.Type, ass *validationAssumptions) bool {
	if a == nil || t == nil {
		return false
	}
	baseKey := types.Key(t)
	key := baseKey + "|" + a.memoCacheEpochKey()
	if ass != nil && ass.copyMemo != nil {
		if value, ok := ass.copyMemo[key]; ok {
			return value
		}
	}
	state := newAssumptionEvalState()
	value := a.isCopyUnderAssumptionsSeen(t, ass, state)
	if ass != nil && !state.cycleHit {
		if ass.copyMemo == nil {
			ass.copyMemo = make(map[string]bool)
		}
		ass.copyMemo[key] = value
	}
	return value
}

func (a *Analyzer) isCopyUnderAssumptionsSeen(t types.Type, ass *validationAssumptions, state *assumptionEvalState) bool {
	if a == nil || t == nil {
		return false
	}
	if a.typeCtx != nil && a.typeCtx.IsCopy(t) {
		return true
	}
	copyKey := hir.TraitKey{PackagePath: prelude.PackagePath, Name: "Copy", Builtin: true}
	if a.assumptionsImplyTraitKey(ass, t, copyKey) {
		return true
	}
	key := "copy|" + types.Key(t)
	if state.visiting[key] {
		state.cycleHit = true
		return false
	}
	state.visiting[key] = true
	defer delete(state.visiting, key)
	switch x := t.(type) {
	case types.Bool, types.Int, types.Float, types.Unit, types.MetaType:
		return true
	case types.Str, types.Never, types.Self:
		return false
	case *types.Ref:
		return x != nil && !x.Mutable
	case *types.Tuple:
		if x == nil {
			return false
		}
		for _, elem := range x.Elems {
			if !a.isCopyUnderAssumptionsSeen(elem, ass, state) {
				return false
			}
		}
		return true
	case *types.Array:
		return x != nil && a.isCopyUnderAssumptionsSeen(x.Elem, ass, state)
	case *types.Nominal:
		if x == nil {
			return false
		}
		info := a.typeCtx.NominalInfo(x)
		if info.Opaque || info.Copy {
			return true
		}
		if info.CopyIfArgs {
			if len(x.TypeArgs) == 0 {
				return false
			}
			for _, arg := range x.TypeArgs {
				if !a.isCopyUnderAssumptionsSeen(arg, ass, state) {
					return false
				}
			}
			return true
		}
		if a.genericImplStore == nil {
			return false
		}
		for _, gi := range a.genericImplStore.impls {
			if gi == nil || gi.inherent || gi.copyRejected || gi.trait == nil {
				continue
			}
			// 只有真正的 Copy impl 才能证明 Copy；继承 Copy 的子 trait impl
			// 不能替代其父 trait 的 Copy 见证。
			if !isCopyTrait(gi.trait.Key()) || !gi.copyAccepted {
				continue
			}
			args, ok := a.matchGenericImplTargetOnly(gi, x)
			if !ok {
				continue
			}
			if a.genericImplBoundsHoldUnderAssumptions(gi, args, ass, state) {
				return true
			}
		}
	}
	return false
}

func (a *Analyzer) genericImplBoundsHoldUnderAssumptions(gi *genericImpl, args []types.Type, ass *validationAssumptions, state *assumptionEvalState) bool {
	if gi == nil || len(args) != len(gi.params) {
		return false
	}
	subst := make(map[string]types.Type, len(gi.params))
	for i, p := range gi.params {
		if p != nil {
			subst[p.Name.Text] = args[i]
		}
	}
	owner := gi.owner
	if owner == nil {
		owner = a
	}
	patternBindings := probePatternBindings(gi, subst)
	impl := owner.validationTraitImplForArgs(gi, subst)
	savedTrait, savedImpl, savedSelf := owner.currentTrait, owner.currentImpl, owner.implSelf
	owner.currentTrait, owner.currentImpl, owner.implSelf = owner.validationTraitContext(gi), impl, impl.SelfType
	defer func() {
		owner.currentTrait, owner.currentImpl, owner.implSelf = savedTrait, savedImpl, savedSelf
	}()
	for _, p := range gi.params {
		if p == nil || p.IsConst {
			continue
		}
		arg := subst[p.Name.Text]
		if arg == nil {
			continue
		}
		for _, ref := range p.Bounds {
			trait := a.probeResolveTraitRef(gi, ref, subst)
			if trait == nil {
				return false
			}
			if !a.typeImplementsTraitWithAssumptions(trait, arg, ass, state) {
				return false
			}
		}
	}
	for _, constraint := range gi.where {
		if constraint == nil {
			continue
		}
		if constraint.Type == nil {
			return false
		}
		pattern := owner.buildTypePatternQuiet(gi, constraint.Type)
		if pattern == nil {
			return false
		}
		typ := substituteCopyPatternProxies(a.typeCtx, pattern, patternBindings)
		if typ == nil {
			return false
		}
		for _, ref := range constraint.Bounds {
			trait := a.probeResolveTraitRef(gi, ref, subst)
			if trait == nil {
				return false
			}
			if !a.typeImplementsTraitWithAssumptions(trait, typ, ass, state) {
				return false
			}
		}
	}
	return true
}

func (a *Analyzer) typeImplementsTraitWithAssumptions(trait *hir.Trait, t types.Type, ass *validationAssumptions, state *assumptionEvalState) bool {
	if trait == nil || t == nil {
		return false
	}
	if state == nil {
		state = newAssumptionEvalState()
	}
	memoKey := canonicalTraitKey(trait.Key()).String() + "|" + types.Key(t) + "|" + a.memoCacheEpochKey()
	if ass != nil && ass.traitMemo != nil {
		if value, ok := ass.traitMemo[memoKey]; ok {
			return value
		}
	}
	result := a.typeImplementsTraitWithAssumptionsImpl(trait, t, ass, state)
	if ass != nil && !state.cycleHit {
		if ass.traitMemo == nil {
			ass.traitMemo = make(map[string]bool)
		}
		ass.traitMemo[memoKey] = result
	}
	return result
}

func (a *Analyzer) typeImplementsTraitWithAssumptionsImpl(trait *hir.Trait, t types.Type, ass *validationAssumptions, state *assumptionEvalState) bool {
	if trait == nil || t == nil {
		return false
	}
	if a.assumptionsImplyTrait(ass, t, trait) {
		return true
	}
	key := "trait|" + canonicalTraitKey(trait.Key()).String() + "|" + types.Key(t)
	if state.visiting[key] {
		state.cycleHit = true
		return false
	}
	state.visiting[key] = true
	defer delete(state.visiting, key)
	if isCopyTrait(trait.Key()) {
		return a.isCopyUnderAssumptionsSeen(t, ass, state)
	}
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || a.isConcreteImplBlocked(impl) {
			continue
		}
		if a.isValidationOnlyImplHidden(impl) {
			continue
		}
		if !types.Equal(impl.SelfType, t) {
			continue
		}
		if sameTrait(impl.Trait, trait) {
			return true
		}
		if implTrait := a.traitByKeyForProbe(impl.Trait); implTrait != nil && a.traitHasSupertrait(implTrait, trait) {
			return true
		}
	}
	if a.genericImplStore == nil {
		return false
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent {
			continue
		}
		args, ok := a.matchGenericImpl(gi, trait, t)
		if !ok {
			continue
		}
		if a.genericImplBoundsHoldUnderAssumptions(gi, args, ass, state) {
			return true
		}
	}
	return false
}

func (a *Analyzer) typeIsDrop(t types.Type) bool {
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || !isDropTrait(impl.Trait) || !types.Equal(impl.SelfType, t) {
			continue
		}
		if a.isValidationOnlyImplHidden(impl) {
			continue
		}
		return true
	}
	return false
}

func (a *Analyzer) checkCopyDropConflicts() {
	for i, impl := range a.globalImpls {
		if impl == nil {
			continue
		}
		isCopy := isCopyTrait(impl.Trait)
		isDrop := isDropTrait(impl.Trait)
		if !isCopy && !isDrop {
			continue
		}
		for j := 0; j < i; j++ {
			prev := a.globalImpls[j]
			if prev == nil || !types.Equal(prev.SelfType, impl.SelfType) {
				continue
			}
			if (isCopy && isDropTrait(prev.Trait)) || (isDrop && isCopyTrait(prev.Trait)) {
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.CopyDropConflict,
					"type `%s` cannot implement both Copy and Drop", impl.SelfType,
				).WithHelp("remove either the Copy impl or the Drop impl"))
				break
			}
		}
	}
	if a.genericImplStore == nil {
		return
	}
	// 泛型 Copy/Drop 模板与具体 impl 或另一泛型模板在目标模式重叠时同样冲突。
	var genericCopy, genericDrop []*genericImpl
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent {
			continue
		}
		if gi.trait != nil && isCopyTrait(gi.trait.Key()) {
			genericCopy = append(genericCopy, gi)
		} else if gi.trait != nil && isDropTrait(gi.trait.Key()) {
			genericDrop = append(genericDrop, gi)
		}
	}
	for _, gi := range genericCopy {
		a.checkGenericConcreteCopyDropConflict(gi, true)
	}
	for _, gi := range genericDrop {
		a.checkGenericConcreteCopyDropConflict(gi, false)
	}
	for _, left := range genericCopy {
		for _, right := range genericDrop {
			if !a.genericImplTargetsOverlap(left, right) {
				continue
			}
			if left.owner != a && right.owner != a {
				continue
			}
			pos := right.decl.Target.Position()
			target := left.displayTarget()
			if right.owner != a {
				pos = left.decl.Target.Position()
				target = right.displayTarget()
			} else if left.owner == a && sameSourceLater(right.decl.Target.Position(), left.decl.Target.Position()) {
				pos = left.decl.Target.Position()
				target = left.displayTarget()
			} else {
				target = right.displayTarget()
			}
			a.reporter.Report(report.NewError(
				pos, report.CopyDropConflict,
				"type `%s` cannot implement both Copy and Drop", target,
			).WithHelp("remove either the Copy impl or the Drop impl"))
		}
	}
}

func sameSourceLater(aPos, bPos reader.Position) bool {
	if aPos.Source != nil && aPos.Source == bPos.Source {
		return bPos.Begin >= aPos.Begin
	}
	return true
}

func (a *Analyzer) checkGenericConcreteCopyDropConflict(gi *genericImpl, genericIsCopy bool) {
	for _, impl := range a.globalImpls {
		if impl == nil {
			continue
		}
		otherIsCopy := isCopyTrait(impl.Trait)
		otherIsDrop := isDropTrait(impl.Trait)
		if genericIsCopy && !otherIsDrop || !genericIsCopy && !otherIsCopy {
			continue
		}
		if gi.owner != a && impl.PackagePath != a.packagePath {
			continue
		}
		bindings := make(map[string]types.Type)
		if !unifyTypePatterns(a.typeCtx, gi.target, impl.SelfType, bindings) {
			continue
		}
		pos := impl.TargetPos
		target := impl.SelfType.String()
		if gi.owner == a && impl.PackagePath != a.packagePath {
			pos = gi.decl.Target.Position()
			target = gi.displayTarget()
		} else if gi.owner == a && impl.PackagePath == a.packagePath &&
			sameSourceLater(impl.TargetPos, gi.decl.Target.Position()) {
			pos = gi.decl.Target.Position()
			target = gi.displayTarget()
		}
		a.reporter.Report(report.NewError(
			pos, report.CopyDropConflict,
			"type `%s` cannot implement both Copy and Drop", target,
		).WithHelp("remove either the Copy impl or the Drop impl"))
	}
}
