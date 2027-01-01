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

func (a *Analyzer) lookupTraitByName(name string) *hir.Trait {
	if sym, ok := a.traitSymbols[name]; ok {
		return sym.hir
	}
	if tr, ok := a.globTraits[name]; ok {
		return tr
	}
	if _, ok := a.globGenericTraits[name]; ok {
		return nil
	}
	return a.builtinTrait(name)
}

func (a *Analyzer) lookupTypeNoDiag(name string) types.Type {
	if t, ok := types.Builtin(name); ok {
		return t
	}
	if t, ok := a.globTypes[name]; ok {
		return t
	}
	if sym, ok := a.typeSymbols[name]; ok {
		if sym.generic != nil {
			return nil
		}
		if sym.resolved == nil {
			a.resolveTypeSymbol(sym, sym.decl.Name.Pos)
		}
		return sym.resolved
	}
	return nil
}

func (a *Analyzer) findTraitImpl(trait *hir.Trait, selfType types.Type) *hir.TraitImpl {
	for _, impl := range a.globalImpls {
		if impl == nil || a.isExcludedImpl(impl) || a.isConcreteImplBlocked(impl) || !sameTrait(impl.Trait, trait) || !types.Equal(impl.SelfType, selfType) {
			continue
		}
		if a.isValidationOnlyImplHidden(impl) {
			// 验证期生成的实例不得直接满足真实/其他验证上下文调用；让
			// findGenericTraitImpl 按当前假设重新校验模板约束或报告缺失实现。
			continue
		}
		return impl
	}
	if impl := a.findGenericTraitImpl(trait, selfType); impl != nil {
		return impl
	}
	return a.findBuiltinTraitImpl(trait, selfType)
}

func (a *Analyzer) findTraitMethod(trait *hir.Trait, name string) *hir.TraitMethod {
	for _, m := range trait.Methods {
		if m.Fn.Name == name {
			return m
		}
	}
	return nil
}

func (a *Analyzer) findInherentAssocFn(selfType types.Type, name string) *hir.Method {
	for _, m := range a.globalMethods {
		if m == nil || !m.Inherent || m.Generic || m.Receiver != hir.ReceiverNone || m.Name != name || !types.Equal(m.SelfType, selfType) {
			continue
		}
		if a.isValidationOnlyMethodHidden(m) {
			continue
		}
		return m
	}
	return nil
}

// tryAnalyzeAssociatedCall 处理 Type::func、Trait::func、Self::func 三类关联函数调用。
func (a *Analyzer) tryAnalyzeAssociatedCall(expr *ast.CallExpr, path []token.Token, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	if len(path) >= 3 {
		if result, typ, handled := a.tryQualifiedTraitAssociatedCall(expr, path, typeArgs, expected); handled {
			return result, typ, true
		}
		if result, typ, handled := a.tryQualifiedTypeAssociatedCall(expr, path, typeArgs, expected); handled {
			return result, typ, true
		}
		if result, typ, handled := a.tryQualifiedEnumConstruction(expr, path, typeArgs, expected); handled {
			return result, typ, true
		}
		return nil, nil, false
	}
	if len(path) != 2 {
		return nil, nil, false
	}
	first, second := path[0], path[1]
	if first.Kind == token.SelfType {
		result, typ := a.analyzeSelfAssociatedCall(expr, second, path)
		return result, typ, true
	}
	if len(typeArgs) > 0 {
		if tmpl := a.genericTraitTemplateForName(first.Text); tmpl != nil {
			if len(typeArgs) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					pathPosition(path), report.InvalidTypeArguments,
					"generic trait `%s` expects %d type argument(s), found %d", first.Text, len(tmpl.params), len(typeArgs),
				))
				return nil, nil, true
			}
			ref := &ast.TraitRef{Segments: []token.Token{first}, Args: typeArgs}
			trait := a.resolveTraitRef(ref)
			if trait == nil {
				return nil, nil, true
			}
			result, typ := a.analyzeTraitAssociatedCall(expr, trait, second, path, expected)
			return result, typ, true
		}
	}
	if tmpl := a.genericTraitTemplateForName(first.Text); tmpl != nil && len(typeArgs) == 0 {
		if decl := a.genericTraitMethodDecl(tmpl, second.Text); decl != nil && len(decl.TypeParams) == 0 {
			paramNames := typeParamsOnly(tmpl.params)
			constParams := constParamsMap(tmpl.params)
			subst := make(map[string]types.Type, len(tmpl.params))
			weak := make(map[string]bool)
			if decl.Result != nil && expected != nil {
				a.bindTypePattern(decl.Result, expected, subst, weak, paramNames, constParams, false)
			}
			recvOffset := 0
			if len(decl.Params) > 0 && decl.Params[0].Name.Kind == token.Self {
				recvOffset = 1
			}
			if len(expr.Args) == len(decl.Params)-recvOffset {
				for i, argExpr := range expr.Args {
					paramDecl := decl.Params[i+recvOffset]
					value, actual := a.analyzeExpr(argExpr, nil)
					_ = value
					if actual == nil {
						break
					}
					a.bindTypePattern(paramDecl.Type, actual, subst, weak, paramNames, constParams, isLiteralOnlyNumericExpr(argExpr))
				}
				args := make([]types.Type, len(tmpl.params))
				all := true
				for i, p := range tmpl.params {
					t, ok := subst[p.Name.Text]
					if !ok {
						all = false
						break
					}
					args[i] = t
				}
				if all {
					trait := tmpl.owner.instantiateGenericTrait(tmpl, args, a, pathPosition(path))
					if trait != nil {
						result, typ := a.analyzeTraitAssociatedCall(expr, trait, second, path, expected)
						return result, typ, true
					}
				}
			}
		}
	}
	if trait := a.lookupTraitByName(first.Text); trait != nil {
		result, typ := a.analyzeTraitAssociatedCall(expr, trait, second, path, expected)
		return result, typ, true
	}
	if a.builtinGenericTraitAvailable(first.Text) {
		if result, typ, handled := a.analyzeBuiltinGenericTraitCall(expr, first.Text, second, path, typeArgs, expected); handled {
			return result, typ, true
		}
	}
	var selfType types.Type
	if len(typeArgs) > 0 {
		if tmpl := a.genericTypeTemplateForName(first.Text); tmpl != nil {
			if len(typeArgs) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					pathPosition(path), report.InvalidTypeArguments,
					"generic type `%s` expects %d type argument(s), found %d", first.Text, len(tmpl.params), len(typeArgs),
				))
				return nil, nil, true
			}
			args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, typeArgs)
			if !ok {
				return nil, nil, true
			}
			selfType = tmpl.owner.instantiateGenericType(tmpl, args, a, pathPosition(path))
		}
	}
	if selfType == nil {
		selfType = a.lookupTypeNoDiag(first.Text)
	}
	if selfType != nil {
		a.instantiateGenericInherentImplsFor(selfType)
		if method := a.findInherentAssocFn(selfType, second.Text); method != nil {
			if !a.checkMethodWhereAtCall(method, expr.Position()) {
				return nil, nil, true
			}
			result, typ := a.analyzeCallTarget(expr, method.Fn, selfType.String()+"::"+second.Text)
			return result, typ, true
		}
		if gm := a.findGenericInherentAssocFn(selfType, second.Text); gm != nil {
			result, typ := a.analyzeGenericMethodCall(expr, nil, nil, nil, gm, selfType, expected)
			return result, typ, true
		}
	}
	return nil, nil, false
}

func (a *Analyzer) analyzeBuiltinGenericTraitCall(expr *ast.CallExpr, traitName string, methodTok token.Token, path []token.Token, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	desc, ok := prelude.LookupGenericTrait(traitName)
	if !ok {
		return nil, nil, false
	}
	arity := desc.Arity()
	if len(typeArgs) > 0 {
		if len(typeArgs) != arity {
			a.reporter.Report(report.NewError(
				pathPosition(path), report.InvalidTypeArguments,
				"generic trait `%s` expects %d type argument(s), found %d", traitName, arity, len(typeArgs),
			))
			return nil, nil, true
		}
		args, ok := a.resolveBuiltinTraitArgs(typeArgs)
		if !ok {
			return nil, nil, true
		}
		trait := a.builtinGenericTrait(desc.Name, args)
		if trait == nil {
			return nil, nil, true
		}
		result, typ := a.analyzeTraitAssociatedCall(expr, trait, methodTok, path, expected)
		return result, typ, true
	}
	if desc.Method == nil || desc.Conversion == nil || methodTok.Text != desc.Method.Name {
		return nil, nil, false
	}
	displayName := desc.MethodDisplayName()
	conv := desc.Conversion
	if conv.FromIdentity {
		if len(expr.Args) != 1 {
			a.reporter.Report(report.NewError(
				expr.Position(), report.ArgumentCount,
				"function `%s` expects 1 argument(s), found %d", displayName, len(expr.Args),
			))
			return nil, nil, true
		}
		argExpr := expr.Args[0]
		_, charLit := argExpr.(*ast.CharLit)
		var argType types.Type
		if conv.InferFromExpectedLit && (isLiteralOnlyNumericExpr(argExpr) || charLit) && validBuiltinTraitArgType(expected) {
			switch expected.(type) {
			case types.Int, types.Float:
				argType = expected
			}
		}
		if argType == nil {
			mark := a.reporter.Mark()
			_, argType = a.analyzeExpr(argExpr, nil)
			if argType == nil || mark.Changed() {
				return nil, nil, true
			}
		}
		if !validBuiltinTraitArgType(argType) {
			a.reporter.Report(report.NewError(
				expr.Args[0].Position(), report.InvalidTypeArguments,
				"type `%s` cannot be used as a `%s` trait argument", argType, desc.Name,
			))
			return nil, nil, true
		}
		trait := a.builtinGenericTrait(desc.Name, []types.Type{argType})
		if trait == nil {
			return nil, nil, true
		}
		result, typ := a.analyzeTraitAssociatedCall(expr, trait, methodTok, path, expected)
		return result, typ, true
	}
	if conv.ViaTrait != "" {
		if len(expr.Args) != 1 {
			a.reporter.Report(report.NewError(
				expr.Position(), report.ArgumentCount,
				"function `%s` expects 1 argument(s), found %d", displayName, len(expr.Args),
			))
			return nil, nil, true
		}
		if !validBuiltinTraitArgType(expected) {
			typeParam := "T"
			if len(desc.TypeParams) > 0 {
				typeParam = desc.TypeParams[0]
			}
			a.reporter.Report(report.NewError(
				pathPosition(path), report.TypeArgumentInference,
				"cannot infer type argument `%s` for `%s`", typeParam, displayName,
			).WithHelp("add an expected type or write `%s::<%s>::%s(x)`", desc.Name, typeParam, desc.Method.Name))
			return nil, nil, true
		}
		trait := a.builtinGenericTrait(desc.Name, []types.Type{expected})
		if trait == nil {
			return nil, nil, true
		}
		result, typ := a.analyzeTraitAssociatedCall(expr, trait, methodTok, path, expected)
		return result, typ, true
	}
	return nil, nil, false
}

func (a *Analyzer) tryQualifiedTraitAssociatedCall(expr *ast.CallExpr, path []token.Token, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	if len(path) < 3 {
		return nil, nil, false
	}
	exp, nameTok, ok := a.resolveExternalPackage(path[:len(path)-1])
	if !ok {
		return nil, nil, false
	}
	_, hasTrait := exp.Traits[nameTok.Text]
	tmpl, hasGeneric := exp.GenericTraits[nameTok.Text]
	if !hasTrait && (!hasGeneric || tmpl == nil) {
		return nil, nil, false
	}
	if tmpl != nil && tmpl.builtin {
		if result, typ, handled := a.analyzeBuiltinGenericTraitCall(expr, tmpl.name, path[len(path)-1], path, typeArgs, expected); handled {
			return result, typ, true
		}
	}
	ref := &ast.TraitRef{Segments: path[:len(path)-1], Args: typeArgs}
	trait := a.resolveTraitRef(ref)
	if trait == nil {
		return nil, nil, true
	}
	result, typ := a.analyzeTraitAssociatedCall(expr, trait, path[len(path)-1], path, expected)
	return result, typ, true
}

func (a *Analyzer) tryQualifiedTypeAssociatedCall(expr *ast.CallExpr, path []token.Token, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	if len(path) < 3 {
		return nil, nil, false
	}
	exp, typeTok, ok := a.resolveExternalPackage(path[:len(path)-1])
	if !ok {
		return nil, nil, false
	}
	itemTok := path[len(path)-1]
	var selfType types.Type
	if tmpl, ok := exp.GenericTypes[typeTok.Text]; ok && tmpl != nil {
		if tmpl.decl != nil && !tmpl.decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.PrivateItem,
				"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return nil, nil, true
		}
		if len(typeArgs) == 0 {
			return nil, nil, false
		}
		if len(typeArgs) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.InvalidTypeArguments,
				"generic type `%s` expects %d type argument(s), found %d", typeTok.Text, len(tmpl.params), len(typeArgs),
			))
			return nil, nil, true
		}
		args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, typeArgs)
		if !ok {
			return nil, nil, true
		}
		selfType = tmpl.owner.instantiateGenericType(tmpl, args, a, pathPosition(path))
	} else if exported, ok := exp.Types[typeTok.Text]; ok {
		if !exported.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.PrivateItem,
				"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return nil, nil, true
		}
		if len(typeArgs) > 0 {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.InvalidTypeArguments,
				"type `%s` does not take type arguments", typeTok.Text,
			).WithHelp("remove the `::<...>` type arguments"))
			return nil, nil, true
		}
		selfType = exported.Type
	} else {
		return nil, nil, false
	}
	if selfType == nil {
		return nil, nil, true
	}
	a.instantiateGenericInherentImplsFor(selfType)
	if method := a.findInherentAssocFn(selfType, itemTok.Text); method != nil {
		if !a.checkMethodWhereAtCall(method, expr.Position()) {
			return nil, nil, true
		}
		result, typ := a.analyzeCallTarget(expr, method.Fn, typeTok.Text+"::"+itemTok.Text)
		return result, typ, true
	}
	if gm := a.findGenericInherentAssocFn(selfType, itemTok.Text); gm != nil {
		result, typ := a.analyzeGenericMethodCall(expr, nil, nil, nil, gm, selfType, expected)
		return result, typ, true
	}
	return nil, nil, false
}

func (a *Analyzer) tryQualifiedEnumConstruction(expr *ast.CallExpr, path []token.Token, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	if len(path) < 3 || !a.isEnumPath(path) {
		return nil, nil, false
	}
	result, typ := a.analyzeEnumConstruction(expr, path, typeArgs, expected)
	return result, typ, true
}

func (a *Analyzer) analyzeSelfAssociatedCall(expr *ast.CallExpr, name token.Token, path []token.Token) (hir.Expr, types.Type) {
	// trait impl / inherent impl 中 Self 已知。
	if a.implSelf != nil && !types.Equal(a.implSelf, types.SelfType) {
		if a.currentTrait != nil {
			if tm := a.findTraitMethod(a.currentTrait, name.Text); tm != nil && tm.Receiver == hir.ReceiverNone {
				if a.currentImpl != nil {
					if method := a.currentImpl.Methods[name.Text]; method != nil {
						if !a.checkMethodWhereAtCall(method, expr.Position()) {
							return nil, nil
						}
						return a.analyzeCallTarget(expr, method.Fn, a.currentTrait.Name+"::"+name.Text)
					}
				}
				if tm.HasBody {
					method := &hir.Method{Fn: tm.Fn, Name: name.Text, SelfType: a.implSelf, Trait: a.currentTrait.Key(), Receiver: tm.Receiver}
					if !a.checkMethodWhereAtCall(method, expr.Position()) {
						return nil, nil
					}
					return a.analyzeCallTarget(expr, tm.Fn, a.currentTrait.Name+"::"+name.Text)
				}
			}
		}
		if method := a.findInherentAssocFn(a.implSelf, name.Text); method != nil {
			if !a.checkMethodWhereAtCall(method, expr.Position()) {
				return nil, nil
			}
			return a.analyzeCallTarget(expr, method.Fn, a.implSelf.String()+"::"+name.Text)
		}
		if gm := a.findGenericInherentAssocFn(a.implSelf, name.Text); gm != nil {
			return a.analyzeGenericMethodCall(expr, nil, nil, nil, gm, a.implSelf, nil)
		}
		a.reporter.Report(report.NewError(
			pathPosition(path), report.UnknownAssociatedFunction,
			"type `%s` has no associated function `%s`", a.implSelf, name.Text,
		).WithHelp("declare it in the current trait or an inherent impl"))
		return nil, nil
	}
	// trait 默认方法体内，Self 是抽象的，调用当前 trait 及其父 trait 的关联函数槽位。
	candidates := a.collectTraitSlotMethodCandidatesWithDominance(a.traitSlotTraitsForType(types.SelfType), name.Text, false, true)
	if len(candidates) == 1 {
		c := candidates[0]
		if !a.checkMethodWhereAtCall(&hir.Method{Fn: c.method.Fn, Name: c.method.Fn.Name, SelfType: types.SelfType, Trait: c.trait.Key()}, expr.Position()) {
			return nil, nil
		}
		return a.analyzeCallTarget(expr, c.method.Fn, c.trait.Name+"::"+name.Text)
	}
	if len(candidates) > 1 {
		names := make([]string, 0, len(candidates))
		for _, c := range candidates {
			names = append(names, c.trait.Name)
		}
		a.reporter.Report(report.NewError(
			pathPosition(path), report.AmbiguousMethod,
			"associated function `%s` is ambiguous; candidates: %s", name.Text, joinNames(names),
		).WithHelp("use fully qualified call syntax `Trait::%s(...)`", name.Text))
		return nil, nil
	}
	a.reporter.Report(report.NewError(
		pathPosition(path), report.UnknownAssociatedFunction,
		"unknown associated function `%s`", name.Text,
	))
	return nil, nil
}

func (a *Analyzer) analyzeTraitAssociatedCall(expr *ast.CallExpr, trait *hir.Trait, name token.Token, path []token.Token, expected types.Type) (hir.Expr, types.Type) {
	tm := a.findTraitMethod(trait, name.Text)
	if tm == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.UnknownAssociatedFunction,
			"trait `%s` has no associated function `%s`", trait.Name, name.Text,
		).WithHelp("declare the function in the trait"))
		return nil, nil
	}
	if tm.Receiver != hir.ReceiverNone {
		return a.analyzeTraitUFCS(expr, trait, tm, path)
	}
	selfType := a.inferSelfFromExpected(tm, expected)
	if selfType == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.TypeArgumentInference,
			"cannot infer `Self` for `%s::%s`", trait.Name, name.Text,
		).WithHelp("add an expected type to the surrounding expression"))
		return nil, nil
	}
	impl := a.findTraitImpl(trait, selfType)
	if impl == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.MissingTraitImpl,
			"type `%s` does not implement trait `%s`", selfType, trait.Name,
		).WithHelp("implement `%s` for `%s`", trait.Name, selfType))
		return nil, nil
	}
	method := impl.Methods[name.Text]
	if method == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.UnknownAssociatedFunction,
			"trait `%s` has no concrete implementation of `%s` for `%s`", trait.Name, name.Text, selfType,
		))
		return nil, nil
	}
	if !a.checkMethodWhereAtCall(method, expr.Position()) {
		return nil, nil
	}
	return a.analyzeCallTarget(expr, method.Fn, trait.Name+"::"+name.Text)
}

func (a *Analyzer) inferSelfFromExpected(tm *hir.TraitMethod, expected types.Type) types.Type {
	if expected == nil || tm.Fn.Result == nil {
		return nil
	}
	if types.Equal(tm.Fn.Result, types.SelfType) {
		return expected
	}
	return nil
}

func (a *Analyzer) analyzeMethodCall(expr *ast.CallExpr, field *ast.FieldExpr, expected types.Type) (hir.Expr, types.Type) {
	recv, recvType := a.analyzeExpr(field.Base, nil)
	if recv == nil || recvType == nil {
		return nil, nil
	}
	base := recvType
	if ref, ok := recvType.(*types.Ref); ok {
		base = ref.Elem
	}
	hasExplicitTypeArgs := len(callTypeArgs(expr)) > 0
	if _, st, ok := types.AsStruct(base); ok && st.FieldIndex(field.Field.Text) >= 0 {
		fld, fldType := a.resolveField(recv, recvType, field.Field, field.Position())
		if fld == nil || fldType == nil {
			return nil, nil
		}
		if ft, ok := fldType.(*types.Function); ok {
			return a.analyzeCallValue(expr, fld, ft)
		}
		a.reporter.Report(report.NewError(
			field.Field.Pos, report.NotCallable,
			"field `%s` has type `%s`, which is not callable", field.Field.Text, fldType,
		).WithHelp("only function values and methods can be called"))
		return nil, nil
	}
	var inherent *hir.Method
	if !hasExplicitTypeArgs {
		for _, m := range a.globalMethods {
			if m == nil || !m.Inherent || m.Generic || m.Receiver == hir.ReceiverNone || m.Name != field.Field.Text || !types.Equal(m.SelfType, base) {
				continue
			}
			if a.isValidationOnlyMethodHidden(m) {
				continue
			}
			inherent = m
			break
		}
	}
	if inherent != nil {
		return a.buildMethodCall(expr, field, recv, recvType, inherent)
	}
	if gm := a.findGenericInherentMethod(base, field.Field.Text); gm != nil {
		return a.analyzeGenericMethodCall(expr, field, recv, recvType, gm, base, expected)
	}
	a.instantiateGenericInherentImplsFor(base)
	if !hasExplicitTypeArgs {
		for _, m := range a.globalMethods {
			if m == nil || !m.Inherent || m.Generic || m.Receiver == hir.ReceiverNone || m.Name != field.Field.Text || !types.Equal(m.SelfType, base) {
				continue
			}
			if a.isValidationOnlyMethodHidden(m) {
				continue
			}
			return a.buildMethodCall(expr, field, recv, recvType, m)
		}
	}
	if gm := a.findGenericInherentMethod(base, field.Field.Text); gm != nil {
		return a.analyzeGenericMethodCall(expr, field, recv, recvType, gm, base, expected)
	}
	if proj, ok := base.(*types.Projection); ok {
		if result, typ, found := a.analyzeProjectionBoundMethodCall(expr, field, recv, recvType, proj); found {
			return result, typ
		}
	}
	// trait 默认方法或验证辅助实例在 trait 上下文中按当前 trait 及其父 trait / 假设槽位解析。
	if a.currentImpl == nil && (a.implSelf == nil || types.Equal(a.implSelf, types.SelfType)) && types.Equal(base, types.SelfType) {
		candidates := a.collectTraitSlotMethodCandidatesWithDominance(a.traitSlotTraitsForType(base), field.Field.Text, true, true)
		if len(candidates) == 1 {
			c := candidates[0]
			return a.buildTraitSlotCall(expr, field, recv, recvType, c.trait, c.method)
		}
		if len(candidates) > 1 {
			names := make([]string, 0, len(candidates))
			for _, c := range candidates {
				names = append(names, c.trait.Name)
			}
			a.reporter.Report(report.NewError(
				field.Field.Pos, report.AmbiguousMethod,
				"method `%s` is ambiguous for type `%s`; candidates: %s", field.Field.Text, base, joinNames(names),
			).WithHelp("use fully qualified call syntax `Trait::%s(receiver, ...)`", field.Field.Text))
			return nil, nil
		}
	}
	a.instantiateGenericTraitImplsFor(base)
	candidates, genericCandidates := a.collectMethodCandidates(base, field.Field.Text)
	if hasExplicitTypeArgs {
		candidates = nil
	} else {
		candidates = append(candidates, a.builtinMethodCandidates(base, field.Field.Text, expected)...)
	}
	total := len(candidates) + len(genericCandidates)
	if total == 1 {
		if len(candidates) == 1 {
			return a.buildMethodCall(expr, field, recv, recvType, candidates[0])
		}
		return a.analyzeGenericMethodCall(expr, field, recv, recvType, genericCandidates[0], base, expected)
	}
	if total > 1 {
		names := make([]string, 0, total)
		for _, c := range candidates {
			names = append(names, c.Trait.Name)
		}
		for _, gm := range genericCandidates {
			names = append(names, gm.trait.Name)
		}
		a.reporter.Report(report.NewError(
			field.Field.Pos, report.AmbiguousMethod,
			"method `%s` is ambiguous for type `%s`; candidates: %s", field.Field.Text, base, joinNames(names),
		).WithHelp("use fully qualified call syntax `Trait::%s(receiver, ...)`", field.Field.Text))
		return nil, nil
	}
	if gm := a.findHiddenGenericInherentMethod(base, field.Field.Text); gm != nil {
		mark := a.reporter.Mark()
		if result, typ := a.analyzeGenericMethodCall(expr, field, recv, recvType, gm, base, expected); result != nil {
			return result, typ
		}
		if mark.Changed() {
			return nil, nil
		}
	}
	// 找到同名关联函数时给出针对性的误用诊断。
	if a.findInherentAssocFn(base, field.Field.Text) != nil || a.findGenericInherentAssocFn(base, field.Field.Text) != nil {
		a.reporter.Report(report.NewError(
			field.Field.Pos, report.AssociatedFunctionAsMethod,
			"`%s` is an associated function, not a method", field.Field.Text,
		).WithHelp("call it as `%s::%s(...)`", base, field.Field.Text))
		return nil, nil
	}
	for _, tr := range a.visibleTraits() {
		if tm := a.findTraitMethod(tr, field.Field.Text); tm != nil && tm.Receiver == hir.ReceiverNone {
			a.reporter.Report(report.NewError(
				field.Field.Pos, report.AssociatedFunctionAsMethod,
				"`%s::%s` is an associated function, not a method", tr.Name, field.Field.Text,
			).WithHelp("call it as `%s::%s(...)`", tr.Name, field.Field.Text))
			return nil, nil
		}
	}
	var relatedTraits []*hir.Trait
	for _, tr := range a.visibleTraits() {
		if tm := a.findTraitMethod(tr, field.Field.Text); tm != nil && tm.Receiver != hir.ReceiverNone {
			if a.methodMissingTraitCandidate(tr, base) {
				relatedTraits = append(relatedTraits, tr)
			}
		}
	}
	if len(relatedTraits) == 1 {
		tr := relatedTraits[0]
		a.reporter.Report(report.NewError(
			expr.Position(), report.MissingTraitImpl,
			"type `%s` does not implement trait `%s`", base, tr.Name,
		).WithHelp("implement `%s` for `%s`", tr.Name, base))
		return nil, nil
	}
	if len(relatedTraits) > 1 {
		names := make([]string, 0, len(relatedTraits))
		for _, tr := range relatedTraits {
			names = append(names, tr.Name)
		}
		a.reporter.Report(report.NewError(
			field.Field.Pos, report.MethodNotFound,
			"type `%s` has no method `%s`", base, field.Field.Text,
		).WithHelp("implement one of the candidate traits (%s) for `%s`", joinNames(names), base))
		return nil, nil
	}
	if desc, ok := prelude.GenericTraitByMethod(field.Field.Text); ok &&
		desc.Method != nil && desc.Method.Receiver == hir.ReceiverNone &&
		desc.Conversion != nil && desc.Conversion.FromIdentity &&
		a.builtinGenericTraitAvailable(desc.Name) {
		displayName := desc.MethodDisplayName()
		a.reporter.Report(report.NewError(
			field.Field.Pos, report.AssociatedFunctionAsMethod,
			"`%s` is an associated function, not a method", displayName,
		).WithHelp("call it as `%s(...)`", displayName))
		return nil, nil
	}
	a.reporter.Report(report.NewError(
		field.Field.Pos, report.MethodNotFound,
		"type `%s` has no method `%s`", base, field.Field.Text,
	).WithHelp("declare an inherent method or implement a trait providing `%s`", field.Field.Text))
	return nil, nil
}

func (a *Analyzer) projectionBoundTraits(p *types.Projection) []*hir.Trait {
	if p == nil {
		return nil
	}
	var bounds []hir.TraitKey
	if a.currentTrait != nil {
		for _, assoc := range a.currentTrait.AssocTypes {
			if assoc != nil && assoc.Name == p.Name {
				bounds = append(bounds, assoc.Bounds...)
				break
			}
		}
	}
	if len(bounds) == 0 && p.Trait != "" {
		name := p.Trait
		if idx := strings.LastIndex(name, "::"); idx >= 0 {
			name = name[idx+2:]
		}
		var candidates []*hir.Trait
		if sym, ok := a.traitSymbols[name]; ok && sym != nil {
			candidates = append(candidates, sym.hir)
		}
		if tr, ok := a.globTraits[name]; ok {
			candidates = append(candidates, tr)
		}
		if tr := a.builtinTrait(name); tr != nil {
			candidates = append(candidates, tr)
		}
		for _, tr := range candidates {
			for _, assoc := range tr.AssocTypes {
				if assoc != nil && assoc.Name == p.Name {
					bounds = append(bounds, assoc.Bounds...)
					goto found
				}
			}
		}
	found:
	}
	var result []*hir.Trait
	seen := make(map[hir.TraitKey]bool)
	var add func(*hir.Trait)
	add = func(t *hir.Trait) {
		if t == nil || seen[t.Key()] {
			return
		}
		seen[t.Key()] = true
		result = append(result, t)
		for _, parentKey := range t.Supertraits {
			add(a.traitByKey(parentKey))
		}
	}
	for _, key := range bounds {
		add(a.traitByKey(key))
	}
	if a.typeAssumptions != nil {
		for _, trait := range a.assumedTraitsForType(a.typeAssumptions, p) {
			add(trait)
		}
	}
	return result
}

func (a *Analyzer) analyzeProjectionBoundMethodCall(expr *ast.CallExpr, field *ast.FieldExpr, recv hir.Expr, recvType types.Type, proj *types.Projection) (hir.Expr, types.Type, bool) {
	candidates := a.collectTraitSlotMethodCandidatesWithDominance(a.projectionBoundTraits(proj), field.Field.Text, true, false)
	if len(candidates) == 1 {
		c := candidates[0]
		result, typ := a.buildTraitSlotCall(expr, field, recv, recvType, c.trait, c.method)
		return result, typ, true
	}
	if len(candidates) > 1 {
		names := make([]string, 0, len(candidates))
		for _, c := range candidates {
			names = append(names, c.trait.Name)
		}
		a.reporter.Report(report.NewError(
			field.Field.Pos, report.AmbiguousMethod,
			"method `%s` is ambiguous for type `%s`; candidates: %s", field.Field.Text, proj, joinNames(names),
		).WithHelp("use fully qualified call syntax `Trait::%s(receiver, ...)`", field.Field.Text))
		return nil, nil, true
	}
	return nil, nil, false
}

func (a *Analyzer) collectMethodCandidates(base types.Type, name string) ([]*hir.Method, []*genericMethod) {
	var candidates []*hir.Method
	var genericCandidates []*genericMethod
	seenTraits := make(map[hir.TraitKey]bool)
	for _, m := range a.globalMethods {
		if m == nil || m.Inherent || m.Generic || m.Trait.IsZero() || m.Receiver == hir.ReceiverNone {
			continue
		}
		if m.Name != name || !types.Equal(m.SelfType, base) {
			continue
		}
		if a.isValidationOnlyMethodHidden(m) {
			continue
		}
		trait := a.traitByKey(m.Trait)
		if trait == nil || !a.traitInScope(trait) || seenTraits[m.Trait] {
			continue
		}
		seenTraits[m.Trait] = true
		candidates = append(candidates, m)
	}
	if a.genericMethodStore != nil {
		for _, gm := range a.genericMethodStore.methods {
			if gm == nil || gm.inherent || gm.trait == nil || gm.receiver == hir.ReceiverNone {
				continue
			}
			if a.isValidationOnlyGenericMethodHidden(gm) {
				continue
			}
			if gm.name != name || gm.selfType == nil || !types.Equal(gm.selfType, base) {
				continue
			}
			key := gm.trait.Key()
			if seenTraits[key] || a.concreteTraitMethodExists(base, key, gm.name) {
				continue
			}
			trait := a.traitByKey(key)
			if trait == nil || !a.traitInScope(trait) {
				continue
			}
			seenTraits[key] = true
			genericCandidates = append(genericCandidates, gm)
		}
	}
	candidates = a.filterDominatedMethods(candidates, base)
	genericCandidates = a.filterDominatedGenericMethods(genericCandidates, base)
	candidates, genericCandidates = a.filterDominatedCombinedMethods(candidates, genericCandidates, base)
	return candidates, genericCandidates
}

// filterDominatedCombinedMethods 在具体方法与泛型方法两个列表之间应用同一
// trait 支配关系，避免子 trait 的泛型覆盖方法与被覆盖的父 trait 具体方法同时
// 存活而误报歧义。
func (a *Analyzer) filterDominatedCombinedMethods(concrete []*hir.Method, generic []*genericMethod, base types.Type) ([]*hir.Method, []*genericMethod) {
	if len(concrete) == 0 || len(generic) == 0 {
		return concrete, generic
	}
	filteredConcrete := make([]*hir.Method, 0, len(concrete))
	for _, cand := range concrete {
		if cand == nil {
			continue
		}
		dominated := false
		for _, other := range generic {
			if other == nil || other.trait == nil {
				continue
			}
			if a.methodTraitDominates(other.trait.Key(), cand.Trait, base) {
				dominated = true
				break
			}
		}
		if !dominated {
			filteredConcrete = append(filteredConcrete, cand)
		}
	}
	filteredGeneric := make([]*genericMethod, 0, len(generic))
	for _, cand := range generic {
		if cand == nil || cand.trait == nil {
			continue
		}
		dominated := false
		for _, other := range concrete {
			if other == nil {
				continue
			}
			if a.methodTraitDominates(other.Trait, cand.trait.Key(), base) {
				dominated = true
				break
			}
		}
		if !dominated {
			filteredGeneric = append(filteredGeneric, cand)
		}
	}
	return filteredConcrete, filteredGeneric
}

func (a *Analyzer) methodTraitDominates(winnerKey, loserKey hir.TraitKey, base types.Type) bool {
	if winnerKey == loserKey || winnerKey.IsZero() || loserKey.IsZero() {
		return false
	}
	winner := a.traitByKey(winnerKey)
	loser := a.traitByKey(loserKey)
	if winner == nil || loser == nil {
		return false
	}
	if a.traitHasSupertrait(winner, loser) {
		return true
	}
	if a.currentTrait != nil && winnerKey == a.currentTrait.Key() {
		resolvingSelf := types.Equal(base, types.SelfType) ||
			(a.currentImpl != nil && a.implSelf != nil && types.Equal(base, a.implSelf))
		if resolvingSelf {
			return true
		}
	}
	return false
}

func (a *Analyzer) filterDominatedMethods(candidates []*hir.Method, base types.Type) []*hir.Method {
	if len(candidates) <= 1 {
		return candidates
	}
	out := make([]*hir.Method, 0, len(candidates))
	for i, cand := range candidates {
		dominated := false
		for j, other := range candidates {
			if i == j {
				continue
			}
			if a.methodTraitDominates(other.Trait, cand.Trait, base) {
				dominated = true
				break
			}
		}
		if !dominated {
			out = append(out, cand)
		}
	}
	return out
}

func (a *Analyzer) filterDominatedGenericMethods(candidates []*genericMethod, base types.Type) []*genericMethod {
	if len(candidates) <= 1 {
		return candidates
	}
	out := make([]*genericMethod, 0, len(candidates))
	for i, cand := range candidates {
		dominated := false
		for j, other := range candidates {
			if i == j || cand == nil || other == nil || cand.trait == nil || other.trait == nil {
				continue
			}
			if a.methodTraitDominates(other.trait.Key(), cand.trait.Key(), base) {
				dominated = true
				break
			}
		}
		if !dominated {
			out = append(out, cand)
		}
	}
	return out
}

func (a *Analyzer) traitInScope(trait *hir.Trait) bool {
	if trait == nil {
		return false
	}
	if a.boundTraits[trait.Key()] {
		return true
	}
	if trait.PackagePath == a.packagePath {
		return true
	}
	if trait.PackagePath == prelude.PackagePath {
		return true
	}
	if tr, ok := a.globTraits[trait.Name]; ok && sameTrait(tr.Key(), trait) {
		return true
	}
	if trait.TypeArgs != "" {
		if tmpl, ok := a.globGenericTraits[trait.Name]; ok &&
			tmpl.packagePath == trait.PackagePath {
			return true
		}
		if tmpl, ok := a.genericTraits[trait.Name]; ok &&
			tmpl.packagePath == trait.PackagePath {
			return true
		}
	}
	for cur := a.currentTrait; cur != nil; {
		if sameTrait(cur.Key(), trait) || a.traitHasSupertrait(cur, trait) {
			return true
		}
		break
	}
	return false
}

type traitSlotMethodCandidate struct {
	trait  *hir.Trait
	method *hir.TraitMethod
}

// collectTraitSlotMethodCandidates 收集 trait 槽位链中同名的全部候选方法：
// 当前 trait 或子 trait 明确覆盖父 trait 同名方法时视为唯一；无支配关系的多个
// 候选（例如两个父 trait 或两个验证假设 trait 都定义同名方法）必须报告歧义。
func (a *Analyzer) collectTraitSlotMethodCandidates(traits []*hir.Trait, name string, wantReceiver bool) []traitSlotMethodCandidate {
	return a.collectTraitSlotMethodCandidatesWithDominance(traits, name, wantReceiver, true)
}

func (a *Analyzer) collectTraitSlotMethodCandidatesWithDominance(traits []*hir.Trait, name string, wantReceiver bool, allowCurrentTraitDominance bool) []traitSlotMethodCandidate {
	var all []traitSlotMethodCandidate
	seen := make(map[hir.TraitKey]bool)
	for _, trait := range traits {
		if trait == nil || seen[trait.Key()] {
			continue
		}
		tm := a.findTraitMethod(trait, name)
		if tm == nil {
			continue
		}
		if wantReceiver && tm.Receiver == hir.ReceiverNone {
			continue
		}
		if !wantReceiver && tm.Receiver != hir.ReceiverNone {
			continue
		}
		seen[trait.Key()] = true
		all = append(all, traitSlotMethodCandidate{trait: trait, method: tm})
	}
	if len(all) <= 1 {
		return all
	}
	dominates := func(winner, loser traitSlotMethodCandidate) bool {
		if winner.trait == nil || loser.trait == nil {
			return false
		}
		if winner.trait.Key() == loser.trait.Key() {
			return false
		}
		if allowCurrentTraitDominance && a.currentTrait != nil && winner.trait.Key() == a.currentTrait.Key() {
			return true
		}
		return a.traitHasSupertrait(winner.trait, loser.trait)
	}
	var result []traitSlotMethodCandidate
	for i, cand := range all {
		dominated := false
		for j, other := range all {
			if i == j {
				continue
			}
			if dominates(other, cand) {
				dominated = true
				break
			}
		}
		if !dominated {
			result = append(result, cand)
		}
	}
	return result
}

// traitSlotTraitsForType 返回抽象类型（尤其是 Self）方法查找可用的 trait 槽位链：
// 当前 trait 优先，其后是传递父 trait 与验证假设中记录的 trait。
func (a *Analyzer) traitSlotTraitsForType(base types.Type) []*hir.Trait {
	var result []*hir.Trait
	seen := make(map[hir.TraitKey]bool)
	var addChain func(*hir.Trait)
	addChain = func(trait *hir.Trait) {
		if trait == nil || seen[trait.Key()] {
			return
		}
		seen[trait.Key()] = true
		result = append(result, trait)
		for _, parentKey := range trait.Supertraits {
			if parent := a.traitByKeyForProbe(parentKey); parent != nil {
				addChain(parent)
			}
		}
	}
	if types.Equal(base, types.SelfType) && a.currentTrait != nil {
		addChain(a.currentTrait)
	}
	for _, trait := range a.assumedTraitsForType(a.typeAssumptions, base) {
		addChain(trait)
		for _, parentKey := range trait.Supertraits {
			if parent := a.traitByKeyForProbe(parentKey); parent != nil {
				addChain(parent)
			}
		}
	}
	return result
}

func (a *Analyzer) traitHasSupertrait(trait, target *hir.Trait) bool {
	seen := make(map[hir.TraitKey]bool)
	var visit func(*hir.Trait) bool
	visit = func(t *hir.Trait) bool {
		if t == nil || seen[t.Key()] {
			return false
		}
		seen[t.Key()] = true
		for _, parentKey := range t.Supertraits {
			if target != nil && sameTraitKey(parentKey, target.Key()) {
				return true
			}
			p := a.traitByKeyForProbe(parentKey)
			if p == nil {
				continue
			}
			if target != nil && sameTraitKey(p.Key(), target.Key()) {
				return true
			}
			if visit(p) {
				return true
			}
		}
		return false
	}
	return visit(trait)
}

// methodMissingTraitCandidate 判断 trait 是否与该类型真正相关（约束、假设或
// 存在的泛型/具体实现模板），避免把无关可见 trait 的方法名误报为缺失实现。
func (a *Analyzer) methodMissingTraitCandidate(trait *hir.Trait, base types.Type) bool {
	if a == nil || trait == nil || base == nil {
		return false
	}
	if !a.traitInScope(trait) {
		return false
	}
	if a.boundTraits[trait.Key()] {
		return true
	}
	if a.currentTrait != nil && (sameTrait(a.currentTrait.Key(), trait) || a.traitHasSupertrait(a.currentTrait, trait)) {
		return true
	}
	if a.assumptionsImplyTrait(a.typeAssumptions, base, trait) {
		return true
	}
	for _, assumed := range a.assumedTraitsForType(a.typeAssumptions, base) {
		if sameTrait(assumed.Key(), trait) || a.traitHasSupertrait(assumed, trait) {
			return true
		}
	}
	if a.genericImplStore != nil {
		for _, gi := range a.genericImplStore.impls {
			if gi == nil || gi.inherent {
				continue
			}
			if _, ok := a.matchGenericImpl(gi, trait, base); ok {
				return true
			}
		}
	}
	return false
}

func (a *Analyzer) visibleTraits() []*hir.Trait {
	var result []*hir.Trait
	seen := make(map[*hir.Trait]bool)
	add := func(tr *hir.Trait) {
		if tr != nil && !seen[tr] {
			seen[tr] = true
			result = append(result, tr)
		}
	}
	for _, sym := range a.traitOrder {
		add(sym.hir)
	}
	globNames := make([]string, 0, len(a.globTraits))
	for name := range a.globTraits {
		globNames = append(globNames, name)
	}
	sort.Strings(globNames)
	for _, name := range globNames {
		add(a.globTraits[name])
	}
	for cur := a.currentTrait; cur != nil; cur = nil {
		add(cur)
		for _, parentKey := range cur.Supertraits {
			add(a.traitByKey(parentKey))
		}
	}
	return result
}

func (a *Analyzer) buildMethodCall(expr *ast.CallExpr, field *ast.FieldExpr, recv hir.Expr, recvType types.Type, method *hir.Method) (hir.Expr, types.Type) {
	recvArg, ok := a.adaptReceiver(expr.Position(), field.Base, recv, recvType, method)
	if !ok {
		return nil, nil
	}
	return a.finishMethodCall(expr, method, recvArg, expr.Args)
}

func (a *Analyzer) buildTraitSlotCall(expr *ast.CallExpr, field *ast.FieldExpr, recv hir.Expr, recvType types.Type, trait *hir.Trait, tm *hir.TraitMethod) (hir.Expr, types.Type) {
	var selfType types.Type = types.SelfType
	base := recvType
	if ref, ok := recvType.(*types.Ref); ok {
		base = ref.Elem
	}
	if base != nil {
		selfType = base
	}
	method := &hir.Method{Fn: tm.Fn, Name: tm.Fn.Name, SelfType: selfType, Trait: trait.Key(), Receiver: tm.Receiver}
	recvArg, ok := a.adaptReceiver(expr.Position(), field.Base, recv, recvType, method)
	if !ok {
		return nil, nil
	}
	return a.finishMethodCall(expr, method, recvArg, expr.Args)
}

func (a *Analyzer) finishMethodCall(expr *ast.CallExpr, method *hir.Method, recvArg hir.Expr, argExprs []ast.Expr) (hir.Expr, types.Type) {
	fn := method.Fn
	expectedArgs := len(fn.Params) - 1
	if len(argExprs) != expectedArgs {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"method `%s` expects %d argument(s), found %d", method.Name, expectedArgs, len(argExprs),
		).WithHelp("signature: `%s`", functionSignature(fn, method.Name)))
		return nil, nil
	}
	if !a.checkMethodWhereAtCall(method, expr.Position()) {
		return nil, nil
	}
	args := make([]hir.Expr, 0, len(fn.Params))
	args = append(args, recvArg)
	for i, argExpr := range argExprs {
		param := fn.Params[i+1]
		value, valueType := a.analyzeExprWith(argExpr, expectation{
			typ:    param.Local.Type,
			pos:    param.Pos,
			reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", param.Local.Name, method.Name, param.Local.Type),
			code:   report.ArgumentTypeMismatch,
		})
		value, _ = a.adaptCallRefArg(expr.Position(), value, valueType, param.Local.Type)
		args = append(args, value)
	}
	return &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       args,
		Type:       fn.Result,
	}, fn.Result
}

func (a *Analyzer) adaptReceiver(pos reader.Position, recvAST ast.Expr, recv hir.Expr, recvType types.Type, method *hir.Method) (hir.Expr, bool) {
	if len(method.Fn.Params) == 0 {
		return nil, false
	}
	paramType := method.Fn.Params[0].Local.Type
	switch method.Receiver {
	case hir.ReceiverValue:
		if _, isRef := recvType.(*types.Ref); isRef {
			a.reporter.Report(report.NewError(
				pos, report.InvalidReceiver,
				"cannot move receiver of type `%s` out of a reference", recvType,
			).WithHelp("use a method with a `&Self` or `&mut Self` receiver"))
			return nil, false
		}
		return recv, true
	case hir.ReceiverShared:
		if ref, isRef := recvType.(*types.Ref); isRef {
			if ref.Mutable {
				return a.makeRefReborrow(pos, recv, ref, paramType), true
			}
			return recv, true
		}
		if !isPlaceExpr(recvAST) {
			// 临时值可由 lowering 物化到临时槽后借用，借用仅持续本次方法调用。
			return &hir.BorrowExpr{Pos: pos, Value: recv, Type: paramType}, true
		}
		if a.rejectGlobalBorrow(pos, recv) {
			return nil, false
		}
		return &hir.BorrowExpr{Pos: pos, Value: recv, Type: paramType}, true
	case hir.ReceiverMutable:
		if ref, isRef := recvType.(*types.Ref); isRef {
			if !ref.Mutable {
				a.reporter.Report(report.NewError(
					pos, report.InvalidReceiver,
					"cannot call a `&mut self` method through shared reference `%s`", recvType,
				).WithHelp("obtain a mutable binding or `&mut` reference"))
				return nil, false
			}
			return a.makeRefReborrow(pos, recv, ref, paramType), true
		}
		if !a.isMutableHIRPlace(recv) {
			a.reporter.Report(report.NewError(
				pos, report.InvalidReceiver,
				"cannot call a `&mut self` method on an immutable place",
			).WithHelp("declare the receiver binding with `let mut` or pass a `&mut` reference"))
			return nil, false
		}
		if a.rejectGlobalBorrow(pos, recv) {
			return nil, false
		}
		return &hir.BorrowExpr{Pos: pos, Value: recv, Type: paramType}, true
	default:
		return recv, true
	}
}

func isPlaceExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		return true
	case *ast.FieldExpr:
		return isPlaceExpr(e.Base)
	case *ast.IndexExpr:
		return isPlaceExpr(e.Base)
	case *ast.DerefExpr:
		return true
	case *ast.GroupExpr:
		return isPlaceExpr(e.Value)
	default:
		return false
	}
}

func joinNames(names []string) string {
	result := ""
	for i, name := range names {
		if i > 0 {
			result += ", "
		}
		result += name
	}
	return result
}

func (a *Analyzer) analyzeTraitUFCS(expr *ast.CallExpr, trait *hir.Trait, tm *hir.TraitMethod, path []token.Token) (hir.Expr, types.Type) {
	if len(expr.Args) == 0 {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.ArgumentCount,
			"method `%s::%s` requires a receiver argument", trait.Name, tm.Fn.Name,
		).WithHelp("pass the receiver as the first argument"))
		return nil, nil
	}
	recvAST := expr.Args[0]
	recv, recvType := a.analyzeExpr(recvAST, nil)
	if recv == nil || recvType == nil {
		return nil, nil
	}
	base := recvType
	if ref, ok := recvType.(*types.Ref); ok {
		base = ref.Elem
	}
	impl := a.findTraitImpl(trait, base)
	if impl == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.MissingTraitImpl,
			"type `%s` does not implement trait `%s`", base, trait.Name,
		).WithHelp("implement `%s` for `%s`", trait.Name, base))
		return nil, nil
	}
	method := impl.Methods[tm.Fn.Name]
	if method == nil {
		a.reporter.Report(report.NewError(
			pathPosition(path), report.UnknownAssociatedFunction,
			"trait `%s` has no concrete implementation of `%s` for `%s`", trait.Name, tm.Fn.Name, base,
		))
		return nil, nil
	}
	recvArg, ok := a.adaptReceiver(expr.Position(), recvAST, recv, recvType, method)
	if !ok {
		return nil, nil
	}
	return a.finishMethodCall(expr, method, recvArg, expr.Args[1:])
}

func (a *Analyzer) analyzeSelfAssociatedValue(path []token.Token, pos reader.Position) (hir.Expr, types.Type) {
	if len(path) != 2 {
		a.reporter.Report(report.NewError(
			pos, report.UnknownAssociatedItem,
			"expected `Self::associated_item`",
		).WithHelp("use a single associated item name after `Self::`"))
		return nil, nil
	}
	name := path[1].Text
	if a.currentImpl != nil && a.currentTrait != nil {
		if c := a.currentImpl.AssocConsts[name]; c != nil {
			return &hir.ConstRef{Pos: pos, Target: c.Key(), Type: c.Type, Value: c.Value}, c.Type
		}
		for _, tc := range a.currentTrait.AssocConsts {
			if tc.Name == name {
				if tc.HasDefault {
					c := &hir.Const{Name: a.currentTrait.Name + "::" + tc.Name, PackagePath: a.packagePath, NamePos: tc.NamePos, Pos: tc.Pos, Type: tc.Type, Value: tc.Value}
					return &hir.ConstRef{Pos: pos, Target: c.Key(), Type: c.Type, Value: c.Value}, c.Type
				}
				break
			}
		}
		a.reporter.Report(report.NewError(
			pos, report.UnknownAssociatedItem,
			"trait `%s` has no associated constant `%s`", a.currentTrait.Name, name,
		).WithHelp("declare `const %s: ...` in the trait", name))
		return nil, nil
	}
	if a.currentTrait != nil {
		for _, tc := range a.currentTrait.AssocConsts {
			if tc.Name == name {
				c := &hir.Const{Name: a.currentTrait.Name + "::" + tc.Name, PackagePath: a.packagePath, NamePos: tc.NamePos, Pos: tc.Pos, Type: tc.Type, Value: tc.Value}
				return &hir.ConstRef{Pos: pos, Target: c.Key(), Type: c.Type, Value: c.Value}, c.Type
			}
		}
		a.reporter.Report(report.NewError(
			pos, report.UnknownAssociatedItem,
			"trait `%s` has no associated constant `%s`", a.currentTrait.Name, name,
		).WithHelp("declare `const %s: ...` in the trait", name))
		return nil, nil
	}
	a.reporter.Report(report.NewError(
		pos, report.UnknownAssociatedItem,
		"`Self::%s` is not available in this context", name,
	).WithHelp("inherent impls cannot declare associated constants"))
	return nil, nil
}
