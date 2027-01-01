package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func isPreludeOptionType(t types.Type) bool {
	_, _, ok := prelude.GenericInstance(t, "Option")
	return ok
}

func isPreludeResultType(t types.Type) bool {
	_, _, ok := prelude.GenericInstance(t, "Result")
	return ok
}

func (a *Analyzer) analyzeTryExpr(expr *ast.TryExpr, expected types.Type) (hir.Expr, types.Type) {
	value, sourceType := a.analyzeExpr(expr.Value, nil)
	if value == nil || sourceType == nil {
		return nil, nil
	}
	pos := expr.Position()
	if a.currentFunction == nil {
		a.reporter.Report(report.NewError(
			pos, report.TryMismatch,
			"`?` can only be used inside a function body",
		).WithHelp("move the `?` expression into a function that returns a `Try` type"))
		return nil, nil
	}
	returnType := a.currentFunction.Result
	if returnType == nil {
		returnType = types.UnitType
	}
	if (isPreludeOptionType(sourceType) && isPreludeResultType(returnType)) ||
		(isPreludeResultType(sourceType) && isPreludeOptionType(returnType)) {
		a.reporter.Report(report.NewError(
			pos, report.TryMismatch,
			"cannot propagate `%s` with `?` in a function returning `%s`", sourceType, returnType,
		).WithHelp("`Option` and `Result` cannot be propagated across each other; handle the value with `match`"))
		return nil, nil
	}
	tryTrait := a.builtinTrait("Try")
	if tryTrait == nil {
		return nil, nil
	}
	sourceImpl := a.findTraitImpl(tryTrait, sourceType)
	if sourceImpl == nil {
		a.reporter.Report(report.NewError(
			pos, report.MissingTraitImpl,
			"type `%s` does not implement trait `Try`", sourceType,
		).WithHelp("use `Result`, `Option`, or implement `Try` for `%s`", sourceType))
		return nil, nil
	}
	outputType := sourceImpl.AssocTypes["Output"]
	residualType := sourceImpl.AssocTypes["Residual"]
	branchMethod := sourceImpl.Methods["branch"]
	if outputType == nil || residualType == nil || branchMethod == nil || branchMethod.Fn == nil {
		a.reporter.Report(report.NewError(
			pos, report.MissingTraitImpl,
			"trait `Try` implementation for `%s` is incomplete", sourceType,
		).WithHelp("implement `type Output`, `type Residual`, `fn branch`, and `fn from_residual`"))
		return nil, nil
	}
	returnImpl := a.findTraitImpl(tryTrait, returnType)
	if returnImpl == nil {
		a.reporter.Report(report.NewError(
			pos, report.TryMismatch,
			"function return type `%s` does not implement trait `Try`", returnType,
		).WithHelp("return a type that implements `Try`, such as `Result` or `Option`"))
		return nil, nil
	}
	returnResidual := returnImpl.AssocTypes["Residual"]
	fromResidualMethod := returnImpl.Methods["from_residual"]
	if returnResidual == nil || fromResidualMethod == nil || fromResidualMethod.Fn == nil {
		a.reporter.Report(report.NewError(
			pos, report.MissingTraitImpl,
			"trait `Try` implementation for `%s` is incomplete", returnType,
		).WithHelp("implement `type Residual` and `fn from_residual`"))
		return nil, nil
	}
	var convertMethod *hir.Method
	if !types.Equal(residualType, returnResidual) {
		fromTrait := a.builtinGenericTrait("From", []types.Type{residualType})
		if fromTrait == nil {
			return nil, nil
		}
		convertImpl := a.findTraitImpl(fromTrait, returnResidual)
		if convertImpl == nil {
			a.reporter.Report(report.NewError(
				pos, report.MissingTraitImpl,
				"type `%s` does not implement trait `From<%s>`", returnResidual, residualType,
			).WithHelp("implement `From::<%s>` for `%s` or make the residual types match", residualType, returnResidual))
			return nil, nil
		}
		convertMethod = convertImpl.Methods["from"]
		if convertMethod == nil || convertMethod.Fn == nil {
			a.reporter.Report(report.NewError(
				pos, report.MissingTraitImpl,
				"trait `From<%s>` has no concrete `from` method for `%s`", residualType, returnResidual,
			))
			return nil, nil
		}
	}
	if !a.checkMethodWhereAtCall(branchMethod, pos) {
		return nil, nil
	}
	if !a.checkMethodWhereAtCall(fromResidualMethod, pos) {
		return nil, nil
	}
	if convertMethod != nil && !a.checkMethodWhereAtCall(convertMethod, pos) {
		return nil, nil
	}
	branchFn := branchMethod.Fn
	fromResidualFn := fromResidualMethod.Fn
	controlType := branchFn.Result
	if controlType == nil {
		controlType, _ = prelude.Instantiate(a.typeCtx, "Result", []types.Type{outputType, residualType})
	}
	branchCall := &hir.CallExpr{
		Pos:        pos,
		Callee:     branchFn.Key(),
		CalleeType: a.functionTypeOf(branchFn),
		Args:       []hir.Expr{value},
		Type:       controlType,
	}
	tempLocal := &hir.Local{Name: "$try", Pos: pos, Type: controlType, Used: true}
	letStmt := &hir.LetStmt{
		Local: tempLocal,
		Init:  branchCall,
		Pos:   pos,
	}
	okLocal := &hir.Local{Name: "$try_ok", Pos: pos, Type: outputType, Used: true}
	errLocal := &hir.Local{Name: "$try_err", Pos: pos, Type: residualType}
	var earlyValue hir.Expr = &hir.LocalRef{Pos: pos, Local: errLocal}
	if convertMethod != nil {
		earlyValue = &hir.CallExpr{
			Pos:        pos,
			Callee:     convertMethod.Fn.Key(),
			CalleeType: a.functionTypeOf(convertMethod.Fn),
			Args:       []hir.Expr{earlyValue},
			Type:       returnResidual,
		}
	}
	returnValue := &hir.CallExpr{
		Pos:        pos,
		Callee:     fromResidualFn.Key(),
		CalleeType: a.functionTypeOf(fromResidualFn),
		Args:       []hir.Expr{earlyValue},
		Type:       returnType,
	}
	okArm := &hir.MatchArm{
		Pattern: &hir.VariantPattern{
			Pos:          pos,
			EnumType:     controlType,
			VariantIndex: 0,
			Payload:      &hir.BindingPattern{Pos: pos, Local: okLocal},
		},
		Value: &hir.LocalRef{Pos: pos, Local: okLocal},
	}
	errArm := &hir.MatchArm{
		Pattern: &hir.VariantPattern{
			Pos:          pos,
			EnumType:     controlType,
			VariantIndex: 1,
			Payload:      &hir.BindingPattern{Pos: pos, Local: errLocal},
		},
		Value: &hir.BlockExpr{
			Pos:   pos,
			Type:  types.NeverType,
			Block: returnBlock(pos, returnValue),
		},
	}
	match := &hir.MatchExpr{
		Pos:           pos,
		Scrutinee:     &hir.LocalRef{Pos: pos, Local: tempLocal},
		ScrutineeType: controlType,
		Arms:          []*hir.MatchArm{okArm, errArm},
		Type:          outputType,
	}
	block := &hir.Block{
		Pos:  pos,
		Type: outputType,
		Stmts: []hir.Stmt{
			letStmt,
			&hir.ExprStmt{Value: match, Type: outputType, Pos: pos},
		},
	}
	return &hir.BlockExpr{Pos: pos, Block: block, Type: outputType}, outputType
}
