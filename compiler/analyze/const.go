package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

type constState uint8

const (
	constUnvisited constState = iota
	constEvaluating
	constDone
	constFailed
)

type constSymbol struct {
	decl         *ast.ConstDecl
	hir          *hir.Const
	attrs        declAttrInfo
	state        constState
	typeResolved bool
}

func (a *Analyzer) resolveConstType(sym *constSymbol) bool {
	if sym.typeResolved {
		return sym.hir.Type != nil && sym.state != constFailed
	}
	sym.typeResolved = true
	declared := a.resolveTypeExpr(sym.decl.Type)
	if declared != nil && types.Equal(declared, types.UnitType) {
		a.reporter.Report(report.NewError(
			sym.decl.Type.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type",
		).WithHelp("give the constant a value type instead of `unit`"))
		declared = nil
	}
	sym.hir.Type = declared
	if declared == nil {
		sym.state = constFailed
		return false
	}
	if sym.decl.Value == nil {
		if sym.attrs.importPresent {
			// @import 常量是外部全局绑定，无初始化器。
			sym.state = constDone
			return true
		}
		a.reporter.Report(report.NewError(
			sym.decl.Name.Pos, report.MissingConstInitializer,
			"constant `%s` requires an initializer", sym.hir.Name,
		).WithHelp("add `= value` to the constant declaration"))
		sym.state = constFailed
		return false
	}
	return true
}

func (a *Analyzer) resolveConst(sym *constSymbol) bool {
	switch sym.state {
	case constDone:
		return true
	case constFailed:
		return false
	case constEvaluating:
		a.reporter.Report(report.NewError(
			sym.hir.NamePos, report.ConstEvalError,
			"cyclic constant definition `%s`", sym.hir.Name,
		).WithHelp("break the cycle so the constant can be evaluated"))
		sym.state = constFailed
		return false
	}
	if !sym.typeResolved {
		if !a.resolveConstType(sym) {
			return false
		}
	}
	if sym.decl.Value == nil || sym.hir.Type == nil || sym.state == constFailed {
		sym.state = constFailed
		return false
	}
	mark := a.reporter.Mark()
	sym.state = constEvaluating
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	expr, actual := a.analyzeExprWith(sym.decl.Value, expectation{
		typ:    sym.hir.Type,
		pos:    sym.decl.Type.Position(),
		reason: fmt.Sprintf("constant `%s` is declared with type `%s` here", sym.hir.Name, sym.hir.Type),
	})
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		sym.state = constFailed
		return false
	}
	if !types.Equal(actual, sym.hir.Type) {
		if !mark.Changed() {
			diag := report.NewError(
				sym.decl.Value.Position(), report.TypeMismatch,
				"constant `%s` has type `%s`, expected `%s`", sym.hir.Name, actual, sym.hir.Type,
			).WithLabel(sym.decl.Type.Position(), "constant type is declared here")
			if help := typeMismatchHelp(sym.hir.Type, actual); help != "" {
				diag.WithHelp("%s", help)
			}
			a.reporter.Report(diag)
		}
		sym.state = constFailed
		return false
	}
	value, err := consteval.Eval(expr)
	if err != nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"cannot evaluate constant `%s`: %v", sym.hir.Name, err,
		))
		sym.state = constFailed
		return false
	}
	sym.hir.Value = value
	sym.state = constDone
	return true
}
