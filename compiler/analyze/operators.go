package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) analyzeLogical(expr *ast.BinaryExpr) (hir.Expr, types.Type) {
	left, leftType := a.analyzeExprWith(expr.Left, expectation{typ: types.BoolType, code: report.OperatorTypeMismatch})
	right, rightType := a.analyzeExprWith(expr.Right, expectation{typ: types.BoolType, code: report.OperatorTypeMismatch})
	if left == nil || right == nil || leftType == nil || rightType == nil {
		return nil, nil
	}
	if !types.Equal(leftType, types.BoolType) || !types.Equal(rightType, types.BoolType) {
		return nil, nil
	}
	op := hir.LogicalAnd
	if expr.Op.Kind == token.OrOr {
		op = hir.LogicalOr
	}
	return &hir.LogicalExpr{
		Pos:   expr.Position(),
		Op:    op,
		Left:  left,
		Right: right,
		Type:  types.BoolType,
	}, types.BoolType
}

// analyzeBinary 分析整数算术表达式。整数字面量按期望类型或其他操作数类型适配；
// 两侧最终必须为同一整数类型，结果类型与操作数相同。
func (a *Analyzer) analyzeBinary(expr *ast.BinaryExpr, expected types.Type) (hir.Expr, types.Type) {
	op, ok := binaryOp(expr.Op.Kind)
	if !ok {
		panic("parser produced an unsupported binary operator " + expr.Op.String())
	}
	comparison := op >= hir.Eq && op <= hir.Ge
	bitwise := op == hir.BitAnd || op == hir.BitOr || op == hir.BitXor || op == hir.Shl || op == hir.Shr

	context := expected
	if comparison {
		context = nil
	} else {
		switch context.(type) {
		case types.Int, types.Float:
		default:
			context = nil
		}
	}

	var left, right hir.Expr
	var leftType, rightType types.Type
	leftLiteral := isLiteralOnlyNumericExpr(expr.Left)
	rightLiteral := isLiteralOnlyNumericExpr(expr.Right)

	switch {
	case leftLiteral && rightLiteral:
		left, leftType = a.analyzeExpr(expr.Left, context)
		right, rightType = a.analyzeExpr(expr.Right, context)
	case leftLiteral:
		right, rightType = a.analyzeExpr(expr.Right, nil)
		leftContext := context
		if leftContext == nil {
			switch t := rightType.(type) {
			case types.Int:
				leftContext = t
			case types.Float:
				leftContext = t
			}
		}
		left, leftType = a.analyzeExpr(expr.Left, leftContext)
	case rightLiteral:
		left, leftType = a.analyzeExpr(expr.Left, nil)
		rightContext := context
		if rightContext == nil {
			switch t := leftType.(type) {
			case types.Int:
				rightContext = t
			case types.Float:
				rightContext = t
			}
		}
		right, rightType = a.analyzeExpr(expr.Right, rightContext)
	default:
		left, leftType = a.analyzeExpr(expr.Left, nil)
		right, rightType = a.analyzeExpr(expr.Right, nil)
	}

	if left == nil || right == nil || leftType == nil || rightType == nil {
		return nil, nil
	}

	if !bitwise && !comparison {
		switch leftType.(type) {
		case types.Int, types.Float:
		default:
			traitName, methodName := arithmeticTraitFor(op)
			return a.buildTraitOperatorCall(expr, traitName, methodName, left, right, leftType, rightType)
		}
	}

	if bitwise {
		leftInt, leftOK := leftType.(types.Int)
		rightInt, rightOK := rightType.(types.Int)
		if !leftOK || !rightOK {
			if _, ok := leftType.(types.Int); !ok {
				traitName, methodName := bitwiseTraitFor(op)
				return a.buildTraitOperatorCall(expr, traitName, methodName, left, right, leftType, rightType)
			}
			a.reportBinaryTypeMismatch(
				expr, leftType, rightType,
				"operator `%s` requires integer operands, found `%s` and `%s`",
				expr.Op.Text, leftType, rightType,
			)
			return nil, nil
		}
		if !types.Equal(leftInt, rightInt) {
			a.reportBinaryTypeMismatch(
				expr, leftInt, rightInt,
				"operator `%s` requires operands of the same type, found `%s` and `%s`",
				expr.Op.Text, leftInt, rightInt,
			)
			return nil, nil
		}
		return &hir.BinaryExpr{
			Pos:         expr.Position(),
			Op:          op,
			Left:        left,
			Right:       right,
			Type:        leftInt,
			OperandType: leftInt,
		}, leftInt
	}

	if comparison {
		if !types.Equal(leftType, rightType) {
			a.reportBinaryTypeMismatch(
				expr, leftType, rightType,
				"operator `%s` requires operands of the same type, found `%s` and `%s`",
				expr.Op.Text, leftType, rightType,
			)
			return nil, nil
		}
		if types.IsMetaType(leftType) {
			if op != hir.Eq && op != hir.Ne {
				a.reportBinaryTypeMismatch(expr, leftType, rightType,
					"operator `%s` is not supported on type values", expr.Op.Text)
				return nil, nil
			}
			return &hir.BinaryExpr{
				Pos:         expr.Position(),
				Op:          op,
				Left:        left,
				Right:       right,
				Type:        types.BoolType,
				OperandType: leftType,
			}, types.BoolType
		}
		switch leftType.(type) {
		case types.Int, types.Bool, types.Float:
		default:
			if op == hir.Eq || op == hir.Ne {
				return a.buildEqualityTraitCall(expr, left, right, leftType, rightType, op == hir.Ne)
			}
			return a.buildOrderingTraitCall(expr, left, right, leftType, rightType, op)
		}
		return &hir.BinaryExpr{
			Pos:         expr.Position(),
			Op:          op,
			Left:        left,
			Right:       right,
			Type:        types.BoolType,
			OperandType: leftType,
		}, types.BoolType
	}

	if !types.Equal(leftType, rightType) {
		a.reportBinaryTypeMismatch(
			expr, leftType, rightType,
			"operator `%s` requires operands of the same type, found `%s` and `%s`",
			expr.Op.Text, leftType, rightType,
		)
		return nil, nil
	}
	switch leftType.(type) {
	case types.Int, types.Float:
	default:
		a.reportBinaryTypeMismatch(
			expr, leftType, rightType,
			"operator `%s` requires numeric operands, found `%s` and `%s`",
			expr.Op.Text, leftType, rightType,
		)
		return nil, nil
	}
	return &hir.BinaryExpr{
		Pos:         expr.Position(),
		Op:          op,
		Left:        left,
		Right:       right,
		Type:        leftType,
		OperandType: leftType,
	}, leftType
}

// analyzeUnary 分析一元运算符 ! - +。直接作用于整数字面量的负号按可表示范围适配，
// 其余一元运算要求操作数为对应类型。
func (a *Analyzer) analyzeUnary(expr *ast.UnaryExpr, expected types.Type) (hir.Expr, types.Type) {
	if expr.Op.Kind == token.Minus {
		operand := expr.Operand
		for {
			switch wrapped := operand.(type) {
			case *ast.GroupExpr:
				operand = wrapped.Value
				continue
			case *ast.ConstExpr:
				operand = wrapped.Value
				continue
			}
			break
		}
		if lit, ok := operand.(*ast.IntegerLit); ok {
			if floatType, ok := expected.(types.Float); ok {
				var value float64
				if lit.Value.Lit.IntOverflow {
					a.reporter.Report(report.NewError(
						expr.Position(), report.IntegerLiteralOutOfRange,
						"negative integer literal `-%s` does not fit in `%s`", lit.Value.Text, floatType,
					).WithHelp("choose a wider target type or adjust the literal value"))
				} else if exact, ok := integerToFloatLiteral(lit.Value.Lit.Int, true, floatType); !ok {
					a.reporter.Report(report.NewError(
						expr.Position(), report.IntegerLiteralOutOfRange,
						"negative integer literal `-%s` cannot be represented exactly in `%s`", lit.Value.Text, floatType,
					).WithHelp("choose a wider or lower-precision target type, or write an explicit floating-point literal"))
				} else {
					value = exact
				}
				return &hir.FloatLit{Pos: expr.Position(), Type: floatType, Value: value}, floatType
			}
			target := types.I64
			if intType, ok := expected.(types.Int); ok {
				target = intType
			}
			value, ok := negativeIntegerLiteralValue(lit.Value, target)
			if !ok {
				a.reporter.Report(report.NewError(
					expr.Position(), report.IntegerLiteralOutOfRange,
					"negative integer literal `-%s` does not fit in `%s`", lit.Value.Text, target,
				).WithHelp("choose a wider target type or adjust the literal value"))
			}
			return &hir.IntLit{Pos: expr.Position(), Type: target, Value: value}, target
		}
	}

	var operandExpected types.Type
	if expr.Op.Kind == token.Minus || expr.Op.Kind == token.Plus {
		switch t := expected.(type) {
		case types.Int:
			if isLiteralOnlyNumericExpr(expr.Operand) {
				operandExpected = t
			}
		case types.Float:
			if isLiteralOnlyNumericExpr(expr.Operand) {
				operandExpected = t
			}
		}
	}
	operand, operandType := a.analyzeExpr(expr.Operand, operandExpected)
	if operand == nil || operandType == nil {
		return nil, nil
	}

	switch expr.Op.Kind {
	case token.Bang:
		if !types.Equal(operandType, types.BoolType) {
			return a.buildTraitUnaryCall(expr, "Not", "not", operand, operandType)
		}
		return &hir.UnaryExpr{
			Pos:     expr.Position(),
			Op:      hir.Not,
			Operand: operand,
			Type:    types.BoolType,
		}, types.BoolType
	case token.Minus, token.Plus:
		switch operandType.(type) {
		case types.Int, types.Float:
		default:
			if expr.Op.Kind == token.Minus {
				return a.buildTraitUnaryCall(expr, "Neg", "neg", operand, operandType)
			}
			a.reportUnaryTypeMismatch(expr, operandType,
				"operator `%s` requires a numeric operand, found `%s`", expr.Op.Text, operandType)
			return nil, nil
		}
		op := hir.Neg
		if expr.Op.Kind == token.Plus {
			op = hir.Pos
		}
		return &hir.UnaryExpr{
			Pos:     expr.Position(),
			Op:      op,
			Operand: operand,
			Type:    operandType,
		}, operandType
	default:
		panic("parser produced an unsupported unary operator " + expr.Op.String())
	}
}

func (a *Analyzer) reportBinaryTypeMismatch(expr *ast.BinaryExpr, leftType, rightType types.Type, format string, args ...any) {
	diag := report.NewError(expr.Position(), report.OperatorTypeMismatch, format, args...)
	if leftType != nil && expr.Left.Position().Source != nil {
		diag.WithLabel(expr.Left.Position(), "left operand has type `%s` here", leftType)
	}
	if rightType != nil && expr.Right.Position().Source != nil {
		diag.WithLabel(expr.Right.Position(), "right operand has type `%s` here", rightType)
	}
	if leftType != nil && rightType != nil &&
		isNumericType(types.Underlying(leftType)) && isNumericType(types.Underlying(rightType)) &&
		!types.Equal(leftType, rightType) {
		diag.WithHelp("use an explicit `as` cast so both operands have the same type")
	}
	a.reporter.Report(diag)
}

func (a *Analyzer) reportUnaryTypeMismatch(expr *ast.UnaryExpr, operandType types.Type, format string, args ...any) {
	diag := report.NewError(expr.Position(), report.OperatorTypeMismatch, format, args...)
	if operandType != nil && expr.Operand.Position().Source != nil {
		diag.WithLabel(expr.Operand.Position(), "operand has type `%s` here", operandType)
	}
	a.reporter.Report(diag)
}

// isLiteralOnlyNumericExpr 报告表达式是否完全由数值字面量与算术运算构成，
// 此类表达式可以按上下文期望类型适配。
func isLiteralOnlyNumericExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.IntegerLit, *ast.FloatLit:
		return true
	case *ast.BinaryExpr:
		return isLiteralOnlyNumericExpr(e.Left) && isLiteralOnlyNumericExpr(e.Right)
	case *ast.UnaryExpr:
		return (e.Op.Kind == token.Minus || e.Op.Kind == token.Plus) && isLiteralOnlyNumericExpr(e.Operand)
	case *ast.GroupExpr:
		return isLiteralOnlyNumericExpr(e.Value)
	default:
		return false
	}
}

func binaryOp(kind token.Kind) (hir.BinaryOp, bool) {
	switch kind {
	case token.Plus:
		return hir.Add, true
	case token.Minus:
		return hir.Sub, true
	case token.Star:
		return hir.Mul, true
	case token.Slash:
		return hir.Div, true
	case token.Percent:
		return hir.Rem, true
	case token.Eq:
		return hir.Eq, true
	case token.Ne:
		return hir.Ne, true
	case token.Lt:
		return hir.Lt, true
	case token.Le:
		return hir.Le, true
	case token.Gt:
		return hir.Gt, true
	case token.Ge:
		return hir.Ge, true
	case token.BitAnd:
		return hir.BitAnd, true
	case token.BitOr:
		return hir.BitOr, true
	case token.BitXor:
		return hir.BitXor, true
	case token.Shl:
		return hir.Shl, true
	case token.Shr:
		return hir.Shr, true
	default:
		return 0, false
	}
}

func arithmeticTraitFor(op hir.BinaryOp) (string, string) {
	switch op {
	case hir.Add:
		return "Add", "add"
	case hir.Sub:
		return "Sub", "sub"
	case hir.Mul:
		return "Mul", "mul"
	case hir.Div:
		return "Div", "div"
	case hir.Rem:
		return "Rem", "rem"
	default:
		return "", ""
	}
}

func bitwiseTraitFor(op hir.BinaryOp) (string, string) {
	switch op {
	case hir.BitAnd:
		return "BitAnd", "bitand"
	case hir.BitOr:
		return "BitOr", "bitor"
	case hir.BitXor:
		return "BitXor", "bitxor"
	case hir.Shl:
		return "Shl", "shl"
	case hir.Shr:
		return "Shr", "shr"
	default:
		return "", ""
	}
}
