package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

// builtinGenericTraitTemplate 返回预导入泛型 trait 的模板描述。
func (a *Analyzer) builtinGenericTraitTemplate(name string) *genericTrait {
	desc, ok := prelude.LookupGenericTrait(name)
	if !ok {
		return nil
	}
	params := make([]*ast.TypeParam, desc.Arity())
	for i := range params {
		params[i] = &ast.TypeParam{Name: token.Token{Kind: token.Ident, Text: fmt.Sprintf("T%d", i)}}
	}
	return &genericTrait{
		name:        desc.Name,
		params:      params,
		packagePath: prelude.PackagePath,
		builtin:     true,
	}
}

func sameGenericTraitTemplate(left, right *genericTrait) bool {
	if left == right {
		return true
	}
	if left == nil || right == nil {
		return false
	}
	return left.builtin && right.builtin &&
		left.name == right.name && left.packagePath == right.packagePath
}

func (a *Analyzer) hasUserTraitNamed(name string) bool {
	if _, ok := a.traitSymbols[name]; ok {
		return true
	}
	if _, ok := a.genericTraits[name]; ok {
		return true
	}
	if _, ok := a.globTraits[name]; ok {
		return true
	}
	if tmpl, ok := a.globGenericTraits[name]; ok && tmpl != nil && !tmpl.builtin {
		return true
	}
	return false
}

func (a *Analyzer) builtinGenericTraitAvailable(name string) bool {
	if _, ok := prelude.LookupGenericTrait(name); !ok {
		return false
	}
	return !a.hasUserTraitNamed(name)
}

func (a *Analyzer) builtinGenericTrait(name string, args []types.Type) *hir.Trait {
	trait := prelude.BuiltinGenericTrait(name, args)
	if trait == nil {
		return nil
	}
	key := trait.Key()
	if existing, ok := a.symbols.Trait(key); ok {
		return existing
	}
	a.symbols.AddTrait(trait)
	return trait
}

func (a *Analyzer) resolveBuiltinTraitArgs(argExprs []ast.TypeExpr) ([]types.Type, bool) {
	args := make([]types.Type, len(argExprs))
	for i, argExpr := range argExprs {
		arg := a.resolveTypeExprAt(argExpr, typePosForbidden)
		if arg == nil {
			return nil, false
		}
		if types.Equal(arg, types.UnitType) {
			a.reporter.Report(report.NewError(
				argExpr.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("use a value type as a type argument"))
			return nil, false
		}
		if typeContainsForbiddenRef(arg) {
			a.reportReferenceEscape(argExpr.Position(), "reference type is not allowed as a generic type argument")
			return nil, false
		}
		args[i] = arg
	}
	return args, true
}

func validBuiltinTraitArgType(t types.Type) bool {
	if t == nil || types.Equal(t, types.UnitType) || types.IsNever(t) || types.IsMetaType(t) {
		return false
	}
	if _, ok := t.(types.Self); ok {
		return false
	}
	return !typeContainsForbiddenRef(t)
}

func (a *Analyzer) checkBuiltinConcreteImplConflict(trait *hir.Trait, target types.Type, pos reader.Position) bool {
	if trait == nil || !trait.Builtin || trait.PackagePath != prelude.PackagePath {
		return false
	}
	desc, ok := prelude.LookupGenericTrait(trait.Name)
	if !ok || desc.Conversion == nil {
		return false
	}
	conflict := false
	switch desc.Conversion.Conflict {
	case prelude.ConversionConflictAny:
		conflict = len(trait.GenericArgs) == desc.Arity()
	case prelude.ConversionConflictTargetMatchesArg:
		conflict = len(trait.GenericArgs) == desc.Arity() && types.Equal(trait.GenericArgs[0], target)
	}
	if !conflict {
		return false
	}
	a.reporter.Report(report.NewError(
		pos, report.TraitImplConflict,
		"conflicting implementation of trait `%s` for type `%s`", trait.Name, target,
	).WithHelp("standard library blanket implementations already provide this conversion"))
	return true
}

func (a *Analyzer) checkBuiltinGenericImplConflict(gi *genericImpl) bool {
	if gi == nil || gi.traitTmpl == nil || !gi.traitTmpl.builtin {
		return false
	}
	desc, ok := prelude.LookupGenericTrait(gi.traitTmpl.name)
	if !ok || desc.Conversion == nil {
		return false
	}
	conflict := false
	switch desc.Conversion.Conflict {
	case prelude.ConversionConflictAny:
		conflict = true
	case prelude.ConversionConflictTargetMatchesArg:
		if len(gi.traitArgs) == desc.Arity() {
			bindings := make(map[string]types.Type)
			conflict = unifyTypePatterns(a.typeCtx, gi.traitArgs[0], gi.target, bindings)
		}
	}
	if !conflict {
		return false
	}
	a.reporter.Report(report.NewError(
		gi.decl.Target.Position(), report.TraitImplConflict,
		"conflicting implementation of trait `%s` for type `%s`", gi.traitName(), gi.target,
	).WithHelp("standard library blanket implementations already provide this conversion"))
	return true
}

func (a *Analyzer) findBuiltinTraitImpl(trait *hir.Trait, selfType types.Type) *hir.TraitImpl {
	if trait == nil || !trait.Builtin || trait.PackagePath != prelude.PackagePath || selfType == nil {
		return nil
	}
	if desc, ok := prelude.LookupBuiltinTrait(trait.Name); ok && desc.IsTry() && len(trait.GenericArgs) == 0 {
		if a.genericImplSolving == nil {
			a.genericImplSolving = make(map[string]bool)
		}
		key := "builtin:" + trait.Key().String() + "|" + types.Key(selfType)
		if a.genericImplSolving[key] {
			return nil
		}
		a.genericImplSolving[key] = true
		defer delete(a.genericImplSolving, key)
		return a.findBuiltinTryImpl(trait, selfType)
	}
	desc, ok := prelude.LookupGenericTrait(trait.Name)
	if !ok || len(trait.GenericArgs) != desc.Arity() || desc.Conversion == nil {
		return nil
	}
	if a.genericImplSolving == nil {
		a.genericImplSolving = make(map[string]bool)
	}
	key := "builtin:" + trait.Key().String() + "|" + types.Key(selfType)
	if a.genericImplSolving[key] {
		return nil
	}
	a.genericImplSolving[key] = true
	defer delete(a.genericImplSolving, key)

	conv := desc.Conversion
	if conv.FromIdentity {
		if !types.Equal(trait.GenericArgs[0], selfType) {
			return nil
		}
		return a.instantiateBuiltinFromIdentity(trait, desc, selfType)
	}
	if conv.ViaTrait != "" {
		target := trait.GenericArgs[0]
		viaDesc, ok := prelude.LookupGenericTrait(conv.ViaTrait)
		if !ok {
			return nil
		}
		fromTrait := a.builtinGenericTrait(viaDesc.Name, []types.Type{selfType})
		if fromTrait == nil {
			return nil
		}
		fromImpl := a.findTraitImpl(fromTrait, target)
		if fromImpl == nil {
			return nil
		}
		fromMethod := fromImpl.Methods[conv.ViaMethod]
		if fromMethod == nil || fromMethod.Fn == nil {
			return nil
		}
		return a.instantiateBuiltinInto(trait, desc, selfType, target, fromImpl, fromMethod)
	}
	return nil
}

func (a *Analyzer) newBuiltinImplFn(displayName string, result types.Type, params []*hir.Param, body *hir.Block) *hir.Function {
	for _, param := range params {
		if param != nil && param.Local != nil {
			param.Local.Used = true
		}
	}
	fn := &hir.Function{
		Name:           fmt.Sprintf("$method$%d", a.hiddenCounter),
		PackagePath:    a.packagePath,
		ExplicitResult: true,
		Result:         result,
		Params:         params,
		Body:           body,
		DisplayName:    displayName,
	}
	a.hiddenCounter++
	a.markCompileTimeFunction(fn)
	a.symbols.AddFunction(fn)
	a.hasNewFunctions = true
	a.registerHiddenFunction(fn)
	return fn
}

func (a *Analyzer) registerBuiltinTraitImpl(trait *hir.Trait, selfType types.Type, methods map[string]*hir.Method, assocTypes map[string]types.Type) *hir.TraitImpl {
	impl := &hir.TraitImpl{
		PackagePath: prelude.PackagePath,
		Trait:       trait.Key(),
		SelfType:    selfType,
		Methods:     methods,
		AssocTypes:  assocTypes,
		AssocConsts: make(map[string]*hir.Const),
	}
	for _, method := range methods {
		a.markValidationMethod(method)
	}
	a.markValidationImpl(impl)
	a.globalImpls = append(a.globalImpls, impl)
	if a.pkg != nil {
		a.pkg.Impls = append(a.pkg.Impls, impl)
	}
	return impl
}

func (a *Analyzer) registerBuiltinImplMethod(trait *hir.Trait, selfType types.Type, name string, receiver hir.ReceiverKind, result types.Type, params []*hir.Param, body *hir.Block) *hir.TraitImpl {
	return a.registerBuiltinImplMethodWithWhere(trait, selfType, name, receiver, result, params, body, nil)
}

func (a *Analyzer) registerBuiltinImplMethodWithWhere(trait *hir.Trait, selfType types.Type, name string, receiver hir.ReceiverKind, result types.Type, params []*hir.Param, body *hir.Block, where []hir.TraitConstraint) *hir.TraitImpl {
	fn := a.newBuiltinImplFn(trait.Name+"::"+name+" for "+selfType.String(), result, params, body)
	method := &hir.Method{
		Fn:          fn,
		Name:        name,
		SelfType:    selfType,
		Trait:       trait.Key(),
		Receiver:    receiver,
		PackagePath: a.packagePath,
		Where:       where,
	}
	return a.registerBuiltinTraitImpl(trait, selfType, map[string]*hir.Method{name: method}, map[string]types.Type{})
}

func (a *Analyzer) instantiateBuiltinFromIdentity(trait *hir.Trait, desc *prelude.TraitDescriptor, selfType types.Type) *hir.TraitImpl {
	if desc == nil || desc.Method == nil {
		return nil
	}
	pos := reader.Position{}
	local := &hir.Local{Name: desc.Method.ParamName, Pos: pos, Type: selfType}
	value := &hir.LocalRef{Pos: pos, Local: local, Move: !a.typeCtx.IsCopy(selfType)}
	body := &hir.Block{
		Pos:   pos,
		Type:  types.NeverType,
		Stmts: []hir.Stmt{&hir.ReturnStmt{Pos: pos, Value: value}},
	}
	return a.registerBuiltinImplMethod(
		trait, selfType, desc.Method.Name, desc.Method.Receiver, selfType,
		[]*hir.Param{{Local: local, Pos: pos}}, body,
	)
}

func (a *Analyzer) builtinMethodCandidates(base types.Type, name string, expected types.Type) []*hir.Method {
	desc, ok := prelude.GenericTraitByMethod(name)
	if !ok || desc.Method == nil || desc.Method.Receiver == hir.ReceiverNone ||
		!a.builtinGenericTraitAvailable(desc.Name) || !validBuiltinTraitArgType(expected) {
		return nil
	}
	trait := a.builtinGenericTrait(desc.Name, []types.Type{expected})
	if trait == nil {
		return nil
	}
	impl := a.findTraitImpl(trait, base)
	if impl == nil {
		return nil
	}
	method := impl.Methods[name]
	if method == nil {
		return nil
	}
	return []*hir.Method{method}
}

func (a *Analyzer) instantiateBuiltinInto(trait *hir.Trait, desc *prelude.TraitDescriptor, source, target types.Type, fromImpl *hir.TraitImpl, fromMethod *hir.Method) *hir.TraitImpl {
	if desc == nil || desc.Method == nil || fromMethod == nil || fromMethod.Fn == nil {
		return nil
	}
	pos := reader.Position{}
	local := &hir.Local{Name: desc.Method.ParamName, Pos: pos, Type: source}
	arg := &hir.LocalRef{Pos: pos, Local: local, Move: !a.typeCtx.IsCopy(source)}
	call := &hir.CallExpr{
		Pos:        pos,
		Callee:     fromMethod.Fn.Key(),
		CalleeType: a.functionTypeOf(fromMethod.Fn),
		Args:       []hir.Expr{arg},
		Type:       target,
	}
	body := &hir.Block{
		Pos:   pos,
		Type:  types.NeverType,
		Stmts: []hir.Stmt{&hir.ReturnStmt{Pos: pos, Value: call}},
	}
	// 派生 Into::into 的方法体直接调用 From::from，因此把 From 方法的 where 约束
	// 具体化后附加到派生的 Into 方法上，确保调用点仍会检查这些约束。
	where := a.concreteMethodWhereConstraints(fromMethod, fromImpl)
	return a.registerBuiltinImplMethodWithWhere(
		trait, source, desc.Method.Name, desc.Method.Receiver, target,
		[]*hir.Param{{Local: local, Pos: pos}}, body, where,
	)
}
