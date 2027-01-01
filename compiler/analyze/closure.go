package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) ensureCapture(closure *hir.Function, b *binding) *hir.Capture {
	cache := a.captures[closure]
	if cache == nil {
		cache = make(map[*hir.Local]*hir.Capture)
		a.captures[closure] = cache
	}
	if capture, ok := cache[b.local]; ok {
		return capture
	}
	var sourceLocal *hir.Local
	var sourceCapture *hir.Capture
	parent := a.closureParents[closure]
	switch {
	case parent != nil && b.owner == parent:
		sourceLocal = b.local
	case parent != nil && parent.HiddenEnv:
		sourceCapture = a.ensureCapture(parent, b)
	default:
		sourceLocal = b.local
	}
	valueRestricted := false
	if _, ok := b.local.Type.(*types.Ref); ok {
		valueRestricted = true
	}
	if a.restrictedLocals[b.local] {
		valueRestricted = true
	}
	if sourceCapture != nil && sourceCapture.ValueRestricted {
		valueRestricted = true
	}
	restricted := valueRestricted
	origin := b.local
	if sourceCapture != nil && sourceCapture.OriginLocal != nil {
		origin = sourceCapture.OriginLocal
	}
	capture := &hir.Capture{
		Name:            b.local.Name,
		Type:            b.local.Type,
		Index:           len(closure.Captures),
		SourceLocal:     sourceLocal,
		SourceCapture:   sourceCapture,
		Restricted:      restricted,
		ValueRestricted: valueRestricted,
		OriginLocal:     origin,
	}
	closure.Captures = append(closure.Captures, capture)
	cache[b.local] = capture
	return capture
}

func (a *Analyzer) analyzeFnExpr(expr *ast.FnExpr) (hir.Expr, types.Type) {
	var resultType types.Type = types.UnitType
	if expr.Result != nil {
		resultType = a.resolveTypeExprAt(expr.Result, typePosForbidden)
		if resultType == nil {
			return nil, nil
		}
	}

	name := fmt.Sprintf("$closure$%d", a.hiddenCounter)
	a.hiddenCounter++
	closure := &hir.Function{
		Name:           name,
		DisplayName:    "closure",
		NamePos:        expr.Fn.Pos,
		PackagePath:    a.packagePath,
		ExplicitResult: expr.Result != nil,
		Result:         resultType,
		Pos:            expr.Position(),
		HiddenEnv:      true,
	}
	parent := a.currentFunction
	validationOnly := a.isValidationOnlyFunction(parent)
	a.closureParents[closure] = parent

	seen := make(map[string]bool, len(expr.Params))
	for _, param := range expr.Params {
		if param.Name.Kind == token.Self {
			a.reporter.Report(report.NewError(
				param.Name.Pos, report.InvalidSelfContext,
				"`self` is only allowed as a receiver in trait or impl methods",
			).WithHelp("rename this parameter"))
			return nil, nil
		}
		paramType := a.resolveTypeExprAt(param.Type, typePosParam)
		if paramType == nil {
			return nil, nil
		}
		if types.Equal(paramType, types.UnitType) {
			a.reporter.Report(report.NewError(
				param.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("remove `unit` from this parameter; parameters must have a value type"))
			return nil, nil
		}
		if seen[param.Name.Text] {
			a.reporter.Report(report.NewError(
				param.Name.Pos, report.DuplicateParameter,
				"parameter `%s` is already defined", param.Name.Text,
			))
			return nil, nil
		}
		seen[param.Name.Text] = true
		closure.Params = append(closure.Params, &hir.Param{
			Local: &hir.Local{
				Name:    param.Name.Text,
				Pos:     param.Name.Pos,
				Type:    paramType,
				Mutable: param.Mut,
			},
			Pos: param.Position(),
		})
	}
	if validationOnly {
		a.registerValidationOnlyFunction(closure)
	} else {
		a.registerHiddenFunction(closure)
		a.symbols.AddFunction(closure)
	}

	scope := newLocalScope(a.scope)
	for _, param := range closure.Params {
		scope.bindings[param.Local.Name] = &binding{local: param.Local, owner: closure, exempt: true}
		scope.order = append(scope.order, scope.bindings[param.Local.Name])
	}

	prevFn := a.currentFunction
	prevLoops := a.loops
	a.currentFunction = closure
	a.loops = nil
	mark := a.reporter.Mark()
	body := a.analyzeBlock(expr.Body, scope, expectation{}, false)
	closure.Body = body
	for _, capture := range closure.Captures {
		if capture.Restricted {
			closure.Restricted = true
			break
		}
	}
	if expr.Result != nil && !mark.Changed() && blockFlow(body).canFallthrough {
		diag := report.NewError(
			tailPosition(expr.Body), report.MissingReturn,
			"closure with return type `%s` must return on all paths", resultType,
		).WithHelp("ensure every path ends with an explicit `return` statement")
		if expr.Result.Position().Source != nil {
			diag.WithLabel(expr.Result.Position(), "closure is declared to return `%s` here", resultType)
		}
		a.reporter.Report(diag)
	}
	a.currentFunction = prevFn
	a.loops = prevLoops

	params := make([]types.Type, len(closure.Params))
	for i, param := range closure.Params {
		params[i] = param.Local.Type
	}
	ft := a.typeCtx.Function(params, resultType)
	return &hir.FnExpr{Pos: expr.Position(), Function: closure, Type: ft}, ft
}
