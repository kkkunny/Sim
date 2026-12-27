package analyze

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) analyzeExpr(expr ast.Expr, expected types.Type) (hir.Expr, types.Type) {
	var result hir.Expr
	var actual types.Type
	mark := a.reporter.Mark()
	if a.constMode {
		switch expr.(type) {
		case *ast.IntegerLit, *ast.FloatLit, *ast.CharLit, *ast.StringLit, *ast.BoolLit,
			*ast.IdentExpr, *ast.UnaryExpr, *ast.BinaryExpr, *ast.GroupExpr:
		default:
			a.reporter.Error(expr.Position(), report.ConstEvalError,
				"expression cannot be evaluated at compile time")
			return nil, nil
		}
	}

	switch e := expr.(type) {
	case *ast.IntegerLit:
		if floatType, ok := expected.(types.Float); ok {
			if e.Value.Lit.IntOverflow {
				a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
					"integer literal %q does not fit in %s", e.Value.Text, floatType)
			}
			result = &hir.FloatLit{Pos: e.Position(), Type: floatType, Value: float64(e.Value.Lit.Int)}
			actual = floatType
			break
		}
		target := types.I64
		if intType, ok := expected.(types.Int); ok {
			target = intType
		}
		value, ok := integerLiteralValue(e.Value, target)
		if !ok {
			a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
				"integer literal %q does not fit in %s", e.Value.Text, target)
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.FloatLit:
		target := types.F64
		if floatType, ok := expected.(types.Float); ok {
			target = floatType
		}
		value, ok := floatLiteralValue(e.Value, target)
		if !ok {
			a.reporter.Error(e.Value.Pos, report.FloatLiteralOutOfRange,
				"float literal %q is out of range for %s", e.Value.Text, target)
		}
		result = &hir.FloatLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.CharLit:
		target := types.I32
		if intType, ok := expected.(types.Int); ok {
			target = intType
		}
		r := e.Value.Lit.Char
		if !intValueFits(uint64(r), target) {
			a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
				"character literal %q does not fit in %s", e.Value.Text, target)
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: uint64(r)}
		actual = target
	case *ast.StringLit:
		value := e.Value.Lit.Str
		var target types.Type = types.StrType
		if expected != nil {
			if _, ok := types.Underlying(expected).(types.Str); ok {
				target = expected
			}
		}
		result = &hir.StrLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.BoolLit:
		result = &hir.BoolLit{Pos: e.Position(), Value: e.Value.Kind == token.True}
		actual = types.BoolType
	case *ast.PathExpr:
		result, actual = a.analyzeExternalValue(e.Path, e.Position())
	case *ast.IdentExpr:
		if !a.constMode {
			if b, ok := a.scope.lookup(e.Name.Text); ok {
				b.local.Used = true
				result = &hir.LocalRef{Pos: e.Position(), Local: b.local}
				actual = b.local.Type
				break
			}
		}
		if sym, ok := a.consts[e.Name.Text]; ok {
			if !a.resolveConst(sym) {
				return nil, nil
			}
			result = &hir.ConstRef{Pos: e.Position(), Const: sym.hir}
			actual = sym.hir.Type
			break
		}
		if c, ok := a.globConsts[e.Name.Text]; ok {
			result = &hir.ConstRef{Pos: e.Position(), Const: c}
			actual = c.Type
			break
		}
		a.reporter.Error(e.Name.Pos, report.UnknownIdentifier,
			"unknown identifier %q", e.Name.Text)
		return nil, nil
	case *ast.CallExpr:
		result, actual = a.analyzeCall(e)
	case *ast.AssignExpr:
		target, targetType := a.analyzeAssignTarget(e.Target)
		var rhsExpected types.Type
		if target != nil {
			rhsExpected = targetType
		}
		value, _ := a.analyzeExpr(e.Value, rhsExpected)
		result = &hir.AssignExpr{Pos: e.Position(), Target: target, Value: value}
		actual = types.UnitType
	case *ast.BinaryExpr:
		if e.Op.Kind == token.AndAnd || e.Op.Kind == token.OrOr {
			result, actual = a.analyzeLogical(e)
		} else {
			result, actual = a.analyzeBinary(e, expected)
		}
	case *ast.UnaryExpr:
		result, actual = a.analyzeUnary(e, expected)
	case *ast.CastExpr:
		result, actual = a.analyzeCast(e)
	case *ast.TupleLit:
		result, actual = a.analyzeTuple(e, expected)
	case *ast.IndexExpr:
		result, actual = a.analyzeIndex(e)
	case *ast.ArrayLit:
		result, actual = a.analyzeArrayLit(e, expected)
	case *ast.StructLit:
		result, actual = a.analyzeStructLit(e, expected)
	case *ast.FieldExpr:
		result, actual = a.analyzeFieldExpr(e)
	case *ast.IfExpr:
		result, actual = a.analyzeIf(e, expected)
	case *ast.ForExpr:
		result, actual = a.analyzeFor(e, expected)
	case *ast.BlockExpr:
		result, actual = a.analyzeBlockExpr(e, expected)
	case *ast.GroupExpr:
		return a.analyzeExpr(e.Value, expected)
	}

	if expected != nil && actual != nil && !types.Equal(actual, expected) &&
		!types.IsNever(actual) && !mark.Changed() {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"expected type %s, found %s", expected, actual)
	}
	return result, actual
}

func (a *Analyzer) analyzeBlockExpr(expr *ast.BlockExpr, expected types.Type) (hir.Expr, types.Type) {
	block := a.analyzeBlock(expr.Block, newLocalScope(a.scope), expected)
	if block.Type == nil {
		return nil, nil
	}
	return &hir.BlockExpr{Pos: expr.Position(), Block: block, Type: block.Type}, block.Type
}

func isNumericType(t types.Type) bool {
	switch t.(type) {
	case types.Int, types.Float:
		return true
	default:
		return false
	}
}

func (a *Analyzer) analyzeCast(expr *ast.CastExpr) (hir.Expr, types.Type) {
	target := a.resolveTypeExpr(expr.Type)
	if target == nil {
		return nil, nil
	}
	value, source := a.analyzeExpr(expr.Value, nil)
	if value == nil || source == nil {
		return nil, nil
	}
	srcBase := types.Underlying(source)
	dstBase := types.Underlying(target)
	allowed := false
	if !types.Equal(srcBase, types.UnitType) && !types.Equal(dstBase, types.UnitType) {
		if types.Equal(srcBase, dstBase) {
			allowed = true
		} else if isNumericType(srcBase) && isNumericType(dstBase) {
			allowed = true
		}
	}
	if !allowed {
		a.reporter.Error(expr.Position(), report.InvalidCast,
			"cannot convert %s to %s with 'as'", source, target)
		return nil, nil
	}
	return &hir.CastExpr{
		Pos:    expr.Position(),
		Value:  value,
		Source: source,
		Type:   target,
	}, target
}

func (a *Analyzer) analyzeCall(expr *ast.CallExpr) (hir.Expr, types.Type) {
	path := expr.Path
	if len(path) == 0 {
		path = []token.Token{expr.Callee}
	}
	if len(path) > 1 {
		exp, nameTok, ok := a.resolveExternalPackage(path)
		if !ok {
			a.reporter.Error(pathPosition(path), report.UnknownPath,
				"unknown package path %q", strings.Join(tokenTexts(path[:len(path)-1]), "::"))
			return nil, nil
		}
		fn, ok := exp.Functions[nameTok.Text]
		if !ok {
			a.reporter.Error(pathPosition(path), report.UnknownPath,
				"package %q has no function %q", exp.Path, nameTok.Text)
			return nil, nil
		}
		if !fn.Pub {
			a.reporter.Error(pathPosition(path), report.PrivateItem,
				"function %q in package %q is private", nameTok.Text, exp.Path)
			return nil, nil
		}
		return a.analyzeCallTarget(expr, fn, strings.Join(tokenTexts(path), "::"))
	}
	if b, ok := a.scope.lookup(expr.Callee.Text); ok {
		b.local.Used = true
		a.reporter.Error(expr.Callee.Pos, report.NotCallable,
			"%q is not callable", expr.Callee.Text)
		return nil, nil
	}
	fn, ok := a.functions[expr.Callee.Text]
	if !ok {
		if fn, ok = a.globFunctions[expr.Callee.Text]; !ok {
			a.reporter.Error(expr.Callee.Pos, report.UnknownIdentifier,
				"unknown function %q", expr.Callee.Text)
			return nil, nil
		}
	}
	return a.analyzeCallTarget(expr, fn, expr.Callee.Text)
}

func (a *Analyzer) analyzeCallTarget(expr *ast.CallExpr, fn *hir.Function, displayName string) (hir.Expr, types.Type) {
	if len(expr.Args) != len(fn.Params) {
		a.reporter.Error(expr.Position(), report.ArgumentCount,
			"function %q expects %d argument(s), found %d",
			displayName, len(fn.Params), len(expr.Args))
	}
	args := make([]hir.Expr, len(expr.Args))
	for i, argExpr := range expr.Args {
		var expected types.Type
		if i < len(fn.Params) {
			expected = fn.Params[i].Local.Type
		}
		arg, _ := a.analyzeExpr(argExpr, expected)
		args[i] = arg
	}
	if len(expr.Args) != len(fn.Params) {
		return nil, nil
	}
	return &hir.CallExpr{
		Pos:    expr.Position(),
		Callee: fn,
		Args:   args,
		Type:   fn.Result,
	}, fn.Result
}
