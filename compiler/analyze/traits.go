package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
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
	seen := make(map[string]bool)
	for _, item := range sym.decl.Items {
		method, ok := item.(*ast.TraitMethod)
		if !ok {
			continue
		}
		decl := method.Decl
		if seen[decl.Name.Text] {
			a.reporter.Report(report.NewError(
				decl.Name.Pos, report.DuplicateDeclaration,
				"trait item `%s` is already defined in trait `%s`", decl.Name.Text, sym.hir.Name,
			).WithHelp("give each trait item a unique name"))
			continue
		}
		seen[decl.Name.Text] = true
		fn, receiver := a.analyzeTraitMethodSignature(sym.hir, decl)
		if fn != nil {
			method := &hir.TraitMethod{Fn: fn, Receiver: receiver, HasBody: decl.Body != nil}
			sym.hir.Methods = append(sym.hir.Methods, method)
			if decl.Body != nil {
				a.pendingTraitMethods = append(a.pendingTraitMethods, pendingTraitMethod{
					decl: decl, trait: sym.hir, method: method,
				})
			}
		}
	}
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
		result := a.resolveTypeExpr(decl.Result)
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
		paramType := a.resolveTypeExpr(param.Type)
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
			kind, ok := receiverKindOf(paramType)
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

func receiverKindOf(t types.Type) (hir.ReceiverKind, bool) {
	if types.Equal(t, types.SelfType) {
		return hir.ReceiverValue, true
	}
	ref, ok := t.(*types.Ref)
	if !ok || !types.Equal(ref.Elem, types.SelfType) {
		return hir.ReceiverNone, false
	}
	if ref.Mutable {
		return hir.ReceiverMutable, true
	}
	return hir.ReceiverShared, true
}
