package analyze

import (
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
		a.reporter.Error(sym.decl.Type.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type")
		declared = nil
	}
	sym.hir.Type = declared
	if declared == nil {
		sym.state = constFailed
		return false
	}
	if sym.decl.Value == nil {
		a.reporter.Error(sym.decl.Name.Pos, report.MissingConstInitializer,
			"constant %q requires an initializer", sym.hir.Name)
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
		a.reporter.Error(sym.hir.NamePos, report.ConstEvalError,
			"cyclic constant definition %q", sym.hir.Name)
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
	expr, actual := a.analyzeExpr(sym.decl.Value, sym.hir.Type)
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		sym.state = constFailed
		return false
	}
	if !types.Equal(actual, sym.hir.Type) {
		if !mark.Changed() {
			a.reporter.Error(sym.decl.Value.Position(), report.TypeMismatch,
				"constant %q has type %s, want %s", sym.hir.Name, actual, sym.hir.Type)
		}
		sym.state = constFailed
		return false
	}
	value, err := consteval.Eval(expr)
	if err != nil {
		a.reporter.Error(expr.Position(), report.ConstEvalError,
			"cannot evaluate constant %q: %v", sym.hir.Name, err)
		sym.state = constFailed
		return false
	}
	sym.hir.Value = value
	sym.state = constDone
	return true
}
