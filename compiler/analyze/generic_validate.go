package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

// validateGenericTemplates 在声明阶段对未实例化的泛型模板做结构校验，
// 避免未使用的泛型函数/类型/trait 中的重复项或未知类型静默通过。
func (a *Analyzer) validateGenericTemplates() {
	for _, tmpl := range a.genericTraitOrder {
		a.validateGenericTraitTemplate(tmpl)
	}
	for _, tmpl := range a.genericTypeOrder {
		a.validateGenericTypeTemplate(tmpl)
	}
	for _, tmpl := range a.genericFuncOrder {
		a.validateGenericFnTemplate(tmpl)
	}
}

func (a *Analyzer) validateGenericTraitTemplate(tmpl *genericTrait) {
	if tmpl == nil || tmpl.decl == nil {
		return
	}
	seen := make(map[string]bool)
	for _, item := range tmpl.decl.Items {
		var name string
		var pos = item.Position()
		switch it := item.(type) {
		case *ast.TraitMethod:
			if it.Decl != nil {
				name, pos = it.Decl.Name.Text, it.Decl.Name.Pos
			}
		case *ast.TraitAssocType:
			name, pos = it.Name.Text, it.Name.Pos
		case *ast.TraitConst:
			name, pos = it.Name.Text, it.Name.Pos
		}
		if name == "" {
			continue
		}
		if seen[name] {
			a.reporter.Report(report.NewError(
				pos, report.DuplicateDeclaration,
				"trait item `%s` is already defined in trait `%s`", name, tmpl.name,
			).WithHelp("give each trait item a unique name"))
			continue
		}
		seen[name] = true
		switch it := item.(type) {
		case *ast.TraitMethod:
			if it.Decl != nil {
				a.validateGenericFnDeclShape(it.Decl, combineTypeParams(tmpl.params, it.Decl.TypeParams), true)
			}
		case *ast.TraitAssocType:
			for _, bound := range it.Bounds {
				a.validateTraitRefShape(bound, tmpl.params)
			}
		case *ast.TraitConst:
			if it.Type != nil {
				a.validateTypeExprShapeCtx(it.Type, tmpl.params, true)
			}
		}
	}
	for _, bound := range tmpl.decl.Supertraits {
		a.validateTraitRefShape(bound, tmpl.params)
	}
	for _, constraint := range tmpl.decl.Where {
		if constraint == nil {
			continue
		}
		if constraint.Type != nil {
			a.validateTypeExprShapeCtx(constraint.Type, tmpl.params, true)
		}
		for _, ref := range constraint.Bounds {
			a.validateTraitRefShape(ref, tmpl.params)
		}
	}
}

func (a *Analyzer) validateGenericTypeTemplate(tmpl *genericType) {
	if tmpl == nil || tmpl.decl == nil {
		return
	}
	decl := tmpl.decl
	switch {
	case decl.Struct != nil:
		seen := make(map[string]reader.Position)
		for _, field := range decl.Struct.Fields {
			if field == nil {
				continue
			}
			name := field.Name.Text
			if prev, ok := seen[name]; ok {
				diag := report.NewError(
					field.Name.Pos, report.DuplicateField,
					"struct field `%s` is already defined", name,
				)
				if prev.Source != nil {
					diag.WithLabel(prev, "previous field is here")
				}
				a.reporter.Report(diag)
				continue
			}
			seen[name] = field.Name.Pos
			if isSyntacticUnitType(field.Type) {
				a.reporter.Report(report.NewError(
					field.Type.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type",
				).WithHelp("use a value type for struct fields"))
				continue
			}
			a.validateTypeExprShape(field.Type, tmpl.params)
		}
	case decl.Enum != nil:
		seen := make(map[string]reader.Position)
		for _, variant := range decl.Enum.Variants {
			if variant == nil {
				continue
			}
			name := variant.Name.Text
			if prev, ok := seen[name]; ok {
				diag := report.NewError(
					variant.Name.Pos, report.DuplicateVariant,
					"enum variant `%s` is already defined", name,
				)
				if prev.Source != nil {
					diag.WithLabel(prev, "previous variant is here")
				}
				a.reporter.Report(diag)
				continue
			}
			seen[name] = variant.Name.Pos
			if variant.Type != nil {
				if isSyntacticUnitType(variant.Type) {
					a.reporter.Report(report.NewError(
						variant.Type.Position(), report.UnitNotReturnType,
						"unit is only allowed as a function return type",
					).WithHelp("omit `: unit` to declare a unit variant"))
					continue
				}
				a.validateTypeExprShape(variant.Type, tmpl.params)
			}
		}
	case decl.Underlying != nil:
		if _, isConst := decl.Underlying.(*ast.ConstArgExpr); !isConst {
			a.validateTypeExprShape(decl.Underlying, tmpl.params)
		}
	case decl.Assign.Kind == token.Assign, tmpl.attrs.opaquePresent:
	default:
		a.reporter.Report(report.NewError(
			decl.Name.Pos, report.MissingTypeBody,
			"type `%s` requires a body", decl.Name.Text,
		))
	}
}

func isSyntacticUnitType(expr ast.TypeExpr) bool {
	t, ok := expr.(*ast.TypeName)
	return ok && t.Name.Text == "unit" && len(t.Args) == 0
}

func combineTypeParams(groups ...[]*ast.TypeParam) []*ast.TypeParam {
	var out []*ast.TypeParam
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

func (a *Analyzer) validateGenericFnTemplate(tmpl *genericFn) {
	if tmpl == nil || tmpl.decl == nil {
		return
	}
	if tmpl.decl.Body == nil && !tmpl.attrs.importPresent {
		a.reporter.Report(report.NewError(
			tmpl.decl.Name.Pos, report.MissingFunctionBody,
			"function `%s` requires a body", tmpl.name,
		).WithHelp("add `{ ... }` or declare it with `@import(c_symbol)`"))
	}
	a.validateGenericFnDeclShape(tmpl.decl, tmpl.params, false)
}

func (a *Analyzer) validateGenericFnDeclShape(decl *ast.FnDecl, params []*ast.TypeParam, traitMethod bool) {
	if decl == nil {
		return
	}
	seenGeneric := make(map[string]bool, len(params))
	for _, p := range params {
		if p == nil {
			continue
		}
		if p.Name.Text != "" {
			if seenGeneric[p.Name.Text] {
				a.reporter.Report(report.NewError(
					p.Name.Pos, report.DuplicateDeclaration,
					"generic parameter `%s` is already defined", p.Name.Text,
				))
				continue
			}
			seenGeneric[p.Name.Text] = true
		}
		if p.IsConst {
			a.constParamType(p)
		}
		for _, ref := range p.Bounds {
			a.validateTraitRefShape(ref, params)
		}
	}
	for _, constraint := range decl.Where {
		if constraint == nil {
			continue
		}
		if constraint.Type != nil {
			a.validateTypeExprShapeCtx(constraint.Type, params, traitMethod)
		}
		for _, ref := range constraint.Bounds {
			a.validateTraitRefShape(ref, params)
		}
	}
	if decl.Result != nil {
		a.validateTypeExprShapeCtx(decl.Result, params, traitMethod)
	}
	seen := make(map[string]reader.Position)
	for _, param := range decl.Params {
		if param == nil {
			continue
		}
		if param.Name.Kind == token.Self && !traitMethod {
			a.reporter.Report(report.NewError(
				param.Name.Pos, report.InvalidSelfContext,
				"`self` is only allowed as a receiver in trait or impl methods",
			))
			continue
		}
		if prev, ok := seen[param.Name.Text]; ok {
			_ = prev
			a.reporter.Report(report.NewError(
				param.Name.Pos, report.DuplicateParameter,
				"parameter `%s` is already defined", param.Name.Text,
			))
			continue
		}
		seen[param.Name.Text] = param.Name.Pos
		if isSyntacticUnitType(param.Type) {
			a.reporter.Report(report.NewError(
				param.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("remove `unit` from this parameter; parameters must have a value type"))
			continue
		}
		a.validateTypeExprShapeCtx(param.Type, params, traitMethod)
	}
}

func (a *Analyzer) validateTraitRefShape(ref *ast.TraitRef, params []*ast.TypeParam) {
	if ref == nil || len(ref.Segments) == 0 {
		return
	}
	tmpl, matched := a.resolveGenericTraitTemplate(ref, true)
	if matched {
		if tmpl == nil {
			return
		}
		if len(ref.Args) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				ref.Position(), report.InvalidTypeArguments,
				"generic trait `%s` expects %d type argument(s), found %d",
				ref.Segments[len(ref.Segments)-1].Text, len(tmpl.params), len(ref.Args),
			))
			return
		}
		for i, arg := range ref.Args {
			if i < len(tmpl.params) && tmpl.params[i].IsConst {
				continue
			}
			if _, ok := arg.(*ast.ConstArgExpr); ok {
				continue
			}
			a.validateTypeExprShapeCtx(arg, params, false)
		}
		return
	}
	if len(ref.Args) != 0 {
		a.reporter.Report(report.NewError(
			ref.Position(), report.InvalidTypeArguments,
			"trait `%s` does not take type arguments", ref.Segments[len(ref.Segments)-1].Text,
		))
	}
	name := ref.Segments[len(ref.Segments)-1].Text
	if len(ref.Segments) == 1 {
		if sym, ok := a.traitSymbols[name]; ok && sym != nil && sym.generic == nil {
			return
		}
		if _, ok := a.globTraits[name]; ok {
			return
		}
		if a.builtinTrait(name) != nil {
			return
		}
		a.reporter.Report(report.NewError(
			ref.Position(), report.UnknownTrait,
			"unknown trait `%s`", name,
		).WithHelp("declare the trait in this package or import it from its package"))
		return
	}
	exp, nameTok, ok := a.resolveExternalPackage(ref.Segments)
	if !ok {
		a.reporter.Report(report.NewError(
			ref.Position(), report.UnknownPath,
			"unknown trait path `%s`", joinTokenText(ref.Segments, "::"),
		))
		return
	}
	if tr, ok := exp.Traits[nameTok.Text]; ok && tr != nil {
		if !tr.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(ref.Segments), report.PrivateItem,
				"trait `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the trait with `pub` or use it inside its declaring package"))
		}
		return
	}
	a.reporter.Report(report.NewError(
		ref.Position(), report.UnknownTrait,
		"unknown trait `%s`", nameTok.Text,
	).WithHelp("declare the trait in this package or import it from its package"))
}

func (a *Analyzer) validateTypeExprShape(expr ast.TypeExpr, params []*ast.TypeParam) {
	a.validateTypeExprShapeCtx(expr, params, false)
}

func (a *Analyzer) validateTypeExprShapeCtx(expr ast.TypeExpr, params []*ast.TypeParam, allowSelf bool) {
	if expr == nil {
		return
	}
	typeParams := make(map[string]bool)
	constParams := make(map[string]*ast.TypeParam)
	for _, p := range params {
		if p == nil {
			continue
		}
		if p.IsConst {
			constParams[p.Name.Text] = p
		} else {
			typeParams[p.Name.Text] = true
		}
	}
	switch t := expr.(type) {
	case *ast.TypeName:
		name := t.Name.Text
		if allowSelf && t.Name.Kind == token.SelfType {
			if len(t.Args) != 0 {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"type `Self` does not take type arguments",
				).WithHelp("remove the `::<...>` type arguments"))
			}
			return
		}
		if len(t.Args) == 0 {
			if typeParams[name] {
				return
			}
			if constParams[name] != nil {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"const generic parameter `%s` is not a type", name,
				).WithHelp("use the const parameter in a compile-time value expression instead"))
				return
			}
			if _, ok := types.Builtin(name); ok {
				return
			}
			if prelude.IsGenericName(name) && !a.hasNamedType(name) {
				arity, _ := prelude.GenericArity(name)
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` requires %d type argument(s)", name, arity,
				).WithHelp("write `%s::<...>` with concrete type arguments", name))
				return
			}
			if prelude.IsBuiltinTypeName(name) {
				return
			}
			if tmpl, ok := a.genericTypes[name]; ok {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` requires %d type argument(s)", name, len(tmpl.params),
				).WithHelp("write `%s::<...>` with concrete type arguments", name))
				return
			}
			if tmpl, ok := a.globGenericTypes[name]; ok {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` requires %d type argument(s)", name, len(tmpl.params),
				).WithHelp("write `%s::<...>` with concrete type arguments", name))
				return
			}
			if _, ok := a.typeSymbols[name]; ok {
				return
			}
			if _, ok := a.globTypes[name]; ok {
				return
			}
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.UnknownType, "unknown type `%s`", name,
			))
			return
		}
		if typeParams[name] {
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.InvalidTypeArguments,
				"type parameter `%s` does not take type arguments", name,
			))
			return
		}
		var argParams []*ast.TypeParam
		if tmpl, ok := a.genericTypes[name]; ok {
			argParams = tmpl.params
			if len(t.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d generic argument(s), found %d", name, len(tmpl.params), len(t.Args),
				))
				return
			}
		} else if tmpl, ok := a.globGenericTypes[name]; ok {
			argParams = tmpl.params
			if len(t.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d generic argument(s), found %d", name, len(tmpl.params), len(t.Args),
				))
				return
			}
		} else if prelude.IsGenericName(name) && !a.hasNamedType(name) {
			arity, _ := prelude.GenericArity(name)
			if len(t.Args) != arity {
				a.reporter.Report(report.NewError(
					t.Name.Pos, report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", name, arity, len(t.Args),
				))
				return
			}
		} else if _, ok := types.Builtin(name); ok || prelude.IsBuiltinTypeName(name) {
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.InvalidTypeArguments,
				"type `%s` does not take type arguments", name,
			).WithHelp("remove the `::<...>` type arguments"))
			return
		} else if _, ok := a.typeSymbols[name]; ok {
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.InvalidTypeArguments,
				"type `%s` does not take type arguments", name,
			).WithHelp("remove the `::<...>` type arguments"))
			return
		} else if _, ok := a.globTypes[name]; ok {
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.InvalidTypeArguments,
				"type `%s` does not take type arguments", name,
			).WithHelp("remove the `::<...>` type arguments"))
			return
		} else {
			a.reporter.Report(report.NewError(
				t.Name.Pos, report.UnknownType, "unknown type `%s`", name,
			))
			return
		}
		for i, arg := range t.Args {
			if i < len(argParams) && argParams[i] != nil && argParams[i].IsConst {
				if _, isConst := arg.(*ast.ConstArgExpr); isConst {
					continue
				}
				if id, ok := arg.(*ast.TypeName); ok && constParams[id.Name.Text] != nil {
					continue
				}
			}
			if _, isConst := arg.(*ast.ConstArgExpr); isConst {
				continue
			}
			a.validateTypeExprShapeCtx(arg, params, false)
		}
	case *ast.TypePath:
		if len(t.Segments) > 0 && t.Segments[0].Kind == token.SelfType {
			return
		}
		exp, nameTok, ok := a.resolveExternalPackage(t.Segments)
		if !ok {
			path := ""
			if len(t.Segments) > 1 {
				parts := tokenTexts(t.Segments[:len(t.Segments)-1])
				path = joinTokenText(t.Segments[:len(t.Segments)-1], "::")
				_ = parts
			}
			a.reporter.Report(report.NewError(
				pathPosition(t.Segments), report.UnknownPath,
				"unknown package path `%s`", path,
			))
			return
		}
		if tmpl, ok := exp.GenericTypes[nameTok.Text]; ok && tmpl != nil {
			if tmpl.decl != nil && !tmpl.decl.Pub {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.PrivateItem,
					"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
				).WithHelp("mark the type with `pub` or use it inside its declaring package"))
				return
			}
			if len(t.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", nameTok.Text, len(tmpl.params), len(t.Args),
				))
				return
			}
			for i, arg := range t.Args {
				if i < len(tmpl.params) && tmpl.params[i].IsConst {
					if _, isConst := arg.(*ast.ConstArgExpr); isConst {
						continue
					}
					if id, ok := arg.(*ast.TypeName); ok && constParams[id.Name.Text] != nil {
						continue
					}
				}
				if _, isConst := arg.(*ast.ConstArgExpr); isConst {
					continue
				}
				a.validateTypeExprShapeCtx(arg, params, false)
			}
			return
		}
		if decl, ok := exp.Types[nameTok.Text]; ok {
			if !decl.Pub {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.PrivateItem,
					"type `%s` in package `%s` is private", nameTok.Text, exp.Path,
				).WithHelp("mark the type with `pub` or use it inside its declaring package"))
				return
			}
			if len(t.Args) != 0 {
				a.reporter.Report(report.NewError(
					pathPosition(t.Segments), report.InvalidTypeArguments,
					"type `%s` does not take type arguments", decl.Type,
				).WithHelp("remove the `::<...>` type arguments"))
			}
			return
		}
		a.reporter.Report(report.NewError(
			pathPosition(t.Segments), report.UnknownPath,
			"package `%s` has no type `%s`", exp.Path, nameTok.Text,
		))
		return
	case *ast.RefType:
		a.validateTypeExprShapeCtx(t.Elem, params, allowSelf)
	case *ast.ArrayType:
		a.validateTypeExprShapeCtx(t.Elem, params, allowSelf)
	case *ast.TupleType:
		for _, elem := range t.Elems {
			a.validateTypeExprShapeCtx(elem, params, allowSelf)
		}
	case *ast.FunctionType:
		for _, param := range t.Params {
			a.validateTypeExprShapeCtx(param, params, allowSelf)
		}
		a.validateTypeExprShapeCtx(t.Result, params, allowSelf)
	case *ast.ConstArgExpr:
		if typeExpr := constArgExprAsTypeExpr(t); typeExpr != nil {
			a.validateTypeExprShapeCtx(typeExpr, params, allowSelf)
		}
	}
}

func (a *Analyzer) validateGenericImplItems(gi *genericImpl) {
	if gi == nil || gi.decl == nil {
		return
	}
	for _, p := range gi.params {
		if p == nil {
			continue
		}
		for _, ref := range p.Bounds {
			a.validateTraitRefShape(ref, gi.params)
		}
	}
	for _, constraint := range gi.where {
		if constraint == nil {
			continue
		}
		if constraint.Type != nil {
			a.validateTypeExprShapeCtx(constraint.Type, gi.params, true)
		}
		for _, ref := range constraint.Bounds {
			a.validateTraitRefShape(ref, gi.params)
		}
	}
	type traitItemInfo struct {
		methods    map[string]bool
		assocTypes map[string]bool
		consts     map[string]bool
		required   []string
	}
	info := &traitItemInfo{
		methods:    make(map[string]bool),
		assocTypes: make(map[string]bool),
		consts:     make(map[string]bool),
	}
	addRequired := func(name string) {
		for _, n := range info.required {
			if n == name {
				return
			}
		}
		info.required = append(info.required, name)
	}
	if gi.traitTmpl != nil && gi.traitTmpl.builtin {
		args := make([]types.Type, len(gi.traitTmpl.params))
		for i := range args {
			args[i] = types.SelfType
		}
		if inst := prelude.BuiltinGenericTrait(gi.traitTmpl.name, args); inst != nil {
			for _, m := range inst.Methods {
				info.methods[m.Fn.Name] = true
				if !m.HasBody {
					addRequired(m.Fn.Name)
				}
			}
			for _, t := range inst.AssocTypes {
				info.assocTypes[t.Name] = true
				addRequired(t.Name)
			}
			for _, c := range inst.AssocConsts {
				info.consts[c.Name] = true
				if !c.HasDefault {
					addRequired(c.Name)
				}
			}
		}
	} else if gi.traitTmpl != nil && gi.traitTmpl.decl != nil {
		for _, item := range gi.traitTmpl.decl.Items {
			switch it := item.(type) {
			case *ast.TraitMethod:
				info.methods[it.Decl.Name.Text] = true
				if it.Decl.Body == nil {
					addRequired(it.Decl.Name.Text)
				}
			case *ast.TraitAssocType:
				info.assocTypes[it.Name.Text] = true
				addRequired(it.Name.Text)
			case *ast.TraitConst:
				info.consts[it.Name.Text] = true
				if it.Value == nil {
					addRequired(it.Name.Text)
				}
			}
		}
	} else if gi.trait != nil {
		if sym, ok := a.traitSymbols[gi.trait.Name]; ok && sym != nil && sym.hir == gi.trait && sym.decl != nil {
			for _, item := range sym.decl.Items {
				switch it := item.(type) {
				case *ast.TraitMethod:
					info.methods[it.Decl.Name.Text] = true
					if it.Decl.Body == nil {
						addRequired(it.Decl.Name.Text)
					}
				case *ast.TraitAssocType:
					info.assocTypes[it.Name.Text] = true
					addRequired(it.Name.Text)
				case *ast.TraitConst:
					info.consts[it.Name.Text] = true
					if it.Value == nil {
						addRequired(it.Name.Text)
					}
				}
			}
		} else {
			for _, m := range gi.trait.Methods {
				info.methods[m.Fn.Name] = true
				if !m.HasBody {
					addRequired(m.Fn.Name)
				}
			}
			for _, t := range gi.trait.AssocTypes {
				info.assocTypes[t.Name] = true
				addRequired(t.Name)
			}
			for _, c := range gi.trait.AssocConsts {
				info.consts[c.Name] = true
				if !c.HasDefault {
					addRequired(c.Name)
				}
			}
		}
	}
	seen := make(map[string]bool)
	seenRequired := make(map[string]bool)
	if gi.inherent {
		for _, item := range gi.decl.Items {
			fn, ok := item.(*ast.ImplFn)
			if !ok {
				pos := item.Position()
				a.reporter.Report(report.NewError(
					pos, report.InvalidInherentItem,
					"inherent impl can only contain functions",
				))
				continue
			}
			nameTok := fn.Decl.Name
			if seen[nameTok.Text] {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.DuplicateDeclaration,
					"inherent item `%s` is already defined in this impl", nameTok.Text,
				))
				continue
			}
			seen[nameTok.Text] = true
			mark := a.reporter.Mark()
			if len(fn.Decl.TypeParams) > 0 {
				a.validateGenericFnDeclShape(fn.Decl, combineTypeParams(gi.params, fn.Decl.TypeParams), true)
			} else {
				a.validateGenericFnDeclShape(fn.Decl, gi.params, true)
			}
			if !mark.Changed() {
				dummies := dummyMethodTypeArgs(a.typeCtx, len(fn.Decl.TypeParams))
				a.resolveGenericImplFnSignature(gi, fn.Decl, nil, nil, dummies)
			}
		}
		return
	}
	tempTrait := a.validationTraitContext(gi)
	tempImpl := a.validationTraitImpl(gi)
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
			a.reporter.Report(report.NewError(
				nameTok.Pos, report.DuplicateDeclaration,
				"impl item `%s` is already defined", nameTok.Text,
			))
			continue
		}
		seen[nameTok.Text] = true
		seenRequired[nameTok.Text] = true
		switch it := item.(type) {
		case *ast.ImplFn:
			mark := a.reporter.Mark()
			if len(it.Decl.TypeParams) > 0 {
				a.validateGenericFnDeclShape(it.Decl, combineTypeParams(gi.params, it.Decl.TypeParams), true)
			} else {
				a.validateGenericFnDeclShape(it.Decl, gi.params, true)
			}
			if !info.methods[nameTok.Text] {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no item `%s`", gi.traitName(), nameTok.Text,
				))
			} else if !mark.Changed() {
				a.validateGenericImplMethodSignature(gi, nameTok, it.Decl, tempTrait, tempImpl)
			}
		case *ast.ImplAssocType:
			if it.Value != nil {
				a.validateTypeExprShapeCtx(it.Value, gi.params, true)
			}
			if !info.assocTypes[nameTok.Text] {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no associated type `%s`", gi.traitName(), nameTok.Text,
				))
			}
		case *ast.ImplConst:
			mark := a.reporter.Mark()
			if it.Type != nil {
				a.validateTypeExprShapeCtx(it.Type, gi.params, true)
			}
			if !info.consts[nameTok.Text] {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no associated constant `%s`", gi.traitName(), nameTok.Text,
				))
			} else if !mark.Changed() && it.Type != nil {
				a.validateGenericImplConstSignature(gi, it, tempTrait, tempImpl)
			}
		}
	}
	for _, req := range info.required {
		if seenRequired[req] {
			continue
		}
		var kind string
		switch {
		case info.methods[req]:
			kind = "method"
		case info.assocTypes[req]:
			kind = "associated type"
		default:
			kind = "associated constant"
		}
		a.reporter.Report(report.NewError(
			gi.decl.Target.Position(), report.MissingTraitItem,
			"missing required %s `%s` for trait `%s`", kind, req, gi.traitName(),
		))
	}
}
