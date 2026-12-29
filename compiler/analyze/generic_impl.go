package analyze

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type genericImplStore struct {
	impls []*genericImpl
}

func (s *genericImplStore) add(gi *genericImpl) {
	if s == nil || gi == nil {
		return
	}
	s.impls = append(s.impls, gi)
}

type genericImpl struct {
	owner     *Analyzer
	pkg       *hir.Package
	decl      *ast.ImplDecl
	params    []*ast.TypeParam
	inherent  bool
	traitTmpl *genericTrait
	traitRef  *ast.TraitRef
	trait     *hir.Trait // 非泛型 trait 的具体声明
	traitArgs []types.Type
	target    types.Type
	where     []*ast.Constraint
	subst     map[string]types.Type
	uid       string
}

func (a *Analyzer) newPatternVars(params []*ast.TypeParam, prefix string) map[string]types.Type {
	subst := make(map[string]types.Type, len(params))
	for i, p := range params {
		subst[p.Name.Text] = a.typeCtx.GenericNominal(types.NominalKey{
			PackagePath: "$implvar",
			Name:        fmt.Sprintf("%s:%d", prefix, i),
		}, nil)
	}
	return subst
}

func isPatternVar(t types.Type) (*types.Nominal, bool) {
	n, ok := t.(*types.Nominal)
	if !ok || n == nil || n.PackagePath != "$implvar" {
		return nil, false
	}
	return n, true
}

// buildTypePattern 将 impl 目标/约束中的类型表达式转换为只含名义身份与模式变量的类型。
func (a *Analyzer) buildTypePattern(expr ast.TypeExpr, vars map[string]types.Type, constParams map[string]*ast.TypeParam) types.Type {
	if expr == nil {
		return nil
	}
	switch t := expr.(type) {
	case *ast.TypeName:
		if len(t.Args) == 0 {
			if v, ok := vars[t.Name.Text]; ok {
				return v
			}
			if bt, ok := types.Builtin(t.Name.Text); ok {
				return bt
			}
			if _, ok := a.genericTypes[t.Name.Text]; ok {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` requires type arguments", t.Name.Text,
				))
				return nil
			}
			if tmpl, ok := a.globGenericTypes[t.Name.Text]; ok {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` requires %d type argument(s)", t.Name.Text, len(tmpl.params),
				))
				return nil
			}
			if sym, ok := a.typeSymbols[t.Name.Text]; ok {
				if sym.generic != nil {
					a.reporter.Report(report.NewError(
						t.Name.Pos, report.InvalidTypeArguments,
						"generic type `%s` requires type arguments", t.Name.Text,
					))
					return nil
				}
				if sym.nominal != nil {
					return sym.nominal
				}
				if sym.resolved == nil {
					a.resolveTypeSymbol(sym, t.Name.Pos)
				}
				return sym.resolved
			}
			if ty, ok := a.globTypes[t.Name.Text]; ok {
				return ty
			}
			if t.Name.Text == "Ordering" {
				return a.typeCtx.Nominal(types.NominalKey{PackagePath: "std", Name: "Ordering"})
			}
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.UnknownType, "unknown type `%s`", t.Name.Text,
			))
			return nil
		}
		args := make([]types.Type, len(t.Args))
		for i, argExpr := range t.Args {
			arg := a.buildTypePattern(argExpr, vars, constParams)
			if arg == nil {
				return nil
			}
			args[i] = arg
		}
		var pkg, name string
		if tmpl, ok := a.genericTypes[t.Name.Text]; ok {
			pkg, name = tmpl.owner.packagePath, tmpl.name
			if len(args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", t.Name.Text, len(tmpl.params), len(args),
				))
				return nil
			}
		} else if tmpl, ok := a.globGenericTypes[t.Name.Text]; ok {
			pkg, name = tmpl.owner.packagePath, tmpl.name
			if len(args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", t.Name.Text, len(tmpl.params), len(args),
				))
				return nil
			}
		} else if t.Name.Text == "Option" || t.Name.Text == "Result" {
			pkg, name = "std", t.Name.Text
			want := 1
			if name == "Result" {
				want = 2
			}
			if len(args) != want {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", t.Name.Text, want, len(args),
				))
				return nil
			}
		} else {
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.InvalidTypeArguments,
				"type `%s` does not take type arguments", t.Name.Text,
			))
			return nil
		}
		return a.typeCtx.GenericNominal(types.NominalKey{PackagePath: pkg, Name: name}, args)
	case *ast.TypePath:
		exp, nameTok, ok := a.resolveExternalPackage(t.Segments)
		if !ok {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"unknown package path `%s`", strings.Join(tokenTexts(t.Segments[:len(t.Segments)-1]), "::"),
			))
			return nil
		}
		args := make([]types.Type, len(t.Args))
		for i, argExpr := range t.Args {
			arg := a.buildTypePattern(argExpr, vars, constParams)
			if arg == nil {
				return nil
			}
			args[i] = arg
		}
		if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok {
			if len(args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", nameTok.Text, len(tmpl.params), len(args),
				))
				return nil
			}
			return a.typeCtx.GenericNominal(types.NominalKey{PackagePath: tmpl.owner.packagePath, Name: tmpl.name}, args)
		}
		decl, ok := exp.Types[nameTok.Text]
		if !ok {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"package `%s` has no type `%s`", exp.Path, nameTok.Text,
			))
			return nil
		}
		if len(args) != 0 {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.InvalidTypeArguments,
				"type `%s` does not take type arguments", nameTok.Text,
			))
			return nil
		}
		return decl.Type
	case *ast.RefType:
		elem := a.buildTypePattern(t.Elem, vars, constParams)
		if elem == nil {
			return nil
		}
		return a.typeCtx.Ref(elem, t.Mutable)
	case *ast.ArrayType:
		elem := a.buildTypePattern(t.Elem, vars, constParams)
		if elem == nil {
			return nil
		}
		if param := constParamInExpr(t.Length, constParams); param != nil {
			return &types.ArrayPattern{
				LengthParam: param.Name.Text,
				LengthType:  a.constParamType(param),
				Elem:        elem,
			}
		}
		length, ok := a.evalArrayLength(t.Length)
		if !ok {
			return nil
		}
		return a.typeCtx.Array(length, elem)
	case *ast.TupleType:
		elems := make([]types.Type, len(t.Elems))
		for i, e := range t.Elems {
			el := a.buildTypePattern(e, vars, constParams)
			if el == nil {
				return nil
			}
			elems[i] = el
		}
		return a.typeCtx.Tuple(elems)
	case *ast.FunctionType:
		params := make([]types.Type, len(t.Params))
		for i, p := range t.Params {
			pt := a.buildTypePattern(p, vars, constParams)
			if pt == nil {
				return nil
			}
			params[i] = pt
		}
		result := a.buildTypePattern(t.Result, vars, constParams)
		if result == nil {
			return nil
		}
		return a.typeCtx.Function(params, result)
	default:
		return nil
	}
}

func constParamInExpr(expr ast.Expr, constParams map[string]*ast.TypeParam) *ast.TypeParam {
	if expr == nil || len(constParams) == 0 {
		return nil
	}
	for {
		switch e := expr.(type) {
		case *ast.GroupExpr:
			expr = e.Value
			continue
		case *ast.ConstExpr:
			expr = e.Value
			continue
		}
		break
	}
	switch e := expr.(type) {
	case *ast.IdentExpr:
		return constParams[e.Name.Text]
	case *ast.PathExpr:
		if len(e.Path) == 1 {
			return constParams[e.Path[0].Text]
		}
	}
	return nil
}

func bindArrayPatternLength(pattern *types.ArrayPattern, length uint64, bindings map[string]types.Type) bool {
	if pattern == nil {
		return false
	}
	arg := &types.ConstArg{
		Value:     types.ConstValue{Kind: types.ConstInt, Int: length},
		ValueType: pattern.LengthType,
	}
	if existing, ok := bindings[pattern.LengthParam]; ok {
		prev, ok := existing.(*types.ConstArg)
		return ok && types.Equal(prev, arg)
	}
	bindings[pattern.LengthParam] = arg
	return true
}

func extractGenericImplPatternArgs(gi *genericImpl, bindings map[string]types.Type) ([]types.Type, bool) {
	args := make([]types.Type, len(gi.params))
	for i, p := range gi.params {
		if p.IsConst {
			if v, ok := bindings[p.Name.Text]; ok {
				arg, ok := v.(*types.ConstArg)
				if !ok {
					return nil, false
				}
				args[i] = arg
				continue
			}
			v := gi.subst[p.Name.Text]
			if patternContainsVar(v, bindings) {
				return nil, false
			}
			arg, ok := resolveBoundPattern(v, bindings).(*types.ConstArg)
			if !ok {
				return nil, false
			}
			args[i] = arg
			continue
		}
		v := gi.subst[p.Name.Text]
		if patternContainsVar(v, bindings) {
			return nil, false
		}
		args[i] = resolveBoundPattern(v, bindings)
	}
	return args, true
}

func patternVarOccurs(name string, t types.Type, bindings map[string]types.Type) bool {
	if t == nil {
		return false
	}
	if n, ok := isPatternVar(t); ok {
		if n.Name == name {
			return true
		}
		if bound, exists := bindings[n.Name]; exists {
			return patternVarOccurs(name, bound, bindings)
		}
		return false
	}
	switch t := t.(type) {
	case *types.Nominal:
		for _, arg := range t.TypeArgs {
			if patternVarOccurs(name, arg, bindings) {
				return true
			}
		}
	case *types.Tuple:
		for _, elem := range t.Elems {
			if patternVarOccurs(name, elem, bindings) {
				return true
			}
		}
	case *types.Array:
		return patternVarOccurs(name, t.Elem, bindings)
	case *types.ArrayPattern:
		return patternVarOccurs(name, t.Elem, bindings)
	case *types.Ref:
		return patternVarOccurs(name, t.Elem, bindings)
	case *types.Function:
		for _, param := range t.Params {
			if patternVarOccurs(name, param, bindings) {
				return true
			}
		}
		return patternVarOccurs(name, t.Result, bindings)
	}
	return false
}

// unifyTypePatterns 尝试让两个模式类型一致，并把模式变量绑定到另一个类型模式。
func unifyTypePatterns(ctx *types.Context, left, right types.Type, bindings map[string]types.Type) bool {
	follow := func(t types.Type) types.Type {
		for {
			n, ok := isPatternVar(t)
			if !ok {
				return t
			}
			bound, ok := bindings[n.Name]
			if !ok {
				return t
			}
			t = bound
		}
	}
	left = follow(left)
	right = follow(right)
	if left == nil || right == nil {
		return left == right
	}
	if lp, ok := left.(*types.ArrayPattern); ok {
		if rp, ok := right.(*types.ArrayPattern); ok {
			if lp.LengthParam != rp.LengthParam && !types.Equal(lp.LengthType, rp.LengthType) {
				return false
			}
			return unifyTypePatterns(ctx, lp.Elem, rp.Elem, bindings)
		}
		if ra, ok := right.(*types.Array); ok {
			if !bindArrayPatternLength(lp, ra.Length, bindings) {
				return false
			}
			return unifyTypePatterns(ctx, lp.Elem, ra.Elem, bindings)
		}
		return false
	}
	if rp, ok := right.(*types.ArrayPattern); ok {
		if la, ok := left.(*types.Array); ok {
			if !bindArrayPatternLength(rp, la.Length, bindings) {
				return false
			}
			return unifyTypePatterns(ctx, la.Elem, rp.Elem, bindings)
		}
		return false
	}
	if ln, ok := isPatternVar(left); ok {
		if rn, ok := isPatternVar(right); ok && ln.Name == rn.Name {
			return true
		}
		if patternVarOccurs(ln.Name, right, bindings) {
			return false
		}
		bindings[ln.Name] = right
		return true
	}
	if rn, ok := isPatternVar(right); ok {
		if patternVarOccurs(rn.Name, left, bindings) {
			return false
		}
		bindings[rn.Name] = left
		return true
	}
	switch l := left.(type) {
	case types.Bool:
		_, ok := right.(types.Bool)
		return ok
	case types.Int:
		r, ok := right.(types.Int)
		return ok && l == r
	case types.Float:
		r, ok := right.(types.Float)
		return ok && l == r
	case types.Str:
		_, ok := right.(types.Str)
		return ok
	case types.Unit:
		_, ok := right.(types.Unit)
		return ok
	case types.Never:
		_, ok := right.(types.Never)
		return ok
	case types.Self:
		_, ok := right.(types.Self)
		return ok
	case *types.Nominal:
		r, ok := right.(*types.Nominal)
		if !ok || l.PackagePath != r.PackagePath || l.Name != r.Name || len(l.TypeArgs) != len(r.TypeArgs) {
			return false
		}
		for i := range l.TypeArgs {
			if !unifyTypePatterns(ctx, l.TypeArgs[i], r.TypeArgs[i], bindings) {
				return false
			}
		}
		return true
	case *types.Tuple:
		r, ok := right.(*types.Tuple)
		if !ok || len(l.Elems) != len(r.Elems) {
			return false
		}
		for i := range l.Elems {
			if !unifyTypePatterns(ctx, l.Elems[i], r.Elems[i], bindings) {
				return false
			}
		}
		return true
	case *types.Array:
		r, ok := right.(*types.Array)
		if !ok || l.Length != r.Length {
			return false
		}
		return unifyTypePatterns(ctx, l.Elem, r.Elem, bindings)
	case *types.Ref:
		r, ok := right.(*types.Ref)
		if !ok || l.Mutable != r.Mutable {
			return false
		}
		return unifyTypePatterns(ctx, l.Elem, r.Elem, bindings)
	case *types.Function:
		r, ok := right.(*types.Function)
		if !ok || len(l.Params) != len(r.Params) {
			return false
		}
		for i := range l.Params {
			if !unifyTypePatterns(ctx, l.Params[i], r.Params[i], bindings) {
				return false
			}
		}
		return unifyTypePatterns(ctx, l.Result, r.Result, bindings)
	case *types.Projection:
		r, ok := right.(*types.Projection)
		return ok && l.Name == r.Name && l.Trait == r.Trait
	default:
		return types.Equal(left, right)
	}
}

func patternContainsVar(t types.Type, bindings map[string]types.Type) bool {
	if n, ok := isPatternVar(t); ok {
		bound, exists := bindings[n.Name]
		if !exists {
			return true
		}
		return patternContainsVar(bound, bindings)
	}
	switch t := t.(type) {
	case *types.Nominal:
		for _, arg := range t.TypeArgs {
			if patternContainsVar(arg, bindings) {
				return true
			}
		}
	case *types.Tuple:
		for _, e := range t.Elems {
			if patternContainsVar(e, bindings) {
				return true
			}
		}
	case *types.Array:
		return patternContainsVar(t.Elem, bindings)
	case *types.ArrayPattern:
		return patternContainsVar(t.Elem, bindings)
	case *types.Ref:
		return patternContainsVar(t.Elem, bindings)
	case *types.Function:
		for _, p := range t.Params {
			if patternContainsVar(p, bindings) {
				return true
			}
		}
		return patternContainsVar(t.Result, bindings)
	}
	return false
}

func resolveBoundPattern(t types.Type, bindings map[string]types.Type) types.Type {
	if n, ok := isPatternVar(t); ok {
		bound, exists := bindings[n.Name]
		if !exists {
			return t
		}
		return resolveBoundPattern(bound, bindings)
	}
	switch t := t.(type) {
	case *types.Nominal:
		if len(t.TypeArgs) == 0 {
			return t
		}
		args := make([]types.Type, len(t.TypeArgs))
		for i, a := range t.TypeArgs {
			args[i] = resolveBoundPattern(a, bindings)
		}
		return &types.Nominal{PackagePath: t.PackagePath, Name: t.Name, TypeArgs: args}
	case *types.Tuple:
		elems := make([]types.Type, len(t.Elems))
		for i, e := range t.Elems {
			elems[i] = resolveBoundPattern(e, bindings)
		}
		return &types.Tuple{Elems: elems}
	case *types.Array:
		return &types.Array{Length: t.Length, Elem: resolveBoundPattern(t.Elem, bindings)}
	case *types.ArrayPattern:
		return &types.ArrayPattern{LengthParam: t.LengthParam, LengthType: t.LengthType, Elem: resolveBoundPattern(t.Elem, bindings)}
	case *types.Ref:
		return &types.Ref{Elem: resolveBoundPattern(t.Elem, bindings), Mutable: t.Mutable}
	case *types.Function:
		params := make([]types.Type, len(t.Params))
		for i, p := range t.Params {
			params[i] = resolveBoundPattern(p, bindings)
		}
		return &types.Function{Params: params, Result: resolveBoundPattern(t.Result, bindings)}
	}
	return t
}

func (a *Analyzer) registerGenericImpl(decl *ast.ImplDecl, pkg *hir.Package) {
	if !a.validateGenericParams(decl.TypeParams) {
		return
	}
	a.validateConstParamTypes(decl.TypeParams)
	gi := &genericImpl{
		owner:    a,
		pkg:      pkg,
		decl:     decl,
		params:   decl.TypeParams,
		inherent: decl.Trait == nil,
		traitRef: decl.Trait,
		where:    decl.Where,
		uid:      fmt.Sprintf("%p", decl),
	}
	gi.subst = a.newPatternVars(decl.TypeParams, gi.uid)
	constParams := constParamsMap(decl.TypeParams)
	if decl.Trait != nil {
		if tmpl := a.lookupGenericTraitTemplate(decl.Trait); tmpl != nil {
			gi.traitTmpl = tmpl
			if len(decl.Trait.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					decl.Trait.Position(), report.InvalidTypeArguments,
					"generic trait `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(decl.Trait.Args),
				))
				return
			}
			for _, argExpr := range decl.Trait.Args {
				arg := a.buildTypePattern(argExpr, gi.subst, constParams)
				if arg == nil {
					return
				}
				gi.traitArgs = append(gi.traitArgs, arg)
			}
		} else {
			trait := a.resolveTraitRef(decl.Trait)
			if trait == nil {
				return
			}
			gi.trait = trait
		}
	}
	gi.target = a.buildTypePattern(decl.Target, gi.subst, constParams)
	if gi.target == nil {
		return
	}
	if gi.inherent {
		n, ok := gi.target.(*types.Nominal)
		if !ok || n.PackagePath != a.packagePath {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.InherentImplForeign,
				"inherent impl is only allowed for types defined in the current package",
			).WithHelp("move this impl into the package that defines the type"))
			return
		}
	}
	if decl.Trait != nil {
		if !a.genericImplOrphanOK(gi) {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.OrphanImpl,
				"cannot implement foreign trait `%s` for foreign type `%s`", gi.traitName(), gi.target,
			).WithHelp("implement the trait for a type defined in this package, or define the trait here"))
			return
		}
		if a.checkBuiltinGenericImplConflict(gi) {
			return
		}
	}
	if gi.inherent {
		for _, m := range a.globalMethods {
			if m == nil || !m.Inherent || m.Generic {
				continue
			}
			if a.genericImplPatternMatchesTarget(gi, m.SelfType) && genericImplDeclaresItem(gi, m.Name) {
				a.reporter.Report(report.NewError(
					decl.Target.Position(), report.DuplicateInherentItem,
					"type `%s` already has an inherent item named `%s`", m.SelfType, m.Name,
				).WithHelp("remove the duplicate or merge the inherent impl blocks"))
				return
			}
		}
	}
	// 与已有具体 impl 和泛型 impl 做重叠检查。
	for _, existing := range a.globalImpls {
		if existing == nil || !gi.inherent {
			if existing != nil && !gi.inherent && a.genericImplOverlapsConcrete(gi, existing) {
				a.reporter.Report(report.NewError(
					decl.Target.Position(), report.TraitImplConflict,
					"conflicting implementation of trait `%s` for type `%s`", gi.traitName(), gi.target,
				).WithHelp("a trait/type pair may have only one impl; remove the duplicate implementation"))
				return
			}
		}
	}
	for _, other := range a.genericImplStore.impls {
		if other == nil {
			continue
		}
		if gi.inherent != other.inherent {
			continue
		}
		if gi.inherent {
			// 固有 impl 允许不同泛型实例，但重叠目标上同名项冲突。
			if !a.genericImplTargetsOverlap(gi, other) {
				continue
			}
			if conflict := a.genericImplInherentConflict(gi, other); conflict != "" {
				a.reporter.Report(report.NewError(
					decl.Target.Position(), report.DuplicateInherentItem,
					"type `%s` already has an inherent item named `%s`", gi.target, conflict,
				).WithHelp("remove the duplicate or merge the inherent impl blocks"))
				return
			}
		} else if a.genericImplOverlapsGeneric(gi, other) {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.TraitImplConflict,
				"conflicting implementation of trait `%s` for type `%s`", gi.traitName(), gi.target,
			).WithHelp("generic impls that may cover the same trait/type pair overlap; remove one or specialize explicitly"))
			return
		}
	}
	a.genericImplStore.add(gi)
}

func (a *Analyzer) traitNameForGenericImpl(gi *genericImpl) string {
	if gi.traitTmpl != nil {
		return gi.traitTmpl.name
	}
	if gi.trait != nil {
		return gi.trait.Name
	}
	return ""
}

func (gi *genericImpl) traitName() string {
	if gi.traitTmpl != nil {
		return gi.traitTmpl.name
	}
	if gi.trait != nil {
		return gi.trait.Name
	}
	return ""
}

func (a *Analyzer) genericImplOrphanOK(gi *genericImpl) bool {
	traitLocal := false
	if gi.traitTmpl != nil {
		traitLocal = gi.traitTmpl.packagePath == a.packagePath
		if a.stdAllowsImpl(gi.traitTmpl.packagePath) {
			return true
		}
	} else if gi.trait != nil {
		traitLocal = gi.trait.PackagePath == a.packagePath
		if a.stdAllowsImpl(gi.trait.PackagePath) {
			return true
		}
	}
	if traitLocal {
		return true
	}
	n, ok := gi.target.(*types.Nominal)
	return ok && n.PackagePath == a.packagePath
}

func (a *Analyzer) genericImplOverlapsConcrete(gi *genericImpl, impl *hir.TraitImpl) bool {
	if gi.inherent || impl == nil {
		return false
	}
	bindings := make(map[string]types.Type)
	if !a.traitMatchesConcrete(gi, impl, bindings) {
		return false
	}
	return unifyTypePatterns(a.typeCtx, gi.target, impl.SelfType, bindings)
}

func (a *Analyzer) traitMatchesConcrete(gi *genericImpl, impl *hir.TraitImpl, bindings map[string]types.Type) bool {
	if impl == nil {
		return false
	}
	if gi.traitTmpl != nil {
		trait := a.traitByKey(impl.Trait)
		if trait == nil || trait.PackagePath != gi.traitTmpl.packagePath || trait.Name != gi.traitTmpl.name {
			return false
		}
		if len(trait.GenericArgs) != len(gi.traitArgs) {
			return false
		}
		for i, arg := range gi.traitArgs {
			if !unifyTypePatterns(a.typeCtx, arg, trait.GenericArgs[i], bindings) {
				return false
			}
		}
		return true
	}
	return gi.trait != nil && impl.Trait == gi.trait.Key()
}

func (a *Analyzer) genericImplTargetsOverlap(left, right *genericImpl) bool {
	bindings := make(map[string]types.Type)
	return unifyTypePatterns(a.typeCtx, left.target, right.target, bindings)
}

func (a *Analyzer) genericImplOverlapsGeneric(left, right *genericImpl) bool {
	if left.traitTmpl != nil || right.traitTmpl != nil {
		if left.traitTmpl == nil || right.traitTmpl == nil {
			// 一个泛型 trait 模板与一个具体泛型 trait 实例（同一 trait 模板也可能）比较
			if left.traitTmpl != nil && right.trait != nil {
				if right.trait.PackagePath != left.traitTmpl.packagePath || right.trait.Name != left.traitTmpl.name {
					return false
				}
				bindings := make(map[string]types.Type)
				if len(right.trait.GenericArgs) != len(left.traitArgs) {
					return false
				}
				for i, arg := range left.traitArgs {
					if !unifyTypePatterns(a.typeCtx, arg, right.trait.GenericArgs[i], bindings) {
						return false
					}
				}
				return unifyTypePatterns(a.typeCtx, left.target, right.target, bindings)
			}
			if right.traitTmpl != nil && left.trait != nil {
				return a.genericImplOverlapsGeneric(right, left)
			}
			return false
		}
		if !sameGenericTraitTemplate(left.traitTmpl, right.traitTmpl) {
			return false
		}
		bindings := make(map[string]types.Type)
		if len(left.traitArgs) != len(right.traitArgs) {
			return false
		}
		for i, arg := range left.traitArgs {
			if !unifyTypePatterns(a.typeCtx, arg, right.traitArgs[i], bindings) {
				return false
			}
		}
		return unifyTypePatterns(a.typeCtx, left.target, right.target, bindings)
	}
	if left.trait == nil || right.trait == nil || left.trait.Key() != right.trait.Key() {
		return false
	}
	bindings := make(map[string]types.Type)
	return unifyTypePatterns(a.typeCtx, left.target, right.target, bindings)
}

func (a *Analyzer) genericImplInherentConflict(left, right *genericImpl) string {
	names := make(map[string]bool)
	for _, item := range left.decl.Items {
		if fn, ok := item.(*ast.ImplFn); ok {
			names[fn.Decl.Name.Text] = true
		}
	}
	for _, item := range right.decl.Items {
		if fn, ok := item.(*ast.ImplFn); ok && names[fn.Decl.Name.Text] {
			return fn.Decl.Name.Text
		}
	}
	return ""
}

// matchGenericImpl 尝试用实际 trait 与 selfType 匹配泛型 impl 模板，并返回推导出的实参。
func (a *Analyzer) matchGenericImpl(gi *genericImpl, trait *hir.Trait, selfType types.Type) ([]types.Type, bool) {
	if gi == nil || gi.inherent || trait == nil || selfType == nil {
		return nil, false
	}
	bindings := make(map[string]types.Type)
	if gi.traitTmpl != nil {
		if trait.PackagePath != gi.traitTmpl.packagePath || trait.Name != gi.traitTmpl.name {
			return nil, false
		}
		if len(trait.GenericArgs) != len(gi.traitArgs) {
			return nil, false
		}
		for i, arg := range gi.traitArgs {
			if !unifyTypePatterns(a.typeCtx, arg, trait.GenericArgs[i], bindings) {
				return nil, false
			}
		}
	} else if gi.trait == nil || trait.Key() != gi.trait.Key() {
		return nil, false
	}
	if !unifyTypePatterns(a.typeCtx, gi.target, selfType, bindings) {
		return nil, false
	}
	args, ok := extractGenericImplPatternArgs(gi, bindings)
	if !ok {
		return nil, false
	}
	return args, true
}

func (a *Analyzer) findGenericTraitImpl(trait *hir.Trait, selfType types.Type) *hir.TraitImpl {
	if a.genericImplStore == nil || trait == nil || selfType == nil {
		return nil
	}
	if a.genericImplSolving == nil {
		a.genericImplSolving = make(map[string]bool)
	}
	solveKey := trait.Key().String() + "|" + types.Key(selfType)
	if a.genericImplSolving[solveKey] {
		return nil
	}
	a.genericImplSolving[solveKey] = true
	defer delete(a.genericImplSolving, solveKey)
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent {
			continue
		}
		args, ok := a.matchGenericImpl(gi, trait, selfType)
		if !ok {
			continue
		}
		subst := make(map[string]types.Type, len(gi.params))
		for i, p := range gi.params {
			subst[p.Name.Text] = args[i]
		}
		if ok, _ := a.checkTemplateBounds(gi.owner, gi.params, gi.where, subst, gi.decl.Target.Position(), false); !ok {
			continue
		}
		impl := gi.owner.instantiateGenericImpl(gi, args, a, gi.decl.Target.Position())
		if impl != nil {
			return impl
		}
	}
	return nil
}

func (a *Analyzer) findTraitGenericTemplateForMethod(trait *hir.Trait, name string) *genericMethod {
	if a.traitGenericMethods != nil {
		for tm, gm := range a.traitGenericMethods {
			if tm != nil && gm != nil && gm.trait == trait && tm.Fn != nil && tm.Fn.Name == name && gm.selfType == nil {
				return gm
			}
		}
	}
	if a.genericMethodStore != nil {
		for _, gm := range a.genericMethodStore.methods {
			if gm != nil && gm.trait == trait && gm.name == name && gm.selfType == nil && gm.decl != nil && len(gm.decl.TypeParams) > 0 {
				return gm
			}
		}
	}
	return nil
}

type traitDeclStore struct {
	decls  map[*hir.TraitMethod]*ast.FnDecl
	substs map[*hir.TraitMethod]map[string]types.Type
}

func newTraitDeclStore() *traitDeclStore {
	return &traitDeclStore{
		decls:  make(map[*hir.TraitMethod]*ast.FnDecl),
		substs: make(map[*hir.TraitMethod]map[string]types.Type),
	}
}

func (a *Analyzer) findTraitMethodDecl(tm *hir.TraitMethod) *ast.FnDecl {
	if tm == nil {
		return nil
	}
	if decl := a.traitMethodDecls[tm]; decl != nil {
		return decl
	}
	if a.traitDeclStore != nil {
		return a.traitDeclStore.decls[tm]
	}
	return nil
}

func (a *Analyzer) traitMethodSubstitution(tm *hir.TraitMethod) map[string]types.Type {
	if tm == nil {
		return nil
	}
	if subst := a.traitMethodSubst[tm]; subst != nil {
		return subst
	}
	if a.traitDeclStore != nil {
		return a.traitDeclStore.substs[tm]
	}
	return nil
}

func (a *Analyzer) instantiateGenericImpl(gi *genericImpl, args []types.Type, requester *Analyzer, pos reader.Position) *hir.TraitImpl {
	if gi == nil || len(args) != len(gi.params) {
		return nil
	}
	owner := gi.owner
	key := typeArgKey(args)
	if owner.genericImplInstances[gi] == nil {
		owner.genericImplInstances[gi] = make(map[string]*hir.TraitImpl)
	}
	if existing := owner.genericImplInstances[gi][key]; existing != nil {
		return existing
	}
	subst := make(map[string]types.Type, len(gi.params))
	for i, p := range gi.params {
		subst[p.Name.Text] = args[i]
	}
	savedSubst := owner.typeSubst
	savedFn := owner.currentFunction
	savedScope := owner.scope
	savedTrait := owner.currentTrait
	savedImpl := owner.currentImpl
	savedSelf := owner.implSelf
	savedLoops := owner.loops
	savedConst := owner.constMode
	savedHiddenLen := len(owner.hiddenFunctions)
	owner.typeSubst = subst
	owner.currentFunction = nil
	owner.scope = nil
	owner.currentTrait = nil
	owner.currentImpl = nil
	owner.implSelf = nil
	owner.loops = nil
	owner.constMode = false
	if requester != nil && requester != owner {
		owner.globalImpls = requester.globalImpls
		owner.globalMethods = requester.globalMethods
	}
	defer func() {
		owner.typeSubst = savedSubst
		owner.currentFunction = savedFn
		owner.scope = savedScope
		owner.currentTrait = savedTrait
		owner.currentImpl = savedImpl
		owner.implSelf = savedSelf
		owner.loops = savedLoops
		owner.constMode = savedConst
	}()

	var trait *hir.Trait
	if gi.traitTmpl != nil {
		trait = owner.resolveTraitRef(gi.decl.Trait)
	} else {
		trait = gi.trait
	}
	if trait == nil && !gi.inherent {
		return nil
	}
	target := owner.resolveTypeExprAt(gi.decl.Target, typePosForbidden)
	if target == nil {
		return nil
	}
	impl := &hir.TraitImpl{
		Pos:         gi.decl.Position(),
		TargetPos:   gi.decl.Target.Position(),
		PackagePath: owner.packagePath,
		SelfType:    target,
		Methods:     make(map[string]*hir.Method),
		AssocTypes:  make(map[string]types.Type),
		AssocConsts: make(map[string]*hir.Const),
	}
	if trait != nil {
		impl.Trait = trait.Key()
	}
	owner.genericImplInstances[gi][key] = impl
	owner.hasNewFunctions = true
	if owner.pkg != nil {
		owner.pkg.Impls = append(owner.pkg.Impls, impl)
	}
	owner.globalImpls = append(owner.globalImpls, impl)
	if requester != nil && requester != owner {
		requester.globalImpls = append(requester.globalImpls, impl)
		if requester.pkg != nil {
			requester.pkg.Impls = append(requester.pkg.Impls, impl)
		}
	}
	owner.currentImpl = impl
	owner.currentTrait = trait
	owner.implSelf = target
	savedBounds := owner.boundTraits
	boundMap := make(map[hir.TraitKey]bool)
	for k := range savedBounds {
		boundMap[k] = true
	}
	if requester != nil {
		for k := range requester.boundTraits {
			boundMap[k] = true
		}
	}
	if _, bound := a.checkTemplateBounds(owner, gi.params, gi.where, subst, pos, false); len(bound) > 0 {
		for k := range bound {
			boundMap[k] = true
		}
	}
	owner.boundTraits = boundMap
	defer func() { owner.boundTraits = savedBounds }()

	if gi.inherent {
		seen := make(map[string]bool)
		for _, item := range gi.decl.Items {
			it, ok := item.(*ast.ImplFn)
			if !ok {
				owner.reporter.Report(report.NewError(
					item.Position(), report.InvalidInherentItem,
					"inherent impl can only contain functions",
				))
				continue
			}
			nameTok := it.Decl.Name
			if seen[nameTok.Text] {
				owner.reporter.Report(report.NewError(
					nameTok.Pos, report.DuplicateDeclaration,
					"inherent item `%s` is already defined in this impl", nameTok.Text,
				))
				continue
			}
			seen[nameTok.Text] = true
			if len(it.Decl.TypeParams) > 0 {
				owner.genericMethodStore.add(&genericMethod{
					owner: owner, pkg: owner.pkg, decl: it.Decl, name: nameTok.Text,
					selfType: target, inherent: true, receiver: receiverKindFromAST(it.Decl),
					baseSubst: copyTypeSubst(subst),
				})
				continue
			}
			fn, receiver := owner.analyzeImplFnSignature(nil, gi.decl, it.Decl, target)
			if fn == nil {
				continue
			}
			fn.DisplayName = "inherent " + target.String() + "::" + nameTok.Text
			method := &hir.Method{
				Fn: fn, Name: nameTok.Text, NamePos: nameTok.Pos, SelfType: target,
				Receiver: receiver, Inherent: true, PackagePath: owner.packagePath,
			}
			impl.Methods[nameTok.Text] = method
			if owner.pkg != nil {
				owner.pkg.Methods = append(owner.pkg.Methods, method)
				owner.pkg.HiddenFunctions = append(owner.pkg.HiddenFunctions, fn)
			}
			owner.globalMethods = append(owner.globalMethods, method)
			if requester != nil && requester != owner {
				requester.globalMethods = append(requester.globalMethods, method)
				if requester.pkg != nil {
					requester.pkg.Methods = append(requester.pkg.Methods, method)
				}
			}
			fn.Body = owner.analyzeFunctionBody(it.Decl, fn)
		}
		if owner.pkg != nil && len(owner.hiddenFunctions) > savedHiddenLen {
			owner.pkg.HiddenFunctions = append(owner.pkg.HiddenFunctions, owner.hiddenFunctions[savedHiddenLen:]...)
		}
		return impl
	}
	traitMethods := make(map[string]*hir.TraitMethod)
	for _, m := range trait.Methods {
		traitMethods[m.Fn.Name] = m
	}
	traitTypes := make(map[string]*hir.TraitAssocType)
	for _, t := range trait.AssocTypes {
		traitTypes[t.Name] = t
	}
	traitConsts := make(map[string]*hir.TraitConst)
	for _, c := range trait.AssocConsts {
		traitConsts[c.Name] = c
	}
	// 先解析关联类型。
	for _, item := range gi.decl.Items {
		it, ok := item.(*ast.ImplAssocType)
		if !ok {
			continue
		}
		if _, declared := traitTypes[it.Name.Text]; !declared {
			continue
		}
		value := owner.resolveTypeExprAt(it.Value, typePosForbidden)
		if value != nil {
			impl.AssocTypes[it.Name.Text] = value
		}
	}
	seen := make(map[string]bool)
	for _, item := range gi.decl.Items {
		var nameTok token.Token
		switch it := item.(type) {
		case *ast.ImplFn:
			nameTok = it.Decl.Name
		case *ast.ImplAssocType:
			nameTok = it.Name
		case *ast.ImplConst:
			nameTok = it.Name
		}
		if seen[nameTok.Text] {
			owner.reporter.Report(report.NewError(
				nameTok.Pos, report.DuplicateDeclaration,
				"impl item `%s` is already defined", nameTok.Text,
			))
			continue
		}
		seen[nameTok.Text] = true
		switch it := item.(type) {
		case *ast.ImplFn:
			tm, ok := traitMethods[nameTok.Text]
			if !ok {
				owner.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no item `%s`", trait.Name, nameTok.Text,
				))
				continue
			}
			if len(it.Decl.TypeParams) > 0 {
				receiver := receiverKindFromAST(it.Decl)
				if receiver != tm.Receiver {
					owner.reporter.Report(report.NewError(
						it.Decl.Name.Pos, report.TraitSignatureMismatch,
						"method `%s` has receiver kind `%s`, but trait `%s` requires `%s`",
						nameTok.Text, receiverKindName(receiver), trait.Name, receiverKindName(tm.Receiver),
					))
					continue
				}
				gmTrait := a.findTraitGenericTemplateForMethod(trait, nameTok.Text)
				if gmTrait == nil || !owner.genericMethodSignatureMatches(trait, tm, gmTrait, gi.decl, impl, target, it.Decl) {
					owner.reporter.Report(report.NewError(
						it.Decl.Name.Pos, report.TraitSignatureMismatch,
						"method `%s` signature does not match trait `%s`", nameTok.Text, trait.Name,
					))
					continue
				}
				owner.genericMethodStore.add(&genericMethod{
					owner: owner, pkg: owner.pkg, decl: it.Decl, name: nameTok.Text,
					selfType: target, trait: trait, traitKey: trait.Key(), impl: impl,
					receiver: receiver, baseSubst: copyTypeSubst(subst),
				})
				continue
			}
			if gmTrait := a.findTraitGenericTemplateForMethod(trait, nameTok.Text); gmTrait != nil {
				owner.reporter.Report(report.NewError(
					it.Decl.Name.Pos, report.TraitSignatureMismatch,
					"method `%s` signature does not match trait `%s`", nameTok.Text, trait.Name,
				))
				continue
			}
			fn, receiver := owner.analyzeImplFnSignature(trait, gi.decl, it.Decl, target)
			if fn == nil {
				continue
			}
			if receiver != tm.Receiver {
				owner.reporter.Report(report.NewError(
					it.Decl.Name.Pos, report.TraitSignatureMismatch,
					"method `%s` has receiver kind `%s`, but trait `%s` requires `%s`",
					nameTok.Text, receiverKindName(receiver), trait.Name, receiverKindName(tm.Receiver),
				))
				continue
			}
			if !owner.implSignatureMatches(trait, tm, fn, target, impl) {
				owner.reporter.Report(report.NewError(
					it.Decl.Name.Pos, report.TraitSignatureMismatch,
					"method `%s` signature does not match trait `%s`", nameTok.Text, trait.Name,
				))
				continue
			}
			method := &hir.Method{
				Fn: fn, Name: nameTok.Text, NamePos: nameTok.Pos, SelfType: target,
				Trait: trait.Key(), Receiver: receiver, PackagePath: owner.packagePath,
			}
			impl.Methods[nameTok.Text] = method
			if owner.pkg != nil {
				owner.pkg.Methods = append(owner.pkg.Methods, method)
				owner.pkg.HiddenFunctions = append(owner.pkg.HiddenFunctions, fn)
			}
			owner.globalMethods = append(owner.globalMethods, method)
			if requester != nil && requester != owner {
				requester.globalMethods = append(requester.globalMethods, method)
				if requester.pkg != nil {
					requester.pkg.Methods = append(requester.pkg.Methods, method)
				}
			}
			fn.Body = owner.analyzeFunctionBody(it.Decl, fn)
		case *ast.ImplAssocType:
			if _, ok := traitTypes[nameTok.Text]; !ok {
				owner.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no associated type `%s`", trait.Name, nameTok.Text,
				))
			}
		case *ast.ImplConst:
			tc, ok := traitConsts[nameTok.Text]
			if !ok {
				owner.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no associated constant `%s`", trait.Name, nameTok.Text,
				))
				continue
			}
			if c := owner.analyzeImplConst(trait, tc, it, target); c != nil {
				impl.AssocConsts[nameTok.Text] = c
			}
		}
	}
	// 检查缺失项并补全默认实现。
	for _, m := range trait.Methods {
		if !m.HasBody && !seen[m.Fn.Name] {
			owner.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.MissingTraitItem,
				"missing required method `%s` for trait `%s`", m.Fn.Name, trait.Name,
			))
		}
	}
	for _, t := range trait.AssocTypes {
		if !seen[t.Name] {
			owner.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.MissingTraitItem,
				"missing required associated type `%s` for trait `%s`", t.Name, trait.Name,
			))
		}
	}
	for _, c := range trait.AssocConsts {
		if !c.HasDefault && !seen[c.Name] {
			owner.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.MissingTraitItem,
				"missing required associated constant `%s` for trait `%s`", c.Name, trait.Name,
			))
		}
	}
	for _, tc := range trait.AssocConsts {
		if impl.AssocConsts[tc.Name] != nil || !tc.HasDefault {
			continue
		}
		impl.AssocConsts[tc.Name] = &hir.Const{
			Name: trait.Name + "::" + tc.Name, NamePos: tc.NamePos, Pos: tc.Pos,
			Type: tc.Type, Value: tc.Value,
		}
	}
	for _, tm := range trait.Methods {
		if !tm.HasBody || seen[tm.Fn.Name] {
			continue
		}
		if gmTrait := a.findTraitGenericTemplateForMethod(trait, tm.Fn.Name); gmTrait != nil {
			owner.genericMethodStore.add(&genericMethod{
				owner: gmTrait.owner, pkg: gmTrait.pkg, decl: gmTrait.decl, name: tm.Fn.Name,
				selfType: target, trait: trait, traitKey: trait.Key(), impl: impl,
				receiver: tm.Receiver, baseSubst: copyTypeSubst(gmTrait.baseSubst), defaultBody: true,
			})
			continue
		}
		if impl.Methods[tm.Fn.Name] != nil {
			continue
		}
		methodDecl := a.findTraitMethodDecl(tm)
		if methodDecl == nil {
			continue
		}
		saved := owner.typeSubst
		if traitSubst := a.traitMethodSubstitution(tm); traitSubst != nil {
			owner.typeSubst = traitSubst
		}
		fn, receiver := owner.analyzeImplFnSignature(trait, gi.decl, methodDecl, target)
		if fn == nil {
			owner.typeSubst = saved
			continue
		}
		fn.DisplayName = trait.Name + "::" + tm.Fn.Name + " for " + target.String()
		method := &hir.Method{
			Fn: fn, Name: tm.Fn.Name, NamePos: tm.Fn.NamePos, SelfType: target,
			Trait: trait.Key(), Receiver: receiver, PackagePath: owner.packagePath,
		}
		impl.Methods[tm.Fn.Name] = method
		if owner.pkg != nil {
			owner.pkg.Methods = append(owner.pkg.Methods, method)
			owner.pkg.HiddenFunctions = append(owner.pkg.HiddenFunctions, fn)
		}
		owner.globalMethods = append(owner.globalMethods, method)
		if requester != nil && requester != owner {
			requester.globalMethods = append(requester.globalMethods, method)
			if requester.pkg != nil {
				requester.pkg.Methods = append(requester.pkg.Methods, method)
			}
		}
		fn.Body = owner.analyzeFunctionBody(methodDecl, fn)
		owner.typeSubst = saved
	}
	if owner.pkg != nil && len(owner.hiddenFunctions) > savedHiddenLen {
		owner.pkg.HiddenFunctions = append(owner.pkg.HiddenFunctions, owner.hiddenFunctions[savedHiddenLen:]...)
	}
	return impl
}

func (a *Analyzer) matchGenericInherentImpl(gi *genericImpl, selfType types.Type) ([]types.Type, bool) {
	if gi == nil || !gi.inherent || selfType == nil {
		return nil, false
	}
	bindings := make(map[string]types.Type)
	if !unifyTypePatterns(a.typeCtx, gi.target, selfType, bindings) {
		return nil, false
	}
	args, ok := extractGenericImplPatternArgs(gi, bindings)
	if !ok {
		return nil, false
	}
	return args, true
}

func (a *Analyzer) instantiateGenericInherentImplsFor(selfType types.Type) {
	if a.genericImplStore == nil || selfType == nil {
		return
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || !gi.inherent {
			continue
		}
		args, ok := a.matchGenericInherentImpl(gi, selfType)
		if !ok {
			continue
		}
		subst := make(map[string]types.Type, len(gi.params))
		for i, p := range gi.params {
			subst[p.Name.Text] = args[i]
		}
		if ok, _ := a.checkTemplateBounds(gi.owner, gi.params, gi.where, subst, gi.decl.Target.Position(), false); !ok {
			continue
		}
		gi.owner.instantiateGenericImpl(gi, args, a, gi.decl.Target.Position())
	}
}

func genericImplDeclaresItem(gi *genericImpl, name string) bool {
	if gi == nil {
		return false
	}
	for _, item := range gi.decl.Items {
		if fn, ok := item.(*ast.ImplFn); ok && fn.Decl.Name.Text == name {
			return true
		}
	}
	return false
}

func (a *Analyzer) genericImplPatternMatchesTarget(gi *genericImpl, selfType types.Type) bool {
	if gi == nil || selfType == nil {
		return false
	}
	bindings := make(map[string]types.Type)
	return unifyTypePatterns(a.typeCtx, gi.target, selfType, bindings)
}

func (a *Analyzer) genericInherentImplHasItem(selfType types.Type, name string) bool {
	if a.genericImplStore == nil {
		return false
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || !gi.inherent {
			continue
		}
		if a.genericImplPatternMatchesTarget(gi, selfType) && genericImplDeclaresItem(gi, name) {
			return true
		}
	}
	return false
}

func (a *Analyzer) instantiateGenericTraitImplsFor(selfType types.Type) {
	if a.genericImplStore == nil || selfType == nil {
		return
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent {
			continue
		}
		args, ok := a.matchGenericImplTargetOnly(gi, selfType)
		if !ok {
			continue
		}
		subst := make(map[string]types.Type, len(gi.params))
		for i, p := range gi.params {
			subst[p.Name.Text] = args[i]
		}
		if ok, _ := a.checkTemplateBounds(gi.owner, gi.params, gi.where, subst, gi.decl.Target.Position(), false); !ok {
			continue
		}
		gi.owner.instantiateGenericImpl(gi, args, a, gi.decl.Target.Position())
	}
}

func (a *Analyzer) matchGenericImplTargetOnly(gi *genericImpl, selfType types.Type) ([]types.Type, bool) {
	if gi == nil || selfType == nil {
		return nil, false
	}
	bindings := make(map[string]types.Type)
	if !unifyTypePatterns(a.typeCtx, gi.target, selfType, bindings) {
		return nil, false
	}
	args, ok := extractGenericImplPatternArgs(gi, bindings)
	if !ok {
		return nil, false
	}
	return args, true
}

// applyGenericMarkerImpls 在泛型类型实例化后应用匹配的 Copy/Drop 泛型 impl。
func (a *Analyzer) applyGenericMarkerImpls(nominal *types.Nominal, pos reader.Position) {
	if a == nil || nominal == nil || a.genericImplStore == nil {
		return
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.trait == nil {
			continue
		}
		isCopy := isCopyTrait(gi.trait.Key())
		isDrop := isDropTrait(gi.trait.Key())
		if !isCopy && !isDrop {
			continue
		}
		args, ok := a.matchGenericImplTargetOnly(gi, nominal)
		if !ok {
			continue
		}
		subst := make(map[string]types.Type, len(gi.params))
		for i, p := range gi.params {
			subst[p.Name.Text] = args[i]
		}
		if ok, _ := a.checkTemplateBounds(gi.owner, gi.params, gi.where, subst, pos, false); !ok {
			continue
		}
		if isCopy {
			if copyNominalComplete(a.typeCtx, nominal) {
				info := a.typeCtx.NominalInfo(nominal)
				if !info.Copy {
					info.Copy = true
					a.typeCtx.SetNominalInfo(nominal, info)
				}
			}
			continue
		}
		if isDrop {
			gi.owner.instantiateGenericImpl(gi, args, a, pos)
		}
	}
}

func (a *Analyzer) genericImplMatchesTrait(gi *genericImpl, trait *hir.Trait) bool {
	if gi == nil || gi.inherent || trait == nil {
		return false
	}
	if gi.traitTmpl != nil {
		if trait.PackagePath != gi.traitTmpl.packagePath || trait.Name != gi.traitTmpl.name {
			return false
		}
		if len(trait.GenericArgs) != len(gi.traitArgs) {
			return false
		}
		bindings := make(map[string]types.Type)
		for i, arg := range gi.traitArgs {
			if !unifyTypePatterns(a.typeCtx, arg, trait.GenericArgs[i], bindings) {
				return false
			}
		}
		return true
	}
	return gi.trait != nil && gi.trait.Key() == trait.Key()
}

func (a *Analyzer) checkGenericImplSupertraits() {
	if a.genericImplStore == nil {
		return
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.owner != a || gi.inherent || gi.trait == nil {
			continue
		}
		for _, parentKey := range gi.trait.Supertraits {
			parent := a.traitByKey(parentKey)
			if parent == nil {
				continue
			}
			found := false
			for _, impl := range a.globalImpls {
				if impl == nil || !sameTrait(impl.Trait, parent) {
					continue
				}
				bindings := make(map[string]types.Type)
				if unifyTypePatterns(a.typeCtx, gi.target, impl.SelfType, bindings) {
					found = true
					break
				}
			}
			if !found {
				for _, other := range a.genericImplStore.impls {
					if other == nil || other == gi || other.inherent {
						continue
					}
					if !a.genericImplMatchesTrait(other, parent) {
						continue
					}
					bindings := make(map[string]types.Type)
					if unifyTypePatterns(a.typeCtx, gi.target, other.target, bindings) {
						found = true
						break
					}
				}
			}
			if !found {
				a.reporter.Report(report.NewError(
					gi.decl.Target.Position(), report.MissingSupertraitImpl,
					"implementation of `%s` for `%s` requires parent trait `%s`",
					gi.trait.Name, gi.target, parent.Name,
				).WithHelp("implement `%s` for `%s` first", parent.Name, gi.target))
			}
		}
	}
}
