package analyze

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) analyzeExpr(expr ast.Expr, expected types.Type) (hir.Expr, types.Type) {
	return a.analyzeExprWith(expr, expectation{typ: expected})
}

func (a *Analyzer) analyzeExprWith(expr ast.Expr, expected expectation) (hir.Expr, types.Type) {
	var result hir.Expr
	var actual types.Type
	mark := a.reporter.Mark()
	expectedType := expected.typ
	switch e := expr.(type) {
	case *ast.IntegerLit:
		if floatType, ok := expectedType.(types.Float); ok {
			var value float64
			if e.Value.Lit.IntOverflow {
				a.reporter.Report(report.NewError(
					e.Value.Pos, report.IntegerLiteralOutOfRange,
					"integer literal `%s` does not fit in `%s`", e.Value.Text, floatType,
				).WithHelp("choose a wider target type or adjust the literal value"))
			} else if exact, ok := integerToFloatLiteral(e.Value.Lit.Int, false, floatType); !ok {
				a.reporter.Report(report.NewError(
					e.Value.Pos, report.IntegerLiteralOutOfRange,
					"integer literal `%s` cannot be represented exactly in `%s`", e.Value.Text, floatType,
				).WithHelp("choose a wider or lower-precision target type, or write an explicit floating-point literal"))
			} else {
				value = exact
			}
			result = &hir.FloatLit{Pos: e.Position(), Type: floatType, Value: value}
			actual = floatType
			break
		}
		target := types.I64
		if intType, ok := expectedType.(types.Int); ok {
			target = intType
		}
		value, ok := integerLiteralValue(e.Value, target)
		if !ok {
			a.reporter.Report(report.NewError(
				e.Value.Pos, report.IntegerLiteralOutOfRange,
				"integer literal `%s` does not fit in `%s`", e.Value.Text, target,
			).WithHelp("choose a wider target type or adjust the literal value"))
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.FloatLit:
		target := types.F64
		if floatType, ok := expectedType.(types.Float); ok {
			target = floatType
		}
		value, ok := floatLiteralValue(e.Value, target)
		if !ok {
			a.reporter.Report(report.NewError(
				e.Value.Pos, report.FloatLiteralOutOfRange,
				"float literal `%s` is out of range for `%s`", e.Value.Text, target,
			).WithHelp("choose a wider floating-point type or adjust the literal value"))
		}
		result = &hir.FloatLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.CharLit:
		target := types.I32
		if intType, ok := expectedType.(types.Int); ok {
			target = intType
		}
		r := e.Value.Lit.Char
		if !intValueFits(uint64(r), target) {
			a.reporter.Report(report.NewError(
				e.Value.Pos, report.IntegerLiteralOutOfRange,
				"character literal `%s` does not fit in `%s`", e.Value.Text, target,
			).WithHelp("choose an integer type that can represent this character value"))
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: uint64(r)}
		actual = target
	case *ast.StringLit:
		value := e.Value.Lit.Str
		var target types.Type = types.StrType
		if expectedType != nil {
			if _, ok := types.Underlying(expectedType).(types.Str); ok {
				target = expectedType
			}
		}
		result = &hir.StrLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.BoolLit:
		result = &hir.BoolLit{Pos: e.Position(), Value: e.Value.Kind == token.True}
		actual = types.BoolType
	case *ast.PathExpr:
		if len(e.Path) >= 1 && e.Path[0].Kind == token.SelfType {
			result, actual = a.analyzeSelfAssociatedValue(e.Path, e.Position())
		} else if a.isEnumPath(e.Path) {
			result, actual = a.analyzeEnumVariantValue(e, expectedType)
		} else if value, typ, ok := a.tryQualifiedExternalEnumValue(e, expectedType); ok {
			result, actual = value, typ
		} else if value, typ, ok := a.tryTypeValuePath(e); ok {
			result, actual = value, typ
		} else {
			result, actual = a.analyzeExternalValue(e.Path, e.Position())
		}
	case *ast.IdentExpr:
		if e.Name.Kind == token.Self && a.currentTrait == nil && a.currentImpl == nil && a.implSelf == nil {
			a.reporter.Report(report.NewError(
				e.Name.Pos, report.InvalidSelfContext,
				"`self` is only allowed inside a trait or impl method body",
			).WithHelp("use a method receiver to access the current value"))
			return nil, nil
		}
		if b, ok := a.scope.lookup(e.Name.Text); ok {
			b.local.Used = true
			if a.currentFunction != nil && a.currentFunction.HiddenEnv && b.owner != a.currentFunction {
				if b.local.Type == nil {
					return nil, nil
				}
				capture := a.ensureCapture(a.currentFunction, b)
				result = &hir.CaptureRef{Pos: e.Position(), Capture: capture, Type: b.local.Type}
				actual = b.local.Type
				break
			}
			result = &hir.LocalRef{Pos: e.Position(), Local: b.local}
			actual = b.local.Type
			break
		}
		if a.typeSubst != nil {
			if c, ok := a.typeSubst[e.Name.Text].(*types.ConstArg); ok && c != nil {
				if c.ValueType == nil {
					return nil, nil
				}
				result = &hir.ConstRef{Pos: e.Position(), Type: c.ValueType, Value: typesConstValueToHIR(c.Value)}
				actual = c.ValueType
				break
			}
			if t, ok := a.typeSubst[e.Name.Text]; ok && t != nil {
				result = typeValueExpr(e.Position(), t)
				actual = types.MetaType{}
				break
			}
		}
		if sym, ok := a.consts[e.Name.Text]; ok {
			if !a.resolveConst(sym) {
				return nil, nil
			}
			result = &hir.ConstRef{Pos: e.Position(), Target: sym.hir.Key(), Type: sym.hir.Type, Value: sym.hir.Value}
			actual = sym.hir.Type
			break
		}
		if c, ok := a.globConsts[e.Name.Text]; ok {
			result = &hir.ConstRef{Pos: e.Position(), Target: c.Key(), Type: c.Type, Value: c.Value}
			actual = c.Type
			break
		}
		if g, ok := a.globals[e.Name.Text]; ok {
			if a.inCompileTimeContext() {
				a.reporter.Report(report.NewError(
					e.Position(), report.ConstEvalError,
					"global variable `%s` is not a compile-time constant", e.Name.Text,
				).WithHelp("use a `const` declaration for compile-time values"))
				return nil, nil
			}
			if !a.resolveGlobal(g) || g.hir.Type == nil {
				return nil, nil
			}
			result = &hir.GlobalRef{Pos: e.Position(), Target: g.hir.Key(), Type: g.hir.Type}
			actual = g.hir.Type
			break
		}
		if g, ok := a.globGlobals[e.Name.Text]; ok {
			if a.inCompileTimeContext() {
				a.reporter.Report(report.NewError(
					e.Position(), report.ConstEvalError,
					"global variable `%s` is not a compile-time constant", e.Name.Text,
				).WithHelp("use a `const` declaration for compile-time values"))
				return nil, nil
			}
			result = &hir.GlobalRef{Pos: e.Position(), Target: g.Key(), Type: g.Type}
			actual = g.Type
			break
		}
		if fn, ok := a.functions[e.Name.Text]; ok {
			if !a.checkFunctionValueABI(fn, e.Position()) {
				return nil, nil
			}
			ft := a.functionTypeOf(fn)
			result = &hir.FunctionValueExpr{Pos: e.Position(), Target: fn.Key(), Type: ft}
			actual = ft
			break
		}
		if fn, ok := a.globFunctions[e.Name.Text]; ok {
			if !a.checkFunctionValueABI(fn, e.Position()) {
				return nil, nil
			}
			ft := a.functionTypeOf(fn)
			result = &hir.FunctionValueExpr{Pos: e.Position(), Target: fn.Key(), Type: ft}
			actual = ft
			break
		}
		if value, typ, ok := a.tryTypeValueIdent(e.Name); ok {
			result, actual = value, typ
			break
		}
		diag := report.NewError(
			e.Name.Pos, report.UnknownIdentifier,
			"unknown identifier `%s`", e.Name.Text,
		)
		a.addDidYouMean(diag, e.Name.Text, a.identifierCandidates())
		a.reporter.Report(diag)
		return nil, nil
	case *ast.CallExpr:
		result, actual = a.analyzeCall(e, expectedType)
	case *ast.AssignExpr:
		target, targetType := a.analyzeAssignTarget(e.Target)
		rhs := expectation{}
		if target != nil {
			rhs = expectation{
				typ:    targetType,
				pos:    e.Target.Position(),
				reason: fmt.Sprintf("assignment target has type `%s` here", targetType),
				code:   report.AssignmentTypeMismatch,
			}
		}
		value, rhsType := a.analyzeExprWith(e.Value, rhs)
		var compound *hir.CompoundAssign
		if e.Op.Kind != token.Assign {
			if value != nil && target != nil && targetType != nil && rhsType != nil {
				compound, value = a.buildCompoundAssign(e, target, targetType, value, rhsType)
			}
		}
		result = &hir.AssignExpr{
			Pos: e.Position(), Target: target, Value: value, TargetType: targetType, Compound: compound,
		}
		actual = types.UnitType
	case *ast.BinaryExpr:
		if e.Op.Kind == token.AndAnd || e.Op.Kind == token.OrOr {
			result, actual = a.analyzeLogical(e)
		} else {
			result, actual = a.analyzeBinary(e, expectedType)
		}
	case *ast.UnaryExpr:
		result, actual = a.analyzeUnary(e, expectedType)
	case *ast.BorrowExpr:
		result, actual = a.analyzeBorrow(e)
	case *ast.DerefExpr:
		result, actual = a.analyzeDerefExpr(e)
	case *ast.CastExpr:
		result, actual = a.analyzeCast(e)
	case *ast.TupleLit:
		result, actual = a.analyzeTuple(e, expected)
	case *ast.IndexExpr:
		result, actual = a.analyzeIndex(e)
	case *ast.ArrayLit:
		result, actual = a.analyzeArrayLit(e, expected)
	case *ast.StructLit:
		result, actual = a.analyzeStructLit(e, expectedType)
	case *ast.FieldExpr:
		result, actual = a.analyzeFieldExpr(e)
	case *ast.IfExpr:
		result, actual = a.analyzeIf(e, expectedType)
	case *ast.ForExpr:
		result, actual = a.analyzeFor(e, expectedType)
	case *ast.MatchExpr:
		result, actual = a.analyzeMatch(e, expected)
	case *ast.BlockExpr:
		result, actual = a.analyzeBlockExpr(e, expected)
	case *ast.ConstExpr:
		result, actual = a.analyzeConstExpr(e, expected)
	case *ast.GroupExpr:
		return a.analyzeExprWith(e.Value, expected)
	case *ast.TryExpr:
		result, actual = a.analyzeTryExpr(e, expectedType)
	case *ast.FnExpr:
		result, actual = a.analyzeFnExpr(e)
	}

	if actual != nil && typeContainsCompileTimeOnly(actual) && !a.inCompileTimeContext() {
		if !mark.Changed() {
			a.reportRuntimeTypeValue(expr.Position(), actual)
		}
		return nil, nil
	}
	if expectedType != nil && actual != nil && !types.Equal(actual, expectedType) &&
		!types.IsNever(actual) && !mark.Changed() {
		if coerced, ok := a.coerceImplicitRef(expr.Position(), result, actual, expectedType); ok {
			result = coerced
			actual = expectedType
		} else if coerced, coercedType, ok := a.coerceImplicitEnumSum(expr, result, actual, expectedType); ok {
			result = coerced
			actual = coercedType
		} else {
			a.reportTypeMismatch(expr.Position(), expected, actual)
		}
	}
	return result, actual
}

// coerceImplicitEnumSum 落实 D16 的和类型注入：期望类型为 enum 且恰有一个
// 负载类型等于表达式类型（或唯一负载可适配字面量）时，自动包装为对应变体。
func (a *Analyzer) coerceImplicitEnumSum(expr ast.Expr, value hir.Expr, actual, expected types.Type) (hir.Expr, types.Type, bool) {
	if expr == nil || value == nil || actual == nil || expected == nil {
		return nil, nil, false
	}
	_, en, ok := types.AsEnum(expected)
	if !ok || en == nil {
		return nil, nil, false
	}
	payloadCount := 0
	singleIdx := -1
	matchCount := 0
	matchIdx := -1
	for i, variant := range en.Variants {
		if variant.Type == nil {
			continue
		}
		payloadCount++
		singleIdx = i
		if types.Equal(variant.Type, actual) {
			matchCount++
			matchIdx = i
		}
	}
	if matchCount == 1 {
		if a.isRestrictedExpr(value) {
			a.reportRestrictedEscape(expr.Position(), "be stored in an enum payload")
		}
		return &hir.EnumLit{Pos: expr.Position(), Type: expected, VariantIndex: matchIdx, Payload: value}, expected, true
	}
	if matchCount > 1 || payloadCount != 1 || !isAdaptableLiteralExpr(expr) {
		return nil, nil, false
	}
	payloadType := en.Variants[singleIdx].Type
	savedReporter := a.reporter
	quiet := report.NewReporter()
	a.reporter = quiet
	adapted, adaptedType := a.analyzeExprWith(expr, expectation{typ: payloadType})
	a.reporter = savedReporter
	if quiet.HasErrors() || adapted == nil || adaptedType == nil || !types.Equal(adaptedType, payloadType) {
		return nil, nil, false
	}
	if a.isRestrictedExpr(adapted) {
		a.reportRestrictedEscape(expr.Position(), "be stored in an enum payload")
	}
	return &hir.EnumLit{Pos: expr.Position(), Type: expected, VariantIndex: singleIdx, Payload: adapted}, expected, true
}

func (a *Analyzer) analyzeConstExpr(expr *ast.ConstExpr, expected expectation) (hir.Expr, types.Type) {
	prevMode := a.constMode
	mark := a.reporter.Mark()
	a.constMode = true
	value, typ := a.analyzeExprWith(expr.Value, expected)
	a.constMode = prevMode
	if value == nil || typ == nil || mark.Changed() {
		return nil, nil
	}
	constValue, err := a.evalConst(value)
	if err != nil {
		a.reportConstEvalError(expr.Position(), "cannot evaluate `const` expression", err)
		return nil, nil
	}
	return &hir.ConstRef{Pos: expr.Position(), Type: typ, Value: constValue}, typ
}

// coerceImplicitRef 实现 D16 的 &mut T -> &T 引用弱化。
func (a *Analyzer) coerceImplicitRef(pos reader.Position, value hir.Expr, actual, expected types.Type) (hir.Expr, bool) {
	if value == nil {
		return nil, false
	}
	actualRef, ok := actual.(*types.Ref)
	if !ok || !actualRef.Mutable {
		return nil, false
	}
	expectedRef, ok := expected.(*types.Ref)
	if !ok || expectedRef.Mutable || !types.Equal(actualRef.Elem, expectedRef.Elem) {
		return nil, false
	}
	return a.makeRefReborrow(pos, value, actualRef, expected), true
}

// makeRefReborrow 为引用实参自动重借用或弱化生成显式 HIR 重借用节点。
func (a *Analyzer) makeRefReborrow(pos reader.Position, value hir.Expr, source *types.Ref, target types.Type) hir.Expr {
	deref := &hir.DerefExpr{Pos: pos, Value: value, Type: source.Elem, Mutable: source.Mutable}
	return &hir.BorrowExpr{Pos: pos, Value: deref, Type: target}
}

// adaptCallRefArg 处理函数/方法实参位置的引用自动重借用与弱化。
func (a *Analyzer) adaptCallRefArg(pos reader.Position, value hir.Expr, valueType, paramType types.Type) (hir.Expr, bool) {
	if value == nil {
		return nil, true
	}
	want, ok := paramType.(*types.Ref)
	if !ok {
		return value, true
	}
	actual, ok := valueType.(*types.Ref)
	if !ok || !types.Equal(actual.Elem, want.Elem) {
		return value, true
	}
	if !actual.Mutable {
		return value, true
	}
	if _, isBorrow := value.(*hir.BorrowExpr); isBorrow {
		return value, true
	}
	return a.makeRefReborrow(pos, value, actual, paramType), true
}

func (a *Analyzer) analyzeBlockExpr(expr *ast.BlockExpr, expected expectation) (hir.Expr, types.Type) {
	block := a.analyzeBlock(expr.Block, newLocalScope(a.scope), expected, true)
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

func isBuiltinNumericType(t types.Type) bool {
	return isNumericType(t)
}

func (a *Analyzer) analyzeCast(expr *ast.CastExpr) (hir.Expr, types.Type) {
	target := a.resolveTypeExpr(expr.Type)
	if target == nil {
		return nil, nil
	}
	var value hir.Expr
	var source types.Type
	if targetNom, ok := target.(*types.Nominal); ok && targetNom.Underlying != nil && isAdaptableLiteralExpr(expr.Value) {
		switch targetNom.Underlying.(type) {
		case types.Int, types.Float, types.Str, types.Bool:
			value, source = a.analyzeExprWith(expr.Value, expectation{typ: targetNom.Underlying})
		}
	}
	if value == nil {
		value, source = a.analyzeExpr(expr.Value, nil)
	}
	if value == nil || source == nil {
		return nil, nil
	}
	srcBase := types.Underlying(source)
	dstBase := types.Underlying(target)
	allowed := false
	if !types.Equal(srcBase, types.UnitType) && !types.Equal(dstBase, types.UnitType) {
		switch {
		case types.Equal(source, target):
			allowed = true
		case isBuiltinNumericType(source) && isBuiltinNumericType(target):
			allowed = true
		default:
			if srcNom, ok := source.(*types.Nominal); ok && srcNom.Underlying != nil && types.Equal(srcNom.Underlying, target) {
				allowed = true
			}
			if dstNom, ok := target.(*types.Nominal); ok && dstNom.Underlying != nil && types.Equal(dstNom.Underlying, source) {
				allowed = true
			}
		}
	}
	if !allowed {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidCast,
			"cannot convert `%s` to `%s` with `as`", source, target,
		).WithHelp("`as` only allows conversions between built-in numeric types and between a nominal type and its declared underlying type; convert nominal types through their underlying type first"))
		return nil, nil
	}
	return &hir.CastExpr{
		Pos:    expr.Position(),
		Value:  value,
		Source: source,
		Type:   target,
	}, target
}

func (a *Analyzer) analyzeCall(expr *ast.CallExpr, expected types.Type) (hir.Expr, types.Type) {
	if field, ok := expr.Callee.(*ast.FieldExpr); ok {
		return a.analyzeMethodCall(expr, field, expected)
	}
	path, isPath := callPath(expr.Callee)
	if !isPath {
		return a.analyzeCallThroughExpr(expr)
	}
	if result, typ, handled := a.tryAnalyzeMetaBuiltinCall(expr, path); handled {
		return result, typ
	}
	if result, typ, handled := a.tryAnalyzeStdIntrinsicCall(expr, path, expected); handled {
		return result, typ
	}
	headTypeArgs := pathHeadTypeArgs(expr)
	typeArgs := callTypeArgs(expr)
	if result, typ, handled := a.tryAnalyzeAssociatedCall(expr, path, headTypeArgs, expected); handled {
		return result, typ
	}
	if a.isEnumPath(path) {
		return a.analyzeEnumConstruction(expr, path, headTypeArgs, expected)
	}
	if len(path) > 1 {
		exp, nameTok, ok := a.resolveExternalPackage(path)
		if !ok {
			pkgPath := strings.Join(tokenTexts(path[:len(path)-1]), "::")
			diag := report.NewError(
				pathPosition(path), report.UnknownPath,
				"unknown package path `%s`", pkgPath,
			)
			a.addDidYouMean(diag, pkgPath, a.packageCandidates())
			a.reporter.Report(diag)
			return nil, nil
		}
		if tmpl, ok := exp.GenericFunctions[nameTok.Text]; ok {
			if !tmpl.decl.Pub {
				a.reporter.Report(report.NewError(
					pathPosition(path), report.PrivateItem,
					"function `%s` in package `%s` is private", nameTok.Text, exp.Path,
				).WithHelp("mark the function with `pub` or move the call into its package"))
				return nil, nil
			}
			return a.analyzeGenericCall(expr, tmpl, strings.Join(tokenTexts(path), "::"), expected)
		}
		fn, ok := exp.Functions[nameTok.Text]
		if !ok {
			diag := report.NewError(
				pathPosition(path), report.UnknownPath,
				"package `%s` has no function `%s`", exp.Path, nameTok.Text,
			)
			names := mapKeys(exp.Functions)
			names = append(names, mapKeys(exp.GenericFunctions)...)
			a.addDidYouMean(diag, nameTok.Text, names)
			addAvailableNames(diag, "functions in this package", names)
			a.reporter.Report(diag)
			return nil, nil
		}
		if !fn.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(path), report.PrivateItem,
				"function `%s` in package `%s` is private", nameTok.Text, exp.Path,
			).WithHelp("mark the function with `pub` or move the call into its package"))
			return nil, nil
		}
		if len(typeArgs) > 0 {
			a.reportUnexpectedTypeArgs(expr, strings.Join(tokenTexts(path), "::"))
			return nil, nil
		}
		return a.analyzeCallTarget(expr, fn, strings.Join(tokenTexts(path), "::"))
	}
	nameTok := path[0]
	if b, ok := a.scope.lookup(nameTok.Text); ok {
		b.local.Used = true
		if b.local.Type == nil {
			return nil, nil
		}
		if ft, ok := b.local.Type.(*types.Function); ok {
			var callee hir.Expr
			if a.currentFunction != nil && a.currentFunction.HiddenEnv && b.owner != a.currentFunction {
				capture := a.ensureCapture(a.currentFunction, b)
				callee = &hir.CaptureRef{Pos: expr.Callee.Position(), Capture: capture, Type: b.local.Type}
			} else {
				callee = &hir.LocalRef{Pos: expr.Callee.Position(), Local: b.local}
			}
			return a.analyzeCallValue(expr, callee, ft)
		}
		a.reporter.Report(report.NewError(
			nameTok.Pos, report.NotCallable,
			"`%s` is a local variable of type `%s`, not a function", nameTok.Text, b.local.Type,
		).WithHelp("only functions can be called"))
		return nil, nil
	}
	if tmpl, ok := a.genericFuncs[nameTok.Text]; ok {
		return a.analyzeGenericCall(expr, tmpl, nameTok.Text, expected)
	}
	if tmpl, ok := a.globGenericFuncs[nameTok.Text]; ok {
		return a.analyzeGenericCall(expr, tmpl, nameTok.Text, expected)
	}
	fn, ok := a.functions[nameTok.Text]
	if !ok {
		if fn, ok = a.globFunctions[nameTok.Text]; !ok {
			diag := report.NewError(
				nameTok.Pos, report.UnknownIdentifier,
				"unknown function `%s`", nameTok.Text,
			)
			names := a.functionCandidates()
			names = append(names, mapKeys(a.genericFuncs)...)
			names = append(names, mapKeys(a.globGenericFuncs)...)
			a.addDidYouMean(diag, nameTok.Text, names)
			a.reporter.Report(diag)
			return nil, nil
		}
	}
	if len(typeArgs) > 0 {
		a.reportUnexpectedTypeArgs(expr, nameTok.Text)
		return nil, nil
	}
	return a.analyzeCallTarget(expr, fn, nameTok.Text)
}

func callTypeArgs(expr *ast.CallExpr) []ast.TypeExpr {
	if expr == nil {
		return nil
	}
	return expr.TypeArgs
}

func pathHeadTypeArgs(expr *ast.CallExpr) []ast.TypeExpr {
	if expr == nil {
		return nil
	}
	if path, ok := expr.Callee.(*ast.PathExpr); ok {
		return path.TypeArgs
	}
	return nil
}

func callPath(callee ast.Expr) ([]token.Token, bool) {
	switch c := callee.(type) {
	case *ast.IdentExpr:
		return []token.Token{c.Name}, true
	case *ast.PathExpr:
		return c.Path, true
	default:
		return nil, false
	}
}

func (a *Analyzer) analyzeCallThroughExpr(expr *ast.CallExpr) (hir.Expr, types.Type) {
	callee, calleeType := a.analyzeExpr(expr.Callee, nil)
	if callee == nil || calleeType == nil {
		return nil, nil
	}
	ft, ok := calleeType.(*types.Function)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Callee.Position(), report.NotCallable,
			"expression of type `%s` is not callable", calleeType,
		).WithHelp("only function values can be called"))
		return nil, nil
	}
	return a.analyzeCallValue(expr, callee, ft)
}

func (a *Analyzer) analyzeCallValue(expr *ast.CallExpr, callee hir.Expr, ft *types.Function) (hir.Expr, types.Type) {
	if len(expr.Args) != len(ft.Params) {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"function value expects %d argument(s), found %d",
			len(ft.Params), len(expr.Args),
		).WithHelp("signature: `%s`", ft))
	}
	args := make([]hir.Expr, len(expr.Args))
	for i, argExpr := range expr.Args {
		arg := expectation{}
		if i < len(ft.Params) {
			arg = expectation{
				typ:    ft.Params[i],
				pos:    expr.Callee.Position(),
				reason: fmt.Sprintf("function value parameter %d has type `%s` here", i+1, ft.Params[i]),
				code:   report.ArgumentTypeMismatch,
			}
		}
		value, valueType := a.analyzeExprWith(argExpr, arg)
		if i < len(ft.Params) {
			value, _ = a.adaptCallRefArg(expr.Position(), value, valueType, ft.Params[i])
		}
		args[i] = value
	}
	if len(expr.Args) != len(ft.Params) {
		return nil, nil
	}
	return &hir.CallExpr{
		Pos:         expr.Position(),
		CalleeValue: callee,
		CalleeType:  ft,
		Args:        args,
		Type:        ft.Result,
	}, ft.Result
}

func (a *Analyzer) analyzeCallTarget(expr *ast.CallExpr, fn *hir.Function, displayName string) (hir.Expr, types.Type) {
	if fn != nil && prelude.IsPreludePath(fn.PackagePath) && fn.Name == "panic" && a.inCompileTimeContext() {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"`panic` cannot be called at compile time",
		).WithHelp("remove the panic call from this compile-time expression"))
		return nil, nil
	}
	if len(expr.Args) != len(fn.Params) {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"function `%s` expects %d argument(s), found %d",
			displayName, len(fn.Params), len(expr.Args),
		).WithHelp("signature: `%s`", functionSignature(fn, displayName)))
	}
	args := make([]hir.Expr, len(expr.Args))
	for i, argExpr := range expr.Args {
		arg := expectation{}
		if i < len(fn.Params) {
			param := fn.Params[i]
			arg = expectation{
				typ:    param.Local.Type,
				pos:    param.Pos,
				reason: fmt.Sprintf("parameter `%s` of `%s` has type `%s` here", param.Local.Name, displayName, param.Local.Type),
				code:   report.ArgumentTypeMismatch,
			}
		}
		allowRawABIFn := false
		if i < len(fn.Params) && isABIFunction(fn) {
			if _, ok := fn.Params[i].Local.Type.(*types.Function); ok {
				allowRawABIFn = true
				a.allowABIFunctionValue++
			}
		}
		value, valueType := a.analyzeExprWith(argExpr, arg)
		if allowRawABIFn {
			a.allowABIFunctionValue--
		}
		if i < len(fn.Params) {
			a.validateABIFunctionPointerArg(fn, fn.Params[i].Local.Type, value, valueType, argExpr.Position())
			value, _ = a.adaptCallRefArg(expr.Position(), value, valueType, fn.Params[i].Local.Type)
		}
		args[i] = value
	}
	if len(expr.Args) != len(fn.Params) {
		return nil, nil
	}
	return &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       args,
		Type:       fn.Result,
	}, fn.Result
}

func (a *Analyzer) functionTypeOf(fn *hir.Function) *types.Function {
	params := make([]types.Type, len(fn.Params))
	for i, param := range fn.Params {
		params[i] = param.Local.Type
	}
	result := fn.Result
	if result == nil {
		result = types.UnitType
	}
	return a.typeCtx.Function(params, result)
}
