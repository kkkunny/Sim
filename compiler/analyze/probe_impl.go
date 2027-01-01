package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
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
	restore := owner.swapTypeSubstAndReporter(subst)
	defer restore()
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
	return a.probeTraitForGenericTemplate(tmpl, args, nil)
}

// registerProbeTrait 在当前探针作用域内登记 trait 视图，供探针期间的父 trait
// 查找使用；调用方负责在阶段结束时清理作用域表，避免跨阶段残留。
func (a *Analyzer) registerProbeTrait(trait *hir.Trait) {
	if a == nil || trait == nil || a.genericImplStore == nil || a.genericImplStore.probeTraits == nil {
		return
	}
	if a.traitByKey(trait.Key()) != nil {
		return
	}
	a.genericImplStore.probeTraits[trait.Key()] = trait
}

// probeTraitForGenericTemplate 在探针上下文中构造泛型 trait 的轻量视图，并按模板
// 参数替换递归构造父 trait 视图，保留泛型父 trait 链而不实例化真实 HIR trait。
func (a *Analyzer) probeTraitForGenericTemplate(tmpl *genericTrait, args []types.Type, visiting map[hir.TraitKey]bool) *hir.Trait {
	if tmpl == nil {
		return nil
	}
	trait := &hir.Trait{
		Name:        tmpl.name,
		PackagePath: tmpl.packagePath,
		Pub:         tmpl.builtin || (tmpl.decl != nil && tmpl.decl.Pub),
		Builtin:     tmpl.builtin,
		GenericArgs: append([]types.Type(nil), args...),
		TypeArgs:    typeArgKey(args),
	}
	a.registerProbeTrait(trait)
	if tmpl.builtin || tmpl.decl == nil || len(tmpl.decl.Supertraits) == 0 {
		return trait
	}
	key := trait.Key()
	if visiting == nil {
		visiting = make(map[hir.TraitKey]bool)
	}
	if visiting[key] {
		return trait
	}
	visiting[key] = true
	defer delete(visiting, key)
	owner := tmpl.owner
	if owner == nil {
		return trait
	}
	subst := make(map[string]types.Type, len(tmpl.params))
	for i, p := range tmpl.params {
		if p != nil && i < len(args) {
			subst[p.Name.Text] = args[i]
		}
	}
	constParams := constParamsMap(tmpl.params)
	for _, parentRef := range tmpl.decl.Supertraits {
		if parentRef == nil {
			continue
		}
		parentTmpl, matched := owner.resolveGenericTraitTemplate(parentRef, false)
		if matched {
			if parentTmpl == nil {
				continue
			}
			if parentTmpl.builtin {
				restore := owner.swapTypeSubstAndReporter(subst)
				parentArgs, ok := owner.resolveBuiltinTraitArgs(parentRef.Args)
				restore()
				if !ok || len(parentArgs) != len(parentTmpl.params) {
					continue
				}
				if parent := prelude.BuiltinGenericTrait(parentTmpl.name, parentArgs); parent != nil {
					trait.Supertraits = append(trait.Supertraits, parent.Key())
				}
				continue
			}
			if len(parentRef.Args) != len(parentTmpl.params) {
				continue
			}
			parentArgs := make([]types.Type, len(parentRef.Args))
			restore := owner.swapTypeSubstAndReporter(subst)
			ok := true
			for i, argExpr := range parentRef.Args {
				var param *ast.TypeParam
				if i < len(parentTmpl.params) {
					param = parentTmpl.params[i]
				}
				arg := owner.buildTypePatternArg(argExpr, param, parentTmpl.owner, subst, constParams)
				if arg == nil {
					ok = false
					break
				}
				parentArgs[i] = arg
			}
			restore()
			if !ok {
				continue
			}
			if parent := a.probeTraitForGenericTemplate(parentTmpl, parentArgs, visiting); parent != nil {
				trait.Supertraits = append(trait.Supertraits, parent.Key())
			}
			continue
		}
		restore := owner.swapTypeSubstAndReporter(subst)
		parent := owner.resolveTraitRef(parentRef)
		restore()
		if parent != nil {
			trait.Supertraits = append(trait.Supertraits, parent.Key())
		}
	}
	return trait
}

// resolveTraitRefLightweight 解析 trait 引用但不实例化泛型 trait 本身（仅构造
// 带规范键与实参的 trait 视图），供关联类型约束静态证明使用。
func (a *Analyzer) resolveTraitRefLightweight(owner *Analyzer, ref *ast.TraitRef, subst map[string]types.Type) *hir.Trait {
	return a.resolveTraitRefLightweightMode(owner, ref, subst, true)
}

// resolveTraitRefLightweightMode 解析 trait 引用而不实例化泛型 trait 本体；
// quiet=false 时把解析失败诊断保留在 owner 的报告器上而不是静默吞掉。
func (a *Analyzer) resolveTraitRefLightweightMode(owner *Analyzer, ref *ast.TraitRef, subst map[string]types.Type, quiet bool) *hir.Trait {
	if owner == nil || ref == nil {
		return nil
	}
	var restore func()
	if quiet {
		restore = owner.swapTypeSubstAndReporter(subst)
	} else {
		restore = owner.swapTypeSubst(subst)
	}
	defer restore()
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
	return a.probeTraitForGenericTemplate(tmpl, args, nil)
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
