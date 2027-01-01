package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func probePatternBindings(gi *genericImpl, subst map[string]types.Type) map[string]types.Type {
	if gi == nil {
		return nil
	}
	bindings := make(map[string]types.Type, len(subst))
	for _, p := range gi.params {
		if p == nil {
			continue
		}
		arg, ok := subst[p.Name.Text]
		if !ok || arg == nil {
			continue
		}
		pv, ok := gi.subst[p.Name.Text]
		if !ok {
			continue
		}
		if pn, ok := isPatternVar(pv); ok {
			bindings[pn.Name] = arg
			continue
		}
		if _, ok := pv.(*types.ConstArg); ok {
			bindings[p.Name.Text] = arg
		}
	}
	return bindings
}

func (a *Analyzer) traitByKeyForProbe(key hir.TraitKey) *hir.Trait {
	if a == nil || key.IsZero() {
		return nil
	}
	if trait := a.traitByKey(key); trait != nil {
		return trait
	}
	if a.genericImplStore != nil {
		return a.genericImplStore.probeTraits[key]
	}
	return nil
}

// probeResolveTraitRef 在探针上下文中解析 trait 引用，不为带探针实参的泛型 trait
// 创建真实实例或分析默认方法体，避免探针状态泄漏到后续 HIR/LIR。
func (a *Analyzer) probeResolveTraitRef(gi *genericImpl, ref *ast.TraitRef, subst map[string]types.Type) *hir.Trait {
	if gi == nil || gi.owner == nil || ref == nil {
		return nil
	}
	owner := gi.owner
	savedSubst := owner.typeSubst
	savedReporter := owner.reporter
	owner.typeSubst = subst
	owner.reporter = report.NewReporter()
	defer func() {
		owner.typeSubst = savedSubst
		owner.reporter = savedReporter
	}()
	tmpl, matched := owner.resolveGenericTraitTemplate(ref, false)
	if !matched {
		return owner.resolveTraitRef(ref)
	}
	if tmpl == nil {
		return nil
	}
	if tmpl.builtin {
		args, ok := owner.resolveBuiltinTraitArgs(ref.Args)
		if !ok {
			return nil
		}
		return prelude.BuiltinGenericTrait(tmpl.name, args)
	}
	if len(ref.Args) != len(tmpl.params) {
		return nil
	}
	patternBindings := probePatternBindings(gi, subst)
	constParams := constParamsMap(gi.params)
	args := make([]types.Type, len(ref.Args))
	for i, argExpr := range ref.Args {
		var param *ast.TypeParam
		if i < len(tmpl.params) {
			param = tmpl.params[i]
		}
		arg := owner.buildTypePatternArg(argExpr, param, tmpl.owner, gi.subst, constParams)
		if arg == nil {
			return nil
		}
		args[i] = substituteCopyPatternProxies(a.typeCtx, arg, patternBindings)
	}
	trait := &hir.Trait{
		Name:        tmpl.name,
		PackagePath: tmpl.packagePath,
		Pub:         tmpl.builtin || (tmpl.decl != nil && tmpl.decl.Pub),
		Builtin:     tmpl.builtin,
		GenericArgs: args,
		TypeArgs:    typeArgKey(args),
	}
	if tmpl.decl != nil {
		for _, parentRef := range tmpl.decl.Supertraits {
			if parentRef == nil {
				continue
			}
			if _, matched := tmpl.owner.resolveGenericTraitTemplate(parentRef, false); matched {
				continue
			}
			savedSubst := tmpl.owner.typeSubst
			savedReporter := tmpl.owner.reporter
			tmpl.owner.typeSubst = nil
			tmpl.owner.reporter = report.NewReporter()
			parent := tmpl.owner.resolveTraitRef(parentRef)
			tmpl.owner.typeSubst = savedSubst
			tmpl.owner.reporter = savedReporter
			if parent != nil {
				trait.Supertraits = append(trait.Supertraits, parent.Key())
			}
		}
	}
	if a.genericImplStore != nil {
		if a.genericImplStore.probeTraits == nil {
			a.genericImplStore.probeTraits = make(map[hir.TraitKey]*hir.Trait)
		}
		a.genericImplStore.probeTraits[trait.Key()] = trait
	}
	return trait
}

// resolveTraitRefLightweight 解析 trait 引用但不实例化泛型 trait 本身（仅构造
// 带规范键与实参的 trait 视图），供关联类型约束静态证明使用。
func (a *Analyzer) resolveTraitRefLightweight(owner *Analyzer, ref *ast.TraitRef, subst map[string]types.Type) *hir.Trait {
	if owner == nil || ref == nil {
		return nil
	}
	savedSubst := owner.typeSubst
	savedReporter := owner.reporter
	owner.typeSubst = subst
	owner.reporter = report.NewReporter()
	defer func() {
		owner.typeSubst = savedSubst
		owner.reporter = savedReporter
	}()
	tmpl, matched := owner.resolveGenericTraitTemplate(ref, false)
	if !matched {
		return owner.resolveTraitRef(ref)
	}
	if tmpl == nil {
		return nil
	}
	if tmpl.builtin {
		args, ok := owner.resolveBuiltinTraitArgs(ref.Args)
		if !ok {
			return nil
		}
		return prelude.BuiltinGenericTrait(tmpl.name, args)
	}
	if len(ref.Args) != len(tmpl.params) {
		return nil
	}
	args, ok := owner.resolveGenericArgs(tmpl.owner, tmpl.params, ref.Args)
	if !ok {
		return nil
	}
	trait := &hir.Trait{
		Name:        tmpl.name,
		PackagePath: tmpl.packagePath,
		Pub:         tmpl.builtin || (tmpl.decl != nil && tmpl.decl.Pub),
		Builtin:     tmpl.builtin,
		GenericArgs: args,
		TypeArgs:    typeArgKey(args),
	}
	if a.genericImplStore != nil {
		if a.genericImplStore.probeTraits == nil {
			a.genericImplStore.probeTraits = make(map[hir.TraitKey]*hir.Trait)
		}
		a.genericImplStore.probeTraits[trait.Key()] = trait
	}
	return trait
}

func (a *Analyzer) typeImplementsTraitProbe(trait *hir.Trait, t types.Type) bool {
	return a.typeImplementsTraitProbeVisited(trait, t, make(map[string]bool))
}

func (a *Analyzer) typeImplementsTraitProbeVisited(trait *hir.Trait, t types.Type, visiting map[string]bool) bool {
	if trait == nil || t == nil {
		return false
	}
	key := trait.Key().String() + "|" + types.Key(t)
	if visiting[key] {
		return false
	}
	visiting[key] = true
	defer delete(visiting, key)
	if isCopyTrait(trait.Key()) {
		return a.typeIsCopyProbe(t, visiting)
	}
	for _, impl := range a.globalImpls {
		if impl == nil {
			continue
		}
		if sameTrait(impl.Trait, trait) && types.Equal(impl.SelfType, t) {
			return true
		}
	}
	for _, impl := range a.globalImpls {
		if impl == nil || !types.Equal(impl.SelfType, t) {
			continue
		}
		implTrait := a.traitByKeyForProbe(impl.Trait)
		if implTrait != nil && a.traitHasSupertrait(implTrait, trait) {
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
		if a.genericImplBoundsHoldForProbe(gi, args, visiting) {
			return true
		}
	}
	return false
}

func (a *Analyzer) typeIsCopyProbe(t types.Type, visiting map[string]bool) bool {
	if t == nil {
		return false
	}
	if a.typeCtx.IsCopy(t) {
		return true
	}
	// 具体 Copy impl（含合成假设）以及继承 Copy 的 trait 实现。
	for _, impl := range a.globalImpls {
		if impl == nil || !types.Equal(impl.SelfType, t) {
			continue
		}
		if isCopyTrait(impl.Trait) {
			if impl.PackagePath == implAssocProbePackagePath {
				return true
			}
			if n, ok := t.(*types.Nominal); ok {
				if !a.typeIsDrop(n) && copyNominalComplete(a.typeCtx, n) {
					return true
				}
			} else {
				return true
			}
		}
		implTrait := a.traitByKeyForProbe(impl.Trait)
		if implTrait != nil && a.traitIsOrExtendsCopy(implTrait) {
			return true
		}
	}
	// 未验证完成的具体 Copy 声明只能在其声明结构完整时作为证据。
	for _, impl := range a.pendingCopyChecks {
		if impl == nil || !types.Equal(impl.SelfType, t) {
			continue
		}
		if n, ok := t.(*types.Nominal); ok && !a.typeIsDrop(n) && copyNominalComplete(a.typeCtx, n) {
			return true
		}
	}
	if a.genericImplStore == nil {
		return false
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.copyRejected || !gi.copyAccepted {
			continue
		}
		copyImpl := false
		if gi.trait != nil && isCopyTrait(gi.trait.Key()) {
			copyImpl = true
		} else if gi.trait != nil {
			if tr := a.traitByKeyForProbe(gi.trait.Key()); tr != nil && a.traitIsOrExtendsCopy(tr) {
				copyImpl = true
			}
		}
		if !copyImpl {
			continue
		}
		args, ok := a.matchGenericImplTargetOnly(gi, t)
		if !ok {
			continue
		}
		if a.genericImplBoundsHoldForProbe(gi, args, visiting) {
			return true
		}
	}
	return false
}

func (a *Analyzer) genericImplBoundsHoldForProbe(gi *genericImpl, args []types.Type, visiting map[string]bool) bool {
	if gi == nil || len(args) != len(gi.params) {
		return false
	}
	subst := make(map[string]types.Type, len(gi.params))
	for i, p := range gi.params {
		if p != nil {
			subst[p.Name.Text] = args[i]
		}
	}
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
				continue
			}
			if !a.typeImplementsTraitProbeVisited(trait, arg, visiting) {
				return false
			}
		}
	}
	owner := gi.owner
	if owner == nil {
		owner = a
	}
	patternBindings := probePatternBindings(gi, subst)
	for _, constraint := range gi.where {
		if constraint == nil {
			continue
		}
		var typ types.Type
		if constraint.Type != nil {
			pattern := owner.buildTypePatternQuiet(gi, constraint.Type)
			if pattern != nil {
				typ = substituteCopyPatternProxies(a.typeCtx, pattern, patternBindings)
			}
		}
		if typ == nil {
			continue
		}
		for _, ref := range constraint.Bounds {
			trait := a.probeResolveTraitRef(gi, ref, subst)
			if trait == nil {
				continue
			}
			if !a.typeImplementsTraitProbeVisited(trait, typ, visiting) {
				return false
			}
		}
	}
	return true
}
