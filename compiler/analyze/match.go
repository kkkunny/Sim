package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) analyzeMatch(expr *ast.MatchExpr, expected expectation) (hir.Expr, types.Type) {
	scrutinee, scrutineeType := a.analyzeExpr(expr.Scrutinee, nil)
	if scrutinee == nil || scrutineeType == nil {
		return nil, nil
	}
	if types.Equal(scrutineeType, types.UnitType) {
		a.reporter.Report(report.NewError(
			expr.Scrutinee.Position(), report.PatternTypeMismatch,
			"cannot match on a value of type `unit`",
		).WithHelp("match a value type such as a tuple, enum, or scalar"))
		return nil, nil
	}

	ok := true
	patternsOK := true
	var resultType types.Type
	var resultPos reader.Position
	var arms []*hir.MatchArm
	for _, arm := range expr.Arms {
		armScope := newLocalScope(a.scope)
		prevScope := a.scope
		a.scope = armScope
		pattern, patternOK := a.analyzePattern(arm.Pattern, scrutineeType, armScope)
		if !patternOK {
			a.scope = prevScope
			patternsOK = false
			ok = false
			for _, b := range armScope.order {
				b.exempt = true
			}
			a.finishScope(armScope)
			continue
		}

		var armExpected expectation
		if expected.typ != nil {
			armExpected = expected
		} else if resultType != nil && !types.IsNever(resultType) {
			armExpected = expectation{
				typ:    resultType,
				pos:    resultPos,
				reason: "previous match arm has this type here",
				code:   report.TypeMismatch,
			}
		}
		mark := a.reporter.Mark()
		value, valueType := a.analyzeExprWith(arm.Value, armExpected)
		a.scope = prevScope
		armOK := value != nil && valueType != nil && !mark.Changed()
		if armOK {
			if resultType == nil {
				resultType = valueType
				resultPos = arm.Value.Position()
			} else if types.IsNever(valueType) {
				// never 是底类型，不参与分支类型统一。
			} else if types.IsNever(resultType) {
				resultType = valueType
				resultPos = arm.Value.Position()
			} else if !types.Equal(resultType, valueType) {
				diag := report.NewError(
					arm.Value.Position(), report.TypeMismatch,
					"match arm has type `%s`, but previous arms have type `%s`", valueType, resultType,
				).WithHelp("make every match arm have the same type")
				if resultPos.Source != nil {
					diag.WithLabel(resultPos, "previous match arm has type `%s` here", resultType)
				}
				if help := typeMismatchHelp(resultType, valueType); help != "" {
					diag.WithHelp("%s", help)
				}
				a.reporter.Report(diag)
				armOK = false
			}
		}
		if !armOK {
			ok = false
		}

		a.finishScope(armScope)
		if pattern != nil {
			var armValue hir.Expr
			if value != nil {
				armValue = value
			}
			arms = append(arms, &hir.MatchArm{Pattern: pattern, Value: armValue})
		}
	}

	if patternsOK {
		witness, covered := matchCoverage(scrutineeType, arms)
		if !covered {
			detail := fmt.Sprintf("missing pattern `%s`", witness)
			a.reporter.Report(report.NewError(
				expr.Position(), report.NonExhaustiveMatch,
				"match expression is not exhaustive: %s", detail,
			).WithHelp("add an arm covering `%s` or a `_` wildcard", witness))
			ok = false
		}
	}
	if !ok {
		return nil, nil
	}
	if resultType == nil {
		resultType = types.NeverType
	}
	return &hir.MatchExpr{
		Pos:           expr.Position(),
		Scrutinee:     scrutinee,
		ScrutineeType: scrutineeType,
		Arms:          arms,
		Type:          resultType,
	}, resultType
}
