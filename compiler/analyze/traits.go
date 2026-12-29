package analyze

import (
	"fmt"
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type traitSymbol struct {
	decl     *ast.TraitDecl
	hir      *hir.Trait
	generic  *genericTrait
	resolved bool
}

type pendingTraitMethod struct {
	decl   *ast.FnDecl
	trait  *hir.Trait
	method *hir.TraitMethod
}

func (a *Analyzer) resolveTrait(sym *traitSymbol) {
	if sym == nil || sym.resolved {
		return
	}
	sym.resolved = true
	prevTrait := a.currentTrait
	a.currentTrait = sym.hir
	defer func() { a.currentTrait = prevTrait }()
	sym.hir.Supertraits = a.resolveTraitRefs(sym.decl.Supertraits)
	seen := make(map[string]bool)
	for _, item := range sym.decl.Items {
		var nameTok token.Token
		switch it := item.(type) {
		case *ast.TraitMethod:
			nameTok = it.Decl.Name
		case *ast.TraitAssocType:
			nameTok = it.Name
		case *ast.TraitConst:
			nameTok = it.Name
		default:
			continue
		}
		if seen[nameTok.Text] {
			a.reporter.Report(report.NewError(
				nameTok.Pos, report.DuplicateDeclaration,
				"trait item `%s` is already defined in trait `%s`", nameTok.Text, sym.hir.Name,
			).WithHelp("give each trait item a unique name"))
			continue
		}
		seen[nameTok.Text] = true
		switch it := item.(type) {
		case *ast.TraitMethod:
			decl := it.Decl
			if len(decl.TypeParams) > 0 {
				a.registerTraitGenericMethod(sym.hir, decl)
				continue
			}
			fn, receiver := a.analyzeTraitMethodSignature(sym.hir, decl)
			if fn != nil {
				method := &hir.TraitMethod{Fn: fn, Receiver: receiver, HasBody: decl.Body != nil}
				sym.hir.Methods = append(sym.hir.Methods, method)
				a.traitMethodDecls[method] = decl
				a.traitDeclStore.decls[method] = decl
				if decl.Body != nil {
					a.pendingTraitMethods = append(a.pendingTraitMethods, pendingTraitMethod{
						decl: decl, trait: sym.hir, method: method,
					})
				}
			}
		case *ast.TraitAssocType:
			assoc := &hir.TraitAssocType{
				Name:    it.Name.Text,
				NamePos: it.Name.Pos,
				Pos:     it.Position(),
				Bounds:  a.resolveTraitRefs(it.Bounds),
			}
			sym.hir.AssocTypes = append(sym.hir.AssocTypes, assoc)
		case *ast.TraitConst:
			if assoc := a.analyzeTraitConst(sym.hir, it); assoc != nil {
				sym.hir.AssocConsts = append(sym.hir.AssocConsts, assoc)
			}
		}
	}
}

func (a *Analyzer) analyzeTraitConst(trait *hir.Trait, decl *ast.TraitConst) *hir.TraitConst {
	declared := a.resolveTypeExpr(decl.Type)
	if declared == nil {
		return nil
	}
	if types.Equal(declared, types.UnitType) {
		a.reporter.Report(report.NewError(
			decl.Type.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type",
		).WithHelp("give the associated constant a value type instead of `unit`"))
		return nil
	}
	assoc := &hir.TraitConst{
		Name:       decl.Name.Text,
		NamePos:    decl.Name.Pos,
		Pos:        decl.Position(),
		Type:       declared,
		HasDefault: decl.Value != nil,
	}
	if decl.Value == nil {
		return assoc
	}
	mark := a.reporter.Mark()
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	expr, actual := a.analyzeExprWith(decl.Value, expectation{
		typ:    declared,
		pos:    decl.Type.Position(),
		reason: fmt.Sprintf("associated constant `%s` is declared with type `%s` here", assoc.Name, declared),
	})
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		return assoc
	}
	if !types.Equal(actual, declared) && !mark.Changed() {
		diag := report.NewError(
			decl.Value.Position(), report.TypeMismatch,
			"associated constant `%s` has type `%s`, expected `%s`", assoc.Name, actual, declared,
		).WithLabel(decl.Type.Position(), "associated constant type is declared here")
		if help := typeMismatchHelp(declared, actual); help != "" {
			diag.WithHelp("%s", help)
		}
		a.reporter.Report(diag)
		return assoc
	}
	value, err := a.evalConst(expr)
	if err != nil {
		a.reportConstEvalError(expr.Position(), fmt.Sprintf("cannot evaluate associated constant `%s`", assoc.Name), err)
		return assoc
	}
	assoc.Value = value
	return assoc
}

func (a *Analyzer) resolveTraitRefs(refs []*ast.TraitRef) []hir.TraitKey {
	var result []hir.TraitKey
	for _, ref := range refs {
		if ref == nil {
			continue
		}
		trait := a.resolveTraitRef(ref)
		if trait != nil {
			result = append(result, trait.Key())
		}
	}
	return result
}

func (a *Analyzer) resolveTraitRef(ref *ast.TraitRef) *hir.Trait {
	name := ref.Segments[len(ref.Segments)-1]
	if tmpl := a.lookupGenericTraitTemplate(ref); tmpl != nil {
		if tmpl.builtin {
			if len(ref.Args) != len(tmpl.params) {
				a.reporter.Report(report.NewError(
					ref.Position(), report.InvalidTypeArguments,
					"generic trait `%s` expects %d type argument(s), found %d", name.Text, len(tmpl.params), len(ref.Args),
				).WithHelp("provide exactly %d type argument(s)", len(tmpl.params)))
				return nil
			}
			args, ok := a.resolveBuiltinTraitArgs(ref.Args)
			if !ok {
				return nil
			}
			return a.builtinGenericTrait(tmpl.name, args)
		}
		if len(ref.Segments) > 1 {
			exp, nameTok, ok := a.resolveExternalPackage(ref.Segments)
			if !ok {
				a.reporter.Report(report.NewError(
					ref.Position(), report.UnknownPath,
					"unknown trait path `%s`", joinTokenText(ref.Segments, "::"),
				))
				return nil
			}
			if !tmpl.decl.Pub {
				a.reporter.Report(report.NewError(
					ref.Position(), report.PrivateItem,
					"trait `%s` in package `%s` is private", nameTok.Text, exp.Path,
				).WithHelp("mark the trait with `pub` or use it inside its declaring package"))
				return nil
			}
		}
		if len(ref.Args) != len(tmpl.params) {
			a.reporter.Report(report.NewError(
				ref.Position(), report.InvalidTypeArguments,
				"generic trait `%s` expects %d type argument(s), found %d", name.Text, len(tmpl.params), len(ref.Args),
			).WithHelp("provide exactly %d type argument(s)", len(tmpl.params)))
			return nil
		}
		args, ok := a.resolveGenericArgs(tmpl.owner, tmpl.params, ref.Args)
		if !ok {
			return nil
		}
		return tmpl.owner.instantiateGenericTrait(tmpl, args, a, ref.Position())
	}
	if len(ref.Args) != 0 {
		a.reporter.Report(report.NewError(
			ref.Position(), report.InvalidTypeArguments,
			"trait `%s` does not take type arguments", name.Text,
		).WithHelp("remove the `::<...>` type arguments"))
		return nil
	}
	if len(ref.Segments) == 1 {
		if sym, ok := a.traitSymbols[name.Text]; ok {
			if sym.generic != nil {
				a.reporter.Report(report.NewError(
					ref.Position(), report.InvalidTypeArguments,
					"generic trait `%s` requires %d type argument(s)", name.Text, len(sym.generic.params),
				).WithHelp("write `%s::<...>` with concrete type arguments", name.Text))
				return nil
			}
			return sym.hir
		}
		if trait, ok := a.globTraits[name.Text]; ok {
			return trait
		}
		if tmpl, ok := a.globGenericTraits[name.Text]; ok {
			a.reporter.Report(report.NewError(
				ref.Position(), report.InvalidTypeArguments,
				"generic trait `%s` requires %d type argument(s)", name.Text, len(tmpl.params),
			).WithHelp("write `%s::<...>` with concrete type arguments", name.Text))
			return nil
		}
		if trait := a.builtinTrait(name.Text); trait != nil {
			return trait
		}
	}
	if len(ref.Segments) > 1 {
		exp, nameTok, ok := a.resolveExternalPackage(ref.Segments)
		if !ok {
			a.reporter.Report(report.NewError(
				ref.Position(), report.UnknownPath,
				"unknown trait path `%s`", joinTokenText(ref.Segments, "::"),
			))
			return nil
		}
		if trait, ok := exp.Traits[nameTok.Text]; ok {
			if !trait.Pub {
				a.reporter.Report(report.NewError(
					ref.Position(), report.PrivateItem,
					"trait `%s` in package `%s` is private", nameTok.Text, exp.Path,
				).WithHelp("mark the trait with `pub` or use it inside its declaring package"))
				return nil
			}
			return trait
		}
		if tmpl, ok := exp.GenericTraits[nameTok.Text]; ok {
			a.reporter.Report(report.NewError(
				ref.Position(), report.InvalidTypeArguments,
				"generic trait `%s` requires %d type argument(s)", nameTok.Text, len(tmpl.params),
			).WithHelp("write `%s::<...>` with concrete type arguments", nameTok.Text))
			return nil
		}
	}
	a.reporter.Report(report.NewError(
		ref.Position(), report.UnknownTrait,
		"unknown trait `%s`", name.Text,
	).WithHelp("declare the trait in this package or import it from its package"))
	return nil
}

func joinTokenText(segments []token.Token, sep string) string {
	result := ""
	for i, seg := range segments {
		if i > 0 {
			result += sep
		}
		result += seg.Text
	}
	return result
}

func (a *Analyzer) analyzeTraitMethodSignature(trait *hir.Trait, decl *ast.FnDecl) (*hir.Function, hir.ReceiverKind) {
	fn := &hir.Function{
		Name:           decl.Name.Text,
		NamePos:        decl.Name.Pos,
		PackagePath:    a.packagePath,
		ExplicitResult: decl.Result != nil,
		Result:         types.UnitType,
		Pos:            decl.Position(),
		DisplayName:    trait.Name + "::" + decl.Name.Text,
	}
	if decl.Result != nil {
		result := a.resolveTypeExprAt(decl.Result, typePosForbidden)
		if result == nil {
			return nil, hir.ReceiverNone
		}
		fn.Result = result
	}
	seen := make(map[string]bool, len(decl.Params))
	receiver := hir.ReceiverNone
	for i, param := range decl.Params {
		if seen[param.Name.Text] {
			a.reporter.Report(report.NewError(
				param.Name.Pos, report.DuplicateParameter,
				"parameter `%s` is already defined", param.Name.Text,
			))
			continue
		}
		seen[param.Name.Text] = true
		paramType := a.resolveTypeExprAt(param.Type, typePosParam)
		if paramType == nil {
			continue
		}
		if types.Equal(paramType, types.UnitType) {
			a.reporter.Report(report.NewError(
				param.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("remove `unit` from this parameter; parameters must have a value type"))
			continue
		}
		if param.Name.Kind == token.Self {
			if i != 0 {
				a.reporter.Report(report.NewError(
					param.Name.Pos, report.InvalidSelfReceiver,
					"`self` must be the first parameter of a method",
				).WithHelp("move the receiver to the first parameter position"))
				continue
			}
			kind, ok := receiverKindFor(paramType, types.SelfType)
			if !ok {
				a.reporter.Report(report.NewError(
					param.Type.Position(), report.InvalidSelfReceiver,
					"method receiver must have type `Self`, `&Self`, or `&mut Self`",
				).WithHelp("write `self: Self`, `self: &Self`, or `self: &mut Self`"))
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
	return fn, receiver
}

func receiverKindFor(t types.Type, selfType types.Type) (hir.ReceiverKind, bool) {
	if types.Equal(t, selfType) {
		return hir.ReceiverValue, true
	}
	ref, ok := t.(*types.Ref)
	if !ok || !types.Equal(ref.Elem, selfType) {
		return hir.ReceiverNone, false
	}
	if ref.Mutable {
		return hir.ReceiverMutable, true
	}
	return hir.ReceiverShared, true
}

func (a *Analyzer) checkTraitCycles() {
	const (
		unvisited = iota
		visiting
		visited
	)
	state := make(map[hir.TraitKey]int)
	reported := false
	var visit func(*hir.Trait)
	visit = func(trait *hir.Trait) {
		key := trait.Key()
		switch state[key] {
		case visiting:
			if !reported {
				a.reporter.Report(report.NewError(
					trait.NamePos, report.CyclicTrait,
					"trait `%s` is part of a cyclic supertrait relationship", trait.Name,
				).WithHelp("remove the cycle so the supertrait graph is acyclic"))
				reported = true
			}
			return
		case visited:
			return
		}
		state[key] = visiting
		for _, parentKey := range trait.Supertraits {
			if parent := a.traitByKey(parentKey); parent != nil {
				visit(parent)
			}
		}
		state[key] = visited
	}
	for _, sym := range a.traitOrder {
		visit(sym.hir)
	}
}

func (a *Analyzer) builtinTrait(name string) *hir.Trait {
	if trait := a.builtinTraits[name]; trait != nil {
		return trait
	}
	key := hir.TraitKey{PackagePath: prelude.PackagePath, Name: name, Builtin: true}
	if existing, ok := a.symbols.Trait(key); ok {
		a.builtinTraits[name] = existing
		return existing
	}
	trait := prelude.BuiltinTrait(a.typeCtx, name)
	if trait != nil {
		a.symbols.AddTrait(trait)
		a.builtinTraits[name] = trait
	}
	return trait
}

func (a *Analyzer) traitByKey(key hir.TraitKey) *hir.Trait {
	if key.IsZero() {
		return nil
	}
	if key.Builtin {
		if key.TypeArgs != "" {
			if trait, ok := a.symbols.Trait(key); ok {
				return trait
			}
			return nil
		}
		return a.builtinTrait(key.Name)
	}
	if trait, ok := a.symbols.Trait(key); ok {
		return trait
	}
	for _, trait := range a.globTraits {
		if trait.Key() == key {
			return trait
		}
	}
	return nil
}

func isCopyTrait(key hir.TraitKey) bool {
	return key.Builtin && key.Name == "Copy"
}

func isDropTrait(key hir.TraitKey) bool {
	return key.Builtin && key.Name == "Drop"
}
