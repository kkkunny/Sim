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
	arity, ok := prelude.BuiltinGenericTraitArity(name)
	if !ok {
		return nil
	}
	params := make([]*ast.TypeParam, arity)
	for i := range params {
		params[i] = &ast.TypeParam{Name: token.Token{Kind: token.Ident, Text: fmt.Sprintf("T%d", i)}}
	}
	return &genericTrait{
		name:        name,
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
	if _, ok := prelude.BuiltinGenericTraitArity(name); !ok {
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
	conflict := false
	switch trait.Name {
	case "Into":
		conflict = len(trait.GenericArgs) == 1
	case "From":
		conflict = len(trait.GenericArgs) == 1 && types.Equal(trait.GenericArgs[0], target)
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
	conflict := false
	switch gi.traitTmpl.name {
	case "Into":
		conflict = true
	case "From":
		if len(gi.traitArgs) == 1 {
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
	if trait.Name == "Try" && len(trait.GenericArgs) == 0 {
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
	if len(trait.GenericArgs) != 1 {
		return nil
	}
	switch trait.Name {
	case "From", "Into":
	default:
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

	switch trait.Name {
	case "From":
		if !types.Equal(trait.GenericArgs[0], selfType) {
			return nil
		}
		return a.instantiateBuiltinFromIdentity(trait, selfType)
	case "Into":
		target := trait.GenericArgs[0]
		fromTrait := a.builtinGenericTrait("From", []types.Type{selfType})
		if fromTrait == nil {
			return nil
		}
		fromImpl := a.findTraitImpl(fromTrait, target)
		if fromImpl == nil {
			return nil
		}
		fromMethod := fromImpl.Methods["from"]
		if fromMethod == nil || fromMethod.Fn == nil {
			return nil
		}
		return a.instantiateBuiltinInto(trait, selfType, target, fromMethod)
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
	if a.pkg != nil {
		a.pkg.HiddenFunctions = append(a.pkg.HiddenFunctions, fn)
	}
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
	a.globalImpls = append(a.globalImpls, impl)
	if a.pkg != nil {
		a.pkg.Impls = append(a.pkg.Impls, impl)
	}
	return impl
}

func (a *Analyzer) registerBuiltinImplMethod(trait *hir.Trait, selfType types.Type, name string, receiver hir.ReceiverKind, result types.Type, params []*hir.Param, body *hir.Block) *hir.TraitImpl {
	fn := a.newBuiltinImplFn(trait.Name+"::"+name+" for "+selfType.String(), result, params, body)
	method := &hir.Method{
		Fn:          fn,
		Name:        name,
		SelfType:    selfType,
		Trait:       trait.Key(),
		Receiver:    receiver,
		PackagePath: a.packagePath,
	}
	return a.registerBuiltinTraitImpl(trait, selfType, map[string]*hir.Method{name: method}, map[string]types.Type{})
}

func (a *Analyzer) instantiateBuiltinFromIdentity(trait *hir.Trait, selfType types.Type) *hir.TraitImpl {
	pos := reader.Position{}
	local := &hir.Local{Name: "x", Pos: pos, Type: selfType}
	value := &hir.LocalRef{Pos: pos, Local: local, Move: !a.typeCtx.IsCopy(selfType)}
	body := &hir.Block{
		Pos:   pos,
		Type:  types.NeverType,
		Stmts: []hir.Stmt{&hir.ReturnStmt{Pos: pos, Value: value}},
	}
	return a.registerBuiltinImplMethod(
		trait, selfType, "from", hir.ReceiverNone, selfType,
		[]*hir.Param{{Local: local, Pos: pos}}, body,
	)
}

func (a *Analyzer) builtinMethodCandidates(base types.Type, name string, expected types.Type) []*hir.Method {
	if name != "into" || !a.builtinGenericTraitAvailable("Into") || !validBuiltinTraitArgType(expected) {
		return nil
	}
	trait := a.builtinGenericTrait("Into", []types.Type{expected})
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

func (a *Analyzer) instantiateBuiltinInto(trait *hir.Trait, source, target types.Type, fromMethod *hir.Method) *hir.TraitImpl {
	pos := reader.Position{}
	local := &hir.Local{Name: "self", Pos: pos, Type: source}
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
	return a.registerBuiltinImplMethod(
		trait, source, "into", hir.ReceiverValue, target,
		[]*hir.Param{{Local: local, Pos: pos}}, body,
	)
}
