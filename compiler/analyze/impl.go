package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type pendingImplMethod struct {
	decl     *ast.FnDecl
	impl     *hir.TraitImpl
	selfType types.Type
	trait    *hir.Trait
	method   *hir.Method
	subst    map[string]types.Type
}

func (a *Analyzer) ensurePendingImplsProcessed(pkg *hir.Package) {
	if a.implsProcessing {
		return
	}
	a.implsProcessing = true
	defer func() { a.implsProcessing = false }()
	for _, sym := range a.traitOrder {
		a.resolveTrait(sym)
	}
	for _, decl := range a.pendingImpls {
		if a.implProcessed[decl] {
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

func (a *Analyzer) processImpl(decl *ast.ImplDecl, pkg *hir.Package) {
	if len(decl.TypeParams) > 0 {
		a.registerGenericImpl(decl, pkg)
		return
	}
	if decl.Trait == nil {
		a.processInherentImpl(decl, pkg)
		return
	}
	trait := a.resolveTraitRef(decl.Trait)
	if trait == nil {
		return
	}
	prevImpl := a.currentImpl
	prevSelf := a.implSelf
	prevTrait := a.currentTrait
	a.currentImpl = nil
	a.implSelf = nil
	a.currentTrait = nil
	target := a.resolveTypeExpr(decl.Target)
	a.currentImpl = prevImpl
	a.implSelf = prevSelf
	a.currentTrait = prevTrait
	if target == nil {
		return
	}
	if types.Equal(target, types.UnitType) {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type",
		).WithHelp("implement the trait for a value type"))
		return
	}
	if trait.PackagePath != a.packagePath && !a.isLocalNominal(target) && !a.stdAllowsImpl(trait.PackagePath) {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.OrphanImpl,
			"cannot implement foreign trait `%s` for foreign type `%s`", trait.Name, target,
		).WithHelp("implement the trait for a type defined in this package, or define the trait here"))
		return
	}
	if a.checkBuiltinConcreteImplConflict(trait, target, decl.Target.Position()) {
		return
	}
	for _, existing := range a.globalImpls {
		if existing != nil && sameTrait(existing.Trait, trait) && types.Equal(existing.SelfType, target) {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.TraitImplConflict,
				"conflicting implementation of trait `%s` for type `%s`", trait.Name, target,
			).WithHelp("a trait/type pair may have only one impl; remove the duplicate implementation"))
			return
		}
	}
	for _, gi := range a.genericImplStore.impls {
		if gi == nil || gi.inherent {
			continue
		}
		probe := &hir.TraitImpl{Trait: trait.Key(), SelfType: target}
		if a.genericImplOverlapsConcrete(gi, probe) {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.TraitImplConflict,
				"conflicting implementation of trait `%s` for type `%s`", trait.Name, target,
			).WithHelp("generic impls that may cover the same trait/type pair overlap; remove one or specialize explicitly"))
			return
		}
	}
	impl := &hir.TraitImpl{
		Pos:         decl.Position(),
		TargetPos:   decl.Target.Position(),
		PackagePath: a.packagePath,
		Trait:       trait.Key(),
		SelfType:    target,
		Methods:     make(map[string]*hir.Method),
		AssocTypes:  make(map[string]types.Type),
		AssocConsts: make(map[string]*hir.Const),
	}
	pkg.Impls = append(pkg.Impls, impl)
	a.globalImpls = append(a.globalImpls, impl)
	a.pendingSupertraitChecks = append(a.pendingSupertraitChecks, impl)
	if isCopyTrait(trait.Key()) {
		a.pendingCopyChecks = append(a.pendingCopyChecks, impl)
	}
	a.currentImpl = impl
	a.implSelf = target
	a.currentTrait = trait
	defer func() {
		a.currentImpl = prevImpl
		a.implSelf = prevSelf
		a.currentTrait = prevTrait
	}()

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
	// 先解析关联类型，使方法签名中的 Self::Item 能立即具体化。
	preTypes := make(map[*ast.ImplAssocType]types.Type)
	preSeen := make(map[string]bool)
	for _, item := range decl.Items {
		it, ok := item.(*ast.ImplAssocType)
		if !ok {
			continue
		}
		if preSeen[it.Name.Text] {
			continue
		}
		preSeen[it.Name.Text] = true
		assocDecl, declared := traitTypes[it.Name.Text]
		if !declared {
			continue
		}
		value := a.resolveTypeExpr(it.Value)
		if value == nil || types.Equal(value, types.UnitType) {
			if value != nil {
				a.reporter.Report(report.NewError(
					it.Value.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type",
				).WithHelp("use a value type for the associated type"))
			}
			continue
		}
		preTypes[it] = value
		impl.AssocTypes[it.Name.Text] = value
		a.queueAssocTypeCheck(a, trait.Name, assocDecl, value, it.Value.Position())
	}
	seen := make(map[string]bool)
	for _, item := range decl.Items {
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
			).WithHelp("give each impl item a unique name"))
			continue
		}
		seen[nameTok.Text] = true
		switch it := item.(type) {
		case *ast.ImplFn:
			tm, ok := traitMethods[nameTok.Text]
			if !ok {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no item `%s`", trait.Name, nameTok.Text,
				).WithHelp("remove this item or declare it in the trait"))
				continue
			}
			if len(it.Decl.TypeParams) > 0 {
				receiver := receiverKindFromAST(it.Decl)
				if receiver != tm.Receiver {
					a.reporter.Report(report.NewError(
						it.Decl.Name.Pos, report.TraitSignatureMismatch,
						"method `%s` has receiver kind `%s`, but trait `%s` requires `%s`",
						nameTok.Text, receiverKindName(receiver), trait.Name, receiverKindName(tm.Receiver),
					).WithHelp("match the receiver declared in the trait"))
					continue
				}
				gmTrait := a.findTraitGenericTemplateForMethod(trait, nameTok.Text)
				if gmTrait == nil || !a.genericMethodSignatureMatches(trait, tm, gmTrait, decl, impl, target, it.Decl) {
					a.reporter.Report(report.NewError(
						it.Decl.Name.Pos, report.TraitSignatureMismatch,
						"method `%s` signature does not match trait `%s`", nameTok.Text, trait.Name,
					).WithHelp("match the parameter and return types declared in the trait"))
					continue
				}
				a.genericMethodStore.add(&genericMethod{
					owner: a, pkg: a.pkg, decl: it.Decl, name: nameTok.Text,
					selfType: target, trait: trait, traitKey: trait.Key(), impl: impl, receiver: receiver,
				})
				continue
			}
			if a.findTraitGenericTemplateForMethod(trait, nameTok.Text) != nil {
				a.reporter.Report(report.NewError(
					it.Decl.Name.Pos, report.TraitSignatureMismatch,
					"method `%s` signature does not match trait `%s`", nameTok.Text, trait.Name,
				).WithHelp("match the type parameters declared in the trait"))
				continue
			}
			fn, receiver := a.analyzeImplFnSignature(trait, decl, it.Decl, target)
			if fn == nil {
				continue
			}
			if receiver != tm.Receiver {
				a.reporter.Report(report.NewError(
					it.Decl.Name.Pos, report.TraitSignatureMismatch,
					"method `%s` has receiver kind `%s`, but trait `%s` requires `%s`",
					nameTok.Text, receiverKindName(receiver), trait.Name, receiverKindName(tm.Receiver),
				).WithHelp("match the receiver declared in the trait"))
				continue
			}
			if !a.implSignatureMatches(trait, tm, fn, target, impl) {
				a.reporter.Report(report.NewError(
					it.Decl.Name.Pos, report.TraitSignatureMismatch,
					"method `%s` signature does not match trait `%s`", nameTok.Text, trait.Name,
				).WithHelp("match the parameter and return types declared in the trait"))
				continue
			}
			method := &hir.Method{
				Fn:          fn,
				Name:        nameTok.Text,
				NamePos:     nameTok.Pos,
				SelfType:    target,
				Trait:       trait.Key(),
				Receiver:    receiver,
				PackagePath: a.packagePath,
			}
			impl.Methods[nameTok.Text] = method
			pkg.Methods = append(pkg.Methods, method)
			a.globalMethods = append(a.globalMethods, method)
			pkg.HiddenFunctions = append(pkg.HiddenFunctions, fn)
			a.pendingImplMethods = append(a.pendingImplMethods, pendingImplMethod{
				decl: it.Decl, impl: impl, selfType: target, trait: trait, method: method,
			})
		case *ast.ImplAssocType:
			if _, ok := traitTypes[nameTok.Text]; !ok {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no associated type `%s`", trait.Name, nameTok.Text,
				).WithHelp("remove this item or declare it in the trait"))
				continue
			}
			if value, ok := preTypes[it]; ok {
				impl.AssocTypes[nameTok.Text] = value
			}
		case *ast.ImplConst:
			tc, ok := traitConsts[nameTok.Text]
			if !ok {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.UnknownTraitItem,
					"trait `%s` has no associated constant `%s`", trait.Name, nameTok.Text,
				).WithHelp("remove this item or declare it in the trait"))
				continue
			}
			if c := a.analyzeImplConst(trait, tc, it, target); c != nil {
				impl.AssocConsts[nameTok.Text] = c
			}
		}
	}

	for _, m := range trait.Methods {
		if !m.HasBody && !seen[m.Fn.Name] {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.MissingTraitItem,
				"missing required method `%s` for trait `%s`", m.Fn.Name, trait.Name,
			).WithHelp("implement `%s` in this impl block", m.Fn.Name))
		}
	}
	for _, t := range trait.AssocTypes {
		if !seen[t.Name] {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.MissingTraitItem,
				"missing required associated type `%s` for trait `%s`", t.Name, trait.Name,
			).WithHelp("add `type %s = ...` to this impl block", t.Name))
		}
	}
	for _, c := range trait.AssocConsts {
		if !c.HasDefault && !seen[c.Name] {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.MissingTraitItem,
				"missing required associated constant `%s` for trait `%s`", c.Name, trait.Name,
			).WithHelp("add `const %s: %s = ...` to this impl block", c.Name, c.Type))
		}
	}
	for _, tc := range trait.AssocConsts {
		if impl.AssocConsts[tc.Name] != nil || !tc.HasDefault {
			continue
		}
		impl.AssocConsts[tc.Name] = &hir.Const{
			Name:    trait.Name + "::" + tc.Name,
			NamePos: tc.NamePos,
			Pos:     tc.Pos,
			Type:    tc.Type,
			Value:   tc.Value,
		}
	}
	for _, tm := range trait.Methods {
		if !tm.HasBody {
			continue
		}
		if gmTrait := a.findTraitGenericTemplateForMethod(trait, tm.Fn.Name); gmTrait != nil {
			if seen[tm.Fn.Name] {
				continue
			}
			a.genericMethodStore.add(&genericMethod{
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
		traitSubst := a.traitMethodSubstitution(tm)
		prevSubst := a.typeSubst
		a.typeSubst = traitSubst
		fn, receiver := a.analyzeImplFnSignature(trait, decl, methodDecl, target)
		a.typeSubst = prevSubst
		if fn == nil {
			continue
		}
		fn.DisplayName = trait.Name + "::" + tm.Fn.Name + " for " + target.String()
		method := &hir.Method{
			Fn:          fn,
			Name:        tm.Fn.Name,
			NamePos:     tm.Fn.NamePos,
			SelfType:    target,
			Trait:       trait.Key(),
			Receiver:    receiver,
			PackagePath: a.packagePath,
		}
		impl.Methods[tm.Fn.Name] = method
		pkg.Methods = append(pkg.Methods, method)
		a.globalMethods = append(a.globalMethods, method)
		pkg.HiddenFunctions = append(pkg.HiddenFunctions, fn)
		a.pendingImplMethods = append(a.pendingImplMethods, pendingImplMethod{
			decl: methodDecl, impl: impl, selfType: target, trait: trait, method: method, subst: traitSubst,
		})
	}
}

func (a *Analyzer) analyzeImplFnSignature(trait *hir.Trait, implDecl *ast.ImplDecl, decl *ast.FnDecl, selfType types.Type) (*hir.Function, hir.ReceiverKind) {
	displayOwner := "inherent"
	if trait != nil {
		displayOwner = trait.Name
	}
	fn := &hir.Function{
		Name:           fmt.Sprintf("$method$%d", a.hiddenCounter),
		NamePos:        decl.Name.Pos,
		PackagePath:    a.packagePath,
		ExplicitResult: decl.Result != nil,
		Result:         types.UnitType,
		Pos:            decl.Position(),
		DisplayName:    displayOwner + "::" + decl.Name.Text + " for " + selfType.String(),
	}
	a.symbols.AddFunction(fn)
	a.hiddenCounter++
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
			kind, ok := receiverKindFor(paramType, selfType)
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

func (a *Analyzer) implSignatureMatches(trait *hir.Trait, tm *hir.TraitMethod, fn *hir.Function, selfType types.Type, impl *hir.TraitImpl) bool {
	expectedParams := len(tm.Fn.Params)
	if len(fn.Params) != expectedParams || !types.Equal(fn.Result, a.substituteTraitType(tm.Fn.Result, selfType, impl)) {
		return false
	}
	for i := 0; i < expectedParams; i++ {
		want := a.substituteTraitType(tm.Fn.Params[i].Local.Type, selfType, impl)
		if !types.Equal(fn.Params[i].Local.Type, want) {
			return false
		}
	}
	return true
}

func (a *Analyzer) substituteTraitType(t types.Type, selfType types.Type, impl *hir.TraitImpl) types.Type {
	return a.substituteTraitTypeVisited(t, selfType, impl, make(map[types.Type]bool))
}

func (a *Analyzer) substituteTraitTypeVisited(t types.Type, selfType types.Type, impl *hir.TraitImpl, visiting map[types.Type]bool) types.Type {
	if t == nil {
		return nil
	}
	if types.Equal(t, types.SelfType) {
		return selfType
	}
	if visiting[t] {
		return t
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t := t.(type) {
	case *types.Projection:
		if impl != nil {
			if concrete, ok := impl.AssocTypes[t.Name]; ok {
				return concrete
			}
		}
		return t
	case *types.Nominal:
		if len(t.TypeArgs) == 0 {
			return t
		}
		args := make([]types.Type, len(t.TypeArgs))
		changed := false
		for i, arg := range t.TypeArgs {
			args[i] = a.substituteTraitTypeVisited(arg, selfType, impl, visiting)
			if !types.Equal(args[i], arg) {
				changed = true
			}
		}
		if !changed {
			return t
		}
		return a.typeCtx.GenericNominal(types.NominalKey{PackagePath: t.PackagePath, Name: t.Name}, args)
	case *types.Ref:
		return a.typeCtx.Ref(a.substituteTraitTypeVisited(t.Elem, selfType, impl, visiting), t.Mutable)
	case *types.Tuple:
		elems := make([]types.Type, len(t.Elems))
		for i, e := range t.Elems {
			elems[i] = a.substituteTraitTypeVisited(e, selfType, impl, visiting)
		}
		return a.typeCtx.Tuple(elems)
	case *types.Array:
		return a.typeCtx.Array(t.Length, a.substituteTraitTypeVisited(t.Elem, selfType, impl, visiting))
	case *types.Function:
		params := make([]types.Type, len(t.Params))
		for i, p := range t.Params {
			params[i] = a.substituteTraitTypeVisited(p, selfType, impl, visiting)
		}
		return a.typeCtx.Function(params, a.substituteTraitTypeVisited(t.Result, selfType, impl, visiting))
	default:
		return t
	}
}

func (a *Analyzer) analyzeImplConst(trait *hir.Trait, tc *hir.TraitConst, decl *ast.ImplConst, selfType types.Type) *hir.Const {
	declared := a.resolveTypeExpr(decl.Type)
	if declared == nil {
		return nil
	}
	want := a.substituteTraitType(tc.Type, selfType, a.currentImpl)
	if !types.Equal(declared, want) {
		a.reporter.Report(report.NewError(
			decl.Type.Position(), report.TraitSignatureMismatch,
			"associated constant `%s` has type `%s`, expected `%s`", decl.Name.Text, declared, want,
		).WithHelp("match the type declared in the trait"))
		return nil
	}
	mark := a.reporter.Mark()
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	expr, actual := a.analyzeExprWith(decl.Value, expectation{
		typ:    declared,
		pos:    decl.Type.Position(),
		reason: fmt.Sprintf("associated constant `%s` is declared with type `%s` here", decl.Name.Text, declared),
	})
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		return nil
	}
	if !types.Equal(actual, declared) && !mark.Changed() {
		a.reporter.Report(report.NewError(
			decl.Value.Position(), report.TypeMismatch,
			"associated constant `%s` has type `%s`, expected `%s`", decl.Name.Text, actual, declared,
		))
		return nil
	}
	value, err := a.evalConst(expr)
	if err != nil {
		a.reportConstEvalError(expr.Position(), fmt.Sprintf("cannot evaluate associated constant `%s`", decl.Name.Text), err)
		return nil
	}
	return &hir.Const{
		Name:    trait.Name + "::" + decl.Name.Text,
		NamePos: decl.Name.Pos,
		Pos:     decl.Position(),
		Type:    declared,
		Value:   value,
	}
}

func receiverKindName(kind hir.ReceiverKind) string {
	switch kind {
	case hir.ReceiverValue:
		return "Self"
	case hir.ReceiverShared:
		return "&Self"
	case hir.ReceiverMutable:
		return "&mut Self"
	default:
		return "none"
	}
}

func (a *Analyzer) processInherentImpl(decl *ast.ImplDecl, pkg *hir.Package) {
	prevImpl := a.currentImpl
	prevSelf := a.implSelf
	prevTrait := a.currentTrait
	a.currentImpl = nil
	a.implSelf = nil
	a.currentTrait = nil
	target := a.resolveTypeExpr(decl.Target)
	a.currentImpl = prevImpl
	a.implSelf = prevSelf
	a.currentTrait = prevTrait
	if target == nil {
		return
	}
	if types.Equal(target, types.UnitType) {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type",
		).WithHelp("implement inherent items on a value type"))
		return
	}
	if !a.isLocalNominal(target) && !(a.isStdPrelude() && isStdBuiltinInherentTarget(target)) {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.InherentImplForeign,
			"inherent impl is only allowed for types defined in the current package",
		).WithHelp("move this impl into the package that defines the type"))
		return
	}
	a.implSelf = target
	defer func() {
		a.currentImpl = prevImpl
		a.implSelf = prevSelf
		a.currentTrait = prevTrait
	}()
	seen := make(map[string]bool)
	for _, item := range decl.Items {
		switch it := item.(type) {
		case *ast.ImplFn:
			nameTok := it.Decl.Name
			if seen[nameTok.Text] {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.DuplicateDeclaration,
					"inherent item `%s` is already defined in this impl", nameTok.Text,
				).WithHelp("give each inherent item a unique name"))
				continue
			}
			seen[nameTok.Text] = true
			if a.findInherentMethod(target, nameTok.Text) != nil || a.findGenericInherentMethod(target, nameTok.Text) != nil || a.genericInherentImplHasItem(target, nameTok.Text) {
				a.reporter.Report(report.NewError(
					nameTok.Pos, report.DuplicateInherentItem,
					"type `%s` already has an inherent item named `%s`", target, nameTok.Text,
				).WithHelp("remove the duplicate or merge the inherent impl blocks"))
				continue
			}
			if len(it.Decl.TypeParams) > 0 {
				a.genericMethodStore.add(&genericMethod{
					owner: a, pkg: a.pkg, decl: it.Decl, name: nameTok.Text,
					selfType: target, inherent: true, receiver: receiverKindFromAST(it.Decl),
				})
				continue
			}
			fn, receiver := a.analyzeImplFnSignature(nil, decl, it.Decl, target)
			if fn == nil {
				continue
			}
			fn.DisplayName = "inherent " + target.String() + "::" + nameTok.Text
			method := &hir.Method{
				Fn:          fn,
				Name:        nameTok.Text,
				NamePos:     nameTok.Pos,
				SelfType:    target,
				Receiver:    receiver,
				Inherent:    true,
				PackagePath: a.packagePath,
			}
			pkg.Methods = append(pkg.Methods, method)
			a.globalMethods = append(a.globalMethods, method)
			pkg.HiddenFunctions = append(pkg.HiddenFunctions, fn)
			a.pendingImplMethods = append(a.pendingImplMethods, pendingImplMethod{
				decl: it.Decl, selfType: target, method: method,
			})
		default:
			pos := item.Position()
			switch it := item.(type) {
			case *ast.ImplAssocType:
				pos = it.Type.Pos
			case *ast.ImplConst:
				pos = it.Const.Pos
			}
			a.reporter.Report(report.NewError(
				pos, report.InvalidInherentItem,
				"inherent impl can only contain functions",
			).WithHelp("use an associated function or method; associated types/constants require a trait impl"))
		}
	}
}

func (a *Analyzer) isLocalNominal(t types.Type) bool {
	if n, ok := t.(*types.Nominal); ok && n.PackagePath == a.packagePath {
		if sym := a.typeSymbols[n.Name]; sym != nil && (sym.nominal != nil || sym.generic != nil) {
			return true
		}
	}
	for _, sym := range a.typeSymbols {
		if sym.nominal != nil && types.Equal(sym.nominal, t) {
			return true
		}
	}
	return false
}

func (a *Analyzer) findInherentMethod(selfType types.Type, name string) *hir.Method {
	for _, m := range a.globalMethods {
		if m.Inherent && !m.Generic && m.Name == name && types.Equal(m.SelfType, selfType) {
			return m
		}
	}
	return nil
}

func sameTrait(key hir.TraitKey, trait *hir.Trait) bool {
	return trait != nil && key == trait.Key()
}

func (a *Analyzer) checkImplSupertraits() {
	for _, impl := range a.pendingSupertraitChecks {
		trait := a.traitByKey(impl.Trait)
		if trait == nil {
			continue
		}
		for _, parentKey := range trait.Supertraits {
			parent := a.traitByKey(parentKey)
			if parent == nil {
				continue
			}
			if a.findTraitImpl(parent, impl.SelfType) == nil {
				a.reporter.Report(report.NewError(
					impl.TargetPos, report.MissingSupertraitImpl,
					"implementation of `%s` for `%s` requires parent trait `%s`", trait.Name, impl.SelfType, parent.Name,
				).WithHelp("implement `%s` for `%s` first", parent.Name, impl.SelfType))
			}
		}
	}
}
