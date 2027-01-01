package analyze

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

// buildTypePatternQuiet 在模板校验阶段推测性地构造模式类型，避免与已完成的
// 结构校验重复报告诊断。
func (a *Analyzer) buildTypePatternQuiet(gi *genericImpl, expr ast.TypeExpr) types.Type {
	if a == nil || gi == nil || expr == nil {
		return nil
	}
	restore := a.swapReporter(report.NewReporter())
	defer restore()
	return a.buildTypePattern(expr, gi.subst, constParamsMap(gi.params))
}

func (a *Analyzer) validationTraitImplForArgs(gi *genericImpl, subst map[string]types.Type) *hir.TraitImpl {
	impl := a.validationTraitImpl(gi)
	if gi == nil || impl == nil {
		return impl
	}
	bindings := probePatternBindings(gi, subst)
	if len(bindings) == 0 {
		return impl
	}
	if impl.SelfType != nil {
		impl.SelfType = substituteCopyPatternProxies(a.typeCtx, impl.SelfType, bindings)
	}
	for name, value := range impl.AssocTypes {
		impl.AssocTypes[name] = substituteCopyPatternProxies(a.typeCtx, value, bindings)
	}
	return impl
}

// checkGenericImplTemplateBounds 在模板 impl 的 Self/关联类型上下文下校验其
// 泛型参数与 where 约束，返回绑定 trait 与验证假设。
func (a *Analyzer) checkGenericImplTemplateBounds(gi *genericImpl, subst map[string]types.Type, pos reader.Position, reportMissing bool) (bool, map[hir.TraitKey]bool, *validationAssumptions) {
	if gi == nil {
		return false, nil, nil
	}
	owner := gi.owner
	if owner == nil {
		owner = a
	}
	if owner == nil {
		return false, nil, nil
	}
	checker := a
	if checker == nil {
		checker = owner
	}
	trait := checker.validationTraitContext(gi)
	impl := checker.validationTraitImplForArgs(gi, subst)
	self := impl.SelfType
	savedTrait, savedImpl, savedSelf := owner.currentTrait, owner.currentImpl, owner.implSelf
	owner.currentTrait, owner.currentImpl, owner.implSelf = trait, impl, self
	defer func() {
		owner.currentTrait, owner.currentImpl, owner.implSelf = savedTrait, savedImpl, savedSelf
	}()
	return checker.checkTemplateBoundsAssumptions(owner, gi.params, gi.where, subst, pos, reportMissing)
}

func (a *Analyzer) validationTraitImpl(gi *genericImpl) *hir.TraitImpl {
	if gi == nil {
		return nil
	}
	impl := &hir.TraitImpl{
		SelfType:   gi.target,
		AssocTypes: make(map[string]types.Type),
	}
	restore := a.swapTypeResolution(gi.subst, a.validationTraitContext(gi), impl, gi.target)
	defer restore()
	for _, item := range gi.decl.Items {
		it, ok := item.(*ast.ImplAssocType)
		if !ok || it.Value == nil {
			continue
		}
		if value := a.buildTypePatternQuiet(gi, it.Value); value != nil {
			impl.AssocTypes[it.Name.Text] = value
		}
	}
	return impl
}

func (a *Analyzer) validationTraitContext(gi *genericImpl) *hir.Trait {
	if gi == nil {
		return nil
	}
	if gi.trait != nil {
		return gi.trait
	}
	if gi.traitTmpl != nil {
		trait := &hir.Trait{
			Name:        gi.traitTmpl.name,
			PackagePath: gi.traitTmpl.packagePath,
			Pub:         gi.traitTmpl.builtin || (gi.traitTmpl.decl != nil && gi.traitTmpl.decl.Pub),
			GenericArgs: append([]types.Type(nil), gi.traitArgs...),
		}
		if tmpl := gi.traitTmpl; tmpl.decl != nil {
			for _, item := range tmpl.decl.Items {
				if at, ok := item.(*ast.TraitAssocType); ok && at != nil {
					trait.AssocTypes = append(trait.AssocTypes, &hir.TraitAssocType{
						Name:    at.Name.Text,
						NamePos: at.Name.Pos,
						Pos:     at.Position(),
					})
				}
			}
		}
		return trait
	}
	return nil
}

func (a *Analyzer) substituteTraitFunction(fn *hir.Function, selfType types.Type, impl *hir.TraitImpl) *hir.Function {
	if fn == nil {
		return nil
	}
	out := &hir.Function{
		Name:           fn.Name,
		NamePos:        fn.NamePos,
		PackagePath:    fn.PackagePath,
		ExplicitResult: fn.ExplicitResult,
		Result:         a.substituteTraitType(fn.Result, selfType, impl),
		Pos:            fn.Pos,
		DisplayName:    fn.DisplayName,
	}
	out.Params = make([]*hir.Param, len(fn.Params))
	for i, param := range fn.Params {
		if param == nil {
			continue
		}
		local := &hir.Local{Name: param.Local.Name, Pos: param.Local.Pos, Mutable: param.Local.Mutable}
		local.Type = a.substituteTraitType(param.Local.Type, selfType, impl)
		out.Params[i] = &hir.Param{Local: local, Pos: param.Pos}
	}
	return out
}

// expectedGenericImplTraitMethod 返回 trait 声明中方法在模板上下文下的期望签名。
// found 表示 trait 是否有该方法；ok 表示签名解析成功（含泛型方法参数个数匹配）。
func (a *Analyzer) expectedGenericImplTraitMethod(gi *genericImpl, name string, dummies []types.Type, tempTrait *hir.Trait, tempImpl *hir.TraitImpl) (*hir.Function, hir.ReceiverKind, bool, bool) {
	if gi == nil {
		return nil, hir.ReceiverNone, false, true
	}
	if gi.traitTmpl != nil {
		tmpl := gi.traitTmpl
		if tmpl.builtin {
			args := append([]types.Type(nil), gi.traitArgs...)
			if len(args) != len(tmpl.params) {
				args = make([]types.Type, len(tmpl.params))
				for i := range args {
					args[i] = types.SelfType
				}
			}
			inst := prelude.BuiltinGenericTrait(tmpl.name, args)
			if inst == nil {
				return nil, hir.ReceiverNone, false, true
			}
			for _, tm := range inst.Methods {
				if tm == nil || tm.Fn == nil || tm.Fn.Name != name {
					continue
				}
				if len(dummies) != 0 {
					return nil, hir.ReceiverNone, true, false
				}
				return a.substituteTraitFunction(tm.Fn, gi.target, tempImpl), tm.Receiver, true, true
			}
			return nil, hir.ReceiverNone, false, true
		}
		if tmpl.decl == nil {
			return nil, hir.ReceiverNone, false, true
		}
		var methodDecl *ast.FnDecl
		for _, item := range tmpl.decl.Items {
			tm, ok := item.(*ast.TraitMethod)
			if ok && tm.Decl != nil && tm.Decl.Name.Text == name {
				methodDecl = tm.Decl
				break
			}
		}
		if methodDecl == nil {
			return nil, hir.ReceiverNone, false, true
		}
		if len(methodDecl.TypeParams) != len(dummies) {
			return nil, hir.ReceiverNone, true, false
		}
		subst := make(map[string]types.Type, len(tmpl.params)+len(methodDecl.TypeParams))
		for i, p := range tmpl.params {
			if i < len(gi.traitArgs) {
				subst[p.Name.Text] = gi.traitArgs[i]
			}
		}
		for i, p := range methodDecl.TypeParams {
			subst[p.Name.Text] = dummies[i]
		}
		fn, recv, ok := a.resolveGenericMethodSignature(tmpl.owner, methodDecl, tempTrait, tempImpl, gi.target, subst)
		return fn, recv, true, ok
	}
	if gi.trait != nil {
		if sym, ok := a.traitSymbols[gi.trait.Name]; ok && sym != nil && sym.hir == gi.trait && sym.decl != nil {
			for _, item := range sym.decl.Items {
				tm, ok := item.(*ast.TraitMethod)
				if !ok || tm.Decl == nil || tm.Decl.Name.Text != name {
					continue
				}
				if len(tm.Decl.TypeParams) != len(dummies) {
					return nil, hir.ReceiverNone, true, false
				}
				subst := make(map[string]types.Type, len(tm.Decl.TypeParams))
				for i, p := range tm.Decl.TypeParams {
					subst[p.Name.Text] = dummies[i]
				}
				fn, recv, ok := a.resolveGenericMethodSignature(a, tm.Decl, tempTrait, tempImpl, gi.target, subst)
				return fn, recv, true, ok
			}
			return nil, hir.ReceiverNone, false, true
		}
		if gm := a.findTraitGenericTemplateForMethod(gi.trait, name); gm != nil {
			if len(gm.decl.TypeParams) != len(dummies) {
				return nil, hir.ReceiverNone, true, false
			}
			subst := copyTypeSubst(gm.baseSubst)
			for i, p := range gm.decl.TypeParams {
				subst[p.Name.Text] = dummies[i]
			}
			fn, recv, ok := a.resolveGenericMethodSignature(gm.owner, gm.decl, gi.trait, tempImpl, gi.target, subst)
			return fn, recv, true, ok
		}
		for _, tm := range gi.trait.Methods {
			if tm == nil || tm.Fn == nil || tm.Fn.Name != name {
				continue
			}
			if len(dummies) != 0 {
				return nil, hir.ReceiverNone, true, false
			}
			return a.substituteTraitFunction(tm.Fn, gi.target, tempImpl), tm.Receiver, true, true
		}
		return nil, hir.ReceiverNone, false, true
	}
	return nil, hir.ReceiverNone, false, true
}

func (a *Analyzer) resolveGenericImplFnSignature(gi *genericImpl, decl *ast.FnDecl, trait *hir.Trait, tempImpl *hir.TraitImpl, dummies []types.Type) (*hir.Function, hir.ReceiverKind, bool) {
	if gi == nil || decl == nil {
		return nil, hir.ReceiverNone, false
	}
	subst := copyTypeSubst(gi.subst)
	for i, p := range decl.TypeParams {
		if i < len(dummies) {
			subst[p.Name.Text] = dummies[i]
		}
	}
	return a.resolveGenericMethodSignature(gi.owner, decl, trait, tempImpl, gi.target, subst)
}

func genericImplFnSignatureEqual(expected, actual *hir.Function) bool {
	if expected == nil || actual == nil {
		return expected == actual
	}
	if len(expected.Params) != len(actual.Params) {
		return false
	}
	if !types.Equal(expected.Result, actual.Result) {
		return false
	}
	for i := range expected.Params {
		if expected.Params[i] == nil || actual.Params[i] == nil {
			if expected.Params[i] != actual.Params[i] {
				return false
			}
			continue
		}
		if !types.Equal(expected.Params[i].Local.Type, actual.Params[i].Local.Type) {
			return false
		}
	}
	return true
}

func (a *Analyzer) validateGenericImplMethodSignature(gi *genericImpl, nameTok token.Token, decl *ast.FnDecl, tempTrait *hir.Trait, tempImpl *hir.TraitImpl) {
	dummies := dummyMethodTypeArgs(a.typeCtx, len(decl.TypeParams))
	mark := a.reporter.Mark()
	expected, expectedRecv, found, ok := a.expectedGenericImplTraitMethod(gi, nameTok.Text, dummies, tempTrait, tempImpl)
	if !found {
		return
	}
	if !ok {
		if !mark.Changed() {
			a.reporter.Report(report.NewError(
				nameTok.Pos, report.TraitSignatureMismatch,
				"method `%s` signature does not match trait `%s`", nameTok.Text, gi.traitName(),
			).WithHelp("match the parameter and return types declared in the trait"))
		}
		return
	}
	actual, actualRecv, actualOK := a.resolveGenericImplFnSignature(gi, decl, tempTrait, tempImpl, dummies)
	if !actualOK {
		return
	}
	if mark.Changed() {
		return
	}
	if actualRecv != expectedRecv {
		a.reporter.Report(report.NewError(
			nameTok.Pos, report.TraitSignatureMismatch,
			"method `%s` has receiver kind `%s`, but trait `%s` requires `%s`",
			nameTok.Text, receiverKindName(actualRecv), gi.traitName(), receiverKindName(expectedRecv),
		).WithHelp("match the receiver declared in the trait"))
		return
	}
	if !genericImplFnSignatureEqual(expected, actual) {
		a.reporter.Report(report.NewError(
			nameTok.Pos, report.TraitSignatureMismatch,
			"method `%s` signature does not match trait `%s`", nameTok.Text, gi.traitName(),
		).WithHelp("match the parameter and return types declared in the trait"))
	}
}

func (a *Analyzer) resolveTypeInImplContext(owner *Analyzer, expr ast.TypeExpr, subst map[string]types.Type, trait *hir.Trait, impl *hir.TraitImpl, self types.Type) types.Type {
	if owner == nil || expr == nil {
		return nil
	}
	restore := owner.swapTypeResolution(subst, trait, impl, self)
	defer restore()
	return owner.resolveTypeExprAt(expr, typePosForbidden)
}

func (a *Analyzer) expectedGenericImplTraitConstType(gi *genericImpl, name string, tempTrait *hir.Trait, tempImpl *hir.TraitImpl) (types.Type, bool) {
	if gi == nil {
		return nil, false
	}
	if gi.traitTmpl != nil {
		tmpl := gi.traitTmpl
		if tmpl.builtin || tmpl.decl == nil {
			return nil, false
		}
		var constDecl *ast.TraitConst
		for _, item := range tmpl.decl.Items {
			tc, ok := item.(*ast.TraitConst)
			if ok && tc.Name.Text == name {
				constDecl = tc
				break
			}
		}
		if constDecl == nil {
			return nil, false
		}
		subst := make(map[string]types.Type, len(tmpl.params))
		for i, p := range tmpl.params {
			if i < len(gi.traitArgs) {
				subst[p.Name.Text] = gi.traitArgs[i]
			}
		}
		return a.resolveTypeInImplContext(tmpl.owner, constDecl.Type, subst, tempTrait, tempImpl, gi.target), true
	}
	if gi.trait != nil {
		if sym, ok := a.traitSymbols[gi.trait.Name]; ok && sym != nil && sym.hir == gi.trait && sym.decl != nil {
			for _, item := range sym.decl.Items {
				tc, ok := item.(*ast.TraitConst)
				if !ok || tc.Name.Text != name {
					continue
				}
				return a.resolveTypeInImplContext(a, tc.Type, nil, tempTrait, tempImpl, gi.target), true
			}
			return nil, false
		}
		for _, tc := range gi.trait.AssocConsts {
			if tc != nil && tc.Name == name {
				return a.substituteTraitType(tc.Type, gi.target, tempImpl), true
			}
		}
	}
	return nil, false
}

func (a *Analyzer) validateGenericImplConstSignature(gi *genericImpl, it *ast.ImplConst, tempTrait *hir.Trait, tempImpl *hir.TraitImpl) {
	if it == nil || it.Type == nil {
		return
	}
	expected, found := a.expectedGenericImplTraitConstType(gi, it.Name.Text, tempTrait, tempImpl)
	if !found || expected == nil {
		return
	}
	mark := a.reporter.Mark()
	actual := a.resolveTypeInImplContext(gi.owner, it.Type, gi.subst, tempTrait, tempImpl, gi.target)
	if actual == nil || mark.Changed() {
		return
	}
	if !types.Equal(actual, expected) {
		a.reporter.Report(report.NewError(
			it.Type.Position(), report.TraitSignatureMismatch,
			"associated constant `%s` has type `%s`, expected `%s`", it.Name.Text, actual, expected,
		).WithHelp("match the type declared in the trait"))
	}
}

// genericImplAssocBounds 返回泛型 impl 模板所针对 trait 的关联类型约束（泛型 trait
// 会按实现中给出的 trait 实参做替换），用于模板登记后的静态约束检查。
func (a *Analyzer) genericImplAssocBounds(gi *genericImpl) map[string][]hir.TraitKey {
	if gi == nil {
		return nil
	}
	if gi.trait != nil {
		trait := a.traitByKey(gi.trait.Key())
		if trait == nil {
			trait = gi.trait
		}
		out := make(map[string][]hir.TraitKey)
		for _, assoc := range trait.AssocTypes {
			if assoc != nil && len(assoc.Bounds) > 0 {
				out[assoc.Name] = assoc.Bounds
			}
		}
		return out
	}
	tmpl := gi.traitTmpl
	if tmpl == nil || tmpl.builtin || tmpl.decl == nil || tmpl.owner == nil {
		return nil
	}
	owner := tmpl.owner
	subst := make(map[string]types.Type, len(tmpl.params))
	for i, p := range tmpl.params {
		if i < len(gi.traitArgs) {
			subst[p.Name.Text] = gi.traitArgs[i]
		}
	}
	restore := owner.swapTypeResolution(subst, a.validationTraitContext(gi), a.validationTraitImpl(gi), gi.target)
	defer restore()
	out := make(map[string][]hir.TraitKey)
	for _, item := range tmpl.decl.Items {
		at, ok := item.(*ast.TraitAssocType)
		if !ok || len(at.Bounds) == 0 {
			continue
		}
		var bounds []hir.TraitKey
		for _, ref := range at.Bounds {
			if ref == nil {
				continue
			}
			if trait := a.resolveTraitRefLightweight(owner, ref, subst); trait != nil {
				bounds = append(bounds, trait.Key())
			}
		}
		if len(bounds) > 0 {
			out[at.Name.Text] = bounds
		}
	}
	return out
}

// constProbeArg 为泛型 impl 的 const 参数构造非零且按模板/参数区分的探针值，
// 避免具体特化（如 N=0 的 impl）被误当成满足所有 const 实参的通用实现。
func constProbeArg(declared types.Type, seed string) *types.ConstArg {
	if declared == nil {
		declared = types.Usize
	}
	base := zeroConstValue(declared)
	var h uint64 = 1469598103934665603
	for i := 0; i < len(seed); i++ {
		h ^= uint64(seed[i])
		h *= 1099511628211
	}
	switch base.Kind {
	case types.ConstBool:
		base.Bool = h&1 == 1
	case types.ConstFloat:
		base.Float = float64(4096+(h%4096)) + 0.25
	case types.ConstStr:
		base.Str = fmt.Sprintf("$const_probe_%x", h)
	default:
		base.Int = 0x5A5A0000 + (h % 0xFFFF)
	}
	return &types.ConstArg{Value: base, ValueType: declared}
}

func zeroConstValue(typ types.Type) types.ConstValue {
	switch types.Underlying(typ).(type) {
	case types.Bool:
		return types.ConstValue{Kind: types.ConstBool}
	case types.Float:
		return types.ConstValue{Kind: types.ConstFloat}
	case types.Str:
		return types.ConstValue{Kind: types.ConstStr}
	default:
		return types.ConstValue{Kind: types.ConstInt}
	}
}

func (a *Analyzer) genericImplParamHasCopyBound(gi *genericImpl, param *ast.TypeParam) bool {
	if gi == nil || param == nil {
		return false
	}
	for _, ref := range param.Bounds {
		if a.traitRefIsCopy(gi, ref) {
			return true
		}
	}
	for _, constraint := range gi.where {
		if constraint == nil || !typeExprIsNamedParam(constraint.Type, param.Name.Text) {
			continue
		}
		for _, ref := range constraint.Bounds {
			if a.traitRefIsCopy(gi, ref) {
				return true
			}
		}
	}
	return false
}

// typeParamHasCopyBound 报告类型/trait 模板参数是否声明了 Copy 或带 Copy 父 trait 的约束。
func (a *Analyzer) typeParamHasCopyBound(owner *Analyzer, param *ast.TypeParam, subst map[string]types.Type) bool {
	if param == nil {
		return false
	}
	for _, ref := range param.Bounds {
		if a.traitRefIsCopyFrom(owner, ref, subst) {
			return true
		}
	}
	return false
}

func (a *Analyzer) genericImplTargetParamHasCopyBound(gi *genericImpl, tmpl *genericType, targetNom *types.Nominal, patternName string) bool {
	if gi == nil || tmpl == nil || targetNom == nil || patternName == "" {
		return false
	}
	subst := make(map[string]types.Type, len(tmpl.params))
	for i, p := range tmpl.params {
		if p != nil && i < len(targetNom.TypeArgs) {
			subst[p.Name.Text] = targetNom.TypeArgs[i]
		}
	}
	for i, arg := range targetNom.TypeArgs {
		if i >= len(tmpl.params) {
			break
		}
		pn, ok := isPatternVar(arg)
		if !ok || pn.Name != patternName {
			continue
		}
		if a.typeParamHasCopyBound(tmpl.owner, tmpl.params[i], subst) {
			return true
		}
	}
	return false
}

// traitIsOrExtendsCopy 递归判断 trait 自身或其父 trait 链是否包含 Copy。
func (a *Analyzer) traitIsOrExtendsCopy(trait *hir.Trait) bool {
	if trait == nil {
		return false
	}
	seen := make(map[hir.TraitKey]bool)
	var visit func(*hir.Trait) bool
	visit = func(t *hir.Trait) bool {
		if t == nil {
			return false
		}
		key := t.Key()
		if isCopyTrait(key) {
			return true
		}
		if seen[key] {
			return false
		}
		seen[key] = true
		for _, parentKey := range t.Supertraits {
			if isCopyTrait(parentKey) {
				return true
			}
			if parent := a.traitByKeyForProbe(parentKey); parent != nil && visit(parent) {
				return true
			}
		}
		return false
	}
	return visit(trait)
}

func typeExprIsNamedParam(expr ast.TypeExpr, name string) bool {
	switch e := expr.(type) {
	case *ast.TypeName:
		return len(e.Args) == 0 && e.Name.Text == name
	case *ast.TypePath:
		return len(e.Segments) == 1 && len(e.Args) == 0 && e.Segments[0].Text == name
	default:
		return false
	}
}

func (a *Analyzer) traitRefIsCopy(gi *genericImpl, ref *ast.TraitRef) bool {
	if gi == nil {
		return false
	}
	return a.traitRefIsCopyFrom(gi.owner, ref, gi.subst)
}

func (a *Analyzer) traitRefIsCopyFrom(owner *Analyzer, ref *ast.TraitRef, subst map[string]types.Type) bool {
	if owner == nil || ref == nil || len(ref.Segments) == 0 {
		return false
	}
	trait := a.resolveTraitRefLightweight(owner, ref, subst)
	return a.traitIsOrExtendsCopy(trait)
}

func (a *Analyzer) findGenericTypeTemplateForNominal(owner *Analyzer, n *types.Nominal) *genericType {
	if owner == nil || n == nil {
		return nil
	}
	try := func(m map[string]*genericType) *genericType {
		if tmpl := m[n.Name]; tmpl != nil && genericTypeTemplatePackagePath(tmpl) == n.PackagePath {
			return tmpl
		}
		return nil
	}
	if tmpl := try(owner.genericTypes); tmpl != nil {
		return tmpl
	}
	if tmpl := try(owner.globGenericTypes); tmpl != nil {
		return tmpl
	}
	if exp, ok := owner.projectPackages[n.PackagePath]; ok && exp != nil {
		if tmpl := exp.GenericTypes[n.Name]; tmpl != nil && genericTypeTemplatePackagePath(tmpl) == n.PackagePath {
			return tmpl
		}
	}
	return nil
}

func (a *Analyzer) findGenericTypeTemplateForCopyTarget(gi *genericImpl, n *types.Nominal) *genericType {
	if gi == nil {
		return nil
	}
	return a.findGenericTypeTemplateForNominal(gi.owner, n)
}

func substituteCopyPatternProxies(ctx *types.Context, t types.Type, proxies map[string]types.Type) types.Type {
	if t == nil || len(proxies) == 0 {
		return t
	}
	return types.Substitute(ctx, t, func(current types.Type) types.Type {
		n, ok := isPatternVar(current)
		if !ok {
			return nil
		}
		if proxy, ok := proxies[n.Name]; ok {
			return proxy
		}
		return nil
	}, types.SubstituteOptions{
		Edges: types.StructuralEdges,
		RebuildNominal: func(original *types.Nominal, args []types.Type) types.Type {
			if original.PackagePath == prelude.PackagePath && prelude.IsGenericName(original.Name) {
				if n, ok := prelude.Instantiate(ctx, original.Name, args); ok {
					return n
				}
			}
			return ctx.GenericNominal(types.NominalKey{PackagePath: original.PackagePath, Name: original.Name}, args)
		},
	})
}

func (a *Analyzer) instantiateGenericTypeQuietly(tmpl *genericType, args []types.Type, pos reader.Position) types.Type {
	if tmpl == nil || tmpl.owner == nil {
		return nil
	}
	owner := tmpl.owner
	savedOwnerReporter := owner.reporter
	savedOwnerValidation := owner.inGenericCopyValidation
	savedReporter := a.reporter
	savedValidation := a.inGenericCopyValidation
	quiet := report.NewReporter()
	owner.reporter = quiet
	owner.inGenericCopyValidation = true
	if a != owner {
		a.inGenericCopyValidation = true
		a.reporter = quiet
	}
	defer func() {
		owner.reporter = savedOwnerReporter
		owner.inGenericCopyValidation = savedOwnerValidation
		if a != owner {
			a.inGenericCopyValidation = savedValidation
			a.reporter = savedReporter
		}
	}()
	return owner.instantiateGenericType(tmpl, args, nil, pos)
}

func formatCopyProxyType(t types.Type, proxyNames map[string]string) string {
	if t == nil {
		return "<nil>"
	}
	text := t.String()
	keys := make([]string, 0, len(proxyNames))
	for key := range proxyNames {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		text = strings.ReplaceAll(text, key, proxyNames[key])
	}
	return text
}

func (a *Analyzer) clearGenericCopyMarkers(gi *genericImpl, targetNom *types.Nominal) {
	if gi == nil || targetNom == nil {
		return
	}
	tmpl := a.findGenericTypeTemplateForCopyTarget(gi, targetNom)
	if tmpl == nil {
		// 非泛型目标直接清理命中该 impl 的具体名义类型。
		instances := []*types.Nominal{targetNom}
		for _, n := range instances {
			info := a.typeCtx.NominalInfo(n)
			if info.Copy && a.genericImplPatternMatchesTarget(gi, n) {
				info.Copy = false
				a.typeCtx.SetNominalInfo(n, info)
			}
		}
		return
	}
	for _, instance := range a.genericTypeInstances[tmpl] {
		n, ok := instance.(*types.Nominal)
		if !ok || n == nil {
			continue
		}
		if !a.genericImplPatternMatchesTarget(gi, n) {
			continue
		}
		info := a.typeCtx.NominalInfo(n)
		if info.Copy {
			info.Copy = false
			a.typeCtx.SetNominalInfo(n, info)
		}
	}
}

// checkGenericCopyImpls 在模板登记先于类型解析的阶段结束后，对未实例化的泛型
// Copy impl 做结构化校验：字段/负载/底层必须为 Copy，类型参数只有带 Copy 约束
// 才能出现在存储位置。无效声明一律报 not-copy，不再在实例化时静默忽略。
func (a *Analyzer) validateGenericCopyImplQuiet(gi *genericImpl) bool {
	restore := a.swapReporter(report.NewReporter())
	defer restore()
	return a.validateGenericCopyImpl(gi)
}

func (a *Analyzer) checkGenericCopyImpls() {
	if a.genericImplStore == nil {
		return
	}
	a.premarkConcreteCopyImpls()
	var pending []*genericImpl
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.owner != a || gi.trait == nil || !isCopyTrait(gi.trait.Key()) {
			continue
		}
		gi.copyRejected = false
		gi.copyAccepted = false
		pending = append(pending, gi)
	}
	// 先按依赖顺序做静默不动点求解：只接受字段/负载/底层全部可证明为 Copy
	// 的泛型 Copy impl，且只有已接受的 impl 才会在探针实例化时设置 marker，
	// 从而消除声明顺序差异并避免信任尚未校验的 Copy 实现。
	progress := true
	for progress {
		progress = false
		for _, gi := range pending {
			if gi.copyAccepted {
				continue
			}
			if a.validateGenericCopyImplQuiet(gi) {
				gi.copyAccepted = true
				a.applyConcreteGenericCopyMarker(gi)
				progress = true
				a.refreshGenericTypeMarkers()
			}
		}
	}
	for _, gi := range pending {
		if gi.copyAccepted {
			continue
		}
		gi.copyRejected = true
		targetNom, _ := gi.target.(*types.Nominal)
		if !a.validateGenericCopyImpl(gi) {
			a.clearGenericCopyMarkers(gi, targetNom)
		}
	}
	a.pruneCopyProbeInstances()
}

func (a *Analyzer) pruneCopyProbeInstances() {
	if a == nil {
		return
	}
	owners := map[*Analyzer]bool{a: true}
	addOwner := func(owner *Analyzer) {
		if owner != nil {
			owners[owner] = true
		}
	}
	for _, tmpl := range a.genericTypes {
		if tmpl != nil {
			addOwner(tmpl.owner)
		}
	}
	for _, tmpl := range a.globGenericTypes {
		if tmpl != nil {
			addOwner(tmpl.owner)
		}
	}
	for _, tmpl := range a.genericTraits {
		if tmpl != nil {
			addOwner(tmpl.owner)
		}
	}
	for _, tmpl := range a.globGenericTraits {
		if tmpl != nil {
			addOwner(tmpl.owner)
		}
	}
	for _, exp := range a.projectPackages {
		if exp == nil {
			continue
		}
		for _, tmpl := range exp.GenericTypes {
			if tmpl != nil {
				addOwner(tmpl.owner)
			}
		}
		for _, tmpl := range exp.GenericTraits {
			if tmpl != nil {
				addOwner(tmpl.owner)
			}
		}
	}
	if a.genericImplStore != nil {
		for _, gi := range a.genericImplStore.impls {
			if gi != nil {
				addOwner(gi.owner)
			}
		}
	}
	if a.genericMethodStore != nil {
		for _, gm := range a.genericMethodStore.methods {
			if gm != nil {
				addOwner(gm.owner)
			}
		}
	}
	for owner := range owners {
		pruneCopyProbeState(owner)
	}
	if a.genericImplStore != nil {
		resetProbeNominalInfos(a.typeCtx, a.genericImplStore)
	}
}

func resetProbeNominalInfos(ctx *types.Context, store *genericImplStore) {
	if store == nil {
		return
	}
	if ctx != nil {
		for nominal := range store.probeNominals {
			if nominal == nil {
				continue
			}
			ctx.SetNominalInfo(nominal, types.NominalInfo{})
		}
	}
	clear(store.probeNominals)
	if store.probeTraitCache != nil {
		clear(store.probeTraitCache)
	}
}

func pruneGenericAssumptionKey[K comparable](keys map[K]map[string]string, tmpl K, key string) {
	if keys == nil {
		return
	}
	m := keys[tmpl]
	if m == nil {
		return
	}
	delete(m, key)
	if len(m) == 0 {
		delete(keys, tmpl)
	}
}

func pruneCopyProbeState(owner *Analyzer) {
	if owner == nil {
		return
	}
	if owner.genericTypeInstances != nil {
		for tmpl, instances := range owner.genericTypeInstances {
			for key, instance := range instances {
				if keyReferencesSyntheticProbe(key) || typeReferencesSyntheticProbe(instance) {
					delete(instances, key)
					pruneGenericAssumptionKey(owner.genericTypeAssumptionKeys, tmpl, key)
				}
			}
			if len(instances) == 0 {
				delete(owner.genericTypeInstances, tmpl)
			}
		}
	}
	if owner.genericTraitInstances != nil {
		for tmpl, instances := range owner.genericTraitInstances {
			for key, trait := range instances {
				if keyReferencesSyntheticProbe(key) ||
					(trait != nil && traitReferencesSyntheticProbe(trait)) {
					delete(instances, key)
					pruneGenericAssumptionKey(owner.genericTraitAssumptionKeys, tmpl, key)
				}
			}
			if len(instances) == 0 {
				delete(owner.genericTraitInstances, tmpl)
			}
		}
	}
	if owner.genericImplInstances != nil {
		for gi, instances := range owner.genericImplInstances {
			for key, impl := range instances {
				if keyReferencesSyntheticProbe(key) ||
					(impl != nil && typeReferencesSyntheticProbe(impl.SelfType)) {
					delete(instances, key)
					pruneGenericAssumptionKey(owner.genericImplAssumptionKeys, gi, key)
				}
			}
			if len(instances) == 0 {
				delete(owner.genericImplInstances, gi)
			}
		}
	}
	if owner.genericMethodInstances != nil {
		for gm, instances := range owner.genericMethodInstances {
			for key, method := range instances {
				if keyReferencesSyntheticProbe(key) ||
					(method != nil && typeReferencesSyntheticProbe(method.SelfType)) {
					delete(instances, key)
					pruneGenericAssumptionKey(owner.genericMethodAssumptionKeys, gm, key)
				}
			}
			if len(instances) == 0 {
				delete(owner.genericMethodInstances, gm)
			}
		}
	}
	if owner.genericFnInstances != nil {
		for tmpl, instances := range owner.genericFnInstances {
			for key := range instances {
				if keyReferencesSyntheticProbe(key) {
					delete(instances, key)
					pruneGenericAssumptionKey(owner.genericFnAssumptionKeys, tmpl, key)
				}
			}
			if len(instances) == 0 {
				delete(owner.genericFnInstances, tmpl)
			}
		}
	}
	pruneSyntheticAssumptionKeys(owner)
}

func pruneAssumptionSignatureMap[T any](keys map[*T]map[string]string) {
	for tmpl, entries := range keys {
		for key := range entries {
			if keyReferencesSyntheticProbe(key) {
				delete(entries, key)
			}
		}
		if len(entries) == 0 {
			delete(keys, tmpl)
		}
	}
}

// pruneSyntheticAssumptionKeys 清除已裁剪探针实例在各类每模板假设签名表中的残留键。
func pruneSyntheticAssumptionKeys(owner *Analyzer) {
	if owner == nil {
		return
	}
	pruneAssumptionSignatureMap(owner.genericTypeAssumptionKeys)
	pruneAssumptionSignatureMap(owner.genericTraitAssumptionKeys)
	pruneAssumptionSignatureMap(owner.genericImplAssumptionKeys)
	pruneAssumptionSignatureMap(owner.genericMethodAssumptionKeys)
	pruneAssumptionSignatureMap(owner.genericFnAssumptionKeys)
}

// applyConcreteGenericCopyMarker 在已接受的泛型 Copy impl 目标是具体名义类型
// （目标模式不含未绑定模式变量）时直接标记该类型，避免只有泛型类型实例化才应用 marker。
func (a *Analyzer) applyConcreteGenericCopyMarker(gi *genericImpl) {
	if gi == nil || a == nil {
		return
	}
	targetNom, ok := gi.target.(*types.Nominal)
	if !ok || targetNom == nil || patternContainsVar(gi.target, nil) {
		return
	}
	args, ok := a.matchGenericImplTargetOnly(gi, targetNom)
	if !ok {
		return
	}
	subst := make(map[string]types.Type, len(gi.params))
	for i, p := range gi.params {
		if p != nil {
			subst[p.Name.Text] = args[i]
		}
	}
	if ok, _, _ := a.checkGenericImplTemplateBounds(gi, subst, gi.decl.Target.Position(), false); !ok {
		return
	}
	if !copyNominalComplete(a.typeCtx, targetNom) {
		return
	}
	info := a.typeCtx.NominalInfo(targetNom)
	if !info.Copy {
		info.Copy = true
		a.typeCtx.SetNominalInfo(targetNom, info)
	}
}

func (a *Analyzer) validateGenericCopyImpl(gi *genericImpl) bool {
	if a.genericImplStore != nil {
		savedCopyProbeTraits := a.genericImplStore.copyProbeTraits
		savedProbeTraits := a.genericImplStore.probeTraits
		savedCopyProbeScope := a.genericImplStore.copyProbeScope
		savedProbeTraitsScope := a.genericImplStore.probeTraitsScope
		a.genericImplStore.copyProbeTraits = make(map[string]map[hir.TraitKey]bool)
		a.genericImplStore.copyProbeScope = a.genericImplStore.newProbeScope()
		a.genericImplStore.probeTraits = make(map[hir.TraitKey]*hir.Trait)
		a.genericImplStore.probeTraitsScope = a.genericImplStore.newProbeScope()
		defer func() {
			a.genericImplStore.copyProbeTraits = savedCopyProbeTraits
			a.genericImplStore.copyProbeScope = savedCopyProbeScope
			a.genericImplStore.probeTraits = savedProbeTraits
			a.genericImplStore.probeTraitsScope = savedProbeTraitsScope
		}()
	}
	targetNom, ok := gi.target.(*types.Nominal)
	if !ok || targetNom == nil {
		a.reporter.Report(report.NewError(
			gi.decl.Target.Position(), report.NotCopy,
			"type `%s` cannot implement Copy: Copy can only be implemented for a nominal type",
			gi.displayTarget(),
		).WithHelp("implement Copy for a type declared in this package"))
		return false
	}
	tmpl := a.findGenericTypeTemplateForCopyTarget(gi, targetNom)
	proxies := make(map[string]types.Type, len(gi.params))
	proxyNames := make(map[string]string, len(gi.params))
	for i, p := range gi.params {
		if p == nil {
			continue
		}
		var patternVarName string
		if pv, ok := gi.subst[p.Name.Text]; ok {
			if pn, ok := isPatternVar(pv); ok {
				patternVarName = pn.Name
			}
		}
		var proxy types.Type
		if p.IsConst {
			declared := gi.owner.constParamType(p)
			if declared == nil {
				declared = types.Usize
			}
			proxy = constProbeArg(declared, gi.uid+":"+p.Name.Text)
		} else {
			name := fmt.Sprintf("%s:%s:%d", copyProbePackagePath, gi.uid, i)
			proxyNom := a.typeCtx.Nominal(types.NominalKey{PackagePath: copyProbePackagePath, Name: name})
			hasCopyBound := a.genericImplParamHasCopyBound(gi, p) ||
				(patternVarName != "" && a.genericImplTargetParamHasCopyBound(gi, tmpl, targetNom, patternVarName))
			a.typeCtx.SetNominalInfo(proxyNom, types.NominalInfo{Copy: hasCopyBound})
			if a.genericImplStore != nil {
				if a.genericImplStore.probeNominals == nil {
					a.genericImplStore.probeNominals = make(map[*types.Nominal]bool)
				}
				a.genericImplStore.probeNominals[proxyNom] = true
			}
			proxy = proxyNom
			proxyNames[name] = p.Name.Text
		}
		if patternVarName != "" {
			proxies[patternVarName] = proxy
		}
	}
	a.registerCopyProbeDeclaredTraits(gi, tmpl, targetNom, proxies)

	var inspecting *types.Nominal
	if tmpl != nil {
		args := make([]types.Type, len(targetNom.TypeArgs))
		for i, arg := range targetNom.TypeArgs {
			args[i] = substituteCopyPatternProxies(a.typeCtx, arg, proxies)
		}
		resolved := a.instantiateGenericTypeQuietly(tmpl, args, gi.decl.Target.Position())
		n, isNominal := resolved.(*types.Nominal)
		if !isNominal || n == nil {
			a.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.NotCopy,
				"type `%s` cannot implement Copy: it has no concrete nominal representation",
				gi.displayTarget(),
			).WithHelp("implement Copy only for concrete nominal types"))
			return false
		}
		inspecting = n
	} else if prelude.IsGenericName(targetNom.Name) && targetNom.PackagePath == prelude.PackagePath {
		args := make([]types.Type, len(targetNom.TypeArgs))
		for i, arg := range targetNom.TypeArgs {
			args[i] = substituteCopyPatternProxies(a.typeCtx, arg, proxies)
		}
		if n, ok := prelude.Instantiate(a.typeCtx, targetNom.Name, args); ok {
			inspecting = n
		}
	} else {
		inspecting = targetNom
	}
	if inspecting == nil || inspecting.Underlying == nil {
		a.reporter.Report(report.NewError(
			gi.decl.Target.Position(), report.NotCopy,
			"type `%s` cannot implement Copy: it has no concrete representation",
			gi.displayTarget(),
		).WithHelp("implement Copy only for concrete nominal types"))
		return false
	}
	valid := true
	switch u := inspecting.Underlying.(type) {
	case *types.Struct:
		for _, field := range u.Fields {
			if a.typeIsCopyInCopyProbe(field.Type) {
				continue
			}
			a.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.NotCopy,
				"type `%s` cannot implement Copy: field `%s` has non-Copy type `%s`",
				gi.displayTarget(), field.Name, formatCopyProxyType(field.Type, proxyNames),
			).WithHelp("make every field Copy, or do not implement Copy"))
			valid = false
		}
	case *types.Enum:
		for _, variant := range u.Variants {
			if variant.Type == nil || a.typeIsCopyInCopyProbe(variant.Type) {
				continue
			}
			a.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.NotCopy,
				"type `%s` cannot implement Copy: variant `%s` has non-Copy payload type `%s`",
				gi.displayTarget(), variant.Name, formatCopyProxyType(variant.Type, proxyNames),
			).WithHelp("make every variant payload Copy, or do not implement Copy"))
			valid = false
		}
	default:
		if !a.typeIsCopyInCopyProbe(u) {
			a.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.NotCopy,
				"type `%s` cannot implement Copy: underlying type `%s` is not Copy",
				gi.displayTarget(), formatCopyProxyType(u, proxyNames),
			).WithHelp("implement Copy only for types whose fields, payloads, and elements are Copy"))
			valid = false
		}
	}
	return valid
}

// registerCopyProbeDeclaredTraits 记录每个 Copy 探针在 impl/目标类型声明中明确
// 声明的 trait 约束（含父 trait 传递），使泛型 Copy 校验中的 trait 检查只信任
// 探针的 Copy 标记与已声明约束，而不是无条件放行任意 trait。
func copyProbeCopyTraitKey() hir.TraitKey {
	return hir.TraitKey{PackagePath: prelude.PackagePath, Name: "Copy", Builtin: true}
}

func (a *Analyzer) inCopyProbeMode() bool {
	return a != nil && a.genericImplStore != nil && a.genericImplStore.copyProbeTraits != nil
}

func (a *Analyzer) copyProbeAssumesTrait(t types.Type, traitKey hir.TraitKey) bool {
	if a == nil || t == nil || a.genericImplStore == nil || a.genericImplStore.copyProbeTraits == nil {
		return false
	}
	traits := a.genericImplStore.copyProbeTraits[types.Key(t)]
	return traits != nil && traits[traitKey]
}

// typeIsCopyInCopyProbe 在泛型 Copy 校验探针上下文中递归检查 Copy 语义：
// 除检查类型上下文中的 Copy 标记外，还信任本次校验登记的复合 where/模板参数假设。
func (a *Analyzer) typeIsCopyInCopyProbe(t types.Type) bool {
	if t == nil {
		return false
	}
	copyKey := copyProbeCopyTraitKey()
	result := true
	types.Walk(t, types.WalkVisitor{
		Visit: func(node types.WalkNode) types.WalkAction {
			switch current := node.Type.(type) {
			case types.Bool, types.Int, types.Float, types.Unit, types.MetaType:
				return types.WalkSkipChildren
			case types.Str, types.Never, types.Self:
				result = false
				return types.WalkStop
			case *types.Ref:
				if current == nil || current.Mutable {
					result = false
					return types.WalkStop
				}
				return types.WalkSkipChildren
			case *types.Tuple:
				if current == nil {
					result = false
					return types.WalkStop
				}
				return types.WalkContinue
			case *types.Array:
				if current == nil {
					result = false
					return types.WalkStop
				}
				return types.WalkContinue
			case *types.Nominal:
				if current == nil {
					result = false
					return types.WalkStop
				}
				if a.copyProbeAssumesTrait(current, copyKey) {
					return types.WalkSkipChildren
				}
				info := a.typeCtx.NominalInfo(current)
				if info.Opaque || info.Copy {
					return types.WalkSkipChildren
				}
				if info.CopyIfArgs {
					if len(current.TypeArgs) == 0 {
						result = false
						return types.WalkStop
					}
					return types.WalkContinue
				}
				if a.inCopyProbeMode() && current.Underlying == nil {
					if tmpl := a.findGenericTypeTemplateForNominal(a, current); tmpl != nil && tmpl.decl != nil {
						if resolved := a.instantiateGenericTypeQuietly(tmpl, current.TypeArgs, tmpl.decl.Name.Pos); resolved != nil {
							if a.typeCtx.IsCopy(resolved) || a.typeCtx.NominalInfo(current).Copy {
								return types.WalkSkipChildren
							}
						}
					}
				}
				if a.genericImplStore != nil {
					for _, gi := range a.genericImplStore.impls {
						if gi == nil || gi.inherent || gi.copyRejected || gi.trait == nil ||
							!isCopyTrait(gi.trait.Key()) || !gi.copyAccepted {
							continue
						}
						args, ok := a.matchGenericImplTargetOnly(gi, current)
						if !ok {
							continue
						}
						if a.genericImplBoundsHoldForProbe(gi, args, map[string]bool{}) {
							return types.WalkSkipChildren
						}
					}
				}
				result = false
				return types.WalkStop
			default:
				result = false
				return types.WalkStop
			}
		},
		Edge: func(parent types.Type, child types.TypeChild) bool {
			switch parent.(type) {
			case *types.Tuple:
				return child.Edge == types.EdgeTupleElem
			case *types.Array:
				return child.Edge == types.EdgeArrayElem
			case *types.Nominal:
				return child.Edge == types.EdgeNominalArg
			default:
				return false
			}
		},
		OnCycle: func(types.WalkNode) types.WalkAction {
			result = false
			return types.WalkStop
		},
	})
	return result
}

// registerCopyProbeDeclaredTraits 记录每个 Copy 探针以及复合 where/模板参数约束
// 所声明的 trait 假设（含父 trait 传递），使泛型 Copy 校验中的 trait/Copy 检查
// 只信任探针标记与本次声明的假设，而不是无条件放行任意 trait。
func (a *Analyzer) registerCopyProbeDeclaredTraits(gi *genericImpl, tmpl *genericType, targetNom *types.Nominal, proxies map[string]types.Type) {
	if a.genericImplStore == nil || gi == nil || targetNom == nil {
		return
	}
	if a.genericImplStore.copyProbeTraits == nil {
		return
	}
	owner := gi.owner
	if owner == nil {
		owner = a
	}
	proxySubst := make(map[string]types.Type, len(gi.params))
	for _, p := range gi.params {
		if p == nil {
			continue
		}
		pv, ok := gi.subst[p.Name.Text]
		if !ok {
			continue
		}
		pn, ok := isPatternVar(pv)
		if !ok {
			continue
		}
		if proxy, ok := proxies[pn.Name]; ok {
			proxySubst[p.Name.Text] = proxy
		}
	}
	addAssumption := func(self types.Type, trait *hir.Trait) {
		if self == nil || trait == nil {
			return
		}
		key := types.Key(self)
		declared := a.genericImplStore.copyProbeTraits[key]
		if declared == nil {
			declared = make(map[hir.TraitKey]bool)
			a.genericImplStore.copyProbeTraits[key] = declared
			a.bumpValidationState()
		}
		seen := make(map[hir.TraitKey]bool)
		var addTrait func(*hir.Trait)
		addTrait = func(t *hir.Trait) {
			if t == nil {
				return
			}
			traitKey := t.Key()
			if seen[traitKey] {
				return
			}
			seen[traitKey] = true
			if !declared[traitKey] {
				declared[traitKey] = true
				a.bumpValidationState()
			}
			for _, parentKey := range t.Supertraits {
				if parent := a.traitByKeyForCopyProbe(parentKey); parent != nil {
					addTrait(parent)
				} else {
					declared[parentKey] = true
				}
			}
		}
		addTrait(trait)
	}
	for _, p := range gi.params {
		if p == nil || p.IsConst {
			continue
		}
		pv, ok := gi.subst[p.Name.Text]
		if !ok {
			continue
		}
		pn, ok := isPatternVar(pv)
		if !ok {
			continue
		}
		proxy, ok := proxies[pn.Name]
		if !ok {
			continue
		}
		proxyNom, ok := proxy.(*types.Nominal)
		if !ok || proxyNom == nil {
			continue
		}
		refs := append([]*ast.TraitRef(nil), p.Bounds...)
		for _, constraint := range gi.where {
			if constraint == nil || !typeExprIsNamedParam(constraint.Type, p.Name.Text) {
				continue
			}
			refs = append(refs, constraint.Bounds...)
		}
		for _, ref := range refs {
			if ref == nil {
				continue
			}
			if trait := a.resolveTraitRefLightweight(owner, ref, proxySubst); trait != nil {
				addAssumption(proxyNom, trait)
			}
		}
	}
	for _, constraint := range gi.where {
		if constraint == nil || constraint.Type == nil {
			continue
		}
		patternSelf := owner.buildTypePatternQuiet(gi, constraint.Type)
		if patternSelf == nil {
			continue
		}
		self := substituteCopyPatternProxies(a.typeCtx, patternSelf, proxies)
		if self == nil {
			continue
		}
		for _, ref := range constraint.Bounds {
			if ref == nil {
				continue
			}
			if trait := a.resolveTraitRefLightweight(owner, ref, proxySubst); trait != nil {
				addAssumption(self, trait)
			}
		}
	}
	if tmpl == nil || tmpl.owner == nil || len(targetNom.TypeArgs) == 0 {
		return
	}
	boundSubst := make(map[string]types.Type, len(tmpl.params))
	for j, tp := range tmpl.params {
		if tp != nil && j < len(targetNom.TypeArgs) {
			boundSubst[tp.Name.Text] = substituteCopyPatternProxies(a.typeCtx, targetNom.TypeArgs[j], proxies)
		}
	}
	for j, arg := range targetNom.TypeArgs {
		if j >= len(tmpl.params) || tmpl.params[j] == nil {
			continue
		}
		actual := substituteCopyPatternProxies(a.typeCtx, arg, proxies)
		if actual == nil {
			continue
		}
		for _, ref := range tmpl.params[j].Bounds {
			if ref == nil {
				continue
			}
			if trait := a.resolveTraitRefLightweight(tmpl.owner, ref, boundSubst); trait != nil {
				addAssumption(actual, trait)
			}
		}
	}
}

func traitReferencesSyntheticProbe(trait *hir.Trait) bool {
	if trait == nil {
		return false
	}
	for _, arg := range trait.GenericArgs {
		if typeReferencesSyntheticProbe(arg) {
			return true
		}
	}
	return keyReferencesSyntheticProbe(trait.TypeArgs)
}

func (a *Analyzer) traitByKeyForCopyProbe(key hir.TraitKey) *hir.Trait {
	if trait := a.traitByKey(key); trait != nil {
		return trait
	}
	if a.genericImplStore != nil {
		return a.genericImplStore.probeTraits[key]
	}
	return nil
}
