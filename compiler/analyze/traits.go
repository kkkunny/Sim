package analyze

import (
	"fmt"
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type traitSymbol struct {
	decl     *ast.TraitDecl
	hir      *hir.Trait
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
			fn, receiver := a.analyzeTraitMethodSignature(sym.hir, decl)
			if fn != nil {
				method := &hir.TraitMethod{Fn: fn, Receiver: receiver, HasBody: decl.Body != nil}
				sym.hir.Methods = append(sym.hir.Methods, method)
				a.traitMethodDecls[method] = decl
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
	value, err := consteval.Eval(expr)
	if err != nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"cannot evaluate associated constant `%s`: %v", assoc.Name, err,
		))
		return assoc
	}
	assoc.Value = value
	return assoc
}

func (a *Analyzer) resolveTraitRefs(refs []*ast.TraitRef) []*hir.Trait {
	var result []*hir.Trait
	for _, ref := range refs {
		if ref == nil {
			continue
		}
		trait := a.resolveTraitRef(ref)
		if trait != nil {
			result = append(result, trait)
		}
	}
	return result
}

func (a *Analyzer) resolveTraitRef(ref *ast.TraitRef) *hir.Trait {
	name := ref.Segments[len(ref.Segments)-1]
	if len(ref.Args) != 0 {
		a.reporter.Report(report.NewError(
			ref.Position(), report.InvalidTypeArguments,
			"trait `%s` does not take type arguments", name.Text,
		).WithHelp("remove the `<...>` type arguments"))
		return nil
	}
	if len(ref.Segments) == 1 {
		if sym, ok := a.traitSymbols[name.Text]; ok {
			return sym.hir
		}
		if trait, ok := a.globTraits[name.Text]; ok {
			return trait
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
	state := make(map[*hir.Trait]int)
	reported := false
	var visit func(*hir.Trait)
	visit = func(trait *hir.Trait) {
		switch state[trait] {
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
		state[trait] = visiting
		for _, parent := range trait.Supertraits {
			if parent != nil {
				visit(parent)
			}
		}
		state[trait] = visited
	}
	for _, sym := range a.traitOrder {
		visit(sym.hir)
	}
}

func (a *Analyzer) builtinTrait(name string) *hir.Trait {
	switch name {
	case "Copy", "Drop", "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor", "Shl", "Shr", "Neg", "Not", "PartialEq", "Eq", "PartialOrd", "Ord", "Index":
	default:
		return nil
	}
	if trait := a.builtinTraits[name]; trait != nil {
		return trait
	}
	trait := &hir.Trait{Name: name, PackagePath: "std", Builtin: true}
	switch name {
	case "Drop":
		fn := &hir.Function{
			Name:        "drop",
			Result:      types.UnitType,
			DisplayName: "Drop::drop",
			Params: []*hir.Param{{
				Local: &hir.Local{Name: "self", Type: &types.Ref{Elem: types.SelfType, Mutable: true}},
			}},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverMutable}}
	case "PartialEq":
		fn := &hir.Function{
			Name: "eq", Result: types.BoolType, DisplayName: "PartialEq::eq",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: &types.Ref{Elem: types.SelfType}}},
				{Local: &hir.Local{Name: "rhs", Type: &types.Ref{Elem: types.SelfType}}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Eq":
		trait.Supertraits = []*hir.Trait{a.builtinTrait("PartialEq")}
	case "PartialOrd":
		optionOrdering, _ := types.InstantiatePreludeGeneric("Option", []types.Type{types.PreludeOrdering()})
		fn := &hir.Function{
			Name: "partial_cmp", Result: optionOrdering, DisplayName: "PartialOrd::partial_cmp",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: &types.Ref{Elem: types.SelfType}}},
				{Local: &hir.Local{Name: "rhs", Type: &types.Ref{Elem: types.SelfType}}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Index":
		trait.AssocTypes = []*hir.TraitAssocType{{Name: "Output"}}
		fn := &hir.Function{
			Name: "index", Result: &types.Projection{Trait: "std::Index", Name: "Output"}, DisplayName: "Index::index",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: &types.Ref{Elem: types.SelfType}}},
				{Local: &hir.Local{Name: "i", Type: types.Usize}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Ord":
		trait.Supertraits = []*hir.Trait{a.builtinTrait("PartialOrd"), a.builtinTrait("Eq")}
		fn := &hir.Function{
			Name: "cmp", Result: types.PreludeOrdering(), DisplayName: "Ord::cmp",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: &types.Ref{Elem: types.SelfType}}},
				{Local: &hir.Local{Name: "rhs", Type: &types.Ref{Elem: types.SelfType}}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Neg", "Not":
		methodName := "neg"
		if name == "Not" {
			methodName = "not"
		}
		trait.Methods = []*hir.TraitMethod{{Fn: &hir.Function{
			Name: methodName, Result: types.SelfType, DisplayName: name + "::" + methodName,
			Params: []*hir.Param{{Local: &hir.Local{Name: "self", Type: types.SelfType}}},
		}, Receiver: hir.ReceiverValue}}
	case "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor", "Shl", "Shr":
		methodName := map[string]string{
			"Add": "add", "Sub": "sub", "Mul": "mul", "Div": "div", "Rem": "rem",
			"BitAnd": "bitand", "BitOr": "bitor", "BitXor": "bitxor", "Shl": "shl", "Shr": "shr",
		}[name]
		trait.Methods = []*hir.TraitMethod{{Fn: builtinBinaryFn(methodName, types.SelfType), Receiver: hir.ReceiverValue}}
	}
	a.builtinTraits[name] = trait
	return trait
}

func builtinBinaryFn(name string, operand types.Type) *hir.Function {
	return &hir.Function{
		Name:        name,
		Result:      types.SelfType,
		DisplayName: name,
		Params: []*hir.Param{
			{Local: &hir.Local{Name: "self", Type: operand}},
			{Local: &hir.Local{Name: "rhs", Type: operand}},
		},
	}
}

func isCopyTrait(trait *hir.Trait) bool {
	return trait != nil && trait.Builtin && trait.Name == "Copy"
}

func isDropTrait(trait *hir.Trait) bool {
	return trait != nil && trait.Builtin && trait.Name == "Drop"
}
