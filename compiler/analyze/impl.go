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

type pendingImplMethod struct {
	decl             *ast.FnDecl
	impl             *hir.TraitImpl
	selfType         types.Type
	trait            *hir.Trait
	method           *hir.Method
	subst            map[string]types.Type
	implWhere        []hir.TraitConstraint
	fromTraitDefault bool
}

type concreteImplWhereCheck struct {
	decl        *ast.ImplDecl
	target      types.Type
	impl        *hir.TraitImpl
	trait       *hir.Trait
	inherent    bool
	constraints []hir.TraitConstraint
}

type concreteImplWork struct {
	decl         *ast.ImplDecl
	pkg          *hir.Package
	impl         *hir.TraitImpl
	trait        *hir.Trait
	target       types.Type
	traitMethods map[string]*hir.TraitMethod
	traitTypes   map[string]*hir.TraitAssocType
	traitConsts  map[string]*hir.TraitConst
	preTypes     map[*ast.ImplAssocType]types.Type
	implWhere    []hir.TraitConstraint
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
	if pkg == nil {
		pkg = a.pkg
	}
	if pkg == nil {
		return
	}
	// 第一阶段：先登记全部具体 trait impl 的头部（目标、关联类型、where 解析），
	// 使后续所有 impl 的约束检查都能看到完整的具体 impl 集合，消除声明顺序依赖。
	// 目标类型解析期间暂缓泛型类型的参数约束报告，等全部具体 impl 头部登记后再统一
	// 校验，避免 `type Box<T: Marker>` + 后声明 `impl Marker for S` 的顺序误报。
	a.deferTypeBounds++
	var works []*concreteImplWork
	for _, decl := range a.pendingImpls {
		if a.implProcessed[decl] {
			continue
		}
		if len(decl.TypeParams) > 0 || decl.Trait == nil {
			continue
		}
		a.implProcessed[decl] = true
		if work := a.processConcreteTraitImplHeader(decl, pkg); work != nil {
			works = append(works, work)
		}
	}
	a.deferTypeBounds--
	for _, check := range a.pendingTypeBoundChecks {
		checker := check.checker
		if checker == nil {
			checker = a
		}
		owner := check.owner
		if owner == nil {
			owner = a
		}
		if check.tmpl == nil {
			continue
		}
		checker.checkTemplateBoundsAssumptions(owner, check.tmpl.params, nil, check.subst, check.pos, true)
	}
	a.pendingTypeBoundChecks = nil
	// 第二阶段：处理已登记 trait impl 的方法与默认实现。
	for _, work := range works {
		a.finishConcreteTraitImpl(work)
	}
	// 第三阶段：处理剩余泛型 impl（若尚未登记）与固有 impl。
	for _, decl := range a.pendingImpls {
		if a.implProcessed[decl] {
			continue
		}
		a.implProcessed[decl] = true
		if len(decl.TypeParams) > 0 {
			a.registerGenericImpl(decl, pkg)
			continue
		}
		if decl.Trait == nil {
			a.processInherentImpl(decl, pkg)
		}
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
	if work := a.processConcreteTraitImplHeader(decl, pkg); work != nil {
		a.finishConcreteTraitImpl(work)
	}
}

func (a *Analyzer) processConcreteTraitImplHeader(decl *ast.ImplDecl, pkg *hir.Package) *concreteImplWork {
	if decl == nil || pkg == nil {
		return nil
	}
	trait := a.resolveTraitRef(decl.Trait)
	if trait == nil {
		return nil
	}
	restoreTarget := a.swapTypeResolution(a.typeSubst, nil, nil, nil)
	target := a.resolveTypeExpr(decl.Target)
	restoreTarget()
	if target == nil {
		return nil
	}
	if types.Equal(target, types.UnitType) {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type",
		).WithHelp("implement the trait for a value type"))
		return nil
	}
	if trait.PackagePath != a.packagePath && !a.isLocalNominal(target) && !a.stdAllowsImpl(trait.PackagePath) {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.OrphanImpl,
			"cannot implement foreign trait `%s` for foreign type `%s`", trait.Name, target,
		).WithHelp("implement the trait for a type defined in this package, or define the trait here"))
		return nil
	}
	if a.checkBuiltinConcreteImplConflict(trait, target, decl.Target.Position()) {
		return nil
	}
	for _, existing := range a.globalImpls {
		if existing != nil && sameTrait(existing.Trait, trait) && types.Equal(existing.SelfType, target) {
			a.reporter.Report(report.NewError(
				decl.Target.Position(), report.TraitImplConflict,
				"conflicting implementation of trait `%s` for type `%s`", trait.Name, target,
			).WithHelp("a trait/type pair may have only one impl; remove the duplicate implementation"))
			return nil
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
			return nil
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
	restoreContext := a.swapTypeResolution(a.typeSubst, trait, impl, target)
	defer restoreContext()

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
		_, declared := traitTypes[it.Name.Text]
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
	}
	implWhere, okWhere := a.resolveConcreteImplWhere(decl, target, trait)
	if !okWhere {
		return nil
	}
	a.concreteImplWhere[impl] = implWhere
	pkg.Impls = append(pkg.Impls, impl)
	a.globalImpls = append(a.globalImpls, impl)
	a.pendingSupertraitChecks = append(a.pendingSupertraitChecks, impl)
	if isCopyTrait(trait.Key()) {
		a.pendingCopyChecks = append(a.pendingCopyChecks, impl)
	}
	for _, item := range decl.Items {
		it, ok := item.(*ast.ImplAssocType)
		if !ok {
			continue
		}
		value, ok := preTypes[it]
		if !ok {
			continue
		}
		if assocDecl := traitTypes[it.Name.Text]; assocDecl != nil {
			a.queueAssocTypeCheck(a, trait.Name, assocDecl, value, it.Value.Position(), nil)
		}
	}
	if len(implWhere) > 0 {
		a.pendingConcreteWhereChecks = append(a.pendingConcreteWhereChecks, concreteImplWhereCheck{
			decl: decl, target: target, impl: impl, trait: trait, constraints: implWhere,
		})
	}
	return &concreteImplWork{
		decl: decl, pkg: pkg, impl: impl, trait: trait, target: target,
		traitMethods: traitMethods, traitTypes: traitTypes, traitConsts: traitConsts,
		preTypes: preTypes, implWhere: implWhere,
	}
}

func (a *Analyzer) finishConcreteTraitImpl(work *concreteImplWork) {
	if work == nil || work.decl == nil || work.pkg == nil || work.impl == nil || work.trait == nil {
		return
	}
	decl := work.decl
	pkg := work.pkg
	impl := work.impl
	trait := work.trait
	target := work.target
	traitMethods := work.traitMethods
	traitTypes := work.traitTypes
	traitConsts := work.traitConsts
	preTypes := work.preTypes
	restoreContext := a.swapTypeResolution(a.typeSubst, trait, impl, target)
	defer restoreContext()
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
					implWhere: work.implWhere,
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
			methodWhere := a.resolveWhereConstraints(it.Decl.Where)
			method := &hir.Method{
				Fn:          fn,
				Name:        nameTok.Text,
				NamePos:     nameTok.Pos,
				SelfType:    target,
				Trait:       trait.Key(),
				Receiver:    receiver,
				PackagePath: a.packagePath,
				Where:       methodWhere,
			}
			impl.Methods[nameTok.Text] = method
			pkg.Methods = append(pkg.Methods, method)
			a.globalMethods = append(a.globalMethods, method)
			a.registerHiddenFunction(fn)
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
				implWhere: work.implWhere,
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
		restoreSubst := a.swapTypeSubst(traitSubst)
		fn, receiver := a.analyzeImplFnSignature(trait, decl, methodDecl, target)
		restoreSubst()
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
		a.registerHiddenFunction(fn)
		a.markTraitDefaultAnalyzed(trait, methodDecl)
		a.pendingImplMethods = append(a.pendingImplMethods, pendingImplMethod{
			decl: methodDecl, impl: impl, selfType: target, trait: trait, method: method, subst: traitSubst,
			fromTraitDefault: true,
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
	return types.Substitute(a.typeCtx, t, func(current types.Type) types.Type {
		if _, ok := current.(types.Self); ok {
			return selfType
		}
		if projection, ok := current.(*types.Projection); ok && impl != nil {
			if concrete, ok := impl.AssocTypes[projection.Name]; ok {
				return concrete
			}
		}
		return nil
	}, types.SubstituteOptions{Edges: types.StructuralEdges})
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
	restoreScope := a.swapConstScope()
	expr, actual := a.analyzeExprWith(decl.Value, expectation{
		typ:    declared,
		pos:    decl.Type.Position(),
		reason: fmt.Sprintf("associated constant `%s` is declared with type `%s` here", decl.Name.Text, declared),
	})
	restoreScope()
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

// resolveConcreteImplWhere 在具体 impl 上下文解析 impl 自身的 where 约束；
// 满足性检查延迟到所有具体 impl 登记完成、Copy marker 可见后的后置阶段。
func (a *Analyzer) resolveConcreteImplWhere(decl *ast.ImplDecl, target types.Type, trait *hir.Trait) ([]hir.TraitConstraint, bool) {
	if a == nil || decl == nil || len(decl.Where) == 0 {
		return nil, true
	}
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	mark := a.reporter.Mark()
	constraints := a.resolveWhereConstraints(decl.Where)
	if len(constraints) == 0 && !mark.Changed() {
		a.reporter.Report(report.NewError(
			decl.Target.Position(), report.MissingTraitImpl,
			"implementation for `%s` has an unresolvable where constraint", target,
		))
		return nil, false
	}
	if mark.Changed() {
		return nil, false
	}
	return constraints, true
}

// checkConcreteImplWheres 在全部具体 impl 与 Copy marker 可见后校验具体 impl
// 的 where 约束是否满足；检查时排除 impl 自身，避免自引用约束自我满足。
func (a *Analyzer) checkConcreteImplWheres() {
	if a == nil || len(a.pendingConcreteWhereChecks) == 0 {
		return
	}
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	savedExcluded := a.excludedImpl
	defer func() { a.excludedImpl = savedExcluded }()
	for _, check := range a.pendingConcreteWhereChecks {
		a.excludedImpl = check.impl
		for _, constraint := range check.constraints {
			if constraint.Type == nil {
				continue
			}
			for _, boundKey := range constraint.Bounds {
				bound := a.traitByKey(boundKey)
				if bound == nil {
					bound = a.builtinTraitFallback(boundKey)
				}
				if bound == nil {
					continue
				}
				satisfied := a.typeImplementsTrait(bound, constraint.Type)
				if satisfied && check.impl != nil && isCopyTrait(check.impl.Trait) && isCopyTrait(boundKey) &&
					types.Equal(constraint.Type, check.impl.SelfType) {
					// 排除 impl 自身作为其 where 约束的见证。
					satisfied = false
				}
				if satisfied {
					continue
				}
				if check.trait != nil {
					a.reporter.Report(report.NewError(
						check.decl.Target.Position(), report.MissingTraitImpl,
						"implementation of trait `%s` for `%s` requires where constraint `%s` to implement trait `%s`",
						check.trait.Name, check.target, constraint.Type, bound.Name,
					).WithHelp("implement `%s` for `%s` or remove the unsatisfied where bound", bound.Name, constraint.Type))
				} else {
					a.reporter.Report(report.NewError(
						check.decl.Target.Position(), report.MissingTraitImpl,
						"implementation for `%s` requires where constraint `%s` to implement trait `%s`",
						check.target, constraint.Type, bound.Name,
					).WithHelp("implement `%s` for `%s` or remove the unsatisfied where bound", bound.Name, constraint.Type))
				}
			}
		}
	}
}

func (a *Analyzer) substituteConstraintType(c hir.TraitConstraint, selfType types.Type, impl *hir.TraitImpl) hir.TraitConstraint {
	if c.Type == nil {
		return c
	}
	if impl != nil || (selfType != nil && !types.Equal(selfType, types.SelfType)) {
		c.Type = a.substituteTraitType(c.Type, selfType, impl)
	}
	return c
}

// traitConstraintListForImpl 把 trait 上已解析的 where 约束按 impl 的 Self 与
// 关联类型替换为具体类型。
func (a *Analyzer) traitConstraintListForImpl(constraints []hir.TraitConstraint, selfType types.Type, impl *hir.TraitImpl) []hir.TraitConstraint {
	if len(constraints) == 0 {
		return nil
	}
	out := make([]hir.TraitConstraint, 0, len(constraints))
	for _, c := range constraints {
		out = append(out, a.substituteConstraintType(c, selfType, impl))
	}
	return out
}

func (a *Analyzer) traitMethodWhereConstraints(trait *hir.Trait, methodName string, selfType types.Type, impl *hir.TraitImpl) []hir.TraitConstraint {
	if trait == nil {
		return nil
	}
	tm := a.findTraitMethod(trait, methodName)
	if tm == nil || len(tm.Where) == 0 {
		return nil
	}
	return a.traitConstraintListForImpl(tm.Where, selfType, impl)
}

// implMethodBodyAssumptions 汇总实例方法体分析应假设的接口约束：trait where、
// 被实现 trait 方法的 where（按 Self/关联类型替换）、具体 impl 自身 where，
// 以及显式 impl 方法自身的 where。
func (a *Analyzer) implMethodBodyAssumptions(trait *hir.Trait, impl *hir.TraitImpl, selfType types.Type, decl *ast.FnDecl, methodName string, fromTraitDefault bool, implWhere, inherentWhere []hir.TraitConstraint) *validationAssumptions {
	ass := newValidationAssumptions()
	if trait != nil {
		a.addWhereConstraintsToAssumptions(ass, a.traitConstraintListForImpl(trait.Where, selfType, impl))
		a.addWhereConstraintsToAssumptions(ass, a.traitMethodWhereConstraints(trait, methodName, selfType, impl))
	}
	a.addWhereConstraintsToAssumptions(ass, implWhere)
	a.addWhereConstraintsToAssumptions(ass, inherentWhere)
	if decl != nil && !fromTraitDefault && len(decl.Where) > 0 {
		a.addWhereConstraintsToAssumptions(ass, a.resolveWhereConstraints(decl.Where))
	}
	if ass.empty() {
		return nil
	}
	return ass
}

func (a *Analyzer) findConcreteImplForMethod(trait *hir.Trait, selfType types.Type) *hir.TraitImpl {
	if trait == nil || selfType == nil {
		return nil
	}
	for _, impl := range a.globalImpls {
		if impl == nil || !sameTrait(impl.Trait, trait) || !types.Equal(impl.SelfType, selfType) {
			continue
		}
		if a.isValidationOnlyImplHidden(impl) {
			continue
		}
		return impl
	}
	return nil
}

func (a *Analyzer) traitByProjectionKey(traitName string) *hir.Trait {
	if a == nil || traitName == "" {
		return nil
	}
	pkgPath, name := "", traitName
	if idx := strings.LastIndex(traitName, "::"); idx >= 0 {
		pkgPath = traitName[:idx]
		name = traitName[idx+2:]
	}
	if sym, ok := a.traitSymbols[name]; ok && sym != nil && sym.hir != nil {
		if pkgPath == "" || sym.hir.PackagePath == pkgPath {
			return sym.hir
		}
	}
	if tr, ok := a.globTraits[name]; ok && tr != nil {
		if pkgPath == "" || tr.PackagePath == pkgPath {
			return tr
		}
	}
	if exp, ok := a.projectPackages[pkgPath]; ok && exp != nil {
		if tr := exp.Traits[name]; tr != nil {
			return tr
		}
	}
	return nil
}

func (a *Analyzer) substituteMethodConstraintType(typ types.Type, method *hir.Method, impl *hir.TraitImpl) types.Type {
	if typ == nil {
		return nil
	}
	if impl != nil {
		return a.substituteTraitType(typ, method.SelfType, impl)
	}
	self := method.SelfType
	if self == nil {
		self = types.SelfType
	}
	return types.Substitute(a.typeCtx, typ, func(cur types.Type) types.Type {
		switch x := cur.(type) {
		case types.Self:
			if !types.Equal(self, types.SelfType) {
				return self
			}
		case *types.Projection:
			if !typeContainsAbstractSelf(self) {
				if projTrait := a.traitByProjectionKey(x.Trait); projTrait != nil {
					if projImpl := a.findTraitImpl(projTrait, self); projImpl != nil {
						if concrete, ok := projImpl.AssocTypes[x.Name]; ok {
							return concrete
						}
					}
				}
			}
		}
		return nil
	}, types.SubstituteOptions{Edges: types.StructuralEdges})
}

// methodWhereConstraintsForCall 汇总方法调用点需要检查的 where 约束（trait 声明中
// 的方法级 where 与 impl/固有方法自身的 where），并返回用于替换投影的实现上下文。
func (a *Analyzer) methodWhereConstraintsForCall(method *hir.Method) ([]hir.TraitConstraint, *hir.TraitImpl) {
	if a == nil || method == nil || method.Fn == nil {
		return nil, nil
	}
	var constraints []hir.TraitConstraint
	var trait *hir.Trait
	if !method.Trait.IsZero() {
		trait = a.traitByKey(method.Trait)
		if trait != nil {
			if tm := a.findTraitMethod(trait, method.Name); tm != nil && len(tm.Where) > 0 {
				var impl *hir.TraitImpl
				impl = a.findConcreteImplForMethod(trait, method.SelfType)
				if impl == nil && method.SelfType != nil && !typeContainsAbstractSelf(method.SelfType) {
					impl = a.findTraitImpl(trait, method.SelfType)
				}
				constraints = append(constraints, a.traitConstraintListForImpl(tm.Where, method.SelfType, impl)...)
			}
		}
	}
	if len(method.Where) > 0 {
		constraints = append(constraints, method.Where...)
	}
	if len(constraints) == 0 {
		return nil, nil
	}
	var impl *hir.TraitImpl
	if trait != nil {
		impl = a.findConcreteImplForMethod(trait, method.SelfType)
		if impl == nil && method.SelfType != nil && !typeContainsAbstractSelf(method.SelfType) {
			impl = a.findTraitImpl(trait, method.SelfType)
		}
	}
	return constraints, impl
}

// concreteMethodWhereConstraints 返回已按方法 Self 与所属 impl 替换为具体类型的
// 方法级 where 约束，供派生的隐式方法复用调用点检查。
func (a *Analyzer) concreteMethodWhereConstraints(method *hir.Method, impl *hir.TraitImpl) []hir.TraitConstraint {
	if a == nil || method == nil {
		return nil
	}
	constraints, resolvedImpl := a.methodWhereConstraintsForCall(method)
	if impl != nil && resolvedImpl == nil {
		resolvedImpl = impl
	}
	if impl != nil {
		// 优先使用调用方给定的实现上下文（例如 From<T> 的具体 impl）。
		constraints = nil
		if !method.Trait.IsZero() {
			if trait := a.traitByKey(method.Trait); trait != nil {
				if tm := a.findTraitMethod(trait, method.Name); tm != nil && len(tm.Where) > 0 {
					constraints = append(constraints, a.traitConstraintListForImpl(tm.Where, method.SelfType, impl)...)
				}
			}
		}
		if len(method.Where) > 0 {
			constraints = append(constraints, method.Where...)
		}
	}
	if len(constraints) == 0 {
		return nil
	}
	out := make([]hir.TraitConstraint, 0, len(constraints))
	for _, constraint := range constraints {
		if constraint.Type == nil {
			continue
		}
		typ := a.substituteMethodConstraintType(constraint.Type, method, resolvedImpl)
		if typ == nil {
			continue
		}
		constraint.Type = typ
		out = append(out, constraint)
	}
	return out
}

// checkMethodWhereAtCall 在方法调用点检查 trait 声明的方法级 where 约束以及
// impl/固有方法自身声明的方法级 where 约束（已按具体 Self/关联类型解析）。
func (a *Analyzer) checkMethodWhereAtCall(method *hir.Method, pos reader.Position) bool {
	if a == nil || method == nil || method.Fn == nil {
		return true
	}
	constraints, impl := a.methodWhereConstraintsForCall(method)
	if len(constraints) == 0 {
		return true
	}
	ok := true
	seen := make(map[string]bool)
	for _, constraint := range constraints {
		if constraint.Type == nil {
			continue
		}
		typ := a.substituteMethodConstraintType(constraint.Type, method, impl)
		if typ == nil {
			continue
		}
		for _, boundKey := range constraint.Bounds {
			dedupeKey := types.Key(typ) + "|" + canonicalTraitKey(boundKey).String()
			if seen[dedupeKey] {
				continue
			}
			seen[dedupeKey] = true
			bound := a.traitByKey(boundKey)
			if bound == nil {
				bound = a.builtinTraitFallback(boundKey)
			}
			if bound == nil {
				continue
			}
			if a.typeImplementsTrait(bound, typ) {
				continue
			}
			ok = false
			a.reporter.Report(report.NewError(
				pos, report.MissingTraitImpl,
				"type `%s` does not implement trait `%s` required by method `%s`",
				typ, bound.Name, method.Name,
			).WithHelp("satisfy the method where constraint or implement `%s` for `%s`", bound.Name, typ))
		}
	}
	return ok
}

func (a *Analyzer) processInherentImpl(decl *ast.ImplDecl, pkg *hir.Package) {
	restoreTarget := a.swapTypeResolution(a.typeSubst, nil, nil, nil)
	target := a.resolveTypeExpr(decl.Target)
	restoreTarget()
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
	restoreContext := a.swapTypeResolution(a.typeSubst, nil, nil, target)
	defer restoreContext()
	implWhere, okWhere := a.resolveConcreteImplWhere(decl, target, nil)
	if !okWhere {
		return
	}
	if len(implWhere) > 0 {
		a.pendingConcreteWhereChecks = append(a.pendingConcreteWhereChecks, concreteImplWhereCheck{
			decl: decl, target: target, inherent: true, constraints: implWhere,
		})
	}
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
					implWhere: implWhere,
				})
				continue
			}
			fn, receiver := a.analyzeImplFnSignature(nil, decl, it.Decl, target)
			if fn == nil {
				continue
			}
			fn.DisplayName = "inherent " + target.String() + "::" + nameTok.Text
			methodWhere := a.resolveWhereConstraints(it.Decl.Where)
			method := &hir.Method{
				Fn:          fn,
				Name:        nameTok.Text,
				NamePos:     nameTok.Pos,
				SelfType:    target,
				Receiver:    receiver,
				Inherent:    true,
				PackagePath: a.packagePath,
				Where:       methodWhere,
			}
			pkg.Methods = append(pkg.Methods, method)
			a.globalMethods = append(a.globalMethods, method)
			a.registerHiddenFunction(fn)
			a.pendingImplMethods = append(a.pendingImplMethods, pendingImplMethod{
				decl: it.Decl, selfType: target, method: method, implWhere: implWhere,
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
		if m == nil || !m.Inherent || m.Generic || m.Name != name || !types.Equal(m.SelfType, selfType) {
			continue
		}
		if a.isValidationOnlyMethodHidden(m) {
			continue
		}
		return m
	}
	return nil
}

func (a *Analyzer) isExcludedImpl(impl *hir.TraitImpl) bool {
	return a != nil && impl != nil && a.excludedImpl == impl
}

// isConcreteImplBlocked 在具体 impl 的 where/supertrait 最小不动点求解期间，
// 屏蔽尚未被接纳的具体 impl，避免循环依赖或自引用约束互相作为见证。
func (a *Analyzer) isConcreteImplBlocked(impl *hir.TraitImpl) bool {
	if a == nil || impl == nil || !a.concreteImplAdmissionActive || a.concreteImplWhere == nil {
		return false
	}
	if _, concrete := a.concreteImplWhere[impl]; !concrete {
		return false
	}
	return !a.concreteImplAdmitted[impl]
}

func (a *Analyzer) traitConstraintsSatisfied(constraints []hir.TraitConstraint) bool {
	for _, constraint := range constraints {
		if constraint.Type == nil {
			continue
		}
		for _, boundKey := range constraint.Bounds {
			bound := a.traitByKey(boundKey)
			if bound == nil {
				bound = a.builtinTraitFallback(boundKey)
			}
			if bound == nil {
				continue
			}
			if !a.typeImplementsTrait(bound, constraint.Type) {
				return false
			}
		}
	}
	return true
}

func (a *Analyzer) concreteImplConstraintsSatisfied(impl *hir.TraitImpl) bool {
	if impl == nil {
		return false
	}
	return a.traitConstraintsSatisfied(a.concreteImplWhere[impl])
}

func (a *Analyzer) concreteImplSupertraitsSatisfied(impl *hir.TraitImpl) bool {
	if impl == nil {
		return false
	}
	trait := a.traitByKey(impl.Trait)
	if trait == nil {
		return true
	}
	for _, parentKey := range trait.Supertraits {
		parent := a.traitByKey(parentKey)
		if parent == nil {
			parent = a.builtinTraitFallback(parentKey)
		}
		if parent == nil {
			continue
		}
		if !a.typeImplementsTrait(parent, impl.SelfType) {
			return false
		}
	}
	return true
}

func (a *Analyzer) concreteCopyImplStructurallyComplete(impl *hir.TraitImpl) bool {
	if impl == nil || !isCopyTrait(impl.Trait) {
		return true
	}
	n, ok := impl.SelfType.(*types.Nominal)
	if !ok || n == nil {
		return false
	}
	if a.typeIsDrop(n) {
		return false
	}
	return copyNominalComplete(a.typeCtx, n)
}

// checkConcreteImpls 以最小不动点同时验证具体 trait impl 的 where 约束、父 trait
// 与具体的 Copy marker 见证：只有约束已由已接纳实现满足的 impl 才被接纳并写入
// Copy marker，循环依赖不会自我证明。随后报告仍缺失的 supertrait/where 与 Copy
// 结构错误。
func (a *Analyzer) checkConcreteImpls() {
	if a == nil {
		return
	}
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = nil
	defer func() { a.typeAssumptions = savedAssumptions }()
	// 从干净的本包具体 Copy marker 开始，仅由本次接纳过程重新写入。
	a.resetLocalCopyMarkers()
	a.concreteImplAdmitted = make(map[*hir.TraitImpl]bool)

	order := make([]*hir.TraitImpl, 0, len(a.pendingSupertraitChecks))
	seen := make(map[*hir.TraitImpl]bool)
	for _, impl := range a.pendingSupertraitChecks {
		if impl == nil || seen[impl] {
			continue
		}
		if _, ok := a.concreteImplWhere[impl]; !ok {
			continue
		}
		if a.isValidationOnlyImplHidden(impl) {
			continue
		}
		seen[impl] = true
		order = append(order, impl)
	}
	traitWhere := make(map[*hir.TraitImpl][]hir.TraitConstraint, len(order))
	for _, impl := range order {
		trait := a.traitByKey(impl.Trait)
		if trait == nil {
			continue
		}
		if constraints := a.traitWhereConstraintsForImpl(trait, impl.SelfType, impl); len(constraints) > 0 {
			traitWhere[impl] = constraints
		}
	}
	a.concreteImplAdmissionActive = true
	defer func() {
		a.concreteImplAdmissionActive = false
	}()
	for {
		changed := false
		// 泛型 Copy marker 在具体接纳前被清理，需要在本轮重新应用；这样依赖该
		// marker 的具体 impl 才能按最小不动点被接纳。
		a.applyAcceptedGenericCopyMarkers()
		for _, impl := range order {
			if a.concreteImplAdmitted[impl] {
				continue
			}
			if !a.concreteImplConstraintsSatisfied(impl) {
				continue
			}
			if !a.traitConstraintsSatisfied(traitWhere[impl]) {
				continue
			}
			if !a.concreteImplSupertraitsSatisfied(impl) {
				continue
			}
			if !a.concreteCopyImplStructurallyComplete(impl) {
				continue
			}
			a.concreteImplAdmitted[impl] = true
			changed = true
			if isCopyTrait(impl.Trait) {
				if n, ok := impl.SelfType.(*types.Nominal); ok && n != nil {
					info := a.typeCtx.NominalInfo(n)
					if !info.Copy {
						info.Copy = true
						a.typeCtx.SetNominalInfo(n, info)
					}
				}
			}
		}
		if !changed {
			break
		}
	}

	// 报告未满足的父 trait。
	for _, impl := range order {
		trait := a.traitByKey(impl.Trait)
		if trait == nil {
			continue
		}
		for _, parentKey := range trait.Supertraits {
			parent := a.traitByKey(parentKey)
			if parent == nil {
				parent = a.builtinTraitFallback(parentKey)
			}
			if parent == nil {
				continue
			}
			if a.typeImplementsTrait(parent, impl.SelfType) {
				continue
			}
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.MissingSupertraitImpl,
				"implementation of `%s` for `%s` requires parent trait `%s`", trait.Name, impl.SelfType, parent.Name,
			).WithHelp("implement `%s` for `%s` first", parent.Name, impl.SelfType))
		}
	}
	// 报告未满足的 where 约束（含固有 impl）。
	checkWhere := func(target types.Type, trait *hir.Trait, constraints []hir.TraitConstraint, pos reader.Position) {
		for _, constraint := range constraints {
			if constraint.Type == nil {
				continue
			}
			for _, boundKey := range constraint.Bounds {
				bound := a.traitByKey(boundKey)
				if bound == nil {
					bound = a.builtinTraitFallback(boundKey)
				}
				if bound == nil {
					continue
				}
				if a.typeImplementsTrait(bound, constraint.Type) {
					continue
				}
				if trait != nil {
					a.reporter.Report(report.NewError(
						pos, report.MissingTraitImpl,
						"implementation of trait `%s` for `%s` requires where constraint `%s` to implement trait `%s`",
						trait.Name, target, constraint.Type, bound.Name,
					).WithHelp("implement `%s` for `%s` or remove the unsatisfied where bound", bound.Name, constraint.Type))
				} else {
					a.reporter.Report(report.NewError(
						pos, report.MissingTraitImpl,
						"implementation for `%s` requires where constraint `%s` to implement trait `%s`",
						target, constraint.Type, bound.Name,
					).WithHelp("implement `%s` for `%s` or remove the unsatisfied where bound", bound.Name, constraint.Type))
				}
			}
		}
	}
	for _, check := range a.pendingConcreteWhereChecks {
		if check.decl == nil {
			continue
		}
		if check.impl != nil && a.isValidationOnlyImplHidden(check.impl) {
			continue
		}
		checkWhere(check.target, check.trait, check.constraints, check.decl.Target.Position())
	}
	// 报告具体 Copy impl 的结构性错误。
	for _, impl := range a.pendingCopyChecks {
		if impl == nil || a.isValidationOnlyImplHidden(impl) {
			continue
		}
		n, ok := impl.SelfType.(*types.Nominal)
		if !ok {
			a.reporter.Report(report.NewError(
				impl.TargetPos, report.NotCopy,
				"type `%s` cannot implement Copy: Copy can only be implemented for a nominal type",
				impl.SelfType,
			).WithHelp("implement Copy for a type declared in this package"))
			continue
		}
		if a.typeIsDrop(n) || a.typeCtx.IsCopy(n) {
			continue
		}
		a.reportCopyViolations(impl, n)
	}
}

func sameTrait(key hir.TraitKey, trait *hir.Trait) bool {
	return trait != nil && sameTraitKey(key, trait.Key())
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
