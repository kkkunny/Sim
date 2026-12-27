package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) analyzeReturn(stmt *ast.ReturnStmt) *hir.ReturnStmt {
	fn := a.currentFunction
	if fn == nil || fn.Result == nil {
		return nil
	}
	var value hir.Expr
	if stmt.Value == nil {
		if !types.Equal(fn.Result, types.UnitType) {
			a.reporter.Error(stmt.Return.Pos, report.ReturnTypeMismatch,
				"return without a value in function returning %s", fn.Result)
		}
	} else {
		value, _ = a.analyzeExpr(stmt.Value, fn.Result)
	}
	return &hir.ReturnStmt{Value: value, Pos: stmt.Position()}
}

func (a *Analyzer) analyzeFor(expr *ast.ForExpr, expected types.Type) (hir.Expr, types.Type) {
	infinite := expr.Cond == nil
	var cond hir.Expr
	loop := &loopInfo{infinite: infinite}
	if infinite {
		loop.expected = expected
	} else {
		analyzedCond, condType := a.analyzeExpr(expr.Cond, types.BoolType)
		if analyzedCond == nil || condType == nil {
			return nil, nil
		}
		if !types.Equal(condType, types.BoolType) {
			return nil, nil
		}
		cond = analyzedCond
	}
	a.loops = append(a.loops, loop)
	body := a.analyzeBlock(expr.Body, newLocalScope(a.scope), types.UnitType)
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
		a.reporter.Error(stmt.Break.Pos, report.BreakOutsideLoop,
			"break is only allowed inside a loop")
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
		a.reporter.Error(stmt.Break.Pos, report.InvalidBreakValue,
			"break with a value is only allowed in an infinite loop")
		return &hir.BreakStmt{Pos: stmt.Position()}
	}
	mark := a.reporter.Mark()
	var expected types.Type
	if loop.hasBreak {
		expected = loop.breakType
	} else if loop.expected != nil {
		expected = loop.expected
	}
	value, valueType := a.analyzeExpr(stmt.Value, expected)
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
		return
	}
	if !types.Equal(loop.breakType, typ) {
		a.reporter.Error(pos, report.TypeMismatch,
			"break value has type %s, but previous break values have type %s", typ, loop.breakType)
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

func (a *Analyzer) analyzeIf(expr *ast.IfExpr, expected types.Type) (hir.Expr, types.Type) {
	cond, condType := a.analyzeExpr(expr.Cond, types.BoolType)
	if cond == nil || condType == nil {
		return nil, nil
	}
	if !types.Equal(condType, types.BoolType) {
		return nil, nil
	}
	thenExpected := expected
	if expr.Else == nil {
		thenExpected = nil
	}
	branchesMark := a.reporter.Mark()
	thenBlock := a.analyzeBlock(expr.Then, newLocalScope(a.scope), thenExpected)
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
			a.reporter.Error(expr.Else.Position(), report.TypeMismatch,
				"if branches have different types: %s and %s", thenBlock.Type, elseType)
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
