package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) analyzeReturn(stmt *ast.ReturnStmt) *hir.ReturnStmt {
	fn := a.currentFunction
	if fn == nil {
		return nil
	}
	if fn.Result == nil {
		// 返回类型解析失败时仍分析返回表达式，避免产生级联的未使用局部变量错误。
		var value hir.Expr
		if stmt.Value != nil {
			value, _ = a.analyzeExpr(stmt.Value, nil)
		}
		return &hir.ReturnStmt{Value: value, Pos: stmt.Position()}
	}
	var value hir.Expr
	if stmt.Value == nil {
		if !types.Equal(fn.Result, types.UnitType) {
			diag := report.NewError(
				stmt.Return.Pos, report.ReturnTypeMismatch,
				"return without a value in function returning `%s`", fn.Result,
			).WithHelp("return a value of type `%s`", fn.Result)
			if fn.NamePos.Source != nil {
				diag.WithLabel(fn.NamePos, "function `%s` is declared to return `%s` here", functionDisplayName(fn), fn.Result)
			}
			a.reporter.Report(diag)
		}
	} else {
		value, _ = a.analyzeExprWith(stmt.Value, expectation{
			typ:    fn.Result,
			pos:    fn.NamePos,
			reason: fmt.Sprintf("function `%s` is declared to return `%s` here", functionDisplayName(fn), fn.Result),
			code:   report.ReturnTypeMismatch,
		})
	}
	return &hir.ReturnStmt{Value: value, Pos: stmt.Position()}
}

func (a *Analyzer) analyzeFor(expr *ast.ForExpr, expected types.Type) (hir.Expr, types.Type) {
	if expr.Iter != nil {
		return a.analyzeForIn(expr)
	}
	infinite := expr.Cond == nil
	var cond hir.Expr
	loop := &loopInfo{infinite: infinite}
	if infinite {
		loop.expected = expected
	} else {
		analyzedCond, condType := a.analyzeExpr(expr.Cond, nil)
		if analyzedCond == nil || condType == nil {
			return nil, nil
		}
		if !types.Equal(condType, types.BoolType) {
			diag := report.NewError(
				expr.Cond.Position(), report.ConditionTypeMismatch,
				"`for` condition must have type `bool`, found `%s`", condType,
			)
			if help := typeMismatchHelp(types.BoolType, condType); help != "" {
				diag.WithHelp("%s", help)
			}
			a.reporter.Report(diag)
			return nil, nil
		}
		cond = analyzedCond
	}
	a.loops = append(a.loops, loop)
	body := a.analyzeBlock(expr.Body, newLocalScope(a.scope), expectation{
		typ:    types.UnitType,
		pos:    expr.Body.Position(),
		reason: "loop body must evaluate to `unit` here",
	}, false)
	a.loops = a.loops[:len(a.loops)-1]
	var resultType types.Type = types.UnitType
	if infinite && loop.hasBreak && loop.breakType != nil {
		resultType = loop.breakType
	}
	forExpr := &hir.ForExpr{
		Pos:      expr.Position(),
		Cond:     cond,
		Body:     body,
		Infinite: infinite,
		Type:     resultType,
	}
	return forExpr, resultType
}

func (a *Analyzer) analyzeBreak(stmt *ast.BreakStmt) *hir.BreakStmt {
	if len(a.loops) == 0 {
		a.reporter.Report(report.NewError(
			stmt.Break.Pos, report.BreakOutsideLoop,
			"`break` is only allowed inside a loop",
		).WithHelp("move `break` into the body of a `for` loop"))
		return nil
	}
	loop := a.loops[len(a.loops)-1]
	if stmt.Value == nil {
		if loop.infinite {
			a.recordBreakType(loop, types.UnitType, stmt.Break.Pos)
		}
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	if !loop.infinite {
		a.reporter.Report(report.NewError(
			stmt.Break.Pos, report.InvalidBreakValue,
			"`break` with a value is only allowed in an infinite loop",
		).WithHelp("use `for { ... }` when a loop yields a value with `break value`"))
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	mark := a.reporter.Mark()
	var expected types.Type
	if loop.hasBreak {
		expected = loop.breakType
	} else if loop.expected != nil {
		expected = loop.expected
	}
	value, valueType := a.analyzeExprWith(stmt.Value, expectation{
		typ:  expected,
		code: report.BreakTypeMismatch,
	})
	if value == nil || valueType == nil {
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	if !mark.Changed() {
		a.recordBreakType(loop, valueType, stmt.Value.Position())
	}
	return &hir.BreakStmt{Value: value, Pos: stmt.Position()}
}

func (a *Analyzer) recordBreakType(loop *loopInfo, typ types.Type, pos reader.Position) {
	if !loop.hasBreak {
		loop.hasBreak = true
		loop.breakType = typ
		loop.breakPos = pos
		return
	}
	if !types.Equal(loop.breakType, typ) {
		diag := report.NewError(
			pos, report.BreakTypeMismatch,
			"break value has type `%s`, but previous break values have type `%s`", typ, loop.breakType,
		).WithHelp("all `break` values in the loop must have the same type")
		if loop.breakPos.Source != nil {
			diag.WithLabel(loop.breakPos, "previous break value has type `%s` here", loop.breakType)
		}
		a.reporter.Report(diag)
	}
}

func unifyIfTypes(thenType, elseType types.Type) types.Type {
	if types.IsNever(thenType) {
		if types.IsNever(elseType) {
			return types.NeverType
		}
		return elseType
	}
	if types.IsNever(elseType) {
		return thenType
	}
	if thenType != nil && elseType != nil && types.Equal(thenType, elseType) {
		return thenType
	}
	return nil
}

func extractIfConstCond(expr ast.Expr) (*ast.ConstExpr, bool) {
	for {
		group, ok := expr.(*ast.GroupExpr)
		if !ok {
			break
		}
		expr = group.Value
	}
	cond, ok := expr.(*ast.ConstExpr)
	return cond, ok
}

func (a *Analyzer) analyzeIf(expr *ast.IfExpr, expected types.Type) (hir.Expr, types.Type) {
	if condExpr, ok := extractIfConstCond(expr.Cond); ok {
		return a.analyzeIfConst(expr, condExpr, expected)
	}
	cond, condType := a.analyzeExpr(expr.Cond, nil)
	if cond == nil || condType == nil {
		return nil, nil
	}
	if !types.Equal(condType, types.BoolType) {
		diag := report.NewError(
			expr.Cond.Position(), report.ConditionTypeMismatch,
			"`if` condition must have type `bool`, found `%s`", condType,
		)
		if help := typeMismatchHelp(types.BoolType, condType); help != "" {
			diag.WithHelp("%s", help)
		}
		a.reporter.Report(diag)
		return nil, nil
	}
	thenExpected := expected
	if expr.Else == nil {
		thenExpected = nil
	}
	branchesMark := a.reporter.Mark()
	thenBlock := a.analyzeBlock(expr.Then, newLocalScope(a.scope), expectation{typ: thenExpected}, expr.Else != nil)
	if expr.Else == nil {
		return &hir.IfExpr{
			Pos:  expr.Position(),
			Cond: cond,
			Then: thenBlock,
			Type: types.UnitType,
		}, types.UnitType
	}
	if thenBlock.Type == nil {
		return nil, nil
	}
	elseExpr, elseType := a.analyzeExpr(expr.Else, expected)
	if elseExpr == nil || elseType == nil {
		return nil, nil
	}
	resultType := unifyIfTypes(thenBlock.Type, elseType)
	if resultType == nil {
		if !branchesMark.Changed() {
			diag := report.NewError(
				expr.Else.Position(), report.TypeMismatch,
				"`if` branches have different types: `%s` and `%s`", thenBlock.Type, elseType,
			).WithHelp("give both branches the same type")
			diag.WithLabel(expr.Then.Position(), "`then` branch has type `%s` here", thenBlock.Type)
			if help := typeMismatchHelp(thenBlock.Type, elseType); help != "" {
				diag.WithHelp("%s", help)
			}
			a.reporter.Report(diag)
		}
		return nil, nil
	}
	return &hir.IfExpr{
		Pos:  expr.Position(),
		Cond: cond,
		Then: thenBlock,
		Else: elseExpr,
		Type: resultType,
	}, resultType
}

func (a *Analyzer) evalIfConstCondition(cond *ast.ConstExpr) (bool, bool) {
	prevMode := a.constMode
	a.constMode = true
	value, typ := a.analyzeExprWith(cond.Value, expectation{})
	a.constMode = prevMode
	if value == nil || typ == nil {
		return false, false
	}
	if !types.Equal(typ, types.BoolType) {
		diag := report.NewError(
			cond.Position(), report.ConditionTypeMismatch,
			"`if const` condition must have type `bool`, found `%s`", typ,
		)
		if help := typeMismatchHelp(types.BoolType, typ); help != "" {
			diag.WithHelp("%s", help)
		}
		a.reporter.Report(diag)
		return false, false
	}
	valueConst, err := a.evalConst(value)
	if err != nil {
		a.reportConstEvalError(cond.Position(), "cannot evaluate `if const` condition", err)
		return false, false
	}
	if valueConst.Kind != hir.ConstBool {
		a.reporter.Report(report.NewError(
			cond.Position(), report.ConditionTypeMismatch,
			"`if const` condition must evaluate to `bool`",
		))
		return false, false
	}
	return valueConst.Bool, true
}

func (a *Analyzer) analyzeIfConst(expr *ast.IfExpr, cond *ast.ConstExpr, expected types.Type) (hir.Expr, types.Type) {
	taken, ok := a.evalIfConstCondition(cond)
	if !ok {
		return nil, nil
	}
	if taken {
		thenExpected := expected
		tailUsed := false
		if expr.Else != nil {
			tailUsed = true
		} else {
			thenExpected = nil
		}
		thenBlock := a.analyzeBlock(expr.Then, newLocalScope(a.scope), expectation{typ: thenExpected}, tailUsed)
		if thenBlock == nil || thenBlock.Type == nil {
			return nil, nil
		}
		resultType := thenBlock.Type
		if expr.Else == nil && !types.IsNever(resultType) {
			resultType = types.UnitType
			thenBlock.Type = types.UnitType
		}
		return &hir.BlockExpr{Pos: expr.Position(), Block: thenBlock, Type: resultType}, resultType
	}
	if expr.Else == nil {
		return &hir.ConstRef{
			Pos:   expr.Position(),
			Type:  types.UnitType,
			Value: hir.ConstValue{Kind: hir.ConstUnit},
		}, types.UnitType
	}
	elseExpr, elseType := a.analyzeExpr(expr.Else, expected)
	if elseExpr == nil || elseType == nil {
		return nil, nil
	}
	return elseExpr, elseType
}
