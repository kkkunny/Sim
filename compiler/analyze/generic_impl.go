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

type genericImplStore struct {
	impls                         []*genericImpl
	stateGeneration               uint64
	probeMode                     bool
	probeTraits                   map[hir.TraitKey]*hir.Trait
	probeTraitsScope              uint64
	copyProbeTraits               map[string]map[hir.TraitKey]bool
	copyProbeScope                uint64
	nextProbeScope                uint64
	validationImpls               map[*hir.TraitImpl]bool
	validationMethods             map[*hir.Method]bool
	validationGenericMethods      map[*genericMethod]bool
	validationImplScopes          map[*hir.TraitImpl]uint64
	validationMethodScopes        map[*hir.Method]uint64
	validationGenericMethodScopes map[*genericMethod]uint64
	validationScopes              map[uint64]uint64
	nextValidationScope           uint64
	pendingMarkerWork             []markerWork
	markerProcessing              bool
	probeNominals                 map[*types.Nominal]bool
	probeTraitCache               map[probeTraitCacheKey]probeTraitCacheEntry
}

func (s *genericImplStore) newProbeScope() uint64 {
	if s == nil {
		return 0
	}
	s.nextProbeScope++
	return s.nextProbeScope
}

func (s *genericImplStore) newValidationScope(parent uint64) uint64 {
	if s == nil {
		return 0
	}
	s.nextValidationScope++
	id := s.nextValidationScope
	if s.validationScopes == nil {
		s.validationScopes = make(map[uint64]uint64)
	}
	s.validationScopes[id] = parent
	return id
}

type markerWork struct {
	analyzer *Analyzer
	nominal  *types.Nominal
	pos      reader.Position
}

type probeTraitCacheKey struct {
	gi              *genericImpl
	ref             *ast.TraitRef
	substKey        string
	scopeKey        string
	ownerContext    string
	validationScope uint64
}

type probeTraitCacheEntry struct {
	trait *hir.Trait
	valid bool
}

func (s *genericImplStore) add(gi *genericImpl) {
	if s == nil || gi == nil {
		return
	}
	s.impls = append(s.impls, gi)
	s.stateGeneration++
}

type genericImpl struct {
	owner             *Analyzer
	pkg               *hir.Package
	decl              *ast.ImplDecl
	params            []*ast.TypeParam
	inherent          bool
	traitTmpl         *genericTrait
	traitRef          *ast.TraitRef
	trait             *hir.Trait // 非泛型 trait 的具体声明
	traitArgs         []types.Type
	target            types.Type
	where             []*ast.Constraint
	subst             map[string]types.Type
	uid               string
	patternNames      map[string]string
	unusedParams      map[string]bool
	unusedPatterns    map[string]bool
	supertraitMissing bool
	copyRejected      bool
	copyAccepted      bool
}

func (a *Analyzer) newPatternVars(params []*ast.TypeParam, prefix string) map[string]types.Type {
	subst := make(map[string]types.Type, len(params))
	for i, p := range params {
		subst[p.Name.Text] = a.typeCtx.GenericNominal(types.NominalKey{
			PackagePath: implVarPackagePath,
			Name:        fmt.Sprintf("%s:%d", prefix, i),
		}, nil)
	}
	return subst
}

func isPatternVar(t types.Type) (*types.Nominal, bool) {
	n, ok := t.(*types.Nominal)
	if !ok || n == nil || n.PackagePath != implVarPackagePath {
		return nil, false
	}
	return n, true
}

func constPatternVarName(expr ast.TypeExpr, constParams map[string]*ast.TypeParam) (string, bool) {
	switch e := expr.(type) {
	case *ast.TypeName:
		if len(e.Args) == 0 && constParams[e.Name.Text] != nil {
			return e.Name.Text, true
		}
	case *ast.TypePath:
		if len(e.Segments) == 1 && len(e.Args) == 0 && constParams[e.Segments[0].Text] != nil {
			return e.Segments[0].Text, true
		}
	case *ast.ConstArgExpr:
		switch v := e.Value.(type) {
		case *ast.IdentExpr:
			if constParams[v.Name.Text] != nil {
				return v.Name.Text, true
			}
		case *ast.PathExpr:
			if len(v.Path) == 1 && constParams[v.Path[0].Text] != nil {
				return v.Path[0].Text, true
			}
		}
	}
	return "", false
}

func (a *Analyzer) buildTypePatternArg(expr ast.TypeExpr, param *ast.TypeParam, templateOwner *Analyzer, vars map[string]types.Type, constParams map[string]*ast.TypeParam) types.Type {
	if expr == nil {
		return nil
	}
	if param != nil && param.IsConst {
		if name, ok := constPatternVarName(expr, constParams); ok {
			if v, ok := vars[name]; ok {
				return v
			}
		}
		if _, ok := expr.(*ast.ConstArgExpr); ok {
			if arg, ok := a.resolveConstGenericArg(templateOwner, param, expr); ok {
				return arg
			}
			return nil
		}
		if _, ok := expr.(*ast.TypeName); ok {
			if arg, ok := a.resolveConstGenericArg(templateOwner, param, expr); ok {
				return arg
			}
			return nil
		}
		if _, ok := expr.(*ast.TypePath); ok {
			if arg, ok := a.resolveConstGenericArg(templateOwner, param, expr); ok {
				return arg
			}
			return nil
		}
		if _, ok := expr.(*ast.ConstArgExpr); !ok {
			a.reporter.Report(report.NewError(
				expr.Position(), report.InvalidTypeArguments,
				"const generic parameter `%s` expects a compile-time value", param.Name.Text,
			))
			return nil
		}
	}
	if constExpr, isConstExpr := expr.(*ast.ConstArgExpr); isConstExpr {
		if typeExpr := constArgExprAsTypeExpr(constExpr); typeExpr != nil {
			return a.buildTypePattern(typeExpr, vars, constParams)
		}
		// 类型位置上的 const 表达式（例如类型值形参）不参与模式匹配变量。
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidTypeArguments,
			"constant expression cannot be used as a type argument here",
		))
		return nil
	}
	return a.buildTypePattern(expr, vars, constParams)
}

// buildTypePattern 将 impl 目标/约束中的类型表达式转换为只含名义身份与模式变量的类型。
func (a *Analyzer) buildTypePattern(expr ast.TypeExpr, vars map[string]types.Type, constParams map[string]*ast.TypeParam) types.Type {
	if expr == nil {
		return nil
	}
	switch t := expr.(type) {
	case *ast.TypeName:
		if t.Name.Kind == token.SelfType {
			if len(t.Args) != 0 {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"type `Self` does not take type arguments",
				).WithHelp("remove the `::<...>` type arguments"))
				return nil
			}
			if a.implSelf != nil {
				return a.implSelf
			}
			if a.currentImpl != nil || a.currentTrait != nil {
				return types.SelfType
			}
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.InvalidSelfContext,
				"`Self` is only allowed inside trait or impl declarations",
			).WithHelp("use a concrete type name here"))
			return nil
		}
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
			if desc, ok := prelude.LookupBuiltinType(t.Name.Text); ok {
				return a.typeCtx.Nominal(types.NominalKey{PackagePath: prelude.PackagePath, Name: desc.Name})
			}
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.UnknownType, "unknown type `%s`", t.Name.Text,
			))
			return nil
		}
		var tparams []*ast.TypeParam
		var towner *Analyzer
		if tmpl, ok := a.genericTypes[t.Name.Text]; ok {
			tparams, towner = tmpl.params, tmpl.owner
		} else if tmpl, ok := a.globGenericTypes[t.Name.Text]; ok {
			tparams, towner = tmpl.params, tmpl.owner
		}
		args := make([]types.Type, len(t.Args))
		for i, argExpr := range t.Args {
			var param *ast.TypeParam
			if i < len(tparams) {
				param = tparams[i]
			}
			arg := a.buildTypePatternArg(argExpr, param, towner, vars, constParams)
			if arg == nil {
				return nil
			}
			args[i] = arg
		}
		var pkg, name string
		if tmpl, ok := a.genericTypes[t.Name.Text]; ok {
			pkg, name = genericTypeTemplatePackagePath(tmpl), tmpl.name
			if len(args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", t.Name.Text, len(tmpl.params), len(args),
				))
				return nil
			}
		} else if tmpl, ok := a.globGenericTypes[t.Name.Text]; ok {
			pkg, name = genericTypeTemplatePackagePath(tmpl), tmpl.name
			if len(args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", t.Name.Text, len(tmpl.params), len(args),
				))
				return nil
			}
		} else if desc, ok := prelude.LookupGenericEnum(t.Name.Text); ok {
			pkg, name = prelude.PackagePath, desc.Name
			if len(args) != desc.Arity() {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", t.Name.Text, desc.Arity(), len(args),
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
		if prelude.IsGenericName(name) && pkg == prelude.PackagePath {
			if n, ok := prelude.Instantiate(a.typeCtx, name, args); ok {
				return n
			}
		}
		return a.typeCtx.GenericNominal(types.NominalKey{PackagePath: pkg, Name: name}, args)
	case *ast.TypePath:
		if len(t.Segments) >= 1 && t.Segments[0].Kind == token.SelfType {
			if len(t.Segments) != 2 {
				a.reporter.Report(report.NewError(
					t.Position(), report.UnknownAssociatedItem,
					"expected `Self::AssociatedType`",
				).WithHelp("associated types are accessed by a single name after `Self::`"))
				return nil
			}
			name := t.Segments[1].Text
			if a.currentImpl != nil {
				if typ, ok := a.currentImpl.AssocTypes[name]; ok {
					return typ
				}
				if a.currentTrait != nil {
					for _, assoc := range a.currentTrait.AssocTypes {
						if assoc != nil && assoc.Name == name {
							return a.typeCtx.Projection(a.currentTrait.PackagePath+"::"+a.currentTrait.Name, name)
						}
					}
				}
				a.reporter.Report(report.NewError(
					t.Position(), report.InvalidSelfContext,
					"inherent impl has no associated type `%s`", name,
				).WithHelp("`Self::%s` is only allowed in trait implementations; use a concrete type name or declare the item in a trait impl", name))
				return nil
			}
			if a.currentTrait != nil {
				for _, assoc := range a.currentTrait.AssocTypes {
					if assoc != nil && assoc.Name == name {
						return a.typeCtx.Projection(a.currentTrait.PackagePath+"::"+a.currentTrait.Name, name)
					}
				}
				a.reporter.Report(report.NewError(
					t.Position(), report.UnknownAssociatedItem,
					"trait `%s` has no associated type `%s`", a.currentTrait.Name, name,
				).WithHelp("declare `type %s = ...` in the impl", name))
				return nil
			}
			a.reporter.Report(report.NewError(
				t.Position(), report.InvalidSelfContext,
				"`Self` is only allowed inside trait or impl declarations",
			).WithHelp("use a concrete type name here"))
			return nil
		}
		exp, nameTok, ok := a.resolveExternalPackage(t.Segments)
		if !ok {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"unknown package path `%s`", strings.Join(tokenTexts(t.Segments[:len(t.Segments)-1]), "::"),
			))
			return nil
		}
		if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok && tmpl != nil && tmpl.decl != nil && !tmpl.decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.PrivateItem,
				"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return nil
		}
		if decl, ok := exp.Types[nameTok.Text]; ok && !decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.PrivateItem,
				"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return nil
		}
		var tparams []*ast.TypeParam
		var towner *Analyzer
		if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok && tmpl != nil {
			tparams, towner = tmpl.params, tmpl.owner
		} else if prelude.IsPreludePath(exp.Path) {
			if desc, ok := prelude.LookupGenericEnum(nameTok.Text); ok {
				for i := 0; i < desc.Arity(); i++ {
					tparams = append(tparams, &ast.TypeParam{Name: token.Token{Kind: token.Ident, Text: fmt.Sprintf("T%d", i)}})
				}
			}
		}
		args := make([]types.Type, len(t.Args))
		for i, argExpr := range t.Args {
			var param *ast.TypeParam
			if i < len(tparams) {
				param = tparams[i]
			}
			arg := a.buildTypePatternArg(argExpr, param, towner, vars, constParams)
			if arg == nil {
				return nil
			}
			args[i] = arg
		}
		if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok && tmpl != nil {
			if len(args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", nameTok.Text, len(tmpl.params), len(args),
				))
				return nil
			}
			return a.typeCtx.GenericNominal(types.NominalKey{PackagePath: genericTypeTemplatePackagePath(tmpl), Name: tmpl.name}, args)
		}
		if prelude.IsPreludePath(exp.Path) {
			if desc, ok := prelude.LookupGenericEnum(nameTok.Text); ok {
				if len(args) != desc.Arity() {
					a.reporter.Report(report.NewError(
						pathPosition(t.Segments), report.InvalidTypeArguments,
						"generic type `%s` expects %d type argument(s), found %d", nameTok.Text, desc.Arity(), len(args),
					))
					return nil
				}
				if n, ok := prelude.Instantiate(a.typeCtx, desc.Name, args); ok {
					return n
				}
				return a.typeCtx.GenericNominal(types.NominalKey{PackagePath: prelude.PackagePath, Name: desc.Name}, args)
			}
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
			return a.typeCtx.ArrayPattern(param.Name.Text, a.constParamType(param), elem)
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
	case *ast.ConstArgExpr:
		if typeExpr := constArgExprAsTypeExpr(t); typeExpr != nil {
			return a.buildTypePattern(typeExpr, vars, constParams)
		}
		return nil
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

func bindArrayPatternLengthArg(param string, arg *types.ConstArg, bindings map[string]types.Type) bool {
	if param == "" || arg == nil {
		return false
	}
	if existing, ok := bindings[param]; ok {
		prev, ok := existing.(*types.ConstArg)
		return ok && types.Equal(prev, arg)
	}
	bindings[param] = arg
	return true
}

func bindArrayPatternLength(pattern *types.ArrayPattern, length uint64, bindings map[string]types.Type) bool {
	if pattern == nil {
		return false
	}
	arg := &types.ConstArg{
		Value:     types.ConstValue{Kind: types.ConstInt, Int: length},
		ValueType: pattern.LengthType,
	}
	return bindArrayPatternLengthArg(pattern.LengthParam, arg, bindings)
}

func typeExprDirectlyNamesParam(expr ast.TypeExpr, name string) bool {
	switch e := expr.(type) {
	case *ast.TypeName:
		return len(e.Args) == 0 && e.Name.Text == name
	case *ast.TypePath:
		return len(e.Segments) == 1 && len(e.Args) == 0 && e.Segments[0].Text == name
	case *ast.ConstArgExpr:
		return exprDirectlyNamesParam(e.Value, name)
	}
	return false
}

func exprDirectlyNamesParam(expr ast.Expr, name string) bool {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		return e.Name.Text == name
	case *ast.PathExpr:
		return len(e.Path) == 1 && len(e.TypeArgs) == 0 && e.Path[0].Text == name
	}
	return false
}

type paramRefCollector struct {
	params    map[string]*ast.TypeParam
	refs      map[string]bool
	namespace func([]token.Token) bool
	scopes    []map[string]bool
}

func newParamRefCollector(params map[string]*ast.TypeParam, refs map[string]bool, namespace func([]token.Token) bool) *paramRefCollector {
	if params == nil {
		params = make(map[string]*ast.TypeParam)
	}
	if refs == nil {
		refs = make(map[string]bool)
	}
	return &paramRefCollector{params: params, refs: refs, namespace: namespace}
}

func (c *paramRefCollector) pushScope() {
	c.scopes = append(c.scopes, make(map[string]bool))
}

func (c *paramRefCollector) popScope() {
	if len(c.scopes) > 0 {
		c.scopes = c.scopes[:len(c.scopes)-1]
	}
}

func (c *paramRefCollector) bindLocal(name string) {
	if name == "" || name == "_" || len(c.scopes) == 0 {
		return
	}
	c.scopes[len(c.scopes)-1][name] = true
}

func (c *paramRefCollector) isShadowed(name string) bool {
	if name == "" {
		return false
	}
	for i := len(c.scopes) - 1; i >= 0; i-- {
		if c.scopes[i][name] {
			return true
		}
	}
	return false
}

func (c *paramRefCollector) bindPattern(pattern ast.Pattern) {
	switch p := pattern.(type) {
	case *ast.IdentPattern:
		if p != nil {
			c.bindLocal(p.Name.Text)
		}
	case *ast.TuplePattern:
		if p != nil {
			for _, elem := range p.Elems {
				c.bindPattern(elem)
			}
		}
	case *ast.VariantPattern:
		if p != nil {
			for _, arg := range p.Args {
				c.bindPattern(arg)
			}
		}
	}
}

func (c *paramRefCollector) isSelfPrefix(tok token.Token) bool {
	return tok.Kind == token.SelfType || tok.Kind == token.Self
}

// multiSegmentParamPrefix 仅在能够证明多段路径首段是类型参数/关联类型前缀时
// 才把它记为参数引用。没有命名空间证明器（例如纯 AST 单元测试）时保守地不记，
// 避免把 `std::prelude::Option` 这类包前缀误判为名为 `std` 的参数使用。
func (c *paramRefCollector) multiSegmentParamPrefix(segments []token.Token) bool {
	if len(segments) < 2 || c.namespace == nil {
		return false
	}
	if c.isSelfPrefix(segments[0]) {
		return false
	}
	return !c.namespace(segments)
}

func (c *paramRefCollector) visitType(t ast.TypeExpr) {
	switch x := t.(type) {
	case *ast.TypeName:
		if len(x.Args) == 0 {
			if _, ok := c.params[x.Name.Text]; ok {
				c.refs[x.Name.Text] = true
			}
		}
	case *ast.TypePath:
		if len(x.Segments) == 0 || c.isSelfPrefix(x.Segments[0]) {
			return
		}
		p, ok := c.params[x.Segments[0].Text]
		if !ok {
			return
		}
		if len(x.Segments) == 1 {
			if len(x.Args) == 0 {
				c.refs[x.Segments[0].Text] = true
			}
			return
		}
		if !p.IsConst && c.multiSegmentParamPrefix(x.Segments) {
			c.refs[x.Segments[0].Text] = true
		}
	}
}

func (c *paramRefCollector) visitExpr(e ast.Expr) {
	switch x := e.(type) {
	case *ast.IdentExpr:
		if c.isShadowed(x.Name.Text) {
			return
		}
		if p, ok := c.params[x.Name.Text]; ok && p.IsConst {
			c.refs[x.Name.Text] = true
		}
	case *ast.PathExpr:
		if len(x.Path) == 0 || c.isSelfPrefix(x.Path[0]) || c.isShadowed(x.Path[0].Text) {
			return
		}
		p, ok := c.params[x.Path[0].Text]
		if !ok {
			return
		}
		if len(x.Path) == 1 {
			if p.IsConst {
				c.refs[x.Path[0].Text] = true
			}
			return
		}
		if !p.IsConst && c.multiSegmentParamPrefix(x.Path) {
			c.refs[x.Path[0].Text] = true
		}
	}
}

func (c *paramRefCollector) walkType(expr ast.TypeExpr) {
	if expr == nil {
		return
	}
	// 类型表达式中的 const 实参在编译期上下文中求值，局部值不遮蔽泛型参数。
	savedScopes := c.scopes
	c.scopes = nil
	defer func() { c.scopes = savedScopes }()
	ast.Walk(&ast.File{Decls: []ast.Decl{&ast.TypeDecl{Underlying: expr}}}, ast.Visitor{
		TypeExpr: c.visitType,
		Expr:     c.visitExpr,
	})
}

func (c *paramRefCollector) walkExpr(expr ast.Expr) {
	c.walkExprScoped(expr)
}

func (c *paramRefCollector) walkBlock(body *ast.Block) {
	if body == nil {
		return
	}
	c.pushScope()
	defer c.popScope()
	for _, stmt := range body.Stmts {
		c.walkStmtScoped(stmt)
	}
}

func (c *paramRefCollector) walkFunctionBody(decl *ast.FnDecl) {
	if decl == nil || decl.Body == nil {
		return
	}
	c.pushScope()
	for _, param := range decl.Params {
		if param != nil {
			c.bindLocal(param.Name.Text)
		}
	}
	c.walkBlock(decl.Body)
	c.popScope()
}

func (c *paramRefCollector) walkStmtScoped(stmt ast.Stmt) {
	switch s := stmt.(type) {
	case nil:
		return
	case *ast.BlockStmt:
		if s != nil {
			c.walkBlock(s.Block)
		}
	case *ast.LetStmt:
		if s == nil {
			return
		}
		c.walkType(s.Type)
		c.walkExprScoped(s.Value)
		c.bindLocal(s.Name.Text)
	case *ast.BreakStmt:
		if s != nil {
			c.walkExprScoped(s.Value)
		}
	case *ast.ContinueStmt:
	case *ast.ReturnStmt:
		if s != nil {
			c.walkExprScoped(s.Value)
		}
	case *ast.ExprStmt:
		if s != nil {
			c.walkExprScoped(s.Value)
		}
	}
}

func (c *paramRefCollector) walkExprScoped(expr ast.Expr) {
	if expr == nil {
		return
	}
	c.visitExpr(expr)
	switch e := expr.(type) {
	case *ast.IdentExpr:
	case *ast.PathExpr:
		if e != nil {
			for _, arg := range e.TypeArgs {
				c.walkType(arg)
			}
		}
	case *ast.CallExpr:
		if e != nil {
			c.walkExprScoped(e.Callee)
			for _, arg := range e.TypeArgs {
				c.walkType(arg)
			}
			for _, arg := range e.Args {
				c.walkExprScoped(arg)
			}
		}
	case *ast.AssignExpr:
		if e != nil {
			c.walkExprScoped(e.Target)
			c.walkExprScoped(e.Value)
		}
	case *ast.BinaryExpr:
		if e != nil {
			c.walkExprScoped(e.Left)
			c.walkExprScoped(e.Right)
		}
	case *ast.UnaryExpr:
		if e != nil {
			c.walkExprScoped(e.Operand)
		}
	case *ast.ConstExpr:
		if e != nil {
			c.walkExprScoped(e.Value)
		}
	case *ast.BorrowExpr:
		if e != nil {
			c.walkExprScoped(e.Value)
		}
	case *ast.DerefExpr:
		if e != nil {
			c.walkExprScoped(e.Value)
		}
	case *ast.BlockExpr:
		if e != nil {
			c.walkBlock(e.Block)
		}
	case *ast.IfExpr:
		if e != nil {
			c.walkExprScoped(e.Cond)
			c.walkBlock(e.Then)
			c.walkExprScoped(e.Else)
		}
	case *ast.ForExpr:
		if e != nil {
			c.walkExprScoped(e.Cond)
			c.walkExprScoped(e.Iter)
			c.pushScope()
			c.bindLocal(e.Var.Text)
			c.walkBlock(e.Body)
			c.popScope()
		}
	case *ast.MatchExpr:
		if e != nil {
			c.walkExprScoped(e.Scrutinee)
			for _, arm := range e.Arms {
				if arm == nil {
					continue
				}
				c.pushScope()
				c.bindPattern(arm.Pattern)
				c.walkExprScoped(arm.Value)
				c.popScope()
			}
		}
	case *ast.FnExpr:
		if e != nil {
			for _, param := range e.Params {
				if param != nil {
					c.walkType(param.Type)
				}
			}
			c.walkType(e.Result)
			c.pushScope()
			for _, param := range e.Params {
				if param != nil {
					c.bindLocal(param.Name.Text)
				}
			}
			c.walkBlock(e.Body)
			c.popScope()
		}
	case *ast.CastExpr:
		if e != nil {
			c.walkExprScoped(e.Value)
			c.walkType(e.Type)
		}
	case *ast.IndexExpr:
		if e != nil {
			c.walkExprScoped(e.Base)
			c.walkExprScoped(e.Index)
		}
	case *ast.ArrayLit:
		if e != nil {
			for _, elem := range e.Elems {
				c.walkExprScoped(elem)
			}
		}
	case *ast.TupleLit:
		if e != nil {
			for _, elem := range e.Elems {
				c.walkExprScoped(elem)
			}
		}
	case *ast.StructLit:
		if e != nil {
			for _, arg := range e.TypeArgs {
				c.walkType(arg)
			}
			for _, field := range e.Fields {
				if field != nil {
					c.walkExprScoped(field.Value)
				}
			}
		}
	case *ast.FieldExpr:
		if e != nil {
			c.walkExprScoped(e.Base)
		}
	case *ast.GroupExpr:
		if e != nil {
			c.walkExprScoped(e.Value)
		}
	case *ast.TryExpr:
		if e != nil {
			c.walkExprScoped(e.Value)
		}
	}
}

func scanTypeExprParamReferences(expr ast.TypeExpr, params map[string]*ast.TypeParam, refs map[string]bool) {
	newParamRefCollector(params, refs, nil).walkType(expr)
}

func scanExprParamReferences(expr ast.Expr, params map[string]*ast.TypeParam, refs map[string]bool) {
	newParamRefCollector(params, refs, nil).walkExpr(expr)
}

func (a *Analyzer) newParamRefCollector(params map[string]*ast.TypeParam, refs map[string]bool) *paramRefCollector {
	var namespace func([]token.Token) bool
	if a != nil {
		namespace = a.pathPrefixIsNamespace
	}
	return newParamRefCollector(params, refs, namespace)
}

func (a *Analyzer) scanTypeExprParamReferences(expr ast.TypeExpr, params map[string]*ast.TypeParam, refs map[string]bool) {
	a.newParamRefCollector(params, refs).walkType(expr)
}

func (a *Analyzer) scanExprParamReferences(expr ast.Expr, params map[string]*ast.TypeParam, refs map[string]bool) {
	a.newParamRefCollector(params, refs).walkExpr(expr)
}

// pathPrefixIsNamespace 判断多段路径的首段是否属于包命名空间或可见类型/trait 命名空间。
// 只有排除这些竞争命名空间后，首段才可被证明是泛型参数前缀。
func (a *Analyzer) pathPrefixIsNamespace(segments []token.Token) bool {
	if a == nil || len(segments) == 0 {
		return false
	}
	first := segments[0]
	if first.Kind == token.SelfType || first.Kind == token.Self {
		return true
	}
	if len(segments) < 2 {
		return false
	}
	if _, ok := a.imports[first.Text]; ok {
		return true
	}
	prefix := strings.Join(tokenTexts(segments[:len(segments)-1]), "/")
	if _, ok := a.projectPackages[prefix]; ok {
		return true
	}
	if prelude.IsStdPath(prefix) || prelude.IsMetaPath(prefix) || prelude.IsPreludePath(prefix) {
		return true
	}
	if first.Text == prelude.PackagePath {
		return true
	}
	name := first.Text
	if name == "" {
		return false
	}
	if _, ok := a.typeSymbols[name]; ok {
		return true
	}
	if _, ok := a.genericTypes[name]; ok {
		return true
	}
	if _, ok := a.globTypes[name]; ok {
		return true
	}
	if _, ok := a.globGenericTypes[name]; ok {
		return true
	}
	if _, ok := a.traitSymbols[name]; ok {
		return true
	}
	if _, ok := a.genericTraits[name]; ok {
		return true
	}
	if _, ok := a.globTraits[name]; ok {
		return true
	}
	if _, ok := a.globGenericTraits[name]; ok {
		return true
	}
	if prelude.IsGenericName(name) {
		return true
	}
	if _, ok := prelude.LookupBuiltinType(name); ok {
		return true
	}
	if _, ok := prelude.LookupBuiltinTrait(name); ok {
		return true
	}
	if _, ok := prelude.LookupGenericTrait(name); ok {
		return true
	}
	return false
}

func collectImplParams(decl *ast.ImplDecl) map[string]*ast.TypeParam {
	if decl == nil {
		return map[string]*ast.TypeParam{}
	}
	params := make(map[string]*ast.TypeParam, len(decl.TypeParams)+2)
	add := func(list []*ast.TypeParam) {
		for _, p := range list {
			if p == nil {
				continue
			}
			if _, exists := params[p.Name.Text]; !exists {
				params[p.Name.Text] = p
			}
		}
	}
	add(decl.TypeParams)
	// 共享 ast.Walk 枚举 impl 方法声明，避免手工列举 item 类型时遗漏新 AST 项。
	ast.Walk(&ast.File{Decls: []ast.Decl{decl}}, ast.Visitor{
		Decl: func(d ast.Decl) {
			if fn, ok := d.(*ast.FnDecl); ok && fn != nil {
				for _, p := range fn.TypeParams {
					if p == nil {
						continue
					}
					if _, exists := params[p.Name.Text]; !exists {
						params[p.Name.Text] = p
					}
				}
			}
		},
	})
	return params
}

func typeExprDirectlyNamesAnyParam(expr ast.TypeExpr, params map[string]*ast.TypeParam) bool {
	switch e := expr.(type) {
	case *ast.TypeName:
		if len(e.Args) != 0 {
			return false
		}
		_, ok := params[e.Name.Text]
		return ok
	case *ast.TypePath:
		if len(e.Segments) != 1 || len(e.Args) != 0 {
			return false
		}
		_, ok := params[e.Segments[0].Text]
		return ok
	case *ast.ConstArgExpr:
		return exprDirectlyNamesAnyParam(e.Value, params)
	}
	return false
}

func exprDirectlyNamesAnyParam(expr ast.Expr, params map[string]*ast.TypeParam) bool {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		_, ok := params[e.Name.Text]
		return ok
	case *ast.PathExpr:
		if len(e.Path) != 1 || len(e.TypeArgs) != 0 {
			return false
		}
		_, ok := params[e.Path[0].Text]
		return ok
	}
	return false
}

func (a *Analyzer) collectImplConstrainedParamNames(decl *ast.ImplDecl) map[string]bool {
	refs := make(map[string]bool)
	if decl == nil {
		return refs
	}
	params := collectImplParams(decl)
	c := a.newParamRefCollector(params, refs)
	c.walkType(decl.Target)
	if decl.Trait != nil {
		for _, arg := range decl.Trait.Args {
			c.walkType(arg)
		}
	}
	return refs
}

func (a *Analyzer) collectImplOutsideParamRefs(decl *ast.ImplDecl) map[string]bool {
	refs := make(map[string]bool)
	if decl == nil {
		return refs
	}
	params := collectImplParams(decl)
	c := a.newParamRefCollector(params, refs)
	scanOwnedType := func(owner *ast.TypeParam, expr ast.TypeExpr) {
		if expr == nil {
			return
		}
		tmp := make(map[string]bool)
		a.newParamRefCollector(params, tmp).walkType(expr)
		for name := range tmp {
			if owner == nil || name != owner.Name.Text {
				refs[name] = true
			}
		}
	}
	scanBounds := func(bounds []*ast.TraitRef) {
		for _, ref := range bounds {
			if ref == nil {
				continue
			}
			for _, arg := range ref.Args {
				c.walkType(arg)
			}
		}
	}
	scanConstraints := func(constraints []*ast.Constraint) {
		for _, constraint := range constraints {
			if constraint == nil {
				continue
			}
			if constraint.Type != nil && !typeExprDirectlyNamesAnyParam(constraint.Type, params) {
				c.walkType(constraint.Type)
			}
			scanBounds(constraint.Bounds)
		}
	}
	for _, tp := range decl.TypeParams {
		if tp == nil {
			continue
		}
		scanOwnedType(tp, tp.Type)
		scanBounds(tp.Bounds)
	}
	scanConstraints(decl.Where)
	for _, item := range decl.Items {
		switch it := item.(type) {
		case *ast.ImplFn:
			if it == nil || it.Decl == nil {
				continue
			}
			for _, tp := range it.Decl.TypeParams {
				if tp == nil {
					continue
				}
				scanOwnedType(tp, tp.Type)
				scanBounds(tp.Bounds)
			}
			scanConstraints(it.Decl.Where)
			for _, p := range it.Decl.Params {
				if p != nil {
					c.walkType(p.Type)
				}
			}
			c.walkType(it.Decl.Result)
			c.walkFunctionBody(it.Decl)
		case *ast.ImplAssocType:
			if it != nil {
				c.walkType(it.Value)
			}
		case *ast.ImplConst:
			if it != nil {
				c.walkType(it.Type)
				c.walkExpr(it.Value)
			}
		}
	}
	return refs
}

func implParamConstrained(decl *ast.ImplDecl, param *ast.TypeParam) bool {
	if decl == nil || param == nil {
		return false
	}
	params := map[string]*ast.TypeParam{param.Name.Text: param}
	refs := make(map[string]bool)
	c := newParamRefCollector(params, refs, nil)
	c.walkType(decl.Target)
	if decl.Trait != nil {
		for _, arg := range decl.Trait.Args {
			c.walkType(arg)
		}
	}
	return refs[param.Name.Text]
}

func implParamReferencedOutsideTargetTrait(decl *ast.ImplDecl, param *ast.TypeParam) bool {
	if decl == nil || param == nil {
		return false
	}
	refs := (&Analyzer{}).collectImplOutsideParamRefs(decl)
	return refs[param.Name.Text]
}

func (a *Analyzer) classifyGenericImplParams(gi *genericImpl) bool {
	if gi == nil || gi.decl == nil {
		return true
	}
	gi.unusedParams = make(map[string]bool)
	gi.unusedPatterns = make(map[string]bool)
	constrained := a.collectImplConstrainedParamNames(gi.decl)
	outside := a.collectImplOutsideParamRefs(gi.decl)
	ok := true
	for _, p := range gi.params {
		if p == nil {
			continue
		}
		if constrained[p.Name.Text] {
			continue
		}
		if outside[p.Name.Text] {
			a.reporter.Report(report.NewError(
				p.Name.Pos, report.InvalidTypeArguments,
				"generic parameter `%s` of impl for `%s` is not constrained by the impl target or trait arguments",
				p.Name.Text, gi.displayTarget(),
			).WithHelp("use `%s` in the impl target or trait arguments, or remove the parameter", p.Name.Text))
			ok = false
			continue
		}
		gi.unusedParams[p.Name.Text] = true
		if pv, exists := gi.subst[p.Name.Text]; exists {
			if n, ok := isPatternVar(pv); ok {
				gi.unusedPatterns[n.Name] = true
			}
		}
	}
	return ok
}

// resolveGenericImplPatternArg 解析 impl 参数的模式变量绑定。真正未使用的无约束
// 参数在匹配时不物化任何占位类型或零值，而是返回 nil；调用方在实例化、边界检查与
// 诊断中跳过该参数，避免内部合成类型泄漏到 HIR/LIR。
func resolveGenericImplPatternArg(ctx *types.Context, gi *genericImpl, bindings map[string]types.Type, v types.Type) (types.Type, bool) {
	resolved := resolveBoundPattern(ctx, v, bindings)
	if !patternContainsVar(resolved, bindings) {
		return resolved, true
	}
	if n, ok := isPatternVar(resolved); ok && gi != nil && gi.unusedPatterns[n.Name] {
		return nil, true
	}
	return nil, false
}

func extractGenericImplPatternArgs(ctx *types.Context, gi *genericImpl, bindings map[string]types.Type) ([]types.Type, bool) {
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
			resolved, ok := resolveGenericImplPatternArg(ctx, gi, bindings, v)
			if !ok {
				return nil, false
			}
			if resolved == nil {
				if gi.unusedParams[p.Name.Text] {
					args[i] = nil
					continue
				}
				return nil, false
			}
			arg, ok := resolved.(*types.ConstArg)
			if !ok {
				return nil, false
			}
			args[i] = arg
			continue
		}
		v := gi.subst[p.Name.Text]
		resolved, ok := resolveGenericImplPatternArg(ctx, gi, bindings, v)
		if !ok {
			return nil, false
		}
		if resolved == nil && !gi.unusedParams[p.Name.Text] {
			return nil, false
		}
		args[i] = resolved
	}
	return args, true
}

func patternVarOccurs(name string, t types.Type, bindings map[string]types.Type) bool {
	seenNames := make(map[string]bool)
	var occurs func(types.Type) bool
	occurs = func(current types.Type) bool {
		if current == nil {
			return false
		}
		if n, ok := isPatternVar(current); ok {
			if n.Name == name {
				return true
			}
			if seenNames[n.Name] {
				return false
			}
			seenNames[n.Name] = true
			bound, exists := bindings[n.Name]
			if !exists {
				return false
			}
			return occurs(bound)
		}
		found := false
		types.Walk(current, types.WalkVisitor{
			Edges: types.StructuralEdges,
			Visit: func(node types.WalkNode) types.WalkAction {
				n, ok := isPatternVar(node.Type)
				if !ok {
					return types.WalkContinue
				}
				if n.Name == name {
					found = true
					return types.WalkStop
				}
				if seenNames[n.Name] {
					return types.WalkSkipChildren
				}
				seenNames[n.Name] = true
				if bound, exists := bindings[n.Name]; exists && occurs(bound) {
					found = true
					return types.WalkStop
				}
				return types.WalkSkipChildren
			},
		})
		return found
	}
	return occurs(t)
}

type typePatternPair struct {
	left  types.Type
	right types.Type
}

// unifyTypePatterns 尝试让两个模式类型一致，并把模式变量绑定到另一个类型模式。
// 递归类型（如函数类型别名）按共同访问对做共归纳假设，避免无限展开。
func unifyTypePatterns(ctx *types.Context, left, right types.Type, bindings map[string]types.Type) bool {
	return unifyTypePatternsVisited(ctx, left, right, bindings, make(map[typePatternPair]bool))
}

func unifyTypePatternsVisited(ctx *types.Context, left, right types.Type, bindings map[string]types.Type, visited map[typePatternPair]bool) bool {
	follow := func(t types.Type) types.Type {
		seen := make(map[string]bool)
		for {
			n, ok := isPatternVar(t)
			if !ok {
				return t
			}
			if seen[n.Name] {
				return t
			}
			seen[n.Name] = true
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
	pair := typePatternPair{left: left, right: right}
	if visited[pair] {
		return true
	}
	visited[pair] = true
	defer delete(visited, pair)
	if lp, ok := left.(*types.ArrayPattern); ok {
		if rp, ok := right.(*types.ArrayPattern); ok {
			if !types.Equal(lp.LengthType, rp.LengthType) {
				return false
			}
			lpProbe := symbolicArrayPatternConstArg(lp)
			rpProbe := symbolicArrayPatternConstArg(rp)
			switch {
			case lpProbe != nil && rpProbe != nil:
				if !types.Equal(lpProbe, rpProbe) {
					return false
				}
			case rpProbe != nil:
				if !bindArrayPatternLengthArg(lp.LengthParam, rpProbe, bindings) {
					return false
				}
			case lpProbe != nil:
				if !bindArrayPatternLengthArg(rp.LengthParam, lpProbe, bindings) {
					return false
				}
			default:
				if lb, lok := bindings[lp.LengthParam]; lok {
					if rb, rok := bindings[rp.LengthParam]; rok {
						if !types.Equal(lb, rb) {
							return false
						}
					} else {
						bindings[rp.LengthParam] = lb
					}
				} else if rb, rok := bindings[rp.LengthParam]; rok {
					bindings[lp.LengthParam] = rb
				}
			}
			return unifyTypePatternsVisited(ctx, lp.Elem, rp.Elem, bindings, visited)
		}
		if ra, ok := right.(*types.Array); ok {
			if symbolicArrayPatternConstArg(lp) != nil || !bindArrayPatternLength(lp, ra.Length, bindings) {
				return false
			}
			return unifyTypePatternsVisited(ctx, lp.Elem, ra.Elem, bindings, visited)
		}
		return false
	}
	if rp, ok := right.(*types.ArrayPattern); ok {
		if la, ok := left.(*types.Array); ok {
			if symbolicArrayPatternConstArg(rp) != nil || !bindArrayPatternLength(rp, la.Length, bindings) {
				return false
			}
			return unifyTypePatternsVisited(ctx, la.Elem, rp.Elem, bindings, visited)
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
			if !unifyTypePatternsVisited(ctx, l.TypeArgs[i], r.TypeArgs[i], bindings, visited) {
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
			if !unifyTypePatternsVisited(ctx, l.Elems[i], r.Elems[i], bindings, visited) {
				return false
			}
		}
		return true
	case *types.Array:
		r, ok := right.(*types.Array)
		if !ok || l.Length != r.Length {
			return false
		}
		return unifyTypePatternsVisited(ctx, l.Elem, r.Elem, bindings, visited)
	case *types.Ref:
		r, ok := right.(*types.Ref)
		if !ok || l.Mutable != r.Mutable {
			return false
		}
		return unifyTypePatternsVisited(ctx, l.Elem, r.Elem, bindings, visited)
	case *types.Function:
		r, ok := right.(*types.Function)
		if !ok || len(l.Params) != len(r.Params) {
			return false
		}
		for i := range l.Params {
			if !unifyTypePatternsVisited(ctx, l.Params[i], r.Params[i], bindings, visited) {
				return false
			}
		}
		return unifyTypePatternsVisited(ctx, l.Result, r.Result, bindings, visited)
	case *types.Projection:
		r, ok := right.(*types.Projection)
		return ok && l.Name == r.Name && l.Trait == r.Trait
	default:
		return types.Equal(left, right)
	}
}

func patternContainsVar(t types.Type, bindings map[string]types.Type) bool {
	seenNames := make(map[string]bool)
	var contains func(types.Type) bool
	contains = func(current types.Type) bool {
		if current == nil {
			return false
		}
		if n, ok := isPatternVar(current); ok {
			bound, exists := bindings[n.Name]
			if !exists {
				return true
			}
			if seenNames[n.Name] {
				return false
			}
			seenNames[n.Name] = true
			return contains(bound)
		}
		found := false
		types.Walk(current, types.WalkVisitor{
			Edges: types.StructuralEdges,
			Visit: func(node types.WalkNode) types.WalkAction {
				n, ok := isPatternVar(node.Type)
				if !ok {
					return types.WalkContinue
				}
				bound, exists := bindings[n.Name]
				if !exists {
					found = true
					return types.WalkStop
				}
				if seenNames[n.Name] {
					return types.WalkSkipChildren
				}
				seenNames[n.Name] = true
				if contains(bound) {
					found = true
					return types.WalkStop
				}
				return types.WalkSkipChildren
			},
		})
		return found
	}
	return contains(t)
}

func resolveBoundPattern(ctx *types.Context, t types.Type, bindings map[string]types.Type) types.Type {
	return resolveBoundPatternSeen(ctx, t, bindings, make(map[string]bool))
}

func resolveBoundPatternSeen(ctx *types.Context, t types.Type, bindings map[string]types.Type, seenNames map[string]bool) types.Type {
	return types.Substitute(ctx, t, func(current types.Type) types.Type {
		n, ok := isPatternVar(current)
		if !ok {
			return nil
		}
		bound, exists := bindings[n.Name]
		if !exists || seenNames[n.Name] {
			return nil
		}
		seenNames[n.Name] = true
		defer delete(seenNames, n.Name)
		return resolveBoundPatternSeen(ctx, bound, bindings, seenNames)
	}, types.SubstituteOptions{Edges: types.StructuralEdges})
}

func (a *Analyzer) registerGenericImpl(decl *ast.ImplDecl, pkg *hir.Package) {
	if !a.validateGenericParams(decl.TypeParams) {
		return
	}
	a.validateConstParamTypes(decl.TypeParams)
	seq := a.genericImplSeq
	a.genericImplSeq++
	pkgName := a.packagePath
	if pkgName == "" {
		pkgName = "<main>"
	}
	gi := &genericImpl{
		owner:    a,
		pkg:      pkg,
		decl:     decl,
		params:   decl.TypeParams,
		inherent: decl.Trait == nil,
		traitRef: decl.Trait,
		where:    decl.Where,
		uid:      fmt.Sprintf("%s#%d", pkgName, seq),
	}
	gi.subst = a.newPatternVars(decl.TypeParams, gi.uid)
	gi.patternNames = make(map[string]string, len(decl.TypeParams))
	for _, p := range decl.TypeParams {
		if n, ok := isPatternVar(gi.subst[p.Name.Text]); ok {
			gi.patternNames[n.Name] = p.Name.Text
		}
	}
	constParams := constParamsMap(decl.TypeParams)
	if decl.Trait != nil {
		if tmpl, matched := a.resolveGenericTraitTemplate(decl.Trait, true); matched {
			if tmpl == nil {
				return
			}
			gi.traitTmpl = tmpl
			if len(decl.Trait.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					decl.Trait.Position(), report.InvalidTypeArguments,
					"generic trait `%s` expects %d type argument(s), found %d", tmpl.name, len(tmpl.params), len(decl.Trait.Args),
				))
				return
			}
			for i, argExpr := range decl.Trait.Args {
				var param *ast.TypeParam
				if i < len(tmpl.params) {
					param = tmpl.params[i]
				}
				arg := a.buildTypePatternArg(argExpr, param, tmpl.owner, gi.subst, constParams)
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
	if !a.classifyGenericImplParams(gi) {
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
				"cannot implement foreign trait `%s` for foreign type `%s`", gi.traitName(), gi.displayTarget(),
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
					"conflicting implementation of trait `%s` for type `%s`", gi.traitName(), gi.displayTarget(),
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
					"type `%s` already has an inherent item named `%s`", gi.displayTarget(), conflict,
				).WithHelp("remove the duplicate or merge the inherent impl blocks"))
				return
			}
		} else if a.genericImplOverlapsGeneric(gi, other) {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.TraitImplConflict,
				"conflicting implementation of trait `%s` for type `%s`", gi.traitName(), gi.displayTarget(),
			).WithHelp("generic impls that may cover the same trait/type pair overlap; remove one or specialize explicitly"))
			return
		}
	}
	a.validateGenericImplItems(gi)
	a.genericImplStore.add(gi)
}

func (gi *genericImpl) displayTarget() string {
	if gi == nil {
		return "<nil>"
	}
	return formatGenericPatternType(gi.target, gi.patternNames)
}

func formatGenericPatternType(t types.Type, names map[string]string) string {
	return types.FormatType(t, types.FormatOptions{
		NominalName: func(nominal *types.Nominal) (string, bool) {
			if nominal == nil || nominal.PackagePath != implVarPackagePath {
				return "", false
			}
			if mapped, ok := names[nominal.Name]; ok {
				return mapped, true
			}
			return "", false
		},
		ArrayLengthParam: func(param string) string {
			if mapped, ok := names[param]; ok {
				return mapped
			}
			return param
		},
	})
}

func (a *Analyzer) registerGenericImplTemplates(pkg *hir.Package) {
	for _, decl := range a.pendingImpls {
		if decl == nil || len(decl.TypeParams) == 0 || a.implProcessed[decl] {
			continue
		}
		a.implProcessed[decl] = true
		if pkg == nil {
			pkg = a.pkg
		}
		if pkg == nil {
			continue
		}
		a.processImpl(decl, pkg)
	}
}

func (a *Analyzer) applyAllGenericMarkerInstancesPass() {
	if a == nil || a.genericImplStore == nil {
		return
	}
	templates := make([]*genericType, 0, len(a.genericTypeInstances))
	for tmpl := range a.genericTypeInstances {
		if tmpl != nil {
			templates = append(templates, tmpl)
		}
	}
	sort.Slice(templates, func(i, j int) bool {
		pi, pj := genericTypeTemplatePackagePath(templates[i]), genericTypeTemplatePackagePath(templates[j])
		if pi != pj {
			return pi < pj
		}
		return templates[i].name < templates[j].name
	})
	for _, tmpl := range templates {
		instances := a.genericTypeInstances[tmpl]
		if len(instances) == 0 {
			continue
		}
		keys := make([]string, 0, len(instances))
		for key := range instances {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		pos := reader.Position{}
		if tmpl.decl != nil {
			pos = tmpl.decl.Name.Pos
		}
		for _, key := range keys {
			nominal, ok := instances[key].(*types.Nominal)
			if !ok || nominal == nil {
				continue
			}
			a.applyGenericMarkerImpls(nominal, pos)
		}
	}
	// 非泛型具体目标不会经历泛型类型实例化事件，也需要在 marker 固定点中应用
	// 匹配的泛型 Copy/Drop impl（例如 impl<T> Drop for X）。
	a.applyGenericMarkerImplsToConcreteTargets()
}

type markerFixpointState struct {
	implInstances     int
	typeInstances     int
	fnInstances       int
	methodInstances   int
	traitInstances    int
	infoVersion       uint64
	pendingAssoc      int
	globalImpls       int
	globalMethods     int
	pkgImpls          int
	pkgMethods        int
	hiddenFunctions   int
	pendingMarkerWork int
}

func markerStateForAnalyzers(analyzers []*Analyzer) markerFixpointState {
	var state markerFixpointState
	for _, a := range analyzers {
		if a == nil {
			continue
		}
		for _, instances := range a.genericImplInstances {
			state.implInstances += len(instances)
		}
		for _, instances := range a.genericTypeInstances {
			state.typeInstances += len(instances)
		}
		for _, instances := range a.genericFnInstances {
			state.fnInstances += len(instances)
		}
		for _, instances := range a.genericMethodInstances {
			state.methodInstances += len(instances)
		}
		for _, instances := range a.genericTraitInstances {
			state.traitInstances += len(instances)
		}
		if a.typeCtx != nil && a.typeCtx.InfoVersion() > state.infoVersion {
			state.infoVersion = a.typeCtx.InfoVersion()
		}
		state.pendingAssoc += len(a.pendingAssocTypeChecks)
		state.globalImpls += len(a.globalImpls)
		state.globalMethods += len(a.globalMethods)
		if a.pkg != nil {
			state.pkgImpls += len(a.pkg.Impls)
			state.pkgMethods += len(a.pkg.Methods)
			state.hiddenFunctions += len(a.pkg.HiddenFunctions)
		}
		state.hiddenFunctions += len(a.hiddenFunctions)
		if a.genericImplStore != nil {
			state.pendingMarkerWork += len(a.genericImplStore.pendingMarkerWork)
		}
	}
	return state
}

const maxMarkerFixpointIterations = 64

// applyProjectMarkerFixpointWithLimit 在全部包体分析与跨包实例化完成后迭代应用
// Copy/Drop 泛型 impl marker 并处理排队的关联类型约束检查，直到所有 marker 状态、
// 实例/函数集合与待处理队列稳定。超过迭代上界时返回 false，由调用方报告内部错误。
func applyProjectMarkerFixpointWithLimit(analyzers []*Analyzer, maxIterations int) bool {
	if maxIterations <= 0 {
		maxIterations = 1
	}
	for iter := 0; iter < maxIterations; iter++ {
		before := markerStateForAnalyzers(analyzers)
		work := false
		for _, a := range analyzers {
			if a == nil {
				continue
			}
			if len(a.pendingAssocTypeChecks) > 0 {
				work = true
			}
			if a.genericImplStore == nil {
				continue
			}
			a.applyAllGenericMarkerInstancesPass()
		}
		for _, a := range analyzers {
			if a == nil || len(a.pendingAssocTypeChecks) == 0 {
				continue
			}
			work = true
			a.checkAssociatedTypeBounds()
		}
		after := markerStateForAnalyzers(analyzers)
		if after == before && !work {
			return true
		}
	}
	return false
}

// applyProjectMarkerFixpoint 执行生产迭代上界下的 marker 收敛；返回 false 表示
// 未收敛（调用方必须报告内部错误，不能静默继续）。
func applyProjectMarkerFixpoint(analyzers []*Analyzer) bool {
	return applyProjectMarkerFixpointWithLimit(analyzers, maxMarkerFixpointIterations)
}

func (a *Analyzer) applyAllGenericMarkerFixpoint() bool {
	return applyProjectMarkerFixpoint([]*Analyzer{a})
}

func (a *Analyzer) refreshGenericTypeMarkers() {
	for {
		changed := false
		for _, tmpl := range a.genericTypeOrder {
			instances := a.genericTypeInstances[tmpl]
			if len(instances) == 0 {
				continue
			}
			keys := make([]string, 0, len(instances))
			for key := range instances {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				if nominal, ok := instances[key].(*types.Nominal); ok && nominal != nil {
					before := a.typeCtx.NominalInfo(nominal).Copy
					a.applyGenericMarkerImpls(nominal, tmpl.decl.Name.Pos)
					if !before && a.typeCtx.NominalInfo(nominal).Copy {
						changed = true
					}
				}
			}
		}
		if !changed {
			return
		}
	}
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
	args, ok := extractGenericImplPatternArgs(a.typeCtx, gi, bindings)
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
		if ok, _, _ := a.checkGenericImplTemplateBounds(gi, subst, gi.decl.Target.Position(), false); !ok {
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
	if a.genericMethodStore == nil {
		return nil
	}
	for _, gm := range a.genericMethodStore.methods {
		if gm == nil || gm.trait != trait || gm.name != name || gm.selfType != nil || gm.decl == nil || len(gm.decl.TypeParams) == 0 {
			continue
		}
		if a.isValidationOnlyGenericMethodHidden(gm) {
			continue
		}
		return gm
	}
	return nil
}

type traitDefaultKey struct {
	trait *hir.Trait
	decl  *ast.FnDecl
}

type traitDeclStore struct {
	decls               map[*hir.TraitMethod]*ast.FnDecl
	substs              map[*hir.TraitMethod]map[string]types.Type
	traitDecls          map[*hir.Trait]*ast.TraitDecl
	traitParams         map[*hir.Trait][]*ast.TypeParam
	traitOwners         map[*hir.Trait]*Analyzer
	traitBounds         map[*hir.Trait]map[hir.TraitKey]bool
	traitAssumptions    map[*hir.Trait]*validationAssumptions
	functionAssumptions map[*hir.Function]*validationAssumptions
	defaultAnalyzed     map[traitDefaultKey]bool
	defaultValidated    map[traitDefaultKey]bool
	defaultQueue        []*defaultValidationTask
	defaultQueued       map[traitDefaultKey]bool
	validationActive    bool
}

func newTraitDeclStore() *traitDeclStore {
	return &traitDeclStore{
		decls:               make(map[*hir.TraitMethod]*ast.FnDecl),
		substs:              make(map[*hir.TraitMethod]map[string]types.Type),
		traitDecls:          make(map[*hir.Trait]*ast.TraitDecl),
		traitParams:         make(map[*hir.Trait][]*ast.TypeParam),
		traitOwners:         make(map[*hir.Trait]*Analyzer),
		traitBounds:         make(map[*hir.Trait]map[hir.TraitKey]bool),
		traitAssumptions:    make(map[*hir.Trait]*validationAssumptions),
		functionAssumptions: make(map[*hir.Function]*validationAssumptions),
		defaultAnalyzed:     make(map[traitDefaultKey]bool),
		defaultValidated:    make(map[traitDefaultKey]bool),
	}
}

func (a *Analyzer) markTraitDefaultAnalyzed(trait *hir.Trait, decl *ast.FnDecl) {
	if a == nil || a.traitDeclStore == nil || trait == nil || decl == nil {
		return
	}
	if a.traitDeclStore.defaultAnalyzed == nil {
		a.traitDeclStore.defaultAnalyzed = make(map[traitDefaultKey]bool)
	}
	a.traitDeclStore.defaultAnalyzed[traitDefaultKey{trait: trait, decl: decl}] = true
}

func (a *Analyzer) findTraitMethodDecl(tm *hir.TraitMethod) *ast.FnDecl {
	if tm == nil {
		return nil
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
	checker := requester
	if checker == nil {
		checker = owner
	}
	defer owner.bumpValidationState()
	key := scopedGenericInstanceKey(typeArgKey(args), effectiveValidationScope(owner, requester))
	subst := make(map[string]types.Type, len(gi.params))
	for i, p := range gi.params {
		subst[p.Name.Text] = args[i]
	}
	assumptionSig := validationAssumptionSignatureFor(owner, checker)
	if owner.genericImplInstances[gi] == nil {
		owner.genericImplInstances[gi] = make(map[string]*hir.TraitImpl)
	}
	if existing := owner.genericImplInstances[gi][key]; existing != nil {
		if !hasGenericAssumptionSignature(owner.genericImplAssumptionKeys, gi, key, assumptionSig) {
			okBounds, _, _ := checker.checkGenericImplTemplateBounds(gi, subst, pos, false)
			if !okBounds {
				return nil
			}
			setGenericAssumptionKey(owner.genericImplAssumptionKeys, gi, key, assumptionSig)
		}
		if !owner.inHypotheticalValidationContext() && !(requester != nil && requester.inHypotheticalValidationContext()) {
			if owner.isValidationOnlyImpl(existing) {
				owner.clearValidationImplMarker(existing)
			}
			for _, method := range existing.Methods {
				if method == nil {
					continue
				}
				if owner.isValidationOnlyMethod(method) {
					owner.clearValidationMethodMarker(method)
				}
				if method.Fn != nil && owner.isValidationActive(method.Fn) {
					owner.promoteValidationFunctionGraph(method.Fn)
				}
			}
		}
		return existing
	}
	probeArgs := false
	for _, arg := range args {
		if typeReferencesSyntheticProbe(arg) {
			probeArgs = true
			break
		}
	}
	if probeArgs {
		return &hir.TraitImpl{
			Pos:         gi.decl.Position(),
			TargetPos:   gi.decl.Target.Position(),
			PackagePath: owner.packagePath,
			SelfType:    gi.target,
			Methods:     make(map[string]*hir.Method),
			AssocTypes:  make(map[string]types.Type),
			AssocConsts: make(map[string]*hir.Const),
		}
	}
	env := owner.enterInstantiation(requester)
	defer env.restore()
	owner.typeSubst = subst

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
	success := false
	defer func() {
		if !success {
			delete(owner.genericImplInstances[gi], key)
		}
	}()
	owner.currentImpl = impl
	owner.currentTrait = trait
	owner.implSelf = target
	okTemplateBounds, bound, boundAssumptions := checker.checkGenericImplTemplateBounds(gi, subst, pos, false)
	if !okTemplateBounds {
		return nil
	}
	{
		marked := false
		if ok, scope := owner.validationProvenance(); ok {
			owner.markValidationImplAtScope(impl, scope)
			marked = true
		}
		if !marked && checker != nil {
			if ok, scope := checker.validationProvenance(); ok {
				owner.markValidationImplAtScope(impl, scope)
			}
		}
	}
	boundMap := make(map[hir.TraitKey]bool, len(bound))
	for k := range bound {
		boundMap[k] = true
	}
	if trait != nil {
		addTraitKeyClosure(boundMap, trait, owner.traitByKeyForProbe)
	}
	owner.boundTraits = boundMap
	// impl 体只继承模板自身约束与实现 trait 的上下文，不合并调用方假设。
	assumptions := boundAssumptions
	if trait != nil {
		assumptions = mergeValidationAssumptions(assumptions, owner.buildTraitAssumptions(trait, nil))
	}
	owner.typeAssumptions = assumptions
	if trait != nil && !gi.supertraitMissing {
		for _, parentKey := range trait.Supertraits {
			parent := owner.traitByKey(parentKey)
			if parent == nil {
				continue
			}
			if owner.findTraitImpl(parent, target) == nil {
				owner.reporter.Report(report.NewError(
					gi.decl.Target.Position(), report.MissingSupertraitImpl,
					"implementation of `%s` for `%s` requires parent trait `%s`",
					trait.Name, target, parent.Name,
				).WithHelp("implement `%s` for `%s` first", parent.Name, target))
			}
		}
	}
	owner.hasNewFunctions = true
	if owner.pkg != nil {
		owner.pkg.Impls = append(owner.pkg.Impls, impl)
	}
	owner.globalImpls = append(owner.globalImpls, impl)
	setGenericAssumptionKey(owner.genericImplAssumptionKeys, gi, key, assumptionSig)
	success = true
	type pendingImplBody struct {
		decl             *ast.FnDecl
		fn               *hir.Function
		subst            map[string]types.Type
		trait            *hir.Trait
		fromTraitDefault bool
	}
	var pendingBodies []pendingImplBody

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
				owner.registerGenericImplMethod(&genericMethod{
					owner: owner, pkg: owner.pkg, decl: it.Decl, name: nameTok.Text,
					selfType: target, inherent: true, receiver: receiverKindFromAST(it.Decl),
					baseSubst: copyTypeSubst(subst), implTemplate: gi, implArgs: append([]types.Type(nil), args...),
				}, impl)
				continue
			}
			fn, receiver := owner.analyzeImplFnSignature(nil, gi.decl, it.Decl, target)
			if fn == nil {
				continue
			}
			fn.DisplayName = "inherent " + target.String() + "::" + nameTok.Text
			methodWhere := owner.resolveWhereConstraints(it.Decl.Where)
			method := &hir.Method{
				Fn: fn, Name: nameTok.Text, NamePos: nameTok.Pos, SelfType: target,
				Receiver: receiver, Inherent: true, PackagePath: owner.packagePath,
				Where: methodWhere,
			}
			impl.Methods[nameTok.Text] = method
			owner.markValidationMethod(method)
			owner.registerHiddenFunction(fn)
			if owner.pkg != nil {
				owner.pkg.Methods = append(owner.pkg.Methods, method)
			}
			owner.globalMethods = append(owner.globalMethods, method)
			pendingBodies = append(pendingBodies, pendingImplBody{decl: it.Decl, fn: fn, subst: subst, trait: trait})
		}
		savedBodyAssumptions := owner.typeAssumptions
		for _, body := range pendingBodies {
			owner.typeSubst = body.subst
			bodyAssumptions := owner.implMethodBodyAssumptions(nil, impl, target, body.decl, body.decl.Name.Text, false, nil, nil)
			owner.typeAssumptions = mergeValidationAssumptions(savedBodyAssumptions, bodyAssumptions)
			body.fn.Body = owner.analyzeFunctionBody(body.decl, body.fn)
		}
		owner.typeAssumptions = savedBodyAssumptions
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
		assocDecl, declared := traitTypes[it.Name.Text]
		if !declared {
			continue
		}
		value := owner.resolveTypeExprAt(it.Value, typePosForbidden)
		if value == nil {
			continue
		}
		if types.Equal(value, types.UnitType) {
			owner.reporter.Report(report.NewError(
				it.Value.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type for the associated type"))
			continue
		}
		impl.AssocTypes[it.Name.Text] = value
		targetAnalyzer := requester
		if targetAnalyzer == nil {
			targetAnalyzer = owner
		}
		owner.queueAssocTypeCheck(targetAnalyzer, trait.Name, assocDecl, value, it.Value.Position(), owner.typeAssumptions)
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
				owner.registerGenericImplMethod(&genericMethod{
					owner: owner, pkg: owner.pkg, decl: it.Decl, name: nameTok.Text,
					selfType: target, trait: trait, traitKey: trait.Key(), impl: impl,
					receiver: receiver, baseSubst: copyTypeSubst(subst),
					implTemplate: gi, implArgs: append([]types.Type(nil), args...),
				}, impl)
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
			methodWhere := owner.resolveWhereConstraints(it.Decl.Where)
			method := &hir.Method{
				Fn: fn, Name: nameTok.Text, NamePos: nameTok.Pos, SelfType: target,
				Trait: trait.Key(), Receiver: receiver, PackagePath: owner.packagePath,
				Where: methodWhere,
			}
			impl.Methods[nameTok.Text] = method
			owner.markValidationMethod(method)
			owner.registerHiddenFunction(fn)
			if owner.pkg != nil {
				owner.pkg.Methods = append(owner.pkg.Methods, method)
			}
			owner.globalMethods = append(owner.globalMethods, method)
			pendingBodies = append(pendingBodies, pendingImplBody{decl: it.Decl, fn: fn, subst: subst})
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
			owner.registerGenericImplMethod(&genericMethod{
				owner: gmTrait.owner, pkg: gmTrait.pkg, decl: gmTrait.decl, name: tm.Fn.Name,
				selfType: target, trait: trait, traitKey: trait.Key(), impl: impl,
				receiver: tm.Receiver, baseSubst: copyTypeSubst(gmTrait.baseSubst), defaultBody: true,
				implTemplate: gi, implArgs: append([]types.Type(nil), args...),
			}, impl)
			continue
		}
		if impl.Methods[tm.Fn.Name] != nil {
			continue
		}
		methodDecl := a.findTraitMethodDecl(tm)
		if methodDecl == nil {
			continue
		}
		bodySubst := subst
		if traitSubst := a.traitMethodSubstitution(tm); traitSubst != nil {
			bodySubst = traitSubst
		}
		owner.typeSubst = bodySubst
		fn, receiver := owner.analyzeImplFnSignature(trait, gi.decl, methodDecl, target)
		if fn == nil {
			continue
		}
		fn.DisplayName = trait.Name + "::" + tm.Fn.Name + " for " + target.String()
		method := &hir.Method{
			Fn: fn, Name: tm.Fn.Name, NamePos: tm.Fn.NamePos, SelfType: target,
			Trait: trait.Key(), Receiver: receiver, PackagePath: owner.packagePath,
		}
		impl.Methods[tm.Fn.Name] = method
		owner.markValidationMethod(method)
		owner.registerHiddenFunction(fn)
		if owner.pkg != nil {
			owner.pkg.Methods = append(owner.pkg.Methods, method)
		}
		owner.globalMethods = append(owner.globalMethods, method)
		pendingBodies = append(pendingBodies, pendingImplBody{
			decl: methodDecl, fn: fn, subst: bodySubst, trait: trait, fromTraitDefault: true,
		})
	}
	savedBodyAssumptions := owner.typeAssumptions
	for _, body := range pendingBodies {
		if body.fromTraitDefault {
			owner.markTraitDefaultAnalyzed(body.trait, body.decl)
		}
		owner.typeSubst = body.subst
		methodName := body.decl.Name.Text
		bodyTrait := body.trait
		if bodyTrait == nil {
			bodyTrait = trait
		}
		bodyAssumptions := owner.implMethodBodyAssumptions(bodyTrait, impl, target, body.decl, methodName, body.fromTraitDefault, owner.concreteImplWhere[impl], nil)
		owner.typeAssumptions = mergeValidationAssumptions(savedBodyAssumptions, bodyAssumptions)
		body.fn.Body = owner.analyzeFunctionBody(body.decl, body.fn)
	}
	owner.typeAssumptions = savedBodyAssumptions
	return impl
}

// registerGenericImplMethod 登记泛型 impl 实例上的泛型方法模板，并记录所属
// impl 模板/实参与验证期标记，供查找与实例化时复核以及收尾裁剪。
func (a *Analyzer) registerGenericImplMethod(gm *genericMethod, impl *hir.TraitImpl) {
	if a == nil || gm == nil {
		return
	}
	if a.genericMethodStore == nil {
		return
	}
	a.genericMethodStore.add(gm)
	if impl != nil && a.isValidationOnlyImpl(impl) && a.genericImplStore != nil {
		if a.genericImplStore.validationGenericMethods == nil {
			a.genericImplStore.validationGenericMethods = make(map[*genericMethod]bool)
		}
		if a.genericImplStore.validationGenericMethodScopes == nil {
			a.genericImplStore.validationGenericMethodScopes = make(map[*genericMethod]uint64)
		}
		a.genericImplStore.validationGenericMethods[gm] = true
		scope := a.currentValidationScopeID()
		if scope == 0 && a.genericImplStore.validationImplScopes != nil {
			scope = a.genericImplStore.validationImplScopes[impl]
		}
		a.genericImplStore.validationGenericMethodScopes[gm] = scope
	}
}

func (a *Analyzer) matchGenericInherentImpl(gi *genericImpl, selfType types.Type) ([]types.Type, bool) {
	if gi == nil || !gi.inherent || selfType == nil {
		return nil, false
	}
	bindings := make(map[string]types.Type)
	if !unifyTypePatterns(a.typeCtx, gi.target, selfType, bindings) {
		return nil, false
	}
	args, ok := extractGenericImplPatternArgs(a.typeCtx, gi, bindings)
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
		if ok, _, _ := a.checkGenericImplTemplateBounds(gi, subst, gi.decl.Target.Position(), false); !ok {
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
		if ok, _, _ := a.checkGenericImplTemplateBounds(gi, subst, gi.decl.Target.Position(), false); !ok {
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
	args, ok := extractGenericImplPatternArgs(a.typeCtx, gi, bindings)
	if !ok {
		return nil, false
	}
	return args, true
}

// markerApplicationProvisional 报告当前是否处于验证/探针上下文：此时由泛型 impl
// 推导出的 Copy/Drop 结论只在该上下文成立，不得写入全局类型属性或生成全局可见的
// impl。来自验证作用域的假设即使脱离该作用域执行也保持临时性。
func (a *Analyzer) markerApplicationProvisional() bool {
	if a == nil {
		return true
	}
	if a.inHypotheticalValidationContext() {
		return true
	}
	if a.genericImplStore != nil {
		if a.genericImplStore.probeMode {
			return true
		}
		if a.genericImplStore.copyProbeTraits != nil || a.genericImplStore.probeTraits != nil {
			return true
		}
	}
	if a.inCopyProbeMode() || a.inGenericCopyValidation {
		return true
	}
	return false
}

// applyGenericMarkerImpls 在泛型类型实例化后应用匹配的 Copy/Drop 泛型 impl。
// 嵌套实例化（例如 Drop impl 方法体创建另一泛型类型）不会丢弃 marker 工作，
// 而是排队到当前处理循环中继续应用。
func (a *Analyzer) applyGenericMarkerImpls(nominal *types.Nominal, pos reader.Position) {
	if a == nil || nominal == nil || a.genericImplStore == nil {
		return
	}
	if a.genericImplStore.probeMode || a.markerApplicationProvisional() {
		return
	}
	store := a.genericImplStore
	if store.markerProcessing {
		store.pendingMarkerWork = append(store.pendingMarkerWork, markerWork{analyzer: a, nominal: nominal, pos: pos})
		return
	}
	store.markerProcessing = true
	defer func() { store.markerProcessing = false }()
	queue := []markerWork{{analyzer: a, nominal: nominal, pos: pos}}
	seen := make(map[*types.Nominal]bool)
	for len(queue) > 0 {
		work := queue[0]
		queue = queue[1:]
		if work.analyzer == nil || work.nominal == nil || seen[work.nominal] {
			continue
		}
		seen[work.nominal] = true
		work.analyzer.applyGenericMarkerImplsNow(work.nominal, work.pos)
		if len(store.pendingMarkerWork) > 0 {
			queue = append(queue, store.pendingMarkerWork...)
			store.pendingMarkerWork = nil
		}
	}
}

func (a *Analyzer) applyGenericMarkerImplsNow(nominal *types.Nominal, pos reader.Position) {
	a.applyGenericMarkerImplsForNominal(nominal, pos, true)
}

func (a *Analyzer) applyGenericMarkerImplsForNominal(nominal *types.Nominal, pos reader.Position, includeDrop bool) {
	if a == nil || nominal == nil || a.genericImplStore == nil {
		return
	}
	if typeContainsAbstractSelf(nominal) || typeReferencesSyntheticProbe(nominal) || patternContainsVar(nominal, nil) {
		return
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.trait == nil || gi.copyRejected {
			continue
		}
		isCopy := isCopyTrait(gi.trait.Key())
		isDrop := isDropTrait(gi.trait.Key())
		if !isCopy && !isDrop {
			continue
		}
		if isCopy && !gi.copyAccepted {
			continue
		}
		if isDrop && !includeDrop {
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
		if ok, _, _ := a.checkGenericImplTemplateBounds(gi, subst, pos, false); !ok {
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
			owner := gi.owner
			if owner == nil {
				owner = a
			}
			owner.instantiateGenericImpl(gi, args, a, pos)
		}
	}
}

// applyAcceptedGenericCopyMarkers 在具体 Copy 接纳清除本包 marker 之后，重新把已接受
// 的泛型 Copy impl 应用到非泛型目标及泛型类型实例，且不触发 Drop 物化。求解期间的
// 具体 impl 阻断仍由调用方的 concreteImplAdmissionActive 生效，避免循环证明。
func (a *Analyzer) applyAcceptedGenericCopyMarkers() {
	if a == nil || a.genericImplStore == nil {
		return
	}
	if a.genericImplStore.probeMode || a.markerApplicationProvisional() {
		return
	}
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.trait == nil || gi.copyRejected || !gi.copyAccepted || !isCopyTrait(gi.trait.Key()) {
			continue
		}
		a.applyConcreteGenericCopyMarker(gi)
	}
	templates := make([]*genericType, 0, len(a.genericTypeInstances))
	for tmpl := range a.genericTypeInstances {
		if tmpl != nil {
			templates = append(templates, tmpl)
		}
	}
	sort.Slice(templates, func(i, j int) bool {
		pi, pj := genericTypeTemplatePackagePath(templates[i]), genericTypeTemplatePackagePath(templates[j])
		if pi != pj {
			return pi < pj
		}
		return templates[i].name < templates[j].name
	})
	for _, tmpl := range templates {
		instances := a.genericTypeInstances[tmpl]
		if len(instances) == 0 {
			continue
		}
		keys := make([]string, 0, len(instances))
		for key := range instances {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		pos := reader.Position{}
		if tmpl.decl != nil {
			pos = tmpl.decl.Name.Pos
		}
		for _, key := range keys {
			if nominal, ok := instances[key].(*types.Nominal); ok && nominal != nil {
				a.applyGenericMarkerImplsForNominal(nominal, pos, false)
			}
		}
	}
}

// applyGenericMarkerImplsToConcreteTargets 为本包非泛型具体名义类型应用匹配的
// 泛型 Copy/Drop impl。该阶段不在验证作用域内，并在检查边界时继续屏蔽未接纳的
// 具体 impl，避免无效 impl 充当泛型 marker 的见证或验证结论泄漏到真实 HIR。
func (a *Analyzer) applyGenericMarkerImplsToConcreteTargets() {
	if a == nil || a.genericImplStore == nil {
		return
	}
	if a.genericImplStore.probeMode || a.markerApplicationProvisional() {
		return
	}
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	savedActive := a.concreteImplAdmissionActive
	a.concreteImplAdmissionActive = true
	defer func() { a.concreteImplAdmissionActive = savedActive }()
	for _, sym := range a.typeOrder {
		if sym == nil || sym.nominal == nil || sym.decl == nil {
			continue
		}
		a.applyGenericMarkerImpls(sym.nominal, sym.decl.Name.Pos)
	}
}

func (a *Analyzer) templateGenericSupertraits(gi *genericImpl) []*hir.Trait {
	if gi == nil || gi.inherent {
		return nil
	}
	if gi.traitTmpl != nil {
		tmpl := gi.traitTmpl
		if tmpl.builtin || tmpl.decl == nil || tmpl.owner == nil {
			return nil
		}
		owner := tmpl.owner
		subst := make(map[string]types.Type, len(tmpl.params))
		for i, p := range tmpl.params {
			if i < len(gi.traitArgs) {
				subst[p.Name.Text] = gi.traitArgs[i]
			}
		}
		restoreSubst := owner.swapTypeResolution(subst, a.validationTraitContext(gi), a.validationTraitImpl(gi), gi.target)
		defer restoreSubst()
		var result []*hir.Trait
		for _, ref := range tmpl.decl.Supertraits {
			if ref == nil {
				continue
			}
			if parentTmpl, _ := a.resolveGenericTraitTemplate(ref, false); parentTmpl != nil && !parentTmpl.builtin {
				args, ok := owner.resolveGenericArgs(parentTmpl.owner, parentTmpl.params, ref.Args)
				if !ok {
					continue
				}
				result = append(result, &hir.Trait{
					PackagePath: parentTmpl.packagePath,
					Name:        parentTmpl.name,
					TypeArgs:    typeArgKey(args),
					GenericArgs: args,
				})
				continue
			}
			if parent := owner.resolveTraitRef(ref); parent != nil {
				result = append(result, parent)
			}
		}
		return result
	}
	if gi.trait != nil {
		trait := a.traitByKey(gi.trait.Key())
		if trait == nil {
			trait = gi.trait
		}
		var result []*hir.Trait
		for _, key := range trait.Supertraits {
			if parent := a.traitByKey(key); parent != nil {
				result = append(result, parent)
			}
		}
		return result
	}
	return nil
}

func (a *Analyzer) concreteImplMatchesTrait(impl *hir.TraitImpl, parent *hir.Trait, bindings map[string]types.Type) bool {
	if impl == nil || parent == nil {
		return false
	}
	if len(parent.GenericArgs) == 0 && parent.TypeArgs == "" {
		return impl.Trait == parent.Key()
	}
	trait := a.traitByKey(impl.Trait)
	if trait == nil || trait.PackagePath != parent.PackagePath || trait.Name != parent.Name {
		return false
	}
	if len(trait.GenericArgs) != len(parent.GenericArgs) {
		return false
	}
	for i, arg := range parent.GenericArgs {
		if !unifyTypePatterns(a.typeCtx, arg, trait.GenericArgs[i], bindings) {
			return false
		}
	}
	return true
}

func (a *Analyzer) genericImplMatchesTraitPattern(gi *genericImpl, trait *hir.Trait, bindings map[string]types.Type) bool {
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
		for i, arg := range gi.traitArgs {
			if !unifyTypePatterns(a.typeCtx, arg, trait.GenericArgs[i], bindings) {
				return false
			}
		}
		return true
	}
	if len(trait.GenericArgs) != 0 || trait.TypeArgs != "" {
		return false
	}
	return gi.trait != nil && gi.trait.Key() == trait.Key()
}

func (a *Analyzer) substituteGenericTargetProbes(gi *genericImpl, target types.Type, probes map[string]types.Type) types.Type {
	substituted := substituteCopyPatternProxies(a.typeCtx, target, probes)
	if substituted == nil || gi == nil {
		return substituted
	}
	constProbes := make(map[string]types.Type)
	for _, p := range gi.params {
		if p == nil || !p.IsConst {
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
		if probe, ok := probes[pn.Name]; ok {
			constProbes[p.Name.Text] = probe
		}
	}
	if len(constProbes) == 0 {
		return substituted
	}
	return types.Substitute(a.typeCtx, substituted, func(cur types.Type) types.Type {
		ap, ok := cur.(*types.ArrayPattern)
		if !ok || ap == nil {
			return nil
		}
		probe, ok := constProbes[ap.LengthParam]
		if !ok {
			return nil
		}
		arg, ok := probe.(*types.ConstArg)
		if !ok {
			return nil
		}
		if arg.Value.Kind == types.ConstSymbolic {
			// 符号 const 长度保持为带探针标记的 ArrayPattern，不能折叠成任何具体长度。
			return a.typeCtx.ArrayPattern(arg.Value.Str, ap.LengthType, ap.Elem)
		}
		return a.typeCtx.Array(arg.Value.Int, ap.Elem)
	}, types.SubstituteOptions{Edges: types.StructuralEdges})
}

func (a *Analyzer) genericImplHasSupertraitImpl(gi *genericImpl, parent *hir.Trait) bool {
	if gi == nil || parent == nil || a.genericImplStore == nil {
		return false
	}
	store := a.genericImplStore
	savedProbeTraits := store.probeTraits
	savedProbeScope := store.probeTraitsScope
	store.probeTraits = make(map[hir.TraitKey]*hir.Trait)
	store.probeTraitsScope = store.newProbeScope()
	defer func() {
		store.probeTraits = savedProbeTraits
		store.probeTraitsScope = savedProbeScope
	}()
	probes, synthetic := a.buildGenericImplAssocProbes(gi)
	if len(synthetic) > 0 {
		a.globalImpls = append(a.globalImpls, synthetic...)
		defer a.removeSyntheticTraitImpls(synthetic)
	}
	probedTarget := a.substituteGenericTargetProbes(gi, gi.target, probes)
	probedParent := a.substituteTraitPatternProxies(a.typeCtx, parent, probes)
	if probedTarget == nil || probedParent == nil {
		return false
	}
	return a.typeImplementsTrait(probedParent, probedTarget)
}

// buildGenericImplAssocProbes 为泛型 impl 的每个类型参数构造唯一探针，并把参数上
// 声明的 trait 约束登记为探针的临时实现；这样关联类型约束中的模式变量既能被
// 视为满足已声明约束，也能用于匹配 blanket 泛型 impl。
func (a *Analyzer) buildGenericImplAssocProbes(gi *genericImpl) (map[string]types.Type, []*hir.TraitImpl) {
	if gi == nil || gi.owner == nil {
		return nil, nil
	}
	probes := make(map[string]types.Type, len(gi.params))
	probeByParam := make(map[int]*types.Nominal, len(gi.params))
	probeSubst := make(map[string]types.Type, len(gi.params))
	for i, p := range gi.params {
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
		if p.IsConst {
			declared := gi.owner.constParamType(p)
			if declared == nil {
				declared = types.Usize
			}
			probe := constProbeArg(declared, gi.uid+":"+p.Name.Text)
			probes[pn.Name] = probe
			probeSubst[p.Name.Text] = probe
			continue
		}
		name := fmt.Sprintf("%s:%s:%d", implAssocProbePackagePath, gi.uid, i)
		probe := a.typeCtx.Nominal(types.NominalKey{PackagePath: implAssocProbePackagePath, Name: name})
		a.typeCtx.SetNominalInfo(probe, types.NominalInfo{})
		if a.genericImplStore != nil {
			if a.genericImplStore.probeNominals == nil {
				a.genericImplStore.probeNominals = make(map[*types.Nominal]bool)
			}
			a.genericImplStore.probeNominals[probe] = true
		}
		probes[pn.Name] = probe
		probeByParam[i] = probe
		probeSubst[p.Name.Text] = probe
	}
	if len(probes) == 0 {
		return probes, nil
	}

	owner := gi.owner
	restoreContext := owner.swapTypeResolution(probeSubst, a.validationTraitContext(gi), a.validationTraitImpl(gi), gi.target)
	restoreReporter := owner.swapReporter(report.NewReporter())
	defer restoreReporter()
	defer restoreContext()

	var synthetic []*hir.TraitImpl
	seenImpl := make(map[string]bool)
	addSynthetic := func(selfType types.Type, refs []*ast.TraitRef) {
		if selfType == nil {
			return
		}
		probeNom, _ := selfType.(*types.Nominal)
		if probeNom != nil && probeNom.PackagePath != implAssocProbePackagePath {
			probeNom = nil
		}
		for _, ref := range refs {
			if ref == nil {
				continue
			}
			trait := a.probeResolveTraitRef(gi, ref, probeSubst)
			if trait == nil {
				continue
			}
			if probeNom != nil && (isCopyTrait(trait.Key()) || a.traitIsOrExtendsCopy(trait)) {
				info := a.typeCtx.NominalInfo(probeNom)
				if !info.Copy {
					info.Copy = true
					a.typeCtx.SetNominalInfo(probeNom, info)
				}
			}
			if isCopyTrait(trait.Key()) && probeNom != nil {
				continue
			}
			key := trait.Key().String() + "|" + types.Key(selfType)
			if seenImpl[key] {
				continue
			}
			seenImpl[key] = true
			synthetic = append(synthetic, &hir.TraitImpl{
				PackagePath: implAssocProbePackagePath,
				Trait:       trait.Key(),
				SelfType:    selfType,
			})
		}
	}
	for i, p := range gi.params {
		probe := probeByParam[i]
		if probe == nil || p == nil {
			continue
		}
		addSynthetic(probe, p.Bounds)
	}
	// 复合 where 约束（如 `Marker: Need<Option<T>>`、`Box<T>: Show`）同样作为
	// 探针假设，替换模式变量为对应探针后再登记合成实现。
	for _, constraint := range gi.where {
		if constraint == nil || constraint.Type == nil {
			continue
		}
		patternSelf := owner.buildTypePatternQuiet(gi, constraint.Type)
		if patternSelf == nil {
			continue
		}
		probedSelf := substituteCopyPatternProxies(a.typeCtx, patternSelf, probes)
		if probedSelf == nil {
			continue
		}
		addSynthetic(probedSelf, constraint.Bounds)
	}
	return probes, synthetic
}

func typeReferencesSyntheticProbe(t types.Type) bool {
	return types.ContainsType(t, types.StructuralEdges, func(current types.Type) bool {
		switch x := current.(type) {
		case *types.Nominal:
			return x != nil && isSyntheticProbePackage(x.PackagePath)
		case *types.ConstArg:
			return x != nil && x.Value.Kind == types.ConstSymbolic
		case *types.ArrayPattern:
			return x != nil && isSymbolicConstProbeMarker(x.LengthParam)
		default:
			return false
		}
	})
}

func (a *Analyzer) removeSyntheticTraitImpls(impls []*hir.TraitImpl) {
	drop := make(map[*hir.TraitImpl]bool, len(impls))
	for _, impl := range impls {
		if impl != nil {
			drop[impl] = true
		}
	}
	isProbeImpl := func(impl *hir.TraitImpl) bool {
		if impl == nil {
			return false
		}
		if drop[impl] {
			return true
		}
		if keyReferencesSyntheticProbe(impl.Trait.TypeArgs) {
			return true
		}
		return typeReferencesSyntheticProbe(impl.SelfType)
	}
	filtered := a.globalImpls[:0]
	for _, impl := range a.globalImpls {
		if isProbeImpl(impl) {
			continue
		}
		filtered = append(filtered, impl)
	}
	a.globalImpls = filtered
	if a.pkg != nil {
		pkgImpls := a.pkg.Impls[:0]
		for _, impl := range a.pkg.Impls {
			if isProbeImpl(impl) {
				continue
			}
			pkgImpls = append(pkgImpls, impl)
		}
		a.pkg.Impls = pkgImpls
	}
	if a.genericImplStore != nil && a.genericImplStore.probeTraits != nil {
		clear(a.genericImplStore.probeTraits)
	}
}

func (a *Analyzer) substituteTraitPatternProxies(ctx *types.Context, trait *hir.Trait, proxies map[string]types.Type) *hir.Trait {
	return a.substituteTraitPatternProxiesVisited(ctx, trait, proxies, make(map[hir.TraitKey]bool))
}

func (a *Analyzer) substituteTraitPatternProxiesVisited(ctx *types.Context, trait *hir.Trait, proxies map[string]types.Type, visiting map[hir.TraitKey]bool) *hir.Trait {
	if trait == nil {
		return nil
	}
	key := trait.Key()
	if visiting[key] {
		return trait
	}
	visiting[key] = true
	defer delete(visiting, key)
	args := trait.GenericArgs
	argsChanged := false
	if len(args) > 0 && len(proxies) > 0 {
		substituted := make([]types.Type, len(args))
		for i, arg := range args {
			substituted[i] = substituteCopyPatternProxies(ctx, arg, proxies)
			if substituted[i] != arg {
				argsChanged = true
			}
		}
		if argsChanged {
			args = substituted
		}
	}
	var supertraits []hir.TraitKey
	superChanged := false
	for _, parentKey := range trait.Supertraits {
		parent := a.traitByKeyForProbe(parentKey)
		if parent == nil {
			supertraits = append(supertraits, parentKey)
			continue
		}
		sub := a.substituteTraitPatternProxiesVisited(ctx, parent, proxies, visiting)
		if sub != nil && sub != parent {
			a.registerProbeTrait(sub)
			supertraits = append(supertraits, sub.Key())
			superChanged = true
		} else {
			supertraits = append(supertraits, parentKey)
		}
	}
	if !argsChanged && !superChanged {
		return trait
	}
	cp := *trait
	if argsChanged {
		cp.GenericArgs = args
		cp.TypeArgs = typeArgKey(args)
	}
	if superChanged {
		cp.Supertraits = supertraits
	}
	result := &cp
	if argsChanged {
		a.registerProbeTrait(result)
	}
	return result
}

func (a *Analyzer) checkGenericImplAssocBounds() {
	if a.genericImplStore == nil {
		return
	}
	savedProbeMode := a.genericImplStore.probeMode
	a.genericImplStore.probeMode = true
	defer func() { a.genericImplStore.probeMode = savedProbeMode }()
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.owner != a || (gi.trait == nil && gi.traitTmpl == nil) {
			continue
		}
		a.checkGenericImplAssocBoundsForImpl(gi)
	}
}

func (a *Analyzer) checkGenericImplAssocBoundsForImpl(gi *genericImpl) {
	savedProbeTraits := a.genericImplStore.probeTraits
	savedProbeTraitsScope := a.genericImplStore.probeTraitsScope
	a.genericImplStore.probeTraits = make(map[hir.TraitKey]*hir.Trait)
	a.genericImplStore.probeTraitsScope = a.genericImplStore.newProbeScope()
	defer func() {
		a.genericImplStore.probeTraits = savedProbeTraits
		a.genericImplStore.probeTraitsScope = savedProbeTraitsScope
	}()
	assocBy := a.genericImplAssocBounds(gi)
	if len(assocBy) == 0 {
		return
	}
	probes, synthetic := a.buildGenericImplAssocProbes(gi)
	if len(synthetic) > 0 {
		a.globalImpls = append(a.globalImpls, synthetic...)
	}
	restoreCtx := a.swapTypeResolution(gi.subst, a.validationTraitContext(gi), a.validationTraitImpl(gi), gi.target)
	defer restoreCtx()
	for _, item := range gi.decl.Items {
		it, ok := item.(*ast.ImplAssocType)
		if !ok {
			continue
		}
		bounds := assocBy[it.Name.Text]
		if len(bounds) == 0 || it.Value == nil {
			continue
		}
		value := a.buildTypePatternQuiet(gi, it.Value)
		if value == nil {
			continue
		}
		display := formatGenericPatternType(value, gi.patternNames)
		probedValue := substituteCopyPatternProxies(a.typeCtx, value, probes)
		for _, boundKey := range bounds {
			bound := a.traitByKey(boundKey)
			if bound == nil {
				bound = a.traitByKeyForProbe(boundKey)
			}
			if bound == nil {
				continue
			}
			bound = a.substituteTraitPatternProxies(a.typeCtx, bound, probes)
			if a.typeImplementsTrait(bound, probedValue) {
				continue
			}
			a.reporter.Report(report.NewError(
				it.Value.Position(), report.MissingTraitImpl,
				"type `%s` does not implement trait `%s` required by associated type `%s`",
				display, bound.Name, it.Name.Text,
			).WithHelp("implement `%s` for `%s` or change the associated type", bound.Name, display))
		}
	}
	a.removeSyntheticTraitImpls(synthetic)
}

// buildTypePatternWithVarsQuiet 在安静报告器下以显式变量表构造模式类型，
// 供复用 trait 模板参数/impl 模式变量的 where 约束静态检查使用。
func (a *Analyzer) buildTypePatternWithVarsQuiet(expr ast.TypeExpr, vars map[string]types.Type, params []*ast.TypeParam) types.Type {
	if a == nil || expr == nil {
		return nil
	}
	restore := a.swapReporter(report.NewReporter())
	defer restore()
	return a.buildTypePattern(expr, vars, constParamsMap(params))
}

func (a *Analyzer) traitWhereConstraintsForImpl(trait *hir.Trait, self types.Type, impl *hir.TraitImpl) []hir.TraitConstraint {
	if a == nil || trait == nil || a.traitDeclStore == nil {
		return nil
	}
	decl := a.traitDeclStore.traitDecls[trait]
	if decl == nil || len(decl.Where) == 0 {
		return nil
	}
	owner := a.traitDeclStore.traitOwners[trait]
	if owner == nil {
		owner = a
	}
	params := a.traitDeclStore.traitParams[trait]
	subst := make(map[string]types.Type, len(params))
	for i, p := range params {
		if p != nil && i < len(trait.GenericArgs) {
			subst[p.Name.Text] = trait.GenericArgs[i]
		}
	}
	restore := owner.swapTypeResolution(subst, trait, impl, self)
	defer restore()
	restoreReporter := owner.swapReporter(report.NewReporter())
	defer restoreReporter()
	return owner.resolveWhereConstraints(decl.Where)
}

func (a *Analyzer) checkImplTraitWhere() {
	if a == nil || len(a.pendingSupertraitChecks) == 0 {
		return
	}
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	// 具体 impl 的 trait where 前置条件必须按最终接纳集合检查，未接纳的具体 impl
	// 不能作为循环依赖的见证。
	savedActive := a.concreteImplAdmissionActive
	a.concreteImplAdmissionActive = true
	defer func() { a.concreteImplAdmissionActive = savedActive }()
	for _, impl := range a.pendingSupertraitChecks {
		if impl == nil {
			continue
		}
		trait := a.traitByKey(impl.Trait)
		if trait == nil {
			continue
		}
		for _, constraint := range a.traitWhereConstraintsForImpl(trait, impl.SelfType, impl) {
			if constraint.Type == nil {
				continue
			}
			for _, boundKey := range constraint.Bounds {
				bound := a.traitByKey(boundKey)
				if bound == nil {
					bound = builtinTraitFallback(boundKey)
				}
				if bound == nil {
					continue
				}
				if a.typeImplementsTrait(bound, constraint.Type) {
					continue
				}
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.MissingTraitImpl,
					"implementation of trait `%s` for `%s` requires where constraint `%s` to implement trait `%s`",
					trait.Name, impl.SelfType, constraint.Type, bound.Name,
				).WithHelp("implement `%s` for `%s` or add the required where bound to the impl",
					bound.Name, constraint.Type))
			}
		}
	}
}

func (a *Analyzer) checkGenericImplTraitWhere() {
	if a == nil || a.genericImplStore == nil {
		return
	}
	savedProbeMode := a.genericImplStore.probeMode
	a.genericImplStore.probeMode = true
	defer func() { a.genericImplStore.probeMode = savedProbeMode }()
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent || gi.owner != a {
			continue
		}
		var decl *ast.TraitDecl
		var params []*ast.TypeParam
		var owner *Analyzer
		var trait *hir.Trait
		if gi.traitTmpl != nil {
			if gi.traitTmpl.builtin {
				continue
			}
			decl = gi.traitTmpl.decl
			params = gi.traitTmpl.params
			owner = gi.traitTmpl.owner
			trait = a.validationTraitContext(gi)
		} else if gi.trait != nil {
			if a.traitDeclStore == nil {
				continue
			}
			decl = a.traitDeclStore.traitDecls[gi.trait]
			params = a.traitDeclStore.traitParams[gi.trait]
			owner = a.traitDeclStore.traitOwners[gi.trait]
			trait = gi.trait
		}
		if decl == nil || len(decl.Where) == 0 || owner == nil {
			continue
		}
		a.checkGenericImplTraitWhereFor(gi, decl, params, owner, trait)
	}
}

// resolveTraitRefPattern 在 trait 声明包上下文中以模式变量替换解析 trait 引用，
// 构造模式泛型 trait 视图而不实例化真实泛型 trait 或对模式变量校验类型参数约束。
func (a *Analyzer) resolveTraitRefPattern(owner *Analyzer, ref *ast.TraitRef, vars map[string]types.Type, constParams map[string]*ast.TypeParam, params []*ast.TypeParam) *hir.Trait {
	if owner == nil || ref == nil {
		return nil
	}
	reporting := *owner
	reporting.reporter = a.reporter
	tmpl, matched := reporting.resolveGenericTraitTemplate(ref, true)
	if !matched {
		// 保留非泛型 trait 引用原有的 unknown/private/arity 诊断。
		return reporting.resolveTraitRef(ref)
	}
	if tmpl == nil {
		// 私有泛型 trait 已由 resolveGenericTraitTemplate 报告。
		return nil
	}
	if len(ref.Args) != len(tmpl.params) {
		name := ref.Segments[len(ref.Segments)-1].Text
		a.reporter.Report(report.NewError(
			ref.Position(), report.InvalidTypeArguments,
			"generic trait `%s` expects %d type argument(s), found %d",
			name, len(tmpl.params), len(ref.Args),
		).WithHelp("provide exactly %d type argument(s)", len(tmpl.params)))
		return nil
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
	if tmpl.builtin {
		return prelude.BuiltinGenericTrait(tmpl.name, args)
	}
	return a.probeTraitForGenericTemplate(tmpl, args, nil)
}

func (a *Analyzer) checkGenericImplTraitWhereFor(gi *genericImpl, decl *ast.TraitDecl, params []*ast.TypeParam, owner *Analyzer, trait *hir.Trait) {
	if gi == nil || owner == nil || a.genericImplStore == nil {
		return
	}
	savedProbeTraits := a.genericImplStore.probeTraits
	savedProbeTraitsScope := a.genericImplStore.probeTraitsScope
	a.genericImplStore.probeTraits = make(map[hir.TraitKey]*hir.Trait)
	a.genericImplStore.probeTraitsScope = a.genericImplStore.newProbeScope()
	defer func() {
		a.genericImplStore.probeTraits = savedProbeTraits
		a.genericImplStore.probeTraitsScope = savedProbeTraitsScope
	}()
	probes, synthetic := a.buildGenericImplAssocProbes(gi)
	if len(synthetic) > 0 {
		a.globalImpls = append(a.globalImpls, synthetic...)
		defer func() { a.removeSyntheticTraitImpls(synthetic) }()
	}
	traitSubst := make(map[string]types.Type, len(params))
	for i, p := range params {
		if p != nil && i < len(gi.traitArgs) {
			traitSubst[p.Name.Text] = gi.traitArgs[i]
		}
	}
	// 统一在 trait 声明包上下文解析 trait 的 where 类型/约束，避免用 impl 包
	// 上下文解析导致跨包未限定名称或 Self/关联类型解析失败后被静默跳过。
	tempImpl := a.validationTraitImpl(gi)
	restoreCtx := owner.swapTypeResolution(traitSubst, trait, tempImpl, gi.target)
	defer restoreCtx()
	combinedVars := copyTypeSubst(gi.subst)
	for name, value := range traitSubst {
		combinedVars[name] = value
	}
	combinedParams := make([]*ast.TypeParam, 0, len(gi.params)+len(params))
	combinedParams = append(combinedParams, gi.params...)
	combinedParams = append(combinedParams, params...)
	combinedConstParams := constParamsMap(combinedParams)
	for _, constraint := range decl.Where {
		if constraint == nil {
			continue
		}
		var pattern types.Type
		if constraint.Type != nil {
			pattern = owner.buildTypePatternWithVarsQuiet(constraint.Type, combinedVars, combinedParams)
			if pattern == nil {
				a.reporter.Report(report.NewError(
					constraint.Type.Position(), report.UnknownType,
					"cannot resolve where constraint type for trait `%s`", gi.traitName(),
				))
				continue
			}
		}
		probedTyp := substituteCopyPatternProxies(a.typeCtx, pattern, probes)
		for _, ref := range constraint.Bounds {
			if ref == nil {
				continue
			}
			mark := a.reporter.Mark()
			bound := a.resolveTraitRefPattern(owner, ref, combinedVars, combinedConstParams, combinedParams)
			if bound == nil {
				if !mark.Changed() {
					a.reporter.Report(report.NewError(
						ref.Position(), report.UnknownTrait,
						"cannot resolve trait bound in where clause of trait `%s`", gi.traitName(),
					))
				}
				continue
			}
			bound = a.substituteTraitPatternProxies(a.typeCtx, bound, probes)
			if a.typeImplementsTrait(bound, probedTyp) {
				continue
			}
			shown := pattern
			if shown == nil {
				shown = probedTyp
			}
			a.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.MissingTraitImpl,
				"implementation of trait `%s` for `%s` requires where constraint `%s` to implement trait `%s`",
				gi.traitName(), gi.displayTarget(), formatGenericPatternType(shown, gi.patternNames), bound.Name,
			).WithHelp("implement `%s` for `%s` or add the required where bound to the impl",
				bound.Name, formatGenericPatternType(shown, gi.patternNames)))
		}
	}
}

func (a *Analyzer) checkGenericImplSupertraits() {
	if a.genericImplStore == nil {
		return
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.owner != a || gi.inherent {
			continue
		}
		for _, parent := range a.templateGenericSupertraits(gi) {
			if parent == nil {
				continue
			}
			if a.genericImplHasSupertraitImpl(gi, parent) {
				continue
			}
			gi.supertraitMissing = true
			a.reporter.Report(report.NewError(
				gi.decl.Target.Position(), report.MissingSupertraitImpl,
				"implementation of `%s` for `%s` requires parent trait `%s`",
				gi.traitName(), gi.displayTarget(), parent.Name,
			).WithHelp("implement `%s` for `%s` first", parent.Name, gi.displayTarget()))
		}
	}
}
