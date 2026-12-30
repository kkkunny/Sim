package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func typeParamsOnly(params []*ast.TypeParam) map[string]bool {
	names := make(map[string]bool, len(params))
	for _, p := range params {
		if !p.IsConst {
			names[p.Name.Text] = true
		}
	}
	return names
}

func constParamsMap(params []*ast.TypeParam) map[string]*ast.TypeParam {
	names := make(map[string]*ast.TypeParam)
	for _, p := range params {
		if p.IsConst {
			names[p.Name.Text] = p
		}
	}
	return names
}

// constParamType 解析并缓存 const 泛型参数的声明类型（仅标量编译期值类型）。
func (a *Analyzer) constParamType(param *ast.TypeParam) types.Type {
	if param == nil || !param.IsConst {
		return nil
	}
	if t := a.constParamTypes[param]; t != nil {
		return t
	}
	if a.constParamChecked[param] {
		return nil
	}
	a.constParamChecked[param] = true
	saved := a.typeSubst
	a.typeSubst = nil
	defer func() { a.typeSubst = saved }()
	typ := a.resolveTypeExprAt(param.Type, typePosForbidden)
	if typ == nil {
		return nil
	}
	switch types.Underlying(typ).(type) {
	case types.Int, types.Bool, types.Float, types.Str:
		a.constParamTypes[param] = typ
		return typ
	default:
		a.reporter.Report(report.NewError(
			param.Type.Position(), report.InvalidTypeArguments,
			"const generic parameter `%s` requires a scalar compile-time type, found `%s`", param.Name.Text, typ,
		).WithHelp("use an integer, float, `bool`, or `str` type for a const generic parameter"))
		return nil
	}
}

func (a *Analyzer) validateConstParamTypes(params []*ast.TypeParam) {
	for _, p := range params {
		if p != nil && p.IsConst {
			a.constParamType(p)
		}
	}
}

func typesConstValueToHIR(v types.ConstValue) hir.ConstValue {
	switch v.Kind {
	case types.ConstBool:
		return hir.ConstValue{Kind: hir.ConstBool, Bool: v.Bool}
	case types.ConstFloat:
		return hir.ConstValue{Kind: hir.ConstFloat, Float: v.Float}
	case types.ConstStr:
		return hir.ConstValue{Kind: hir.ConstStr, Str: v.Str}
	default:
		return hir.ConstValue{Kind: hir.ConstInt, Int: v.Int}
	}
}

func hirConstValueToTypes(v hir.ConstValue) (types.ConstValue, bool) {
	switch v.Kind {
	case hir.ConstInt:
		return types.ConstValue{Kind: types.ConstInt, Int: v.Int}, true
	case hir.ConstBool:
		return types.ConstValue{Kind: types.ConstBool, Bool: v.Bool}, true
	case hir.ConstFloat:
		return types.ConstValue{Kind: types.ConstFloat, Float: v.Float}, true
	case hir.ConstStr:
		return types.ConstValue{Kind: types.ConstStr, Str: v.Str}, true
	default:
		return types.ConstValue{}, false
	}
}

func constArgMatchesType(arg *types.ConstArg, typ types.Type) bool {
	if arg == nil || arg.ValueType == nil || !types.Equal(arg.ValueType, typ) {
		return false
	}
	switch types.Underlying(typ).(type) {
	case types.Int:
		return arg.Value.Kind == types.ConstInt
	case types.Bool:
		return arg.Value.Kind == types.ConstBool
	case types.Float:
		return arg.Value.Kind == types.ConstFloat
	case types.Str:
		return arg.Value.Kind == types.ConstStr
	default:
		return false
	}
}

// constArgExprAsTypeExpr 识别解析器在类型实参位置把泛型路径（如 Box::<T>）
// 包装成 ConstArgExpr 的 type value 形式，并还原为类型表达式。
func constArgExprAsTypeExpr(e *ast.ConstArgExpr) ast.TypeExpr {
	if e == nil {
		return nil
	}
	pathExpr, ok := e.Value.(*ast.PathExpr)
	if !ok || len(pathExpr.TypeArgs) == 0 || len(pathExpr.Path) == 0 {
		return nil
	}
	if len(pathExpr.Path) == 1 {
		return &ast.TypeName{Name: pathExpr.Path[0], Args: pathExpr.TypeArgs}
	}
	return &ast.TypePath{Segments: pathExpr.Path, Args: pathExpr.TypeArgs}
}

// typeArgAsConstExpr 把类型实参位置上的裸类型名/路径视为可求值的 const 表达式。
func typeArgAsConstExpr(arg ast.TypeExpr) ast.Expr {
	switch e := arg.(type) {
	case *ast.ConstArgExpr:
		return e.Value
	case *ast.TypeName:
		if len(e.Args) == 0 {
			return &ast.IdentExpr{Name: e.Name}
		}
	case *ast.TypePath:
		if len(e.Args) == 0 {
			return &ast.PathExpr{Path: e.Segments}
		}
	}
	return nil
}

func (a *Analyzer) reportConstArgTypeMismatch(param *ast.TypeParam, arg ast.TypeExpr) {
	a.reporter.Report(report.NewError(
		arg.Position(), report.InvalidTypeArguments,
		"const generic parameter `%s` expects a value expression, found a type", param.Name.Text,
	).WithHelp("pass a compile-time value such as a literal or `const` name"))
}

func looksLikeTypeName(a *Analyzer, expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.IdentExpr:
		if _, ok := a.consts[e.Name.Text]; ok {
			return false
		}
		if _, ok := a.globConsts[e.Name.Text]; ok {
			return false
		}
		if _, ok := a.globals[e.Name.Text]; ok {
			return false
		}
		if _, ok := a.globGlobals[e.Name.Text]; ok {
			return false
		}
		if a.typeSubst != nil {
			if _, ok := a.typeSubst[e.Name.Text]; ok {
				return false
			}
		}
		if a.scope != nil {
			if _, ok := a.scope.lookup(e.Name.Text); ok {
				return false
			}
		}
		if _, ok := a.functions[e.Name.Text]; ok {
			return false
		}
		if _, ok := a.globFunctions[e.Name.Text]; ok {
			return false
		}
		if _, ok := types.Builtin(e.Name.Text); ok {
			return true
		}
		return a.hasNamedType(e.Name.Text)
	case *ast.PathExpr:
		if len(e.Path) == 2 {
			if exp, ok := a.imports[e.Path[0].Text]; ok {
				if _, isType := exp.Types[e.Path[1].Text]; isType {
					_, isConst := exp.Consts[e.Path[1].Text]
					return !isConst
				}
			}
		}
	}
	return false
}

// resolveConstGenericArg 将实参位置上的表达式求值为 const 泛型实参。
func (a *Analyzer) resolveConstGenericArg(owner *Analyzer, param *ast.TypeParam, argExpr ast.TypeExpr) (*types.ConstArg, bool) {
	declared := owner.constParamType(param)
	if declared == nil {
		return nil, false
	}
	expr := typeArgAsConstExpr(argExpr)
	if expr == nil {
		a.reportConstArgTypeMismatch(param, argExpr)
		return nil, false
	}
	if _, ok := argExpr.(*ast.TypeName); ok && looksLikeTypeName(a, expr) {
		a.reportConstArgTypeMismatch(param, argExpr)
		return nil, false
	}
	if _, ok := argExpr.(*ast.TypePath); ok && looksLikeTypeName(a, expr) {
		a.reportConstArgTypeMismatch(param, argExpr)
		return nil, false
	}
	prevMode := a.constMode
	a.constMode = true
	value, actual := a.analyzeExprWith(expr, expectation{
		typ:    declared,
		pos:    argExpr.Position(),
		reason: fmt.Sprintf("const generic parameter `%s` has type `%s` here", param.Name.Text, declared),
		code:   report.InvalidTypeArguments,
	})
	a.constMode = prevMode
	if value == nil || actual == nil {
		return nil, false
	}
	if !types.Equal(actual, declared) {
		return nil, false
	}
	constValue, err := a.evalConst(value)
	if err != nil {
		a.reportConstEvalError(argExpr.Position(), fmt.Sprintf("cannot evaluate const generic argument for `%s`", param.Name.Text), err)
		return nil, false
	}
	converted, ok := hirConstValueToTypes(constValue)
	if !ok {
		a.reporter.Report(report.NewError(
			argExpr.Position(), report.InvalidTypeArguments,
			"const generic argument for `%s` is not a scalar compile-time value", param.Name.Text,
		))
		return nil, false
	}
	arg := &types.ConstArg{Value: converted, ValueType: declared}
	if !constArgMatchesType(arg, declared) {
		a.reporter.Report(report.NewError(
			argExpr.Position(), report.InvalidTypeArguments,
			"const generic argument for `%s` has an incompatible value kind", param.Name.Text,
		))
		return nil, false
	}
	return arg, true
}

func (a *Analyzer) resolveGenericArgs(owner *Analyzer, params []*ast.TypeParam, argExprs []ast.TypeExpr) ([]types.Type, bool) {
	args := make([]types.Type, len(params))
	for i, param := range params {
		argExpr := argExprs[i]
		if param.IsConst {
			arg, ok := a.resolveConstGenericArg(owner, param, argExpr)
			if !ok {
				return nil, false
			}
			args[i] = arg
			continue
		}
		var arg types.Type
		if constExpr, isConstExpr := argExpr.(*ast.ConstArgExpr); isConstExpr {
			arg = a.resolveConstTypeValueExpr(constExpr.Value)
		} else {
			arg = a.resolveTypeExprAt(argExpr, typePosForbidden)
		}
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

func exprContainsUnboundConst(expr ast.Expr, subst map[string]types.Type, constParams map[string]*ast.TypeParam) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.IdentExpr:
		if constParams[e.Name.Text] != nil {
			_, bound := subst[e.Name.Text]
			return !bound
		}
	case *ast.PathExpr:
		if len(e.Path) == 1 && constParams[e.Path[0].Text] != nil {
			_, bound := subst[e.Path[0].Text]
			return !bound
		}
	case *ast.ConstExpr:
		return exprContainsUnboundConst(e.Value, subst, constParams)
	case *ast.GroupExpr:
		return exprContainsUnboundConst(e.Value, subst, constParams)
	case *ast.UnaryExpr:
		return exprContainsUnboundConst(e.Operand, subst, constParams)
	case *ast.BinaryExpr:
		return exprContainsUnboundConst(e.Left, subst, constParams) || exprContainsUnboundConst(e.Right, subst, constParams)
	case *ast.CallExpr:
		if exprContainsUnboundConst(e.Callee, subst, constParams) {
			return true
		}
		for _, arg := range e.Args {
			if exprContainsUnboundConst(arg, subst, constParams) {
				return true
			}
		}
	case *ast.CastExpr:
		return exprContainsUnboundConst(e.Value, subst, constParams)
	}
	return false
}

func (a *Analyzer) bindConstLengthPattern(expr ast.Expr, length uint64, subst map[string]types.Type, constParams map[string]*ast.TypeParam) bool {
	for {
		switch e := expr.(type) {
		case *ast.GroupExpr:
			expr = e.Value
			continue
		case *ast.ConstExpr:
			expr = e.Value
			continue
		}
		break
	}
	var identName string
	switch e := expr.(type) {
	case *ast.IdentExpr:
		identName = e.Name.Text
	case *ast.PathExpr:
		if len(e.Path) == 1 {
			identName = e.Path[0].Text
		}
	}
	if identName != "" {
		if param := constParams[identName]; param != nil {
			if existing, ok := subst[identName]; ok {
				arg, ok := existing.(*types.ConstArg)
				return ok && arg.Value.Kind == types.ConstInt && arg.Value.Int == length
			}
			declared := a.constParamType(param)
			if declared == nil {
				return false
			}
			arg := &types.ConstArg{
				Value:     types.ConstValue{Kind: types.ConstInt, Int: length},
				ValueType: declared,
			}
			if !constArgMatchesType(arg, declared) {
				return false
			}
			subst[identName] = arg
			return true
		}
	}
	if exprContainsUnboundConst(expr, map[string]types.Type{}, constParams) {
		return true
	}
	if exprContainsUnboundConst(expr, subst, constParams) {
		return false
	}
	value, ok := a.evalArrayLength(expr)
	if !ok {
		return false
	}
	return value == length
}

func isConstPatternArg(arg ast.TypeExpr, constParams map[string]*ast.TypeParam) bool {
	switch a := arg.(type) {
	case *ast.ConstArgExpr:
		return constArgExprAsTypeExpr(a) == nil
	case *ast.TypeName:
		return len(a.Args) == 0 && constParams[a.Name.Text] != nil
	case *ast.TypePath:
		return len(a.Args) == 0 && len(a.Segments) == 1 && constParams[a.Segments[0].Text] != nil
	}
	return false
}

func (a *Analyzer) evalConstPatternArg(arg ast.TypeExpr, declared types.Type) (*types.ConstArg, bool) {
	if arg == nil || declared == nil {
		return nil, false
	}
	expr := typeArgAsConstExpr(arg)
	if expr == nil {
		return nil, false
	}
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	defer func() {
		a.constMode = prevMode
		a.scope = prevScope
	}()
	mark := a.reporter.Mark()
	value, actual := a.analyzeExprWith(expr, expectation{
		typ:    declared,
		pos:    arg.Position(),
		reason: fmt.Sprintf("const generic pattern argument has type `%s` here", declared),
		code:   report.InvalidTypeArguments,
	})
	if mark.Changed() || value == nil || actual == nil || !types.Equal(actual, declared) {
		return nil, false
	}
	constValue, err := a.evalConst(value)
	if err != nil {
		return nil, false
	}
	converted, ok := hirConstValueToTypes(constValue)
	if !ok {
		return nil, false
	}
	out := &types.ConstArg{Value: converted, ValueType: declared}
	if !constArgMatchesType(out, declared) {
		return nil, false
	}
	return out, true
}

func (a *Analyzer) bindConstPatternArg(arg ast.TypeExpr, actual types.Type, subst map[string]types.Type, constParams map[string]*ast.TypeParam) bool {
	actualArg, ok := actual.(*types.ConstArg)
	if !ok || actualArg == nil {
		return false
	}
	var identName string
	switch e := arg.(type) {
	case *ast.ConstArgExpr:
		if id, ok := e.Value.(*ast.IdentExpr); ok {
			identName = id.Name.Text
		}
	case *ast.TypeName:
		if len(e.Args) == 0 {
			identName = e.Name.Text
		}
	case *ast.TypePath:
		if len(e.Args) == 0 && len(e.Segments) == 1 {
			identName = e.Segments[0].Text
		}
	}
	param := constParams[identName]
	if param == nil {
		if expr := typeArgAsConstExpr(arg); expr != nil && exprContainsUnboundConst(expr, map[string]types.Type{}, constParams) {
			// 符号化 const 表达式模式（如 N + 1）在后续实例化/参数匹配阶段求解，不在此处误判为具体值。
			return true
		}
		declared := actualArg.ValueType
		if declared == nil {
			return false
		}
		expected, ok := a.evalConstPatternArg(arg, declared)
		if !ok {
			return false
		}
		return types.Equal(expected, actualArg)
	}
	if existing, ok := subst[identName]; ok {
		prev, ok := existing.(*types.ConstArg)
		return ok && types.Equal(prev, actualArg)
	}
	declared := a.constParamType(param)
	if declared == nil {
		return false
	}
	value := actualArg.Value
	argVal := &types.ConstArg{Value: value, ValueType: declared}
	if !constArgMatchesType(argVal, declared) {
		return false
	}
	subst[identName] = argVal
	return true
}

func (a *Analyzer) instantiateConstGenericArgs(owner *Analyzer, params []*ast.TypeParam, args []types.Type, pos reader.Position) ([]types.Type, bool) {
	if len(args) != len(params) {
		return nil, false
	}
	out := make([]types.Type, len(args))
	for i, param := range params {
		if param.IsConst {
			arg, ok := args[i].(*types.ConstArg)
			if !ok || arg == nil {
				a.reporter.Report(report.NewError(
					pos, report.InvalidTypeArguments,
					"const generic parameter `%s` requires a compile-time value argument", param.Name.Text,
				))
				return nil, false
			}
			declared := owner.constParamType(param)
			if declared == nil {
				return nil, false
			}
			if arg.ValueType == nil {
				arg = &types.ConstArg{Value: arg.Value, ValueType: declared}
			}
			if !types.Equal(arg.ValueType, declared) || !constArgMatchesType(arg, declared) {
				a.reporter.Report(report.NewError(
					pos, report.InvalidTypeArguments,
					"const generic argument for `%s` does not match declared type `%s`", param.Name.Text, declared,
				))
				return nil, false
			}
			out[i] = arg
			continue
		}
		if _, isConst := args[i].(*types.ConstArg); isConst {
			a.reporter.Report(report.NewError(
				pos, report.InvalidTypeArguments,
				"type parameter `%s` requires a type argument", param.Name.Text,
			))
			return nil, false
		}
		out[i] = args[i]
	}
	return out, true
}
