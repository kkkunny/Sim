package analyze

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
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

func canonicalTypeSubstKey(subst map[string]types.Type) string {
	if len(subst) == 0 {
		return ""
	}
	names := make([]string, 0, len(subst))
	for name := range subst {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, "%d:%s=%d:%s;", len(name), name, len(types.Key(subst[name])), types.Key(subst[name]))
	}
	return b.String()
}

func constParamsFromSubst(subst map[string]types.Type) map[string]*ast.TypeParam {
	out := make(map[string]*ast.TypeParam)
	for name, value := range subst {
		if value == nil {
			continue
		}
		if _, ok := value.(*types.ConstArg); ok {
			out[name] = &ast.TypeParam{Name: token.Token{Kind: token.Ident, Text: name}, IsConst: true}
		}
	}
	return out
}

// buildPatternArgQuiet 在浅拷贝的安静分析器上构造模式实参，避免修改 owner 的
// typeSubst/reporter 等查询状态。
func buildPatternArgQuiet(owner *Analyzer, expr ast.TypeExpr, param *ast.TypeParam, templateOwner *Analyzer, vars map[string]types.Type, constParams map[string]*ast.TypeParam) types.Type {
	if owner == nil || expr == nil {
		return nil
	}
	quiet := *owner
	quiet.reporter = report.NewReporter()
	return quiet.buildTypePatternArg(expr, param, templateOwner, vars, constParams)
}

// lookupTraitRefNoReport 纯查找非泛型 trait 引用，不修改分析器状态也不报告诊断。
func lookupTraitRefNoReport(owner *Analyzer, ref *ast.TraitRef) *hir.Trait {
	if owner == nil || ref == nil || len(ref.Segments) == 0 || len(ref.Args) != 0 {
		return nil
	}
	name := ref.Segments[len(ref.Segments)-1]
	if len(ref.Segments) == 1 {
		if sym, ok := owner.traitSymbols[name.Text]; ok && sym != nil {
			if sym.generic == nil {
				return sym.hir
			}
			return nil
		}
		if trait, ok := owner.globTraits[name.Text]; ok {
			return trait
		}
		if trait := prelude.BuiltinTrait(owner.typeCtx, name.Text); trait != nil {
			return trait
		}
		return nil
	}
	exp, nameTok, ok := owner.resolveExternalPackage(ref.Segments)
	if !ok || exp == nil {
		return nil
	}
	if trait, ok := exp.Traits[nameTok.Text]; ok && trait != nil && trait.Pub {
		return trait
	}
	return nil
}

// probeResolveTraitRef 在探针上下文中解析 trait 引用，不为带探针实参的泛型 trait
// 创建真实实例或分析默认方法体；解析过程不修改 owner.typeSubst/reporter，并按
// 探针作用域/替换缓存结果。
// probeOwnerContextToken 编码探针 trait 引用解析所依赖的 owner 解析上下文，
// 避免不同 currentTrait/currentImpl/implSelf/typeSubst 状态之间错误复用缓存。
func probeOwnerContextToken(owner *Analyzer) string {
	if owner == nil {
		return ""
	}
	var b strings.Builder
	if owner.currentTrait != nil {
		writeSignatureField(&b, owner.currentTrait.Key().String())
	} else {
		writeSignatureField(&b, "")
	}
	fmt.Fprintf(&b, "%p|", owner.currentImpl)
	selfKey := ""
	if owner.implSelf != nil {
		selfKey = types.Key(owner.implSelf)
	}
	writeSignatureField(&b, selfKey)
	writeSignatureField(&b, canonicalTypeSubstKey(owner.typeSubst))
	writeSignatureField(&b, validationAssumptionSignature(owner))
	writeSignatureField(&b, owner.validationScopeStackToken())
	return b.String()
}

func (a *Analyzer) validationScopeStackToken() string {
	if a == nil || len(a.validationScopeStack) == 0 {
		return ""
	}
	var b strings.Builder
	for _, scope := range a.validationScopeStack {
		fmt.Fprintf(&b, "%d,", scope)
	}
	return b.String()
}

func (a *Analyzer) probeResolveTraitRef(gi *genericImpl, ref *ast.TraitRef, subst map[string]types.Type) *hir.Trait {
	if gi == nil || gi.owner == nil || ref == nil {
		return nil
	}
	var store *genericImplStore
	if a != nil {
		store = a.genericImplStore
	}
	if store == nil {
		store = gi.owner.genericImplStore
	}
	var cacheKey probeTraitCacheKey
	if store != nil {
		scopeKey := ""
		if a != nil {
			scopeKey = validationAssumptionSignatureFor(gi.owner, a)
		}
		requester := a
		if requester == nil {
			requester = gi.owner
		}
		scopeKey += fmt.Sprintf("|c%d|t%d", store.copyProbeScope, store.probeTraitsScope)
		cacheKey = probeTraitCacheKey{
			gi: gi, ref: ref, substKey: canonicalTypeSubstKey(subst), scopeKey: scopeKey,
			ownerContext: probeOwnerContextToken(gi.owner), validationScope: requester.currentValidationScopeID(),
		}
		if store.probeTraitCache != nil {
			if entry, ok := store.probeTraitCache[cacheKey]; ok && entry.valid {
				return entry.trait
			}
		}
	}
	result := a.resolveProbeTraitRefUncached(gi, ref, subst)
	if store != nil {
		if store.probeTraitCache == nil {
			store.probeTraitCache = make(map[probeTraitCacheKey]probeTraitCacheEntry)
		}
		store.probeTraitCache[cacheKey] = probeTraitCacheEntry{trait: result, valid: true}
	}
	return result
}

func (a *Analyzer) resolveProbeTraitRefUncached(gi *genericImpl, ref *ast.TraitRef, subst map[string]types.Type) *hir.Trait {
	owner := gi.owner
	tmpl, matched := owner.resolveGenericTraitTemplate(ref, false)
	if !matched {
		return lookupTraitRefNoReport(owner, ref)
	}
	if tmpl == nil {
		return nil
	}
	constParams := constParamsMap(gi.params)
	if len(ref.Args) != len(tmpl.params) {
		return nil
	}
	patternBindings := probePatternBindings(gi, subst)
	args := make([]types.Type, len(ref.Args))
	for i, argExpr := range ref.Args {
		var param *ast.TypeParam
		if i < len(tmpl.params) {
			param = tmpl.params[i]
		}
		arg := buildPatternArgQuiet(owner, argExpr, param, tmpl.owner, gi.subst, constParams)
		if arg == nil {
			return nil
		}
		args[i] = substituteCopyPatternProxies(a.typeCtx, arg, patternBindings)
	}
	if tmpl.builtin {
		return prelude.BuiltinGenericTrait(tmpl.name, args)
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
				if len(parentRef.Args) != len(parentTmpl.params) {
					continue
				}
				parentArgs := make([]types.Type, len(parentRef.Args))
				ok := true
				for i, argExpr := range parentRef.Args {
					var param *ast.TypeParam
					if i < len(parentTmpl.params) {
						param = parentTmpl.params[i]
					}
					arg := buildPatternArgQuiet(owner, argExpr, param, parentTmpl.owner, subst, constParams)
					if arg == nil {
						ok = false
						break
					}
					parentArgs[i] = arg
				}
				if !ok {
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
			ok := true
			for i, argExpr := range parentRef.Args {
				var param *ast.TypeParam
				if i < len(parentTmpl.params) {
					param = parentTmpl.params[i]
				}
				arg := buildPatternArgQuiet(owner, argExpr, param, parentTmpl.owner, subst, constParams)
				if arg == nil {
					ok = false
					break
				}
				parentArgs[i] = arg
			}
			if !ok {
				continue
			}
			if parent := a.probeTraitForGenericTemplate(parentTmpl, parentArgs, visiting); parent != nil {
				trait.Supertraits = append(trait.Supertraits, parent.Key())
			}
			continue
		}
		if parent := lookupTraitRefNoReport(owner, parentRef); parent != nil {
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
	tmpl, matched := owner.resolveGenericTraitTemplate(ref, false)
	if !matched {
		if quiet {
			return lookupTraitRefNoReport(owner, ref)
		}
		return owner.resolveTraitRef(ref)
	}
	if tmpl == nil {
		return nil
	}
	if len(ref.Args) != len(tmpl.params) {
		return nil
	}
	vars := subst
	if vars == nil {
		vars = map[string]types.Type{}
	}
	constParams := constParamsFromSubst(vars)
	if tmpl.builtin {
		args := make([]types.Type, len(ref.Args))
		for i, argExpr := range ref.Args {
			var param *ast.TypeParam
			if i < len(tmpl.params) {
				param = tmpl.params[i]
			}
			arg := buildPatternArgQuiet(owner, argExpr, param, tmpl.owner, vars, constParams)
			if arg == nil {
				return nil
			}
			args[i] = arg
		}
		return prelude.BuiltinGenericTrait(tmpl.name, args)
	}
	args := make([]types.Type, len(ref.Args))
	for i, argExpr := range ref.Args {
		var param *ast.TypeParam
		if i < len(tmpl.params) {
			param = tmpl.params[i]
		}
		arg := buildPatternArgQuiet(owner, argExpr, param, tmpl.owner, vars, constParams)
		if arg == nil {
			return nil
		}
		args[i] = arg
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
	if a.inCopyProbeMode() && a.copyProbeAssumesTrait(t, trait.Key()) {
		return true
	}
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || a.isConcreteImplBlocked(impl) || a.isValidationOnlyImplHidden(impl) {
			continue
		}
		if sameTrait(impl.Trait, trait) && types.Equal(impl.SelfType, t) {
			return true
		}
	}
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || a.isConcreteImplBlocked(impl) || a.isValidationOnlyImplHidden(impl) || !types.Equal(impl.SelfType, t) {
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
	if a.inCopyProbeMode() && a.copyProbeAssumesTrait(t, copyProbeCopyTraitKey()) {
		return true
	}
	// 具体 Copy impl（含合成假设）才能证明 Copy；继承 Copy 的子 trait impl 不能替代父 trait。
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || a.isConcreteImplBlocked(impl) || !types.Equal(impl.SelfType, t) {
			continue
		}
		if !isCopyTrait(impl.Trait) {
			continue
		}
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
	if a.genericImplStore == nil {
		return false
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.copyRejected || !gi.copyAccepted {
			continue
		}
		if gi.trait == nil || !isCopyTrait(gi.trait.Key()) {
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
			if !a.typeImplementsTraitProbeVisited(trait, arg, visiting) {
				return false
			}
		}
	}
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
			return false
		}
		for _, ref := range constraint.Bounds {
			trait := a.probeResolveTraitRef(gi, ref, subst)
			if trait == nil {
				return false
			}
			if !a.typeImplementsTraitProbeVisited(trait, typ, visiting) {
				return false
			}
		}
	}
	return true
}
