package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// analyzeForIn 将 `for [mut] x in iter { body }` 脱糖为 IntoIterator::into_iter 与
// 循环调用 Iterator::next 的 HIR 控制流，结果类型固定为 unit。
func (a *Analyzer) analyzeForIn(expr *ast.ForExpr) (hir.Expr, types.Type) {
	pos := expr.Position()
	iterValue, iterType := a.analyzeExpr(expr.Iter, nil)
	if iterValue == nil || iterType == nil {
		return nil, nil
	}
	intoTrait := a.lookupTraitByName("IntoIterator")
	if intoTrait == nil {
		a.reporter.Report(report.NewError(
			pos, report.UnknownTrait,
			"standard library trait `IntoIterator` is not available",
		))
		return nil, nil
	}
	intoImpl := a.findTraitImpl(intoTrait, iterType)
	if intoImpl == nil || intoImpl.Methods["into_iter"] == nil {
		a.reporter.Report(report.NewError(
			expr.Iter.Position(), report.MissingTraitImpl,
			"type `%s` does not implement trait `IntoIterator`", iterType,
		).WithHelp("implement `IntoIterator` for `%s` or iterate an array", iterType))
		return nil, nil
	}
	intoMethod := intoImpl.Methods["into_iter"]
	if !a.checkMethodWhereAtCall(intoMethod, expr.Iter.Position()) {
		return nil, nil
	}
	intoCall := &hir.CallExpr{
		Pos:        expr.Iter.Position(),
		Callee:     intoMethod.Fn.Key(),
		CalleeType: a.functionTypeOf(intoMethod.Fn),
		Args:       []hir.Expr{iterValue},
		Type:       intoMethod.Fn.Result,
	}
	iteratorType := intoMethod.Fn.Result
	iterTrait := a.lookupTraitByName("Iterator")
	if iterTrait == nil {
		a.reporter.Report(report.NewError(
			pos, report.UnknownTrait,
			"standard library trait `Iterator` is not available",
		))
		return nil, nil
	}
	iterImpl := a.findTraitImpl(iterTrait, iteratorType)
	if iterImpl == nil || iterImpl.Methods["next"] == nil {
		a.reporter.Report(report.NewError(
			expr.Iter.Position(), report.MissingTraitImpl,
			"iterator type `%s` does not implement trait `Iterator`", iteratorType,
		).WithHelp("implement `Iterator` for `%s`", iteratorType))
		return nil, nil
	}
	nextMethod := iterImpl.Methods["next"]
	if !a.checkMethodWhereAtCall(nextMethod, pos) {
		return nil, nil
	}
	nextResultType := nextMethod.Fn.Result
	option, _, ok := prelude.GenericInstance(nextResultType, "Option")
	if !ok || len(option.TypeArgs) != 1 {
		a.reporter.Report(report.NewError(
			pos, report.TraitSignatureMismatch,
			"iterator `next` method must return `Option::<Self::Item>`, found `%s`", nextResultType,
		))
		return nil, nil
	}
	itemType := option.TypeArgs[0]
	iterLocal := &hir.Local{
		Name:    "$iter",
		Pos:     expr.Iter.Position(),
		Type:    iteratorType,
		Mutable: true,
		Used:    true,
	}
	loopVar := &hir.Local{
		Name:    expr.Var.Text,
		Pos:     expr.Var.Pos,
		Type:    itemType,
		Mutable: expr.Mut,
	}
	loopScope := newLocalScope(a.scope)
	binding := &binding{local: loopVar, owner: a.currentFunction}
	loopScope.bindings[loopVar.Name] = binding
	loopScope.order = append(loopScope.order, binding)

	a.loops = append(a.loops, &loopInfo{infinite: false})
	bodyScope := newLocalScope(loopScope)
	body := a.analyzeBlock(expr.Body, bodyScope, expectation{
		typ:    types.UnitType,
		pos:    expr.Body.Position(),
		reason: "loop body must evaluate to `unit` here",
	}, false)
	a.loops = a.loops[:len(a.loops)-1]
	a.finishScope(loopScope)
	if body == nil || body.Type == nil {
		return nil, nil
	}
	nextParamType := a.typeCtx.Ref(iteratorType, true)
	iterRef := &hir.BorrowExpr{
		Pos:   pos,
		Value: &hir.LocalRef{Pos: pos, Local: iterLocal},
		Type:  nextParamType,
	}
	nextCall := &hir.CallExpr{
		Pos:        pos,
		Callee:     nextMethod.Fn.Key(),
		CalleeType: a.functionTypeOf(nextMethod.Fn),
		Args:       []hir.Expr{iterRef},
		Type:       nextResultType,
	}
	noneArm := &hir.MatchArm{
		Pattern: &hir.VariantPattern{Pos: pos, EnumType: nextResultType, VariantIndex: 0},
		Value: &hir.BlockExpr{
			Pos:  pos,
			Type: types.NeverType,
			Block: &hir.Block{
				Pos:   pos,
				Type:  types.NeverType,
				Stmts: []hir.Stmt{&hir.BreakStmt{Pos: pos}},
			},
		},
	}
	someArm := &hir.MatchArm{
		Pattern: &hir.VariantPattern{
			Pos:          pos,
			EnumType:     nextResultType,
			VariantIndex: 1,
			Payload:      &hir.BindingPattern{Pos: expr.Var.Pos, Local: loopVar},
		},
		Value: &hir.BlockExpr{Pos: expr.Body.Position(), Block: body, Type: body.Type},
	}
	match := &hir.MatchExpr{
		Pos:           pos,
		Scrutinee:     nextCall,
		ScrutineeType: nextResultType,
		Arms:          []*hir.MatchArm{noneArm, someArm},
		Type:          types.UnitType,
	}
	loopBody := &hir.Block{
		Pos:  expr.Body.Position(),
		Type: types.UnitType,
		Stmts: []hir.Stmt{&hir.ExprStmt{
			Pos:   pos,
			Value: match,
			Type:  types.UnitType,
		}},
	}
	loop := &hir.ForExpr{
		Pos:      pos,
		Body:     loopBody,
		Infinite: true,
		Type:     types.UnitType,
	}
	outerBlock := &hir.Block{
		Pos:  pos,
		Type: types.UnitType,
		Stmts: []hir.Stmt{
			&hir.LetStmt{Pos: pos, Local: iterLocal, Init: intoCall},
			&hir.ExprStmt{Pos: pos, Value: loop, Type: types.UnitType},
		},
	}
	return &hir.BlockExpr{Pos: pos, Block: outerBlock, Type: types.UnitType}, types.UnitType
}
