package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) adaptParam(pos ast.Expr, value hir.Expr, valueType types.Type, paramType types.Type) (hir.Expr, bool) {
	if ref, ok := paramType.(*types.Ref); ok {
		if actualRef, ok := valueType.(*types.Ref); ok {
			if !actualRef.Mutable && ref.Mutable {
				a.reporter.Report(report.NewError(
					pos.Position(), report.InvalidReceiver,
					"cannot pass shared reference `%s` where `%s` is required", valueType, paramType,
				))
				return nil, false
			}
			return a.adaptCallRefArg(pos.Position(), value, valueType, paramType)
		}
		if !isPlaceExpr(pos) {
			if ref.Mutable {
				a.reporter.Report(report.NewError(
					pos.Position(), report.InvalidReceiver,
					"borrowing argument requires a place expression",
				))
				return nil, false
			}
			return &hir.BorrowExpr{Pos: pos.Position(), Value: value, Type: paramType}, true
		}
		if a.rejectGlobalBorrow(pos.Position(), value) {
			return nil, false
		}
		if ref.Mutable && !a.isMutableHIRPlace(value) {
			a.reporter.Report(report.NewError(
				pos.Position(), report.InvalidReceiver,
				"cannot mutably borrow an immutable place",
			))
			return nil, false
		}
		return &hir.BorrowExpr{Pos: pos.Position(), Value: value, Type: paramType}, true
	}
	return value, true
}

func (a *Analyzer) buildTraitOperatorCall(expr *ast.BinaryExpr, traitName, methodName string, left, right hir.Expr, leftType, rightType types.Type) (hir.Expr, types.Type) {
	if !types.Equal(leftType, rightType) {
		a.reportBinaryTypeMismatch(expr, leftType, rightType,
			"operator `%s` requires operands of the same type, found `%s` and `%s`",
			expr.Op.Text, leftType, rightType)
		return nil, nil
	}
	trait := a.builtinTrait(traitName)
	impl := a.findTraitImpl(trait, leftType)
	if impl == nil {
		a.reportBinaryTypeMismatch(expr, leftType, rightType,
			"operator `%s` requires type `%s` to implement trait `%s`", expr.Op.Text, leftType, traitName)
		return nil, nil
	}
	method := impl.Methods[methodName]
	if method == nil {
		a.reportBinaryTypeMismatch(expr, leftType, rightType,
			"trait `%s` has no concrete `%s` method for `%s`", traitName, methodName, leftType)
		return nil, nil
	}
	if !a.checkMethodWhereAtCall(method, expr.Position()) {
		return nil, nil
	}
	recvArg, ok := a.adaptReceiver(expr.Position(), expr.Left, left, leftType, method)
	if !ok {
		return nil, nil
	}
	rhsArg, ok := a.adaptParam(expr.Right, right, rightType, method.Fn.Params[1].Local.Type)
	if !ok {
		return nil, nil
	}
	call := &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     method.Fn.Key(),
		CalleeType: a.functionTypeOf(method.Fn),
		Args:       []hir.Expr{recvArg, rhsArg},
		Type:       method.Fn.Result,
	}
	return call, method.Fn.Result
}

func (a *Analyzer) buildTraitUnaryCall(expr *ast.UnaryExpr, traitName, methodName string, operand hir.Expr, operandType types.Type) (hir.Expr, types.Type) {
	trait := a.builtinTrait(traitName)
	impl := a.findTraitImpl(trait, operandType)
	if impl == nil {
		a.reportUnaryTypeMismatch(expr, operandType,
			"operator `%s` requires type `%s` to implement trait `%s`", expr.Op.Text, operandType, traitName)
		return nil, nil
	}
	method := impl.Methods[methodName]
	if method == nil {
		a.reportUnaryTypeMismatch(expr, operandType,
			"trait `%s` has no concrete `%s` method for `%s`", traitName, methodName, operandType)
		return nil, nil
	}
	if !a.checkMethodWhereAtCall(method, expr.Position()) {
		return nil, nil
	}
	recvArg, ok := a.adaptReceiver(expr.Position(), expr.Operand, operand, operandType, method)
	if !ok {
		return nil, nil
	}
	call := &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     method.Fn.Key(),
		CalleeType: a.functionTypeOf(method.Fn),
		Args:       []hir.Expr{recvArg},
		Type:       method.Fn.Result,
	}
	return call, method.Fn.Result
}

func (a *Analyzer) buildEqualityTraitCall(expr *ast.BinaryExpr, left, right hir.Expr, leftType, rightType types.Type, negate bool) (hir.Expr, types.Type) {
	call, typ := a.buildTraitOperatorCall(expr, "PartialEq", "eq", left, right, leftType, rightType)
	if call == nil {
		return nil, nil
	}
	if negate {
		call = &hir.UnaryExpr{Pos: expr.Position(), Op: hir.Not, Operand: call, Type: types.BoolType}
	}
	return call, typ
}

func (a *Analyzer) buildOrderingTraitCall(expr *ast.BinaryExpr, left, right hir.Expr, leftType, rightType types.Type, op hir.BinaryOp) (hir.Expr, types.Type) {
	call, _ := a.buildTraitOperatorCall(expr, "PartialOrd", "partial_cmp", left, right, leftType, rightType)
	if call == nil {
		return nil, nil
	}
	optionType := call.(*hir.CallExpr).Type
	orderingType := prelude.Ordering(a.typeCtx)
	pos := expr.Position()
	orderLocal := &hir.Local{Name: "$ordering", Type: orderingType}
	orderRef := &hir.LocalRef{Pos: pos, Local: orderLocal}
	orderingArms := []*hir.MatchArm{
		{Pattern: &hir.VariantPattern{Pos: pos, EnumType: orderingType, VariantIndex: 0}, Value: &hir.BoolLit{Pos: pos, Value: op == hir.Lt || op == hir.Le}},
		{Pattern: &hir.VariantPattern{Pos: pos, EnumType: orderingType, VariantIndex: 1}, Value: &hir.BoolLit{Pos: pos, Value: op == hir.Le || op == hir.Ge}},
		{Pattern: &hir.VariantPattern{Pos: pos, EnumType: orderingType, VariantIndex: 2}, Value: &hir.BoolLit{Pos: pos, Value: op == hir.Gt || op == hir.Ge}},
	}
	orderingMatch := &hir.MatchExpr{
		Pos: pos, Scrutinee: orderRef, ScrutineeType: orderingType, Arms: orderingArms, Type: types.BoolType,
	}
	optionArms := []*hir.MatchArm{
		{Pattern: &hir.VariantPattern{Pos: pos, EnumType: optionType, VariantIndex: 0}, Value: &hir.BoolLit{Pos: pos, Value: false}},
		{Pattern: &hir.VariantPattern{Pos: pos, EnumType: optionType, VariantIndex: 1, Payload: &hir.BindingPattern{Pos: pos, Local: orderLocal}}, Value: orderingMatch},
	}
	match := &hir.MatchExpr{
		Pos: pos, Scrutinee: call, ScrutineeType: optionType, Arms: optionArms, Type: types.BoolType,
	}
	return match, types.BoolType
}

func compoundOpInfo(kind token.Kind) (hir.BinaryOp, token.Kind, string, string, bool) {
	switch kind {
	case token.PlusAssign:
		return hir.Add, token.Plus, "Add", "add", true
	case token.MinusAssign:
		return hir.Sub, token.Minus, "Sub", "sub", true
	case token.StarAssign:
		return hir.Mul, token.Star, "Mul", "mul", true
	case token.SlashAssign:
		return hir.Div, token.Slash, "Div", "div", true
	case token.PercentAssign:
		return hir.Rem, token.Percent, "Rem", "rem", true
	case token.BitAndAssign:
		return hir.BitAnd, token.BitAnd, "BitAnd", "bitand", true
	case token.BitOrAssign:
		return hir.BitOr, token.BitOr, "BitOr", "bitor", true
	case token.BitXorAssign:
		return hir.BitXor, token.BitXor, "BitXor", "bitxor", true
	case token.ShlAssign:
		return hir.Shl, token.Shl, "Shl", "shl", true
	case token.ShrAssign:
		return hir.Shr, token.Shr, "Shr", "shr", true
	default:
		return 0, 0, "", "", false
	}
}

// buildCompoundAssign 解析复合赋值的运算符并完成右侧参数适配。
// 目标 place 只由调用方分析一次；这里只记录运算符与接收者适配信息，不将目标表达式嵌入值中。
func (a *Analyzer) buildCompoundAssign(e *ast.AssignExpr, target hir.Expr, targetType types.Type, rhs hir.Expr, rhsType types.Type) (*hir.CompoundAssign, hir.Expr) {
	op, baseKind, traitName, methodName, ok := compoundOpInfo(e.Op.Kind)
	if !ok {
		return nil, rhs
	}
	if !types.Equal(targetType, rhsType) {
		a.reportBinaryTypeMismatch(&ast.BinaryExpr{Left: e.Target, Op: e.Op, Right: e.Value}, targetType, rhsType,
			"operator `%s` requires operands of the same type, found `%s` and `%s`", e.Op.Text, targetType, rhsType)
		return nil, rhs
	}
	switch targetType.(type) {
	case types.Int:
		return &hir.CompoundAssign{Kind: hir.CompoundAssignBinary, Op: op}, rhs
	case types.Float:
		if op == hir.BitAnd || op == hir.BitOr || op == hir.BitXor || op == hir.Shl || op == hir.Shr {
			a.reportBinaryTypeMismatch(&ast.BinaryExpr{Left: e.Target, Op: e.Op, Right: e.Value}, targetType, rhsType,
				"operator `%s` requires integer operands, found `%s` and `%s`", e.Op.Text, targetType, rhsType)
			return nil, rhs
		}
		return &hir.CompoundAssign{Kind: hir.CompoundAssignBinary, Op: op}, rhs
	default:
		bin := &ast.BinaryExpr{Left: e.Target, Op: token.Token{Kind: baseKind, Text: e.Op.Text, Pos: e.Op.Pos}, Right: e.Value}
		trait := a.builtinTrait(traitName)
		impl := a.findTraitImpl(trait, targetType)
		if impl == nil {
			a.reportBinaryTypeMismatch(bin, targetType, rhsType,
				"operator `%s` requires type `%s` to implement trait `%s`", e.Op.Text, targetType, traitName)
			return nil, rhs
		}
		method := impl.Methods[methodName]
		if method == nil {
			a.reportBinaryTypeMismatch(bin, targetType, rhsType,
				"trait `%s` has no concrete `%s` method for `%s`", traitName, methodName, targetType)
			return nil, rhs
		}
		if len(method.Fn.Params) < 2 {
			a.reportBinaryTypeMismatch(bin, targetType, rhsType,
				"trait `%s` operator method `%s` requires two parameters", traitName, methodName)
			return nil, rhs
		}
		if !a.checkMethodWhereAtCall(method, e.Position()) {
			return nil, rhs
		}
		switch method.Receiver {
		case hir.ReceiverValue:
			if _, isRef := targetType.(*types.Ref); isRef {
				a.reporter.Report(report.NewError(
					e.Position(), report.InvalidReceiver,
					"cannot move receiver of type `%s` out of a reference", targetType,
				).WithHelp("use a method with a `&Self` or `&mut Self` receiver"))
				return nil, rhs
			}
		case hir.ReceiverShared:
			if a.rejectGlobalBorrow(e.Target.Position(), target) {
				return nil, rhs
			}
		case hir.ReceiverMutable:
			if !a.isMutableHIRPlace(target) {
				a.reporter.Report(report.NewError(
					e.Position(), report.InvalidReceiver,
					"cannot call a `&mut self` method on an immutable place",
				).WithHelp("declare the receiver binding with `let mut` or pass a `&mut` reference"))
				return nil, rhs
			}
			if a.rejectGlobalBorrow(e.Target.Position(), target) {
				return nil, rhs
			}
		}
		rhsArg, ok := a.adaptParam(e.Value, rhs, rhsType, method.Fn.Params[1].Local.Type)
		if !ok {
			return nil, rhs
		}
		return &hir.CompoundAssign{
			Kind:       hir.CompoundAssignTrait,
			Op:         op,
			Callee:     method.Fn.Key(),
			CalleeType: a.functionTypeOf(method.Fn),
			Receiver:   method.Receiver,
		}, rhsArg
	}
}
