package analyze

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

// genericFn 是泛型函数模板；实际 HIR 函数在单态化实例化时生成。
type genericFn struct {
	owner  *Analyzer
	pkg    *hir.Package
	decl   *ast.FnDecl
	name   string
	params []*ast.TypeParam
	where  []*ast.Constraint
	attrs  declAttrInfo
	active []string
}

// genericTypeActive 记录正在展开的泛型类型实例，用于区分合法递归与发散变换。
type genericTypeRevalidationKey struct {
	tmpl *genericType
	key  string
}

type genericTypeActive struct {
	key           string
	args          []types.Type
	resolvingBody bool
}

// genericType 是泛型类型（struct/enum/别名/新类型）模板。
type genericType struct {
	owner   *Analyzer
	pkg     *hir.Package
	decl    *ast.TypeDecl
	name    string
	params  []*ast.TypeParam
	attrs   declAttrInfo
	builtin bool
	active  []genericTypeActive
}

func genericTypeTemplatePackagePath(tmpl *genericType) string {
	if tmpl != nil && tmpl.builtin {
		return prelude.PackagePath
	}
	if tmpl != nil && tmpl.owner != nil {
		return tmpl.owner.packagePath
	}
	return ""
}

// genericTraitActive 记录正在实例化的泛型 trait 实例，用于检测变换实参的递归。
type genericTraitActive struct {
	key  string
	args []types.Type
}

// genericTrait 是泛型 trait 模板。
type genericTrait struct {
	owner       *Analyzer
	pkg         *hir.Package
	decl        *ast.TraitDecl
	name        string
	params      []*ast.TypeParam
	where       []*ast.Constraint
	packagePath string
	builtin     bool
	active      []genericTraitActive
}

func (a *Analyzer) validateGenericParams(params []*ast.TypeParam) bool {
	seen := make(map[string]bool, len(params))
	ok := true
	for _, param := range params {
		if seen[param.Name.Text] {
			a.reporter.Report(report.NewError(
				param.Name.Pos, report.DuplicateDeclaration,
				"generic parameter `%s` is already defined", param.Name.Text,
			))
			ok = false
		}
		seen[param.Name.Text] = true
	}
	return ok
}

func effectiveValidationScope(owner, requester *Analyzer) uint64 {
	if requester != nil && len(requester.validationScopeStack) > 0 {
		return requester.validationScopeStack[len(requester.validationScopeStack)-1]
	}
	if owner != nil && len(owner.validationScopeStack) > 0 {
		return owner.validationScopeStack[len(owner.validationScopeStack)-1]
	}
	return 0
}

func scopedGenericInstanceKey(base string, scope uint64) string {
	if scope == 0 {
		return base
	}
	return base + "|vs:" + strconv.FormatUint(scope, 10)
}

func typeArgKey(args []types.Type) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = types.Key(arg)
	}
	return strings.Join(parts, ",")
}

const maxGenericRecursiveInstantiations = 64

// typeContainsSubterm 报告 container 是否在结构上包含 target（含相等）。
func typeContainsSubterm(container, target types.Type) bool {
	if container == nil || target == nil {
		return false
	}
	return types.ContainsType(container, types.StructuralEdges, func(current types.Type) bool {
		return types.Equal(current, target)
	})
}

// typeArgsGrow 报告 newArgs 是否通过类型构造器严格包裹了某个 activeArgs 中的实参
// （例如 T -> Option<T>）。这种变换会无限生成新实参，属于发散递归；
// 不相关的具体实参变化（例如 List<str> 引用 List<i32>）不属于增长。
func typeArgsGrow(newArgs, activeArgs []types.Type) bool {
	for _, newArg := range newArgs {
		if newArg == nil {
			continue
		}
		for _, activeArg := range activeArgs {
			if activeArg == nil || types.Equal(newArg, activeArg) {
				continue
			}
			if typeContainsSubterm(newArg, activeArg) {
				return true
			}
		}
	}
	return false
}

func typeListString(args []types.Type) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		if arg == nil {
			parts[i] = "?"
			continue
		}
		parts[i] = arg.String()
	}
	return strings.Join(parts, ", ")
}

// typeSubstLookup 在泛型实例化上下文中查询类型参数替换。
func (a *Analyzer) typeSubstLookup(name string) (types.Type, bool) {
	if a.typeSubst == nil {
		return nil, false
	}
	t, ok := a.typeSubst[name]
	return t, ok
}

// typeExprContainsUnbound 报告类型表达式是否还含有尚未绑定的类型参数或 const 参数。
func typeExprContainsUnbound(expr ast.TypeExpr, subst map[string]types.Type, paramNames map[string]bool, constParams map[string]*ast.TypeParam) bool {
	if expr == nil {
		return false
	}
	switch t := expr.(type) {
	case *ast.TypeName:
		if len(t.Args) == 0 {
			if paramNames[t.Name.Text] {
				_, ok := subst[t.Name.Text]
				return !ok
			}
			if constParams[t.Name.Text] != nil {
				_, ok := subst[t.Name.Text].(*types.ConstArg)
				return !ok
			}
		}
		for _, arg := range t.Args {
			if typeExprContainsUnbound(arg, subst, paramNames, constParams) {
				return true
			}
		}
		return false
	case *ast.TypePath:
		for _, arg := range t.Args {
			if typeExprContainsUnbound(arg, subst, paramNames, constParams) {
				return true
			}
		}
		return false
	case *ast.ConstArgExpr:
		if typeExpr := constArgExprAsTypeExpr(t); typeExpr != nil {
			return typeExprContainsUnbound(typeExpr, subst, paramNames, constParams)
		}
		return exprContainsUnboundConst(t.Value, subst, constParams)
	case *ast.RefType:
		return typeExprContainsUnbound(t.Elem, subst, paramNames, constParams)
	case *ast.ArrayType:
		if exprContainsUnboundConst(t.Length, subst, constParams) {
			return true
		}
		return typeExprContainsUnbound(t.Elem, subst, paramNames, constParams)
	case *ast.TupleType:
		for _, elem := range t.Elems {
			if typeExprContainsUnbound(elem, subst, paramNames, constParams) {
				return true
			}
		}
		return false
	case *ast.FunctionType:
		for _, p := range t.Params {
			if typeExprContainsUnbound(p, subst, paramNames, constParams) {
				return true
			}
		}
		return typeExprContainsUnbound(t.Result, subst, paramNames, constParams)
	default:
		return false
	}
}

func (a *Analyzer) patternTypeNamePackage(name string) (string, bool) {
	if prelude.IsGenericName(name) && !a.hasNamedType(name) {
		return prelude.PackagePath, true
	}
	if tmpl, ok := a.genericTypes[name]; ok {
		return genericTypeTemplatePackagePath(tmpl), true
	}
	if tmpl, ok := a.globGenericTypes[name]; ok {
		return genericTypeTemplatePackagePath(tmpl), true
	}
	if sym, ok := a.typeSymbols[name]; ok {
		if sym.generic != nil {
			return a.packagePath, true
		}
		if sym.nominal != nil {
			return sym.nominal.PackagePath, true
		}
	}
	if t, ok := a.globTypes[name]; ok {
		if nominal, ok := t.(*types.Nominal); ok {
			return nominal.PackagePath, true
		}
	}
	if prelude.IsBuiltinTypeName(name) {
		return prelude.PackagePath, true
	}
	return "", false
}

// bindTypePattern 将参数类型模式（可能含类型参数）与实参类型匹配，把绑定的类型参数写入 subst。
// weak 记录由无上下文数值字面量推导出的弱绑定，后续更强的实参类型可以覆盖它。
func (a *Analyzer) bindTypePattern(expr ast.TypeExpr, actual types.Type, subst map[string]types.Type, weak map[string]bool, paramNames map[string]bool, constParams map[string]*ast.TypeParam, actualWeak bool) bool {
	if expr == nil || actual == nil {
		return false
	}
	switch pat := expr.(type) {
	case *ast.TypeName:
		if len(pat.Args) == 0 && paramNames[pat.Name.Text] {
			name := pat.Name.Text
			if existing, ok := subst[name]; ok {
				if types.Equal(existing, actual) {
					if weak[name] && !actualWeak {
						weak[name] = false
					}
					return true
				}
				if weak[name] && !actualWeak {
					subst[name] = actual
					weak[name] = false
					return true
				}
				return false
			}
			subst[name] = actual
			weak[name] = actualWeak
			return true
		}
		// 具体名义类型/预导入泛型类型模式：递归匹配类型实参。
		if len(pat.Args) > 0 {
			n, ok := actual.(*types.Nominal)
			if !ok || n.Name != pat.Name.Text {
				return false
			}
			if pkgPath, known := a.patternTypeNamePackage(pat.Name.Text); known && n.PackagePath != pkgPath {
				return false
			}
			if len(n.TypeArgs) != len(pat.Args) {
				return false
			}
			for i, argExpr := range pat.Args {
				actualArg := n.TypeArgs[i]
				if _, isConst := actualArg.(*types.ConstArg); isConst || isConstPatternArg(argExpr, constParams) {
					if !a.bindConstPatternArg(argExpr, actualArg, subst, constParams) {
						return false
					}
					continue
				}
				if !a.bindTypePattern(argExpr, actualArg, subst, weak, paramNames, constParams, actualWeak) {
					return false
				}
			}
			return true
		}
		return false
	case *ast.TypePath:
		if len(pat.Args) > 0 {
			n, ok := actual.(*types.Nominal)
			if !ok || len(n.TypeArgs) != len(pat.Args) {
				return false
			}
			last := pat.Segments[len(pat.Segments)-1].Text
			if n.Name != last {
				return false
			}
			if exp, nameTok, ok := a.resolveExternalPackage(pat.Segments); ok {
				pkgPath := exp.Path
				if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok && tmpl != nil {
					pkgPath = genericTypeTemplatePackagePath(tmpl)
				} else if decl, ok := exp.Types[nameTok.Text]; ok {
					if nominal, ok := decl.Type.(*types.Nominal); ok {
						pkgPath = nominal.PackagePath
					}
				}
				if n.PackagePath != pkgPath {
					return false
				}
			}
			for i, argExpr := range pat.Args {
				actualArg := n.TypeArgs[i]
				if _, isConst := actualArg.(*types.ConstArg); isConst || isConstPatternArg(argExpr, constParams) {
					if !a.bindConstPatternArg(argExpr, actualArg, subst, constParams) {
						return false
					}
					continue
				}
				if !a.bindTypePattern(argExpr, actualArg, subst, weak, paramNames, constParams, actualWeak) {
					return false
				}
			}
			return true
		}
		return false
	case *ast.ConstArgExpr:
		if typeExpr := constArgExprAsTypeExpr(pat); typeExpr != nil {
			return a.bindTypePattern(typeExpr, actual, subst, weak, paramNames, constParams, actualWeak)
		}
		return a.bindConstPatternArg(pat, actual, subst, constParams)
	case *ast.RefType:
		ref, ok := actual.(*types.Ref)
		if !ok || ref.Mutable != pat.Mutable {
			return false
		}
		return a.bindTypePattern(pat.Elem, ref.Elem, subst, weak, paramNames, constParams, actualWeak)
	case *ast.TupleType:
		tuple, ok := actual.(*types.Tuple)
		if !ok || len(tuple.Elems) != len(pat.Elems) {
			return false
		}
		for i, elem := range pat.Elems {
			if !a.bindTypePattern(elem, tuple.Elems[i], subst, weak, paramNames, constParams, actualWeak) {
				return false
			}
		}
		return true
	case *ast.ArrayType:
		arr, ok := actual.(*types.Array)
		if !ok {
			return false
		}
		if !a.bindConstLengthPattern(pat.Length, arr.Length, subst, constParams) {
			return false
		}
		return a.bindTypePattern(pat.Elem, arr.Elem, subst, weak, paramNames, constParams, actualWeak)
	case *ast.FunctionType:
		fn, ok := actual.(*types.Function)
		if !ok || len(fn.Params) != len(pat.Params) {
			return false
		}
		for i, p := range pat.Params {
			if !a.bindTypePattern(p, fn.Params[i], subst, weak, paramNames, constParams, actualWeak) {
				return false
			}
		}
		return a.bindTypePattern(pat.Result, fn.Result, subst, weak, paramNames, constParams, actualWeak)
	default:
		return false
	}
}

func (a *Analyzer) typeImplementsTrait(trait *hir.Trait, t types.Type) bool {
	if trait == nil || t == nil {
		return false
	}
	if a.assumptionsImplyTrait(a.typeAssumptions, t, trait) {
		return true
	}
	if a.genericImplStore != nil && a.genericImplStore.probeMode {
		return a.typeImplementsTraitProbe(trait, t)
	}
	if a.inCopyProbeMode() {
		if a.copyProbeAssumesTrait(t, trait.Key()) {
			return true
		}
		if isCopyTrait(trait.Key()) && a.typeIsCopyInCopyProbe(t) {
			return true
		}
	}
	if n, ok := t.(*types.Nominal); ok && n != nil && n.PackagePath == copyProbePackagePath {
		if isCopyTrait(trait.Key()) {
			return a.typeCtx.IsCopy(t)
		}
		if a.genericImplStore != nil {
			if traits := a.genericImplStore.copyProbeTraits[types.Key(n)]; traits != nil {
				return traits[trait.Key()]
			}
		}
		return false
	}
	a.ensurePendingImplsProcessed(a.pkg)
	if isCopyTrait(trait.Key()) {
		if a.isCopyUnderAssumptions(t, a.typeAssumptions) {
			return true
		}
		if n, ok := t.(*types.Nominal); ok && n != nil && n.Underlying == nil {
			if tmpl := a.findGenericTypeTemplateForNominal(a, n); tmpl != nil {
				pos := reader.Position{}
				if tmpl.decl != nil {
					pos = tmpl.decl.Name.Pos
				}
				if resolved := a.instantiateGenericTypeQuietly(tmpl, n.TypeArgs, pos); resolved != nil && a.typeCtx.IsCopy(resolved) {
					return true
				}
			}
			if n.PackagePath == prelude.PackagePath && prelude.IsGenericName(n.Name) {
				if resolved, ok := prelude.Instantiate(a.typeCtx, n.Name, n.TypeArgs); ok && a.typeCtx.IsCopy(resolved) {
					return true
				}
			}
		}
		return false
	}
	if a.findTraitImpl(trait, t) != nil {
		return true
	}
	// 父 trait 传递：实现子 trait 即满足父 trait。
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || a.isConcreteImplBlocked(impl) || !types.Equal(impl.SelfType, t) {
			continue
		}
		if a.isValidationOnlyImplHidden(impl) {
			continue
		}
		implTrait := a.traitByKey(impl.Trait)
		if implTrait != nil && a.traitHasSupertrait(implTrait, trait) {
			return true
		}
	}
	return false
}

func (a *Analyzer) checkTemplateBounds(tmplOwner *Analyzer, params []*ast.TypeParam, where []*ast.Constraint, subst map[string]types.Type, pos reader.Position, reportMissing bool) (bool, map[hir.TraitKey]bool) {
	ok, bound, _ := a.checkTemplateBoundsAssumptions(tmplOwner, params, where, subst, pos, reportMissing)
	return ok, bound
}

func (a *Analyzer) checkTemplateBoundsAssumptions(tmplOwner *Analyzer, params []*ast.TypeParam, where []*ast.Constraint, subst map[string]types.Type, pos reader.Position, reportMissing bool) (bool, map[hir.TraitKey]bool, *validationAssumptions) {
	return a.checkTemplateBoundsAssumptionsMode(tmplOwner, params, where, subst, pos, reportMissing, false)
}

func (a *Analyzer) checkTemplateBoundsAssumptionsMode(tmplOwner *Analyzer, params []*ast.TypeParam, where []*ast.Constraint, subst map[string]types.Type, pos reader.Position, reportMissing bool, skipSelfWhere bool) (bool, map[hir.TraitKey]bool, *validationAssumptions) {
	bounds := make(map[string][]*hir.Trait)
	assumptions := newValidationAssumptions()
	savedOwnerScopes := tmplOwner.validationScopeStack
	savedOwnerDepth := tmplOwner.validationOnlyDepth
	if a != nil && a != tmplOwner {
		if len(a.validationScopeStack) > 0 {
			tmplOwner.validationScopeStack = append(append([]uint64(nil), savedOwnerScopes...), a.validationScopeStack...)
		}
		if a.validationOnlyDepth > tmplOwner.validationOnlyDepth {
			tmplOwner.validationOnlyDepth = a.validationOnlyDepth
		}
	}
	defer func() {
		tmplOwner.validationScopeStack = savedOwnerScopes
		tmplOwner.validationOnlyDepth = savedOwnerDepth
	}()
	restoreSubst := tmplOwner.swapTypeSubst(subst)
	defer restoreSubst()
	probeResolution := a.inCopyProbeMode() || a.inGenericCopyValidation || tmplOwner.inGenericCopyValidation
	resolveBoundTrait := func(ref *ast.TraitRef) *hir.Trait {
		if probeResolution {
			return tmplOwner.resolveTraitRefLightweight(tmplOwner, ref, subst)
		}
		return tmplOwner.resolveTraitRef(ref)
	}
	for _, param := range params {
		if param.IsConst {
			continue
		}
		for _, ref := range param.Bounds {
			if trait := resolveBoundTrait(ref); trait != nil {
				bounds[param.Name.Text] = append(bounds[param.Name.Text], trait)
			}
		}
	}
	boundTraits := make(map[hir.TraitKey]bool)
	var addTrait func(t *hir.Trait)
	addTrait = func(t *hir.Trait) {
		if t == nil || boundTraits[canonicalTraitKey(t.Key())] {
			return
		}
		boundTraits[canonicalTraitKey(t.Key())] = true
		for _, parentKey := range t.Supertraits {
			p := tmplOwner.traitByKeyForProbe(parentKey)
			if p == nil {
				p = tmplOwner.builtinTraitFallback(parentKey)
			}
			if p != nil {
				addTrait(p)
			}
		}
	}
	ok := true
	for _, param := range params {
		if param.IsConst {
			continue
		}
		arg := subst[param.Name.Text]
		for _, trait := range bounds[param.Name.Text] {
			addTrait(trait)
			if arg == nil {
				continue
			}
			if a.typeImplementsTrait(trait, arg) {
				a.addTraitToAssumptions(assumptions, arg, trait)
				continue
			}
			ok = false
			if reportMissing {
				a.reporter.Report(report.NewError(
					pos, report.MissingTraitImpl,
					"type `%s` does not implement trait `%s` required by `%s`", arg, trait.Name, param.Name.Text,
				).WithHelp("implement `%s` for `%s` or relax the bound", trait.Name, arg))
			}
		}
	}
	for _, constraint := range where {
		if constraint == nil {
			continue
		}
		var typ types.Type
		if constraint.Type != nil {
			restore := tmplOwner.swapTypeSubst(subst)
			typ = tmplOwner.resolveTypeExprAt(constraint.Type, typePosForbidden)
			restore()
			if typ == nil {
				ok = false
				continue
			}
		} else {
			ok = false
			continue
		}
		for _, ref := range constraint.Bounds {
			trait := resolveBoundTrait(ref)
			if trait == nil {
				ok = false
				continue
			}
			addTrait(trait)
			if skipSelfWhere && typeContainsAbstractSelf(typ) {
				// trait 声明上依赖 Self/投影的 where 是实现者的前置条件：
				// trait 实例化本身不要求抽象 Self 已有 impl，只把它作为验证假设。
				a.addTraitToAssumptions(assumptions, typ, trait)
				continue
			}
			if a.typeImplementsTrait(trait, typ) {
				a.addTraitToAssumptions(assumptions, typ, trait)
				continue
			}
			ok = false
			if reportMissing {
				a.reporter.Report(report.NewError(
					pos, report.MissingTraitImpl,
					"type `%s` does not implement trait `%s`", typ, trait.Name,
				).WithHelp("implement `%s` for `%s` or add the required implementation", trait.Name, typ))
			}
		}
	}
	return ok, boundTraits, assumptions
}

func (a *Analyzer) instantiateGenericFn(tmpl *genericFn, args []types.Type, requester *Analyzer, pos reader.Position) *hir.Function {
	if tmpl == nil || len(args) != len(tmpl.params) {
		a.reporter.Report(report.NewError(
			pos, report.InvalidTypeArguments,
			"generic function `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(args),
		))
		return nil
	}
	owner := tmpl.owner
	defer owner.bumpValidationState()
	args, ok := owner.instantiateConstGenericArgs(owner, tmpl.params, args, pos)
	if !ok {
		return nil
	}
	key := typeArgKey(args)
	subst := make(map[string]types.Type, len(tmpl.params))
	for i, param := range tmpl.params {
		subst[param.Name.Text] = args[i]
	}
	checker := requester
	if checker == nil {
		checker = owner
	}
	assumptionSig := validationAssumptionSignatureFor(owner, checker)
	if owner.genericFnInstances[tmpl] == nil {
		owner.genericFnInstances[tmpl] = make(map[string]*hir.Function)
	}
	if existing := owner.genericFnInstances[tmpl][key]; existing != nil {
		if !hasGenericAssumptionSignature(owner.genericFnAssumptionKeys, tmpl, key, assumptionSig) {
			okBounds, _, _ := checker.checkTemplateBoundsAssumptions(owner, tmpl.params, tmpl.where, subst, pos, true)
			if !okBounds {
				return nil
			}
			setGenericAssumptionKey(owner.genericFnAssumptionKeys, tmpl, key, assumptionSig)
		}
		if !owner.inHypotheticalValidationContext() && !(requester != nil && requester.inHypotheticalValidationContext()) &&
			owner.isValidationActive(existing) {
			owner.promoteValidationFunctionGraph(existing)
		}
		return existing
	}
	okBounds, bound, boundAssumptions := checker.checkTemplateBoundsAssumptions(owner, tmpl.params, tmpl.where, subst, pos, true)
	if !okBounds {
		return nil
	}
	for _, active := range tmpl.active {
		if active == key {
			owner.reporter.Report(report.NewError(
				pos, report.RecursiveType,
				"generic function `%s` is recursively instantiated with the same type arguments", tmpl.name,
			).WithHelp("remove the recursive bound or change the type arguments"))
			return nil
		}
	}
	if len(tmpl.active) >= maxGenericRecursiveInstantiations {
		owner.reporter.Report(report.NewError(
			pos, report.RecursiveType,
			"generic function `%s` exceeds the instantiation recursion limit", tmpl.name,
		).WithHelp("reduce the recursive generic instantiation depth"))
		return nil
	}
	tmpl.active = append(tmpl.active, key)
	defer func() { tmpl.active = tmpl.active[:len(tmpl.active)-1] }()

	env := owner.enterInstantiation(requester)
	defer env.restore()
	restoreSubst := owner.swapTypeSubst(subst)
	defer restoreSubst()
	mergedBounds := make(map[hir.TraitKey]bool, len(bound))
	for k := range bound {
		mergedBounds[k] = true
	}
	owner.boundTraits = mergedBounds
	// 泛型函数体只依赖模板自身声明的约束/where；调用方假设不能泄漏到
	// 缓存的实例体中，否则验证期临时假设会污染真实调用。
	owner.typeAssumptions = boundAssumptions

	fn := &hir.Function{
		NamePos:        tmpl.decl.Name.Pos,
		PackagePath:    owner.packagePath,
		ExplicitResult: tmpl.decl.Result != nil,
		Result:         types.UnitType,
		Pos:            tmpl.decl.Position(),
		DisplayName:    tmpl.name + "<" + typeListString(args) + ">",
	}
	signatureOK := true
	if tmpl.decl.Result != nil {
		result := owner.resolveTypeExprAt(tmpl.decl.Result, typePosForbidden)
		if result != nil {
			fn.Result = result
			if typeContainsForbiddenRef(result) {
				owner.reportReferenceEscape(tmpl.decl.Result.Position(), "reference type is not allowed in a function return type")
				signatureOK = false
			}
		} else {
			fn.Result = nil
			signatureOK = false
		}
	}
	seen := make(map[string]bool, len(tmpl.decl.Params))
	for _, param := range tmpl.decl.Params {
		if param.Name.Kind == token.Self {
			owner.reporter.Report(report.NewError(
				param.Name.Pos, report.InvalidSelfContext,
				"`self` is only allowed as a receiver in trait or impl methods",
			))
			signatureOK = false
			continue
		}
		paramType := owner.resolveTypeExprAt(param.Type, typePosParam)
		if paramType == nil {
			signatureOK = false
			continue
		}
		if types.Equal(paramType, types.UnitType) {
			owner.reporter.Report(report.NewError(
				param.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			))
			signatureOK = false
			continue
		}
		if seen[param.Name.Text] {
			owner.reporter.Report(report.NewError(
				param.Name.Pos, report.DuplicateParameter,
				"parameter `%s` is already defined", param.Name.Text,
			))
			signatureOK = false
			continue
		}
		seen[param.Name.Text] = true
		fn.Params = append(fn.Params, &hir.Param{
			Local: &hir.Local{
				Name:    param.Name.Text,
				Pos:     param.Name.Pos,
				Type:    paramType,
				Mutable: param.Mut,
			},
			Pos: param.Position(),
		})
	}
	if !signatureOK {
		return nil
	}
	fn.Name = fmt.Sprintf("$generic$%s$%d", tmpl.name, owner.hiddenCounter)
	owner.hiddenCounter++
	owner.symbols.AddFunction(fn)
	owner.hasNewFunctions = true
	owner.registerHiddenFunction(fn)
	owner.genericFnInstances[tmpl][key] = fn
	setGenericAssumptionKey(owner.genericFnAssumptionKeys, tmpl, key, assumptionSig)
	if tmpl.decl.Body == nil {
		fn.Body = &hir.Block{Pos: tmpl.decl.Position(), Type: types.UnitType, Stmts: []hir.Stmt{}}
	} else {
		fn.Body = owner.analyzeFunctionBody(tmpl.decl, fn)
	}
	return fn
}

type deferredTypeBoundCheck struct {
	checker *Analyzer
	owner   *Analyzer
	tmpl    *genericType
	subst   map[string]types.Type
	pos     reader.Position
}

func (a *Analyzer) checkInstantiatedGenericTypeBounds(checker, owner *Analyzer, tmpl *genericType, subst map[string]types.Type, pos reader.Position) bool {
	if checker == nil {
		checker = owner
	}
	if owner == nil {
		owner = a
	}
	if checker == nil {
		checker = a
	}
	holder := checker
	if holder == nil || holder.deferTypeBounds == 0 {
		if owner != nil && owner.deferTypeBounds > 0 {
			holder = owner
		}
	}
	if holder != nil && holder.deferTypeBounds > 0 {
		holder.pendingTypeBoundChecks = append(holder.pendingTypeBoundChecks, deferredTypeBoundCheck{
			checker: checker,
			owner:   owner,
			tmpl:    tmpl,
			subst:   copyTypeSubst(subst),
			pos:     pos,
		})
		return true
	}
	ok, _, _ := checker.checkTemplateBoundsAssumptions(owner, tmpl.params, nil, subst, pos, true)
	return ok
}

func (a *Analyzer) instantiateGenericType(tmpl *genericType, args []types.Type, requester *Analyzer, pos reader.Position) types.Type {
	if tmpl == nil || len(args) != len(tmpl.params) {
		a.reporter.Report(report.NewError(
			pos, report.InvalidTypeArguments,
			"generic type `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(args),
		))
		return nil
	}
	owner := tmpl.owner
	defer owner.bumpValidationState()
	args, ok := owner.instantiateConstGenericArgs(owner, tmpl.params, args, pos)
	if !ok {
		return nil
	}
	if tmpl.builtin {
		if n, ok := prelude.Instantiate(owner.typeCtx, tmpl.name, args); ok {
			return n
		}
		return nil
	}
	key := typeArgKey(args)
	if owner.genericTypeInstances[tmpl] == nil {
		owner.genericTypeInstances[tmpl] = make(map[string]types.Type)
	}
	decl := tmpl.decl
	subst := make(map[string]types.Type, len(tmpl.params))
	for i, param := range tmpl.params {
		subst[param.Name.Text] = args[i]
	}
	checker := requester
	if checker == nil {
		checker = owner
	}
	assumptionSig := validationAssumptionSignatureFor(owner, checker)
	if existing := owner.genericTypeInstances[tmpl][key]; existing != nil {
		resolvingBody := false
		for _, active := range tmpl.active {
			if active.key == key && active.resolvingBody {
				resolvingBody = true
				break
			}
		}
		if !resolvingBody || owner.indirectDepth > 0 {
			checkingBounds := false
			for _, active := range tmpl.active {
				if active.key == key && !active.resolvingBody {
					checkingBounds = true
					break
				}
			}
			if checkingBounds {
				return existing
			}
			if !hasGenericAssumptionSignature(owner.genericTypeAssumptionKeys, tmpl, key, assumptionSig) {
				revalKey := genericTypeRevalidationKey{tmpl: tmpl, key: key}
				if owner.genericTypeRevalidating == nil {
					owner.genericTypeRevalidating = make(map[genericTypeRevalidationKey]bool)
				}
				if owner.genericTypeRevalidating[revalKey] {
					// 重校验期间再次进入同一模板/实参说明约束或包含类型自引用，
					// 直接以循环失败终止，避免无限递归。
					return nil
				}
				owner.genericTypeRevalidating[revalKey] = true
				defer delete(owner.genericTypeRevalidating, revalKey)
				if !checker.checkInstantiatedGenericTypeBounds(checker, owner, tmpl, subst, pos) {
					return nil
				}
				if decl.Assign.Kind == token.Assign {
					a.revalidateContainedGenericTypes(checker, existing, pos, map[string]bool{})
				} else if nominal, ok := existing.(*types.Nominal); ok && nominal != nil {
					seen := map[string]bool{types.Key(nominal): true}
					for _, arg := range nominal.TypeArgs {
						a.revalidateContainedGenericTypes(checker, arg, pos, seen)
					}
					a.revalidateContainedGenericTypes(checker, nominal.Underlying, pos, seen)
					checker.applyGenericMarkerImpls(nominal, pos)
				}
				// 仅在约束及包含类型全部重校验成功后记录假设签名。
				setGenericAssumptionKey(owner.genericTypeAssumptionKeys, tmpl, key, assumptionSig)
				return existing
			} else {
				return existing
			}
		} else {
			owner.reporter.Report(report.NewError(
				pos, report.RecursiveType,
				"type `%s` is defined recursively", tmpl.name,
			).WithHelp("remove the recursive reference or keep the same type arguments; recursive generic expansion has infinite size"))
			return nil
		}
	}

	// 递归展开按模板跟踪活动实例：在解析参数约束前先安装活动标记，
	// 避免约束中的同名递归引用无限展开；变换实参的递归只有在确实增长
	// （如 Loop<T> = Loop<Option<T>>）时拒绝，让 List<T> 引用 List<i32>
	// 这类有限递归与声明顺序无关。
	for _, active := range tmpl.active {
		if active.key == key {
			if owner.indirectDepth > 0 && decl.Assign.Kind != token.Assign {
				return owner.typeCtx.GenericNominal(types.NominalKey{PackagePath: owner.packagePath, Name: tmpl.name}, args)
			}
			owner.reporter.Report(report.NewError(
				pos, report.RecursiveType,
				"type `%s` is defined recursively", tmpl.name,
			).WithHelp("remove the recursive reference or keep the same type arguments; recursive generic expansion has infinite size"))
			return nil
		}
	}
	grows := false
	for _, active := range tmpl.active {
		if typeArgsGrow(args, active.args) {
			grows = true
			break
		}
	}
	if grows || len(tmpl.active) >= maxGenericRecursiveInstantiations {
		owner.reporter.Report(report.NewError(
			pos, report.RecursiveType,
			"type `%s` is defined recursively", tmpl.name,
		).WithHelp("remove the recursive reference or keep the same type arguments; recursive generic expansion has infinite size"))
		return nil
	}
	tmpl.active = append(tmpl.active, genericTypeActive{key: key, args: append([]types.Type(nil), args...)})
	activePopped := false
	popActive := func() {
		if !activePopped {
			tmpl.active = tmpl.active[:len(tmpl.active)-1]
			activePopped = true
		}
	}
	defer popActive()

	// 直接函数类型别名需要先发布占位符，使函数类型内部对自身的引用
	// 指向同一个递归函数类型，而不是 nil Underlying 的名义占位类型。
	if decl.Assign.Kind == token.Assign {
		if _, isFn := decl.Underlying.(*ast.FunctionType); isFn {
			placeholder := owner.typeCtx.NewFunctionPlaceholder()
			owner.genericTypeInstances[tmpl][key] = placeholder
			success := false
			defer func() {
				if !success {
					delete(owner.genericTypeInstances[tmpl], key)
				}
			}()
			if !checker.checkInstantiatedGenericTypeBounds(checker, owner, tmpl, subst, pos) {
				return nil
			}
			tmpl.active[len(tmpl.active)-1].resolvingBody = true
			env := owner.enterInstantiation(requester)
			owner.typeSubst = subst
			resolved := owner.resolveTypeExprAt(decl.Underlying, typePosForbidden)
			if resolved == nil {
				env.restore()
				return nil
			}
			fnType, ok := resolved.(*types.Function)
			if !ok {
				env.restore()
				return nil
			}
			owner.typeCtx.FillFunctionPlaceholder(placeholder, fnType.Params, fnType.Result)
			env.restore()
			setGenericAssumptionKey(owner.genericTypeAssumptionKeys, tmpl, key, assumptionSig)
			success = true
			return placeholder
		}
		env := owner.enterInstantiation(requester)
		defer env.restore()
		restoreSubst := owner.swapTypeSubst(subst)
		defer restoreSubst()
		resolved := owner.resolveTypeExprAt(decl.Underlying, typePosForbidden)
		if resolved == nil {
			return nil
		}
		owner.genericTypeInstances[tmpl][key] = resolved
		if !checker.checkInstantiatedGenericTypeBounds(checker, owner, tmpl, subst, pos) {
			delete(owner.genericTypeInstances[tmpl], key)
			return nil
		}
		setGenericAssumptionKey(owner.genericTypeAssumptionKeys, tmpl, key, assumptionSig)
		return resolved
	}

	// 名义泛型类型先发布只含身份与实参的占位符，使同名递归约束引用
	// 返回同一个占位名义类型，而不是再次进入实例化流程。
	nominal := owner.typeCtx.GenericNominal(types.NominalKey{PackagePath: owner.packagePath, Name: tmpl.name}, args)
	owner.genericTypeInstances[tmpl][key] = nominal
	success := false
	defer func() {
		if !success {
			delete(owner.genericTypeInstances[tmpl], key)
		}
	}()
	if !checker.checkInstantiatedGenericTypeBounds(checker, owner, tmpl, subst, pos) {
		return nil
	}
	if nominal.Underlying != nil {
		popActive()
		setGenericAssumptionKey(owner.genericTypeAssumptionKeys, tmpl, key, assumptionSig)
		checker.applyGenericMarkerImpls(nominal, pos)
		success = true
		return nominal
	}
	tmpl.active[len(tmpl.active)-1].resolvingBody = true
	env := owner.enterInstantiation(requester)
	defer env.restore()
	restoreSubst := owner.swapTypeSubst(subst)
	defer restoreSubst()
	var underlying types.Type
	switch {
	case decl.Struct != nil:
		st, ok := owner.resolveStructFields(decl)
		if !ok {
			return nil
		}
		underlying = st
	case decl.Enum != nil:
		en, ok := owner.resolveEnumVariants(decl)
		if !ok {
			return nil
		}
		underlying = en
	case decl.Underlying != nil:
		underlying = owner.resolveTypeExprAt(decl.Underlying, typePosForbidden)
		if underlying == nil {
			return nil
		}
	case tmpl.attrs.opaquePresent:
		underlying = nil
	default:
		owner.reporter.Report(report.NewError(
			decl.Name.Pos, report.MissingTypeBody,
			"type `%s` requires a body", decl.Name.Text,
		))
		return nil
	}
	if underlying != nil && typeContainsForbiddenRef(underlying) {
		owner.reportReferenceEscape(pos, "reference type is not allowed in a generic type's storage")
		return nil
	}
	owner.typeCtx.SetNominalUnderlying(nominal, underlying)
	info := types.NominalInfo{MustUse: tmpl.attrs.mustUse}
	if tmpl.attrs.reprC {
		info.ReprC = true
	}
	if tmpl.attrs.opaquePresent {
		info.Opaque = true
	}
	owner.typeCtx.SetNominalInfo(nominal, info)
	owner.genericTypeInstances[tmpl][key] = nominal
	popActive()
	setGenericAssumptionKey(owner.genericTypeAssumptionKeys, tmpl, key, assumptionSig)
	checker.applyGenericMarkerImpls(nominal, pos)
	success = true
	return nominal
}

// revalidateContainedGenericTypes 在缓存泛型类型的假设上下文变化时，递归复核其
// 实参/底层中出现的内嵌泛型实例约束，避免验证期假设经由嵌套实例泄漏到真实上下文。
func (a *Analyzer) revalidateContainedGenericTypes(checker *Analyzer, t types.Type, pos reader.Position, seen map[string]bool) {
	if a == nil || t == nil || seen[types.Key(t)] {
		return
	}
	seen[types.Key(t)] = true
	switch x := t.(type) {
	case *types.Nominal:
		if x == nil {
			return
		}
		if tmpl := a.findGenericTypeTemplateForNominal(checker, x); tmpl != nil && tmpl.owner != nil && len(x.TypeArgs) == len(tmpl.params) {
			tmpl.owner.instantiateGenericType(tmpl, x.TypeArgs, checker, pos)
		}
		for _, arg := range x.TypeArgs {
			a.revalidateContainedGenericTypes(checker, arg, pos, seen)
		}
		a.revalidateContainedGenericTypes(checker, x.Underlying, pos, seen)
	case *types.Struct:
		if x != nil {
			for _, field := range x.Fields {
				a.revalidateContainedGenericTypes(checker, field.Type, pos, seen)
			}
		}
	case *types.Enum:
		if x != nil {
			for _, variant := range x.Variants {
				a.revalidateContainedGenericTypes(checker, variant.Type, pos, seen)
			}
		}
	case *types.Tuple:
		if x != nil {
			for _, elem := range x.Elems {
				a.revalidateContainedGenericTypes(checker, elem, pos, seen)
			}
		}
	case *types.Array:
		if x != nil {
			a.revalidateContainedGenericTypes(checker, x.Elem, pos, seen)
		}
	case *types.Ref:
		if x != nil {
			a.revalidateContainedGenericTypes(checker, x.Elem, pos, seen)
		}
	case *types.Function:
		if x != nil {
			for _, param := range x.Params {
				a.revalidateContainedGenericTypes(checker, param, pos, seen)
			}
			a.revalidateContainedGenericTypes(checker, x.Result, pos, seen)
		}
	}
}

func (a *Analyzer) reportUnexpectedTypeArgs(expr *ast.CallExpr, name string) {
	pos := expr.Position()
	if typeArgs := callTypeArgs(expr); len(typeArgs) > 0 {
		pos = typeArgs[0].Position()
	}
	a.reporter.Report(report.NewError(
		pos, report.InvalidTypeArguments,
		"function `%s` does not take type arguments", name,
	).WithHelp("remove the `::<...>` type arguments"))
}

func resolveGenericMethodType(gm *genericMethod, fallbackSelf types.Type, subst map[string]types.Type, expr ast.TypeExpr, pos typePosition) types.Type {
	owner := gm.owner
	effSelf := gm.selfType
	if effSelf == nil {
		effSelf = fallbackSelf
	}
	restore := owner.swapTypeResolution(subst, gm.trait, gm.impl, effSelf)
	defer restore()
	return owner.resolveTypeExprAt(expr, pos)
}

func resolveTypeWithSubst(owner *Analyzer, subst map[string]types.Type, expr ast.TypeExpr, pos typePosition) types.Type {
	restore := owner.swapTypeSubst(subst)
	defer restore()
	return owner.resolveTypeExprAt(expr, pos)
}

func (a *Analyzer) analyzeGenericCall(expr *ast.CallExpr, tmpl *genericFn, displayName string, expected types.Type) (hir.Expr, types.Type) {
	if len(expr.Args) != len(tmpl.decl.Params) {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"function `%s` expects %d argument(s), found %d", displayName, len(tmpl.decl.Params), len(expr.Args),
		).WithHelp("pass exactly %d argument(s)", len(tmpl.decl.Params)))
		return nil, nil
	}
	paramNames := typeParamsOnly(tmpl.params)
	constParams := constParamsMap(tmpl.params)
	subst := make(map[string]types.Type, len(tmpl.params))
	weak := make(map[string]bool)
	typeArgs := callTypeArgs(expr)
	if len(typeArgs) > 0 {
		if len(typeArgs) != len(tmpl.params) {
			pos := typeArgs[0].Position()
			a.reporter.Report(report.NewError(
				pos, report.InvalidTypeArguments,
				"generic function `%s` expects %d generic argument(s), found %d",
				displayName, len(tmpl.params), len(typeArgs),
			).WithHelp("provide exactly %d generic argument(s)", len(tmpl.params)))
			return nil, nil
		}
		resolved, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, typeArgs)
		if !ok {
			return nil, nil
		}
		for i, arg := range resolved {
			subst[tmpl.params[i].Name.Text] = arg
		}
	}
	if tmpl.decl.Result != nil && expected != nil && !types.Equal(expected, types.NeverType) {
		a.bindTypePattern(tmpl.decl.Result, expected, subst, weak, paramNames, constParams, false)
	}

	args := make([]hir.Expr, len(expr.Args))
	actualTypes := make([]types.Type, len(expr.Args))
	for i, argExpr := range expr.Args {
		paramDecl := tmpl.decl.Params[i]
		if !typeExprContainsUnbound(paramDecl.Type, subst, paramNames, constParams) {
			paramType := resolveTypeWithSubst(tmpl.owner, subst, paramDecl.Type, typePosParam)
			if paramType == nil {
				return nil, nil
			}
			mark := a.reporter.Mark()
			value, actual := a.analyzeExprWith(argExpr, expectation{
				typ:    paramType,
				pos:    paramDecl.Type.Position(),
				reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", paramDecl.Name.Text, displayName, paramType),
				code:   report.ArgumentTypeMismatch,
			})
			if mark.Changed() || value == nil || actual == nil {
				return nil, nil
			}
			args[i] = value
			actualTypes[i] = actual
			continue
		}
		value, actual := a.analyzeExpr(argExpr, nil)
		if value == nil || actual == nil {
			return nil, nil
		}
		args[i] = value
		actualTypes[i] = actual
		actualWeak := isLiteralOnlyNumericExpr(argExpr)
		a.bindTypePattern(paramDecl.Type, actual, subst, weak, paramNames, constParams, actualWeak)
	}

	argsOrdered := make([]types.Type, len(tmpl.params))
	for i, p := range tmpl.params {
		t, ok := subst[p.Name.Text]
		if !ok {
			kind := "type"
			if p.IsConst {
				kind = "const"
			}
			a.reporter.Report(report.NewError(
				expr.Position(), report.TypeArgumentInference,
				"cannot infer %s argument `%s` for `%s`", kind, p.Name.Text, displayName,
			).WithHelp("add a type annotation or explicit generic arguments `::<...>`"))
			return nil, nil
		}
		if p.IsConst {
			if _, ok := t.(*types.ConstArg); !ok {
				a.reporter.Report(report.NewError(
					expr.Position(), report.TypeArgumentInference,
					"const argument `%s` for `%s` is not a compile-time value", p.Name.Text, displayName,
				))
				return nil, nil
			}
		} else if _, isConst := t.(*types.ConstArg); isConst {
			a.reporter.Report(report.NewError(
				expr.Position(), report.TypeArgumentInference,
				"type argument `%s` for `%s` is not a type", p.Name.Text, displayName,
			))
			return nil, nil
		}
		argsOrdered[i] = t
	}
	fn := tmpl.owner.instantiateGenericFn(tmpl, argsOrdered, a, expr.Position())
	if fn == nil || len(fn.Params) != len(args) {
		return nil, nil
	}
	for i, argExpr := range expr.Args {
		paramType := fn.Params[i].Local.Type
		value := args[i]
		actual := actualTypes[i]
		if value == nil || actual == nil {
			return nil, nil
		}
		if !types.Equal(actual, paramType) {
			if isAdaptableLiteralExpr(argExpr) {
				mark := a.reporter.Mark()
				value, actual = a.analyzeExprWith(argExpr, expectation{
					typ:    paramType,
					pos:    fn.Params[i].Pos,
					reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", fn.Params[i].Local.Name, displayName, paramType),
					code:   report.ArgumentTypeMismatch,
				})
				if mark.Changed() || value == nil || actual == nil {
					return nil, nil
				}
				args[i] = value
			}
			if !types.Equal(actual, paramType) {
				a.reportTypeMismatch(argExpr.Position(), expectation{
					typ:    paramType,
					pos:    fn.Params[i].Pos,
					reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", fn.Params[i].Local.Name, displayName, paramType),
					code:   report.ArgumentTypeMismatch,
				}, actual)
				return nil, nil
			}
		}
		value, _ = a.adaptCallRefArg(expr.Position(), value, actual, paramType)
		args[i] = value
	}
	return &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       args,
		Type:       fn.Result,
	}, fn.Result
}

type preAnalyzedExpr struct {
	value hir.Expr
	typ   types.Type
}

func (a *Analyzer) genericTypeTemplateForName(name string) *genericType {
	if tmpl, ok := a.genericTypes[name]; ok {
		return tmpl
	}
	return a.globGenericTypes[name]
}

func (a *Analyzer) genericTypeTemplateForPath(path []token.Token) (*genericType, bool) {
	if len(path) == 1 {
		if tmpl := a.genericTypeTemplateForName(path[0].Text); tmpl != nil {
			return tmpl, true
		}
		return nil, false
	}
	exp, nameTok, ok := a.resolveExternalPackage(path)
	if !ok {
		return nil, false
	}
	tmpl, ok := exp.GenericTypes[nameTok.Text]
	if !ok || tmpl == nil {
		return nil, false
	}
	if tmpl.decl != nil && !tmpl.decl.Pub {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.PrivateItem,
			"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
		).WithHelp("mark the type with `pub` or use it inside its declaring package"))
		return nil, true
	}
	return tmpl, true
}

func (a *Analyzer) expectedGenericInstance(tmpl *genericType, expected types.Type) (*types.Nominal, bool) {
	n, ok := expected.(*types.Nominal)
	if !ok || n.PackagePath != genericTypeTemplatePackagePath(tmpl) || n.Name != tmpl.name || len(n.TypeArgs) != len(tmpl.params) {
		return nil, false
	}
	return n, true
}

// inferGenericTypeFromFields 从 struct 字面量字段表达式推导泛型实参，并返回已分析的字段值。
func (a *Analyzer) inferGenericTypeFromFields(tmpl *genericType, expr *ast.StructLit) ([]types.Type, map[*ast.StructFieldInit]*preAnalyzedExpr, bool) {
	if tmpl.decl.Struct == nil {
		return nil, nil, false
	}
	paramNames := typeParamsOnly(tmpl.params)
	constParams := constParamsMap(tmpl.params)
	subst := make(map[string]types.Type, len(tmpl.params))
	weak := make(map[string]bool)
	fieldDecls := make(map[string]*ast.Field)
	for _, field := range tmpl.decl.Struct.Fields {
		fieldDecls[field.Name.Text] = field
	}
	pre := make(map[*ast.StructFieldInit]*preAnalyzedExpr)
	for _, init := range expr.Fields {
		fieldDecl := fieldDecls[init.Name.Text]
		if fieldDecl == nil {
			continue
		}
		value, actual := a.analyzeExpr(init.Value, nil)
		if value == nil || actual == nil {
			return nil, nil, false
		}
		pre[init] = &preAnalyzedExpr{value: value, typ: actual}
		a.bindTypePattern(fieldDecl.Type, actual, subst, weak, paramNames, constParams, isLiteralOnlyNumericExpr(init.Value))
	}
	args := make([]types.Type, len(tmpl.params))
	for i, p := range tmpl.params {
		t, ok := subst[p.Name.Text]
		if !ok {
			kind := "type"
			if p.IsConst {
				kind = "const"
			}
			a.reporter.Report(report.NewError(
				expr.Position(), report.TypeArgumentInference,
				"cannot infer %s argument `%s` for `%s`", kind, p.Name.Text, tmpl.name,
			).WithHelp("add a type annotation or explicit generic arguments `::<...>`"))
			return nil, nil, false
		}
		args[i] = t
	}
	return args, pre, true
}

func (a *Analyzer) resolveStructLitType(expr *ast.StructLit, expected types.Type) (types.Type, *types.Struct, map[*ast.StructFieldInit]*preAnalyzedExpr, bool) {
	tmpl, isGeneric := a.genericTypeTemplateForPath(expr.Path)
	if isGeneric && tmpl == nil {
		return nil, nil, nil, false
	}
	if !isGeneric {
		if len(expr.TypeArgs) > 0 {
			a.reporter.Report(report.NewError(
				expr.TypeArgs[0].Position(), report.InvalidTypeArguments,
				"struct literal `%s` does not take explicit type arguments", expr.Path[0].Text,
			).WithHelp("remove the `::<...>` type arguments"))
			return nil, nil, nil, false
		}
		typ, st, ok := a.resolveStructType(expr.Path, expr.Position())
		return typ, st, nil, ok
	}
	if tmpl.decl.Struct == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.NotStruct,
			"type `%s` is not a struct", tmpl.name,
		).WithHelp("struct literals and field access require a struct type"))
		return nil, nil, nil, false
	}
	var args []types.Type
	var pre map[*ast.StructFieldInit]*preAnalyzedExpr
	if len(expr.TypeArgs) > 0 {
		if len(expr.TypeArgs) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				expr.TypeArgs[0].Position(), report.InvalidTypeArguments,
				"generic struct `%s` expects %d type argument(s), found %d",
				tmpl.name, len(tmpl.params), len(expr.TypeArgs),
			).WithHelp("provide exactly %d type argument(s)", len(tmpl.params)))
			return nil, nil, nil, false
		}
		resolved, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, expr.TypeArgs)
		if !ok {
			return nil, nil, nil, false
		}
		args = resolved
	} else if n, ok := a.expectedGenericInstance(tmpl, expected); ok {
		args = n.TypeArgs
	} else {
		inferred, analyzed, ok := a.inferGenericTypeFromFields(tmpl, expr)
		if !ok {
			return nil, nil, nil, false
		}
		args, pre = inferred, analyzed
	}
	typ := tmpl.owner.instantiateGenericType(tmpl, args, a, expr.Path[0].Pos)
	if typ == nil {
		return nil, nil, nil, false
	}
	_, st, ok := types.AsStruct(typ)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Position(), report.NotStruct,
			"type `%s` is not a struct", typ,
		).WithHelp("struct literals and field access require a struct type"))
		return nil, nil, nil, false
	}
	return typ, st, pre, true
}

func genericTypeTemplateDisplayName(tmpl *genericType) string {
	if tmpl == nil {
		return "<nil>"
	}
	if len(tmpl.params) == 0 {
		return tmpl.name
	}
	params := make([]string, len(tmpl.params))
	for i, param := range tmpl.params {
		if param != nil {
			params[i] = param.Name.Text
		}
	}
	return tmpl.name + "<" + strings.Join(params, ", ") + ">"
}

// genericEnumTemplateForPath 解析泛型枚举模板路径；matched 表示路径指向了泛型类型模板
// （包括因私有访问或非枚举已报告诊断而返回 nil 的情况），调用方据此停止回退到普通枚举解析。
func (a *Analyzer) genericEnumTemplateForPath(path []token.Token) (*genericType, bool) {
	var tmpl *genericType
	switch {
	case len(path) == 2:
		tmpl = a.genericTypeTemplateForName(path[0].Text)
	case len(path) >= 3:
		exp, typeTok, _, ok := a.resolveExternalEnumPath(path)
		if !ok {
			return nil, false
		}
		tmpl = exp.GenericTypes[typeTok.Text]
		if tmpl == nil {
			return nil, false
		}
		if tmpl.decl != nil && !tmpl.decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.PrivateItem,
				"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return nil, true
		}
	default:
		return nil, false
	}
	if tmpl == nil {
		return nil, false
	}
	if tmpl.decl == nil || tmpl.decl.Enum == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path[:len(path)-1]), report.NotEnum,
			"type `%s` is not an enum", genericTypeTemplateDisplayName(tmpl),
		).WithHelp("enum constructors use `Enum::Variant` on an enum type"))
		return nil, true
	}
	return tmpl, true
}

func (a *Analyzer) resolveGenericEnumVariantPath(tmpl *genericType, path []token.Token, expected types.Type, pos reader.Position) (enumVariantRef, bool) {
	n, ok := a.expectedGenericInstance(tmpl, expected)
	if !ok {
		a.reporter.Report(report.NewError(
			pos, report.TypeArgumentInference,
			"cannot infer type arguments of generic enum `%s`", tmpl.name,
		).WithHelp("add an expected type such as `%s<...>`", tmpl.name))
		return enumVariantRef{}, false
	}
	typ := tmpl.owner.instantiateGenericType(tmpl, n.TypeArgs, a, pos)
	if typ == nil {
		return enumVariantRef{}, false
	}
	_, en, ok := types.AsEnum(typ)
	if !ok {
		return enumVariantRef{}, false
	}
	variantTok := path[len(path)-1]
	idx := en.VariantIndex(variantTok.Text)
	if idx < 0 {
		diag := report.NewError(
			variantTok.Pos, report.UnknownVariant,
			"enum `%s` has no variant `%s`", typ, variantTok.Text,
		)
		candidates := enumVariantCandidates(en)
		a.addDidYouMean(diag, variantTok.Text, candidates)
		addAvailableNames(diag, "variants of this enum", candidates)
		a.reporter.Report(diag)
		return enumVariantRef{}, false
	}
	return enumVariantRef{typ: typ, enum: en, index: idx, variant: en.Variants[idx], pos: a.variantPos(en, idx)}, true
}

func (a *Analyzer) genericEnumVariantDecl(tmpl *genericType, name string) *ast.Variant {
	if tmpl == nil || tmpl.decl.Enum == nil {
		return nil
	}
	for _, v := range tmpl.decl.Enum.Variants {
		if v.Name.Text == name {
			return v
		}
	}
	return nil
}

func (a *Analyzer) analyzeGenericEnumVariantValue(expr *ast.PathExpr, tmpl *genericType, expected types.Type) (hir.Expr, types.Type) {
	var ref enumVariantRef
	var ok bool
	if len(expr.TypeArgs) > 0 {
		if len(expr.TypeArgs) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				expr.Position(), report.InvalidTypeArguments,
				"generic enum `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(expr.TypeArgs),
			))
			return nil, nil
		}
		args, resolved := a.resolveGenericArgs(tmpl.owner, tmpl.params, expr.TypeArgs)
		if !resolved {
			return nil, nil
		}
		typ := tmpl.owner.instantiateGenericType(tmpl, args, a, expr.Path[0].Pos)
		if typ == nil {
			return nil, nil
		}
		_, en, isEnum := types.AsEnum(typ)
		if !isEnum {
			return nil, nil
		}
		variantTok := expr.Path[len(expr.Path)-1]
		idx := en.VariantIndex(variantTok.Text)
		if idx < 0 {
			a.reporter.Report(report.NewError(variantTok.Pos, report.UnknownVariant,
				"enum `%s` has no variant `%s`", typ, variantTok.Text))
			return nil, nil
		}
		ref = enumVariantRef{typ: typ, enum: en, index: idx, variant: en.Variants[idx], pos: a.variantPos(en, idx)}
		ok = true
	} else {
		ref, ok = a.resolveGenericEnumVariantPath(tmpl, expr.Path, expected, expr.Position())
	}
	if !ok {
		return nil, nil
	}
	display := strings.Join(tokenTexts(expr.Path), "::")
	if ref.variant.Type != nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` requires one argument", display,
		).WithHelp("construct it as `%s(value)`", display))
		return nil, nil
	}
	return &hir.EnumLit{Pos: expr.Position(), Type: ref.typ, VariantIndex: ref.index}, ref.typ
}

func (a *Analyzer) analyzeGenericEnumConstruction(expr *ast.CallExpr, path []token.Token, tmpl *genericType, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type) {
	display := strings.Join(tokenTexts(path), "::")
	variantDecl := a.genericEnumVariantDecl(tmpl, path[len(path)-1].Text)
	if variantDecl == nil {
		a.reporter.Report(report.NewError(
			path[len(path)-1].Pos, report.UnknownVariant,
			"enum `%s` has no variant `%s`", tmpl.name, path[len(path)-1].Text,
		))
		return nil, nil
	}
	var n *types.Nominal
	if len(typeArgs) > 0 {
		if len(typeArgs) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				pathPosition(path), report.InvalidTypeArguments,
				"generic enum `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(typeArgs),
			))
			return nil, nil
		}
		args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, typeArgs)
		if !ok {
			return nil, nil
		}
		typ := tmpl.owner.instantiateGenericType(tmpl, args, a, path[0].Pos)
		if typ == nil {
			return nil, nil
		}
		n, _ = typ.(*types.Nominal)
		if n == nil {
			return nil, nil
		}
	} else if matched, ok := a.expectedGenericInstance(tmpl, expected); ok {
		n = matched
	} else if variantDecl.Type == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeArgumentInference,
			"cannot infer type arguments of generic enum `%s`", tmpl.name,
		).WithHelp("add an expected type such as `%s<...>`", tmpl.name))
		return nil, nil
	} else {
		if len(expr.Args) != 1 {
			a.reporter.Report(report.NewError(
				expr.Position(), report.VariantArgCount,
				"payload variant `%s` expects one argument, found %d", display, len(expr.Args),
			).WithHelp("pass exactly one payload argument"))
			return nil, nil
		}
		paramNames := typeParamsOnly(tmpl.params)
		constParams := constParamsMap(tmpl.params)
		subst := make(map[string]types.Type, len(tmpl.params))
		weak := make(map[string]bool)
		payload, payloadType := a.analyzeExpr(expr.Args[0], nil)
		if payload == nil || payloadType == nil {
			return nil, nil
		}
		a.bindTypePattern(variantDecl.Type, payloadType, subst, weak, paramNames, constParams, isLiteralOnlyNumericExpr(expr.Args[0]))
		args := make([]types.Type, len(tmpl.params))
		for i, p := range tmpl.params {
			t, ok := subst[p.Name.Text]
			if !ok {
				a.reporter.Report(report.NewError(
					expr.Position(), report.TypeArgumentInference,
					"cannot infer generic argument `%s` for `%s`", p.Name.Text, tmpl.name,
				).WithHelp("add an expected type annotation"))
				return nil, nil
			}
			args[i] = t
		}
		typ := tmpl.owner.instantiateGenericType(tmpl, args, a, path[0].Pos)
		if typ == nil {
			return nil, nil
		}
		n, _ = typ.(*types.Nominal)
		if n == nil {
			return nil, nil
		}
		_, en, _ := types.AsEnum(n)
		idx := en.VariantIndex(variantDecl.Name.Text)
		fieldType := en.Variants[idx].Type
		if !types.Equal(payloadType, fieldType) {
			if isLiteralOnlyNumericExpr(expr.Args[0]) {
				mark := a.reporter.Mark()
				payload, payloadType = a.analyzeExprWith(expr.Args[0], expectation{
					typ:    fieldType,
					pos:    variantDecl.Type.Position(),
					reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, fieldType),
					code:   report.ArgumentTypeMismatch,
				})
				if mark.Changed() || payload == nil || payloadType == nil {
					return nil, nil
				}
			}
			if !types.Equal(payloadType, fieldType) {
				a.reportTypeMismatch(expr.Args[0].Position(), expectation{
					typ:    fieldType,
					pos:    variantDecl.Type.Position(),
					reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, fieldType),
					code:   report.ArgumentTypeMismatch,
				}, payloadType)
				return nil, nil
			}
		}
		if typeContainsForbiddenRef(payloadType) {
			a.reportReferenceEscape(expr.Args[0].Position(), "reference type is not allowed in enum payload")
			return nil, nil
		}
		if a.isRestrictedExpr(payload) {
			a.reportRestrictedEscape(expr.Args[0].Position(), "be stored in an enum payload")
			return nil, nil
		}
		return &hir.EnumLit{Pos: expr.Position(), Type: n, VariantIndex: idx, Payload: payload}, n
	}
	typ := tmpl.owner.instantiateGenericType(tmpl, n.TypeArgs, a, path[0].Pos)
	if typ == nil {
		return nil, nil
	}
	_, en, ok := types.AsEnum(typ)
	if !ok {
		return nil, nil
	}
	idx := en.VariantIndex(variantDecl.Name.Text)
	if en.Variants[idx].Type == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"unit variant `%s` does not take a payload", display,
		).WithHelp("write `%s` without parentheses", display))
		return nil, nil
	}
	if len(expr.Args) != 1 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` expects one argument, found %d", display, len(expr.Args),
		).WithHelp("pass exactly one payload argument"))
		return nil, nil
	}
	fieldType := en.Variants[idx].Type
	mark := a.reporter.Mark()
	payload, payloadType := a.analyzeExprWith(expr.Args[0], expectation{
		typ:    fieldType,
		pos:    a.variantPos(en, idx),
		reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, fieldType),
		code:   report.ArgumentTypeMismatch,
	})
	if payload == nil || payloadType == nil || mark.Changed() || !types.Equal(payloadType, fieldType) {
		return nil, nil
	}
	if typeContainsForbiddenRef(payloadType) {
		a.reportReferenceEscape(expr.Args[0].Position(), "reference type is not allowed in enum payload")
		return nil, nil
	}
	if a.isRestrictedExpr(payload) {
		a.reportRestrictedEscape(expr.Args[0].Position(), "be stored in an enum payload")
		return nil, nil
	}
	return &hir.EnumLit{Pos: expr.Position(), Type: typ, VariantIndex: idx, Payload: payload}, typ
}

// resolveGenericTraitTemplate 查找泛型 trait 模板并把跨包可见性检查集中在此处。
// matched 表示路径指向了某个泛型模板（即使因私有访问返回 nil 并已报告诊断），
// 调用方据此停止回退到非泛型 trait 解析。
func (a *Analyzer) resolveGenericTraitTemplate(ref *ast.TraitRef, reportPrivate bool) (*genericTrait, bool) {
	if ref == nil || len(ref.Segments) == 0 {
		return nil, false
	}
	name := ref.Segments[len(ref.Segments)-1].Text
	if len(ref.Segments) == 1 {
		if tmpl, ok := a.genericTraits[name]; ok {
			return tmpl, true
		}
		if _, shadow := a.traitSymbols[name]; shadow {
			return nil, false
		}
		if tmpl, ok := a.globGenericTraits[name]; ok {
			return tmpl, true
		}
		if _, shadow := a.globTraits[name]; shadow {
			return nil, false
		}
		if tmpl := a.builtinGenericTraitTemplate(name); tmpl != nil {
			return tmpl, true
		}
		return nil, false
	}
	exp, nameTok, ok := a.resolveExternalPackage(ref.Segments)
	if !ok {
		return nil, false
	}
	tmpl := exp.GenericTraits[nameTok.Text]
	if tmpl == nil {
		return nil, false
	}
	if tmpl.decl != nil && !tmpl.decl.Pub {
		if reportPrivate {
			a.reporter.Report(report.NewError(
				pathPosition(ref.Segments), report.PrivateItem,
				"trait `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the trait with `pub` or use it inside its declaring package"))
		}
		return nil, true
	}
	return tmpl, true
}

// genericTraitSupertraitGraphCyclic 报告从 tmpl 出发的泛型父 trait 图是否成环。
// 成环时 checkTraitCycles 已报告 cyclic-trait，实例化只需确定性停止，避免重复诊断。
func genericTraitSupertraitGraphCyclic(tmpl *genericTrait) bool {
	if tmpl == nil || tmpl.decl == nil || tmpl.owner == nil {
		return false
	}
	state := make(map[*genericTrait]int)
	var visit func(*genericTrait) bool
	visit = func(cur *genericTrait) bool {
		if cur == nil {
			return false
		}
		switch state[cur] {
		case 1:
			return true
		case 2:
			return false
		}
		state[cur] = 1
		for _, ref := range cur.decl.Supertraits {
			if ref == nil {
				continue
			}
			parent, _ := cur.owner.resolveGenericTraitTemplate(ref, false)
			if parent != nil && !parent.builtin && visit(parent) {
				return true
			}
		}
		state[cur] = 2
		return false
	}
	return visit(tmpl)
}

func (a *Analyzer) instantiateGenericTrait(tmpl *genericTrait, args []types.Type, requester *Analyzer, pos reader.Position) *hir.Trait {
	if tmpl == nil || len(args) != len(tmpl.params) {
		a.reporter.Report(report.NewError(
			pos, report.InvalidTypeArguments,
			"generic trait `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(args),
		))
		return nil
	}
	owner := tmpl.owner
	defer owner.bumpValidationState()
	args, ok := owner.instantiateConstGenericArgs(owner, tmpl.params, args, pos)
	if !ok {
		return nil
	}
	key := typeArgKey(args)
	subst := make(map[string]types.Type, len(tmpl.params))
	for i, param := range tmpl.params {
		subst[param.Name.Text] = args[i]
	}
	checker := requester
	if checker == nil {
		checker = owner
	}
	if owner.genericTraitInstances[tmpl] == nil {
		owner.genericTraitInstances[tmpl] = make(map[string]*hir.Trait)
	}
	assumptionSig := validationAssumptionSignatureFor(owner, checker)
	if existing := owner.genericTraitInstances[tmpl][key]; existing != nil {
		activeRecursive := false
		for _, active := range tmpl.active {
			if active.key == key {
				activeRecursive = true
				break
			}
		}
		if activeRecursive {
			return existing
		}
		if !hasGenericAssumptionSignature(owner.genericTraitAssumptionKeys, tmpl, key, assumptionSig) {
			restoreCtx := owner.swapTypeResolution(subst, existing, nil, nil)
			okBounds, _, _ := checker.checkTemplateBoundsAssumptionsMode(owner, tmpl.params, tmpl.where, subst, pos, true, true)
			restoreCtx()
			if !okBounds {
				return nil
			}
			setGenericAssumptionKey(owner.genericTraitAssumptionKeys, tmpl, key, assumptionSig)
		}
		return existing
	}
	for _, active := range tmpl.active {
		if active.key == key {
			return nil
		}
	}
	transformed := false
	for _, active := range tmpl.active {
		if typeArgsGrow(args, active.args) {
			transformed = true
			break
		}
	}
	if transformed || len(tmpl.active) >= maxGenericRecursiveInstantiations {
		if !genericTraitSupertraitGraphCyclic(tmpl) {
			owner.reporter.Report(report.NewError(
				pos, report.RecursiveType,
				"trait `%s` is recursively instantiated with transformed type arguments", tmpl.name,
			).WithHelp("remove the recursive trait reference or keep the same type arguments"))
		}
		return nil
	}
	tmpl.active = append(tmpl.active, genericTraitActive{key: key, args: append([]types.Type(nil), args...)})
	defer func() { tmpl.active = tmpl.active[:len(tmpl.active)-1] }()

	// 先发布缓存占位，使同名递归约束解析到当前正在实例化的 trait，
	// 再做约束检查，避免 self-referential bound 无限递归。
	trait := &hir.Trait{
		Name:        tmpl.name,
		NamePos:     tmpl.decl.Name.Pos,
		Pos:         tmpl.decl.Position(),
		Pub:         tmpl.decl.Pub,
		PackagePath: owner.packagePath,
		TypeArgs:    key,
		GenericArgs: append([]types.Type(nil), args...),
	}
	owner.genericTraitInstances[tmpl][key] = trait
	success := false
	defer func() {
		if !success {
			delete(owner.genericTraitInstances[tmpl], key)
		}
	}()
	// 在任何 where/成员/关联类型解析前建立 trait 与替换上下文，并预先登记
	// 关联类型名称，使 `Self` 与 `Self::Item` 投影在约束检查中可解析。
	env := owner.enterInstantiation(requester)
	defer env.restore()
	owner.typeSubst = subst
	owner.currentTrait = trait
	owner.currentImpl = nil
	owner.implSelf = nil
	assocByName := make(map[string]*hir.TraitAssocType)
	for _, item := range tmpl.decl.Items {
		at, ok := item.(*ast.TraitAssocType)
		if !ok || at == nil {
			continue
		}
		if _, exists := assocByName[at.Name.Text]; exists {
			continue
		}
		assoc := &hir.TraitAssocType{Name: at.Name.Text, NamePos: at.Name.Pos, Pos: at.Position()}
		assocByName[at.Name.Text] = assoc
		trait.AssocTypes = append(trait.AssocTypes, assoc)
	}
	okBounds, bound, boundAssumptions := checker.checkTemplateBoundsAssumptionsMode(owner, tmpl.params, tmpl.where, subst, pos, true, true)
	if !okBounds {
		return nil
	}
	owner.symbols.AddTrait(trait)
	if owner.traitDeclStore != nil {
		owner.traitDeclStore.traitDecls[trait] = tmpl.decl
		owner.traitDeclStore.traitParams[trait] = tmpl.params
		owner.traitDeclStore.traitOwners[trait] = owner
	}

	mergedBounds := make(map[hir.TraitKey]bool, len(bound))
	for k := range bound {
		mergedBounds[k] = true
	}
	owner.boundTraits = mergedBounds
	owner.typeAssumptions = boundAssumptions
	if owner.traitDeclStore != nil {
		boundsCopy := make(map[hir.TraitKey]bool, len(mergedBounds))
		for k := range mergedBounds {
			boundsCopy[k] = true
		}
		owner.traitDeclStore.traitBounds[trait] = boundsCopy
		if owner.traitDeclStore.traitAssumptions == nil {
			owner.traitDeclStore.traitAssumptions = make(map[*hir.Trait]*validationAssumptions)
		}
		owner.traitDeclStore.traitAssumptions[trait] = boundAssumptions.clone()
	}

	trait.Supertraits = owner.resolveTraitRefs(tmpl.decl.Supertraits)
	seen := make(map[string]bool)
	for _, item := range tmpl.decl.Items {
		var itemName string
		var itemPos reader.Position
		switch it := item.(type) {
		case *ast.TraitMethod:
			itemName, itemPos = it.Decl.Name.Text, it.Decl.Name.Pos
		case *ast.TraitAssocType:
			itemName, itemPos = it.Name.Text, it.Name.Pos
		case *ast.TraitConst:
			itemName, itemPos = it.Name.Text, it.Name.Pos
		default:
			continue
		}
		if seen[itemName] {
			owner.reporter.Report(report.NewError(
				itemPos, report.DuplicateDeclaration,
				"trait item `%s` is already defined in trait `%s`", itemName, trait.Name,
			).WithHelp("give each trait item a unique name"))
			continue
		}
		seen[itemName] = true
		switch it := item.(type) {
		case *ast.TraitMethod:
			if len(it.Decl.TypeParams) > 0 {
				// 泛型方法模板的 trait 实例化在通用方法设施中处理。
				owner.registerTraitGenericMethod(trait, it.Decl)
				continue
			}
			fn, receiver := owner.analyzeTraitMethodSignature(trait, it.Decl)
			if fn == nil {
				continue
			}
			method := &hir.TraitMethod{Fn: fn, Receiver: receiver, HasBody: it.Decl.Body != nil}
			trait.Methods = append(trait.Methods, method)
			owner.traitDeclStore.decls[method] = it.Decl
			owner.traitDeclStore.substs[method] = copyTypeSubst(subst)
		case *ast.TraitAssocType:
			assoc := assocByName[it.Name.Text]
			if assoc == nil {
				continue
			}
			assoc.Bounds = owner.resolveTraitRefs(it.Bounds)
		case *ast.TraitConst:
			if assoc := owner.analyzeTraitConst(trait, it); assoc != nil {
				trait.AssocConsts = append(trait.AssocConsts, assoc)
			}
		}
	}
	trait.Where = owner.resolveWhereConstraints(tmpl.decl.Where)
	for _, method := range trait.Methods {
		if method == nil {
			continue
		}
		if decl := owner.findTraitMethodDecl(method); decl != nil && len(decl.TypeParams) == 0 {
			method.Where = owner.resolveWhereConstraints(decl.Where)
		}
	}
	success = true
	setGenericAssumptionKey(owner.genericTraitAssumptionKeys, tmpl, key, assumptionSig)
	if owner.traitDeclStore != nil && owner.traitDeclStore.validationActive {
		owner.traitDeclStore.enqueueTraitDefaultTasks(owner, trait)
	}
	return trait
}

type genericMethodStore struct {
	methods []*genericMethod
}

func (s *genericMethodStore) add(m *genericMethod) {
	if s == nil || m == nil {
		return
	}
	if m.owner != nil && m.decl != nil {
		m.owner.validateGenericParams(m.decl.TypeParams)
		m.owner.validateConstParamTypes(m.decl.TypeParams)
	}
	s.methods = append(s.methods, m)
}

// genericMethod 是带自身类型参数的方法模板（属于 trait、trait impl 或固有 impl）。
type genericMethod struct {
	owner        *Analyzer
	pkg          *hir.Package
	decl         *ast.FnDecl
	name         string
	selfType     types.Type
	trait        *hir.Trait
	traitKey     hir.TraitKey
	impl         *hir.TraitImpl
	inherent     bool
	receiver     hir.ReceiverKind
	baseSubst    map[string]types.Type
	defaultBody  bool
	implTemplate *genericImpl
	implArgs     []types.Type
	implWhere    []hir.TraitConstraint
	active       []string
}

func receiverKindFromAST(decl *ast.FnDecl) hir.ReceiverKind {
	if decl == nil || len(decl.Params) == 0 || decl.Params[0].Name.Kind != token.Self {
		return hir.ReceiverNone
	}
	typ := decl.Params[0].Type
	switch t := typ.(type) {
	case *ast.TypeName:
		if t.Name.Kind == token.SelfType {
			return hir.ReceiverValue
		}
	case *ast.RefType:
		elem, ok := t.Elem.(*ast.TypeName)
		if ok && elem.Name.Kind == token.SelfType {
			if t.Mutable {
				return hir.ReceiverMutable
			}
			return hir.ReceiverShared
		}
	}
	return hir.ReceiverNone
}

func copyTypeSubst(base map[string]types.Type) map[string]types.Type {
	if len(base) == 0 {
		return make(map[string]types.Type)
	}
	out := make(map[string]types.Type, len(base))
	for k, v := range base {
		out[k] = v
	}
	return out
}

// registerTraitGenericMethod 在 trait（或具体实例化 trait）中登记泛型方法模板并返回占位项。
func (a *Analyzer) registerTraitGenericMethod(trait *hir.Trait, decl *ast.FnDecl) *hir.TraitMethod {
	if trait == nil || decl == nil {
		return nil
	}
	fn := &hir.Function{
		Name:           decl.Name.Text,
		SymbolName:     traitMethodSymbolName(trait, decl.Name.Text),
		NamePos:        decl.Name.Pos,
		PackagePath:    a.packagePath,
		ExplicitResult: decl.Result != nil,
		Result:         types.UnitType,
		Pos:            decl.Position(),
		DisplayName:    trait.Name + "::" + decl.Name.Text,
	}
	method := &hir.TraitMethod{Fn: fn, Receiver: receiverKindFromAST(decl), HasBody: decl.Body != nil}
	trait.Methods = append(trait.Methods, method)
	base := map[string]types.Type(nil)
	if len(trait.GenericArgs) > 0 {
		// 具体泛型 trait 实例的方法模板需要带上 trait 实参替换。
		if a.typeSubst != nil {
			base = copyTypeSubst(a.typeSubst)
		}
	}
	gm := &genericMethod{
		owner:       a,
		pkg:         a.pkg,
		decl:        decl,
		name:        decl.Name.Text,
		trait:       trait,
		traitKey:    trait.Key(),
		receiver:    method.Receiver,
		baseSubst:   base,
		defaultBody: decl.Body != nil,
	}
	a.genericMethodStore.add(gm)
	return method
}

func (a *Analyzer) findGenericInherentMethod(selfType types.Type, name string) *genericMethod {
	if a.genericMethodStore == nil {
		return nil
	}
	for _, gm := range a.genericMethodStore.methods {
		if gm == nil || !gm.inherent || gm.name != name || gm.selfType == nil || !types.Equal(gm.selfType, selfType) {
			continue
		}
		if a.isValidationOnlyGenericMethodHidden(gm) {
			continue
		}
		return gm
	}
	return nil
}

func (a *Analyzer) findHiddenGenericInherentMethod(selfType types.Type, name string) *genericMethod {
	if a == nil || a.genericMethodStore == nil {
		return nil
	}
	for _, gm := range a.genericMethodStore.methods {
		if gm == nil || !gm.inherent || gm.name != name || gm.receiver == hir.ReceiverNone ||
			gm.selfType == nil || !types.Equal(gm.selfType, selfType) {
			continue
		}
		if !a.isValidationOnlyGenericMethodHidden(gm) {
			continue
		}
		return gm
	}
	return nil
}

func (a *Analyzer) findGenericInherentAssocFn(selfType types.Type, name string) *genericMethod {
	if a.genericMethodStore == nil {
		return nil
	}
	for _, gm := range a.genericMethodStore.methods {
		if gm == nil || !gm.inherent || gm.receiver != hir.ReceiverNone || gm.name != name ||
			gm.selfType == nil || !types.Equal(gm.selfType, selfType) {
			continue
		}
		if a.isValidationOnlyGenericMethodHidden(gm) {
			continue
		}
		return gm
	}
	return nil
}

func (a *Analyzer) concreteTraitMethodExists(selfType types.Type, traitKey hir.TraitKey, name string) bool {
	for _, m := range a.globalMethods {
		if m == nil || m.Inherent || m.Generic || m.Name != name || m.Trait != traitKey || !types.Equal(m.SelfType, selfType) {
			continue
		}
		if a.isValidationOnlyMethodHidden(m) {
			continue
		}
		return true
	}
	return false
}

func (a *Analyzer) resolveGenericMethodSignature(owner *Analyzer, decl *ast.FnDecl, trait *hir.Trait, impl *hir.TraitImpl, implSelf types.Type, subst map[string]types.Type) (*hir.Function, hir.ReceiverKind, bool) {
	restore := owner.swapTypeResolution(subst, trait, impl, implSelf)
	defer restore()
	displayOwner := "inherent"
	if trait != nil {
		displayOwner = trait.Name
	}
	fn := &hir.Function{
		Name:           decl.Name.Text,
		NamePos:        decl.Name.Pos,
		PackagePath:    owner.packagePath,
		ExplicitResult: decl.Result != nil,
		Result:         types.UnitType,
		Pos:            decl.Position(),
		DisplayName:    displayOwner + "::" + decl.Name.Text,
	}
	if decl.Result != nil {
		result := owner.resolveTypeExprAt(decl.Result, typePosForbidden)
		if result == nil {
			return nil, hir.ReceiverNone, false
		}
		fn.Result = result
	}
	seen := make(map[string]bool, len(decl.Params))
	receiver := hir.ReceiverNone
	ok := true
	for i, param := range decl.Params {
		if seen[param.Name.Text] {
			owner.reporter.Report(report.NewError(
				param.Name.Pos, report.DuplicateParameter,
				"parameter `%s` is already defined", param.Name.Text,
			))
			ok = false
			continue
		}
		seen[param.Name.Text] = true
		paramType := owner.resolveTypeExprAt(param.Type, typePosParam)
		if paramType == nil {
			ok = false
			continue
		}
		if types.Equal(paramType, types.UnitType) {
			owner.reporter.Report(report.NewError(
				param.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("remove `unit` from this parameter; parameters must have a value type"))
			ok = false
			continue
		}
		if param.Name.Kind == token.Self {
			if i != 0 {
				owner.reporter.Report(report.NewError(
					param.Name.Pos, report.InvalidSelfReceiver,
					"`self` must be the first parameter of a method",
				).WithHelp("move the receiver to the first parameter position"))
				ok = false
				continue
			}
			kind, valid := receiverKindFor(paramType, implSelf)
			if !valid {
				owner.reporter.Report(report.NewError(
					param.Type.Position(), report.InvalidSelfReceiver,
					"method receiver must have type `Self`, `&Self`, or `&mut Self`",
				).WithHelp("write `self: Self`, `self: &Self`, or `self: &mut Self`"))
				ok = false
				continue
			}
			receiver = kind
		}
		fn.Params = append(fn.Params, &hir.Param{
			Local: &hir.Local{
				Name:    param.Name.Text,
				Pos:     param.Name.Pos,
				Type:    paramType,
				Mutable: param.Mut,
			},
			Pos: param.Position(),
		})
	}
	return fn, receiver, ok
}

// checkGenericMethodBounds 在方法实例化/缓存复用时同时校验方法模板自身约束与
// 所属泛型 impl 模板约束，避免验证期假设满足的 impl 实例在真实上下文中泄漏。
func (a *Analyzer) checkGenericMethodBounds(gm *genericMethod, checker *Analyzer, effSelf types.Type, subst map[string]types.Type, pos reader.Position, reportMissing bool) (bool, map[hir.TraitKey]bool, *validationAssumptions) {
	if gm == nil || checker == nil {
		return false, nil, nil
	}
	owner := gm.owner
	if owner == nil {
		return false, nil, nil
	}
	mergedBounds := make(map[hir.TraitKey]bool)
	var mergedAssumptions *validationAssumptions
	if gm.implTemplate != nil {
		gi := gm.implTemplate
		giOwner := gi.owner
		if giOwner == nil {
			giOwner = owner
		}
		implArgs := gm.implArgs
		if len(implArgs) != len(gi.params) {
			implArgs = make([]types.Type, len(gi.params))
			for i, p := range gi.params {
				if p != nil {
					implArgs[i] = gm.baseSubst[p.Name.Text]
				}
			}
		}
		implSubst := make(map[string]types.Type, len(gi.params))
		for i, p := range gi.params {
			if p != nil {
				implSubst[p.Name.Text] = implArgs[i]
			}
		}
		self := gm.selfType
		if self == nil {
			self = effSelf
		}
		savedTrait, savedImpl, savedSelf := giOwner.currentTrait, giOwner.currentImpl, giOwner.implSelf
		giOwner.currentTrait, giOwner.currentImpl, giOwner.implSelf = gm.trait, gm.impl, self
		okImpl, implBound, implAssumptions := checker.checkGenericImplTemplateBounds(gi, implSubst, pos, reportMissing)
		giOwner.currentTrait, giOwner.currentImpl, giOwner.implSelf = savedTrait, savedImpl, savedSelf
		if !okImpl {
			return false, nil, nil
		}
		for k := range implBound {
			mergedBounds[canonicalTraitKey(k)] = true
		}
		mergedAssumptions = mergeValidationAssumptions(mergedAssumptions, implAssumptions)
	}
	savedTrait, savedImpl, savedSelf := owner.currentTrait, owner.currentImpl, owner.implSelf
	owner.currentTrait, owner.currentImpl, owner.implSelf = gm.trait, gm.impl, effSelf
	ok, bound, assumptions := checker.checkTemplateBoundsAssumptions(owner, gm.decl.TypeParams, gm.decl.Where, subst, pos, reportMissing)
	owner.currentTrait, owner.currentImpl, owner.implSelf = savedTrait, savedImpl, savedSelf
	if !ok {
		return false, bound, assumptions
	}
	for k := range bound {
		mergedBounds[canonicalTraitKey(k)] = true
	}
	mergedAssumptions = mergeValidationAssumptions(mergedAssumptions, assumptions)
	okTraitWhere, traitWhereAssumptions := a.checkTraitGenericMethodTemplateWhere(gm, checker, effSelf, subst, pos, reportMissing)
	if !okTraitWhere {
		return false, mergedBounds, mergedAssumptions
	}
	mergedAssumptions = mergeValidationAssumptions(mergedAssumptions, traitWhereAssumptions)
	addConstraints := func(constraints []hir.TraitConstraint) {
		if len(constraints) == 0 {
			return
		}
		tmp := newValidationAssumptions()
		checker.addWhereConstraintsToAssumptions(tmp, constraints)
		if !tmp.empty() {
			mergedAssumptions = mergeValidationAssumptions(mergedAssumptions, tmp)
		}
		for _, constraint := range constraints {
			for _, boundKey := range constraint.Bounds {
				bound := checker.traitByKeyForProbe(boundKey)
				if bound == nil {
					bound = checker.builtinTraitFallback(boundKey)
				}
				if bound != nil {
					addTraitKeyClosure(mergedBounds, bound, checker.traitByKeyForProbe)
				} else {
					mergedBounds[canonicalTraitKey(boundKey)] = true
				}
			}
		}
	}
	if gm.impl != nil {
		if owner.concreteImplWhere != nil {
			addConstraints(owner.concreteImplWhere[gm.impl])
		}
		if checker != owner && checker.concreteImplWhere != nil {
			addConstraints(checker.concreteImplWhere[gm.impl])
		}
	}
	addConstraints(gm.implWhere)
	return true, mergedBounds, mergedAssumptions
}

// checkTraitGenericMethodTemplateWhere 为显式 impl 提供的泛型方法补查 trait 声明模板上
// 的方法级 where 约束（impl 方法声明可能省略重复的 where），并返回对应假设。
func (a *Analyzer) checkTraitGenericMethodTemplateWhere(gm *genericMethod, checker *Analyzer, effSelf types.Type, subst map[string]types.Type, pos reader.Position, reportMissing bool) (bool, *validationAssumptions) {
	if gm == nil || gm.trait == nil || checker == nil {
		return true, nil
	}
	tmplGM := a.findTraitGenericTemplateForMethod(gm.trait, gm.name)
	if tmplGM == nil || tmplGM == gm || tmplGM.decl == nil || tmplGM.decl == gm.decl || len(tmplGM.decl.TypeParams) == 0 || len(tmplGM.decl.Where) == 0 {
		return true, nil
	}
	traitSubst := copyTypeSubst(tmplGM.baseSubst)
	for i, p := range tmplGM.decl.TypeParams {
		if p == nil {
			continue
		}
		if declared := gm.decl.TypeParams; i < len(declared) && declared[i] != nil {
			if value, ok := subst[declared[i].Name.Text]; ok {
				traitSubst[p.Name.Text] = value
				continue
			}
		}
		if value, ok := subst[p.Name.Text]; ok {
			traitSubst[p.Name.Text] = value
		}
	}
	owner := tmplGM.owner
	if owner == nil {
		owner = checker
	}
	savedTrait, savedImpl, savedSelf := owner.currentTrait, owner.currentImpl, owner.implSelf
	owner.currentTrait, owner.currentImpl, owner.implSelf = gm.trait, gm.impl, effSelf
	ok, _, assumptions := checker.checkTemplateBoundsAssumptions(owner, tmplGM.decl.TypeParams, tmplGM.decl.Where, traitSubst, pos, reportMissing)
	owner.currentTrait, owner.currentImpl, owner.implSelf = savedTrait, savedImpl, savedSelf
	return ok, assumptions
}

func (a *Analyzer) instantiateGenericMethod(gm *genericMethod, selfType types.Type, args []types.Type, requester *Analyzer, pos reader.Position) *hir.Method {
	if gm == nil || len(args) != len(gm.decl.TypeParams) {
		if gm != nil {
			a.reporter.Report(report.NewError(
				pos, report.InvalidTypeArguments,
				"generic method `%s` expects %d type argument(s), found %d", gm.name, len(gm.decl.TypeParams), len(args),
			))
		}
		return nil
	}
	owner := gm.owner
	defer owner.bumpValidationState()
	args, ok := owner.instantiateConstGenericArgs(owner, gm.decl.TypeParams, args, pos)
	if !ok {
		return nil
	}
	effSelf := gm.selfType
	if effSelf == nil {
		effSelf = selfType
	}
	if effSelf == nil {
		effSelf = types.SelfType
	}
	checker := requester
	if checker == nil {
		checker = owner
	}
	if checker.isValidationOnlyGenericMethodHidden(gm) {
		if !checker.inHypotheticalValidationContext() {
			subst := copyTypeSubst(gm.baseSubst)
			for i, p := range gm.decl.TypeParams {
				subst[p.Name.Text] = args[i]
			}
			a.checkGenericMethodBounds(gm, checker, effSelf, subst, pos, true)
		}
		return nil
	}
	key := scopedGenericInstanceKey(types.Key(effSelf)+"|"+typeArgKey(args), effectiveValidationScope(owner, requester))
	subst := copyTypeSubst(gm.baseSubst)
	for i, p := range gm.decl.TypeParams {
		subst[p.Name.Text] = args[i]
	}
	assumptionSig := validationAssumptionSignatureFor(owner, checker)
	if owner.genericMethodInstances[gm] == nil {
		owner.genericMethodInstances[gm] = make(map[string]*hir.Method)
	}
	if existing := owner.genericMethodInstances[gm][key]; existing != nil {
		if !hasGenericAssumptionSignature(owner.genericMethodAssumptionKeys, gm, key, assumptionSig) {
			okBounds, _, _ := a.checkGenericMethodBounds(gm, checker, effSelf, subst, pos, true)
			if !okBounds {
				return nil
			}
			setGenericAssumptionKey(owner.genericMethodAssumptionKeys, gm, key, assumptionSig)
		}
		if !owner.inHypotheticalValidationContext() && !(requester != nil && requester.inHypotheticalValidationContext()) &&
			!checker.isValidationOnlyGenericMethodHidden(gm) {
			if owner.isValidationOnlyGenericMethod(gm) && !checker.isValidationOnlyGenericMethodHidden(gm) {
				owner.clearValidationGenericMethodMarker(gm)
			}
			if owner.isValidationOnlyMethod(existing) && !checker.isValidationOnlyMethodHidden(existing) {
				owner.clearValidationMethodMarker(existing)
			}
			if gm.impl != nil && owner.isValidationOnlyImpl(gm.impl) && !checker.isValidationOnlyImplHidden(gm.impl) {
				owner.clearValidationImplMarker(gm.impl)
				for _, m := range gm.impl.Methods {
					if m != nil && owner.isValidationOnlyMethod(m) && !checker.isValidationOnlyMethodHidden(m) {
						owner.clearValidationMethodMarker(m)
					}
					if m != nil && m.Fn != nil && owner.isValidationActive(m.Fn) {
						owner.promoteValidationFunctionGraph(m.Fn)
					}
				}
			}
			if existing.Fn != nil && owner.isValidationActive(existing.Fn) {
				owner.promoteValidationFunctionGraph(existing.Fn)
			}
		}
		return existing
	}
	okBounds, bound, boundAssumptions := a.checkGenericMethodBounds(gm, checker, effSelf, subst, pos, true)
	if !okBounds {
		return nil
	}
	if !owner.inHypotheticalValidationContext() && !(requester != nil && requester.inHypotheticalValidationContext()) &&
		!checker.isValidationOnlyGenericMethodHidden(gm) {
		if owner.isValidationOnlyGenericMethod(gm) {
			owner.clearValidationGenericMethodMarker(gm)
		}
		if gm.impl != nil && owner.isValidationOnlyImpl(gm.impl) && !checker.isValidationOnlyImplHidden(gm.impl) {
			owner.clearValidationImplMarker(gm.impl)
			for _, m := range gm.impl.Methods {
				if m != nil && owner.isValidationOnlyMethod(m) && !checker.isValidationOnlyMethodHidden(m) {
					owner.clearValidationMethodMarker(m)
				}
				if m != nil && m.Fn != nil && owner.isValidationActive(m.Fn) {
					owner.promoteValidationFunctionGraph(m.Fn)
				}
			}
		}
	}
	for _, active := range gm.active {
		if active == key {
			owner.reporter.Report(report.NewError(
				pos, report.RecursiveType,
				"generic method `%s` is recursively instantiated with the same type arguments", gm.name,
			).WithHelp("remove the recursive bound or change the type arguments"))
			return nil
		}
	}
	if len(gm.active) >= maxGenericRecursiveInstantiations {
		owner.reporter.Report(report.NewError(
			pos, report.RecursiveType,
			"generic method `%s` exceeds the instantiation recursion limit", gm.name,
		).WithHelp("reduce the recursive generic instantiation depth"))
		return nil
	}
	gm.active = append(gm.active, key)
	defer func() { gm.active = gm.active[:len(gm.active)-1] }()
	env := owner.enterInstantiation(requester)
	defer env.restore()
	mergedBounds := make(map[hir.TraitKey]bool, len(bound))
	for k := range bound {
		mergedBounds[canonicalTraitKey(k)] = true
	}
	if gm.trait != nil {
		addTraitKeyClosure(mergedBounds, gm.trait, owner.traitByKeyForProbe)
	}
	owner.boundTraits = mergedBounds
	owner.typeSubst = subst
	owner.currentTrait = gm.trait
	owner.currentImpl = gm.impl
	owner.implSelf = effSelf
	// 方法体继承自身模板约束、所属泛型 impl 约束与 trait 上下文，不合并调用方假设。
	assumptions := boundAssumptions
	if gm.trait != nil {
		assumptions = mergeValidationAssumptions(assumptions, owner.buildTraitAssumptions(gm.trait, nil))
	}
	owner.typeAssumptions = assumptions

	fn, receiver, ok := a.resolveGenericMethodSignature(owner, gm.decl, gm.trait, gm.impl, effSelf, subst)
	if !ok || fn == nil {
		return nil
	}
	name := fmt.Sprintf("$method$%d", owner.hiddenCounter)
	owner.hiddenCounter++
	fn.Name = name
	fn.PackagePath = owner.packagePath
	fn.DisplayName = gm.name + "<" + typeListString(args) + ">"
	method := &hir.Method{
		Fn:          fn,
		Name:        gm.name,
		NamePos:     gm.decl.Name.Pos,
		SelfType:    effSelf,
		Receiver:    receiver,
		Inherent:    gm.inherent,
		Generic:     true,
		PackagePath: owner.packagePath,
	}
	if gm.trait != nil {
		method.Trait = gm.trait.Key()
	} else {
		method.Trait = gm.traitKey
	}
	owner.symbols.AddFunction(fn)
	owner.hasNewFunctions = true
	owner.registerHiddenFunction(fn)
	owner.markValidationMethod(method)
	if owner.pkg != nil {
		owner.pkg.Methods = append(owner.pkg.Methods, method)
	}
	owner.globalMethods = append(owner.globalMethods, method)
	if gm.impl != nil {
		gm.impl.Methods[gm.name] = method
	}
	owner.genericMethodInstances[gm][key] = method
	setGenericAssumptionKey(owner.genericMethodAssumptionKeys, gm, key, assumptionSig)
	if gm.decl.Body != nil {
		if gm.defaultBody {
			owner.markTraitDefaultAnalyzed(gm.trait, gm.decl)
		}
		fn.Body = owner.analyzeFunctionBody(gm.decl, fn)
	} else {
		fn.Body = &hir.Block{Pos: gm.decl.Position(), Type: types.UnitType, Stmts: []hir.Stmt{}}
	}
	return method
}

func dummyMethodTypeArgs(ctx *types.Context, n int) []types.Type {
	args := make([]types.Type, n)
	for i := range args {
		args[i] = ctx.GenericNominal(types.NominalKey{PackagePath: "$generic", Name: fmt.Sprintf("M%d", i)}, nil)
	}
	return args
}

func (a *Analyzer) genericMethodSignatureMatches(trait *hir.Trait, tm *hir.TraitMethod, traitGM *genericMethod, implDecl *ast.ImplDecl, impl *hir.TraitImpl, target types.Type, implFn *ast.FnDecl) bool {
	if traitGM == nil || len(traitGM.decl.TypeParams) != len(implFn.TypeParams) {
		return false
	}
	dummies := dummyMethodTypeArgs(a.typeCtx, len(implFn.TypeParams))
	traitSubst := copyTypeSubst(traitGM.baseSubst)
	implSubst := make(map[string]types.Type)
	for i, p := range traitGM.decl.TypeParams {
		traitSubst[p.Name.Text] = dummies[i]
	}
	for i, p := range implFn.TypeParams {
		implSubst[p.Name.Text] = dummies[i]
	}
	wantFn, wantRecv, ok := a.resolveGenericMethodSignature(traitGM.owner, traitGM.decl, trait, impl, target, traitSubst)
	if !ok || wantFn == nil {
		return false
	}
	gotFn, gotRecv, ok := a.resolveGenericMethodSignature(traitGM.owner, implFn, trait, impl, target, implSubst)
	if !ok || gotFn == nil {
		return false
	}
	if wantRecv != gotRecv || len(wantFn.Params) != len(gotFn.Params) || !types.Equal(wantFn.Result, gotFn.Result) {
		return false
	}
	for i := range wantFn.Params {
		if !types.Equal(wantFn.Params[i].Local.Type, gotFn.Params[i].Local.Type) {
			return false
		}
	}
	return true
}

func (a *Analyzer) analyzeGenericMethodCall(expr *ast.CallExpr, field *ast.FieldExpr, recv hir.Expr, recvType types.Type, gm *genericMethod, base types.Type, expected types.Type) (hir.Expr, types.Type) {
	displayName := gm.name
	if gm.trait != nil {
		displayName = gm.trait.Name + "::" + gm.name
	} else if base != nil {
		displayName = base.String() + "::" + gm.name
	}
	hasReceiver := field != nil && recv != nil
	paramDecls := gm.decl.Params
	recvOffset := 0
	if hasReceiver || (gm.receiver != hir.ReceiverNone && len(paramDecls) > 0 && paramDecls[0].Name.Kind == token.Self) {
		recvOffset = 1
	}
	expectedArgs := len(paramDecls) - recvOffset
	if len(expr.Args) != expectedArgs {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"method `%s` expects %d argument(s), found %d", displayName, expectedArgs, len(expr.Args),
		).WithHelp("pass exactly %d argument(s)", expectedArgs))
		return nil, nil
	}
	paramNames := typeParamsOnly(gm.decl.TypeParams)
	constParams := constParamsMap(gm.decl.TypeParams)
	for name, value := range gm.baseSubst {
		if _, isConst := value.(*types.ConstArg); isConst {
			continue
		}
		paramNames[name] = true
	}
	subst := copyTypeSubst(gm.baseSubst)
	weak := make(map[string]bool)
	typeArgs := callTypeArgs(expr)
	if len(typeArgs) > 0 {
		if len(typeArgs) != len(gm.decl.TypeParams) {
			pos := typeArgs[0].Position()
			a.reporter.Report(report.NewError(
				pos, report.InvalidTypeArguments,
				"generic method `%s` expects %d type argument(s), found %d",
				displayName, len(gm.decl.TypeParams), len(typeArgs),
			).WithHelp("provide exactly %d type argument(s)", len(gm.decl.TypeParams)))
			return nil, nil
		}
		resolved, ok := a.resolveGenericArgs(gm.owner, gm.decl.TypeParams, typeArgs)
		if !ok {
			return nil, nil
		}
		for i, arg := range resolved {
			subst[gm.decl.TypeParams[i].Name.Text] = arg
		}
	}
	if gm.decl.Result != nil && expected != nil && !types.Equal(expected, types.NeverType) {
		a.bindTypePattern(gm.decl.Result, expected, subst, weak, paramNames, constParams, false)
	}
	args := make([]hir.Expr, len(expr.Args))
	actualTypes := make([]types.Type, len(expr.Args))
	for i, argExpr := range expr.Args {
		paramDecl := paramDecls[i+recvOffset]
		if !typeExprContainsUnbound(paramDecl.Type, subst, paramNames, constParams) {
			paramType := resolveGenericMethodType(gm, base, subst, paramDecl.Type, typePosParam)
			if paramType == nil {
				return nil, nil
			}
			mark := a.reporter.Mark()
			value, actual := a.analyzeExprWith(argExpr, expectation{
				typ:    paramType,
				pos:    paramDecl.Type.Position(),
				reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", paramDecl.Name.Text, displayName, paramType),
				code:   report.ArgumentTypeMismatch,
			})
			if mark.Changed() || value == nil || actual == nil {
				return nil, nil
			}
			args[i] = value
			actualTypes[i] = actual
			continue
		}
		value, actual := a.analyzeExpr(argExpr, nil)
		if value == nil || actual == nil {
			return nil, nil
		}
		args[i] = value
		actualTypes[i] = actual
		a.bindTypePattern(paramDecl.Type, actual, subst, weak, paramNames, constParams, isLiteralOnlyNumericExpr(argExpr))
	}
	argsOrdered := make([]types.Type, len(gm.decl.TypeParams))
	for i, p := range gm.decl.TypeParams {
		t, ok := subst[p.Name.Text]
		if !ok {
			a.reporter.Report(report.NewError(
				expr.Position(), report.TypeArgumentInference,
				"cannot infer type argument `%s` for `%s`", p.Name.Text, displayName,
			).WithHelp("add a type annotation or explicit generic arguments `::<...>`"))
			return nil, nil
		}
		argsOrdered[i] = t
	}
	method := gm.owner.instantiateGenericMethod(gm, base, argsOrdered, a, expr.Position())
	if method == nil || method.Fn == nil {
		return nil, nil
	}
	if !a.checkMethodWhereAtCall(method, expr.Position()) {
		return nil, nil
	}
	fn := method.Fn
	hirArgs := make([]hir.Expr, 0, len(args)+1)
	if hasReceiver {
		recvArg, ok := a.adaptReceiver(expr.Position(), field.Base, recv, recvType, method)
		if !ok {
			return nil, nil
		}
		hirArgs = append(hirArgs, recvArg)
	}
	paramBase := recvOffset
	if len(fn.Params) < paramBase+len(args) {
		return nil, nil
	}
	for i, argExpr := range expr.Args {
		paramType := fn.Params[paramBase+i].Local.Type
		value := args[i]
		actual := actualTypes[i]
		if value == nil || actual == nil {
			return nil, nil
		}
		if !types.Equal(actual, paramType) {
			if isAdaptableLiteralExpr(argExpr) {
				mark := a.reporter.Mark()
				value, actual = a.analyzeExprWith(argExpr, expectation{
					typ:    paramType,
					pos:    fn.Params[paramBase+i].Pos,
					reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", fn.Params[paramBase+i].Local.Name, displayName, paramType),
					code:   report.ArgumentTypeMismatch,
				})
				if mark.Changed() || value == nil || actual == nil {
					return nil, nil
				}
			}
			if !types.Equal(actual, paramType) {
				a.reportTypeMismatch(argExpr.Position(), expectation{
					typ:    paramType,
					pos:    fn.Params[paramBase+i].Pos,
					reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", fn.Params[paramBase+i].Local.Name, displayName, paramType),
					code:   report.ArgumentTypeMismatch,
				}, actual)
				return nil, nil
			}
		}
		value, _ = a.adaptCallRefArg(expr.Position(), value, actual, paramType)
		hirArgs = append(hirArgs, value)
	}
	return &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       hirArgs,
		Type:       fn.Result,
	}, fn.Result
}

func (a *Analyzer) genericTraitTemplateForName(name string) *genericTrait {
	if tmpl, ok := a.genericTraits[name]; ok {
		return tmpl
	}
	return a.globGenericTraits[name]
}

func (a *Analyzer) genericTraitMethodDecl(tmpl *genericTrait, name string) *ast.FnDecl {
	if tmpl == nil {
		return nil
	}
	for _, item := range tmpl.decl.Items {
		if m, ok := item.(*ast.TraitMethod); ok && m.Decl != nil && m.Decl.Name.Text == name {
			return m.Decl
		}
	}
	return nil
}
