package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

type globalSymbol struct {
	decl     *ast.LetDecl
	hir      *hir.Global
	attrs    declAttrInfo
	resolved bool
	failed   bool
}

func (a *Analyzer) resolveGlobal(sym *globalSymbol) bool {
	if sym == nil {
		return false
	}
	if sym.resolved {
		return true
	}
	if sym.failed {
		return false
	}
	if sym.attrs.importPresent && !sym.attrs.importValid {
		sym.failed = true
		return false
	}

	decl := sym.decl
	hasDeclaredType := decl.Type != nil
	var declared types.Type
	if hasDeclaredType {
		declared = a.resolveTypeExprAt(decl.Type, typePosForbidden)
		if declared == nil {
			sym.failed = true
			return false
		}
		if types.Equal(declared, types.UnitType) {
			a.reporter.Report(report.NewError(
				decl.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type",
			).WithHelp("give the global variable a value type instead of `unit`"))
			sym.failed = true
			return false
		}
		if !a.checkRuntimeType(decl.Type.Position(), declared, "a global variable") {
			sym.failed = true
			return false
		}
	}

	if sym.attrs.importPresent {
		if !hasDeclaredType || decl.Value != nil || decl.Mut {
			// 目标不合法已由 validateAttrs 报告。
			sym.failed = true
			return false
		}
		if !a.checkGlobalType(sym.hir, declared, decl.Type.Position()) {
			sym.failed = true
			return false
		}
		if !isABICompatibleGlobalType(a.typeCtx, declared) {
			a.reporter.Report(report.NewError(
				decl.Type.Position(), report.InvalidGlobalType,
				"external global variable `%s` has ABI-incompatible type `%s`", sym.hir.Name, declared,
			).WithHelp("external C globals must use a scalar integer, float, or bool type"))
			sym.failed = true
			return false
		}
		sym.hir.Type = declared
		sym.hir.External = true
		sym.hir.ImportSymbol = sym.attrs.importSymbol
		sym.resolved = true
		return true
	}

	if decl.Value == nil {
		if declared == nil {
			sym.failed = true
			return false
		}
		if !a.checkGlobalType(sym.hir, declared, decl.Type.Position()) {
			sym.failed = true
			return false
		}
		if !types.HasZero(declared) {
			a.reporter.Report(report.NewError(
				decl.Type.Position(), report.MissingZeroValue,
				"type `%s` has no zero value; provide an initializer for global variable `%s`", declared, sym.hir.Name,
			).WithHelp("initialize the global variable explicitly, for example `let %s: %s = ...`", decl.Name.Text, declared))
			sym.failed = true
			return false
		}
		sym.hir.Type = declared
		sym.resolved = true
		return true
	}

	expected := expectation{}
	if declared != nil {
		expected = expectation{
			typ:    declared,
			pos:    decl.Type.Position(),
			reason: fmt.Sprintf("global variable `%s` is declared with type `%s` here", sym.hir.Name, declared),
		}
	}
	mark := a.reporter.Mark()
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	expr, actual := a.analyzeExprWith(decl.Value, expected)
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		sym.failed = true
		return false
	}
	if declared == nil {
		declared = actual
	} else if !types.Equal(actual, declared) {
		if !mark.Changed() {
			diag := report.NewError(
				decl.Value.Position(), report.TypeMismatch,
				"global variable `%s` has type `%s`, expected `%s`", sym.hir.Name, actual, declared,
			).WithLabel(decl.Type.Position(), "global variable type is declared here")
			if help := typeMismatchHelp(declared, actual); help != "" {
				diag.WithHelp("%s", help)
			}
			a.reporter.Report(diag)
		}
		sym.failed = true
		return false
	}
	if types.Equal(declared, types.UnitType) {
		a.reporter.Report(report.NewError(
			decl.Value.Position(), report.UnitNotStorable,
			"unit value cannot be stored in a global variable",
		).WithHelp("initialize the global variable with an expression that has a value"))
		sym.failed = true
		return false
	}
	typePos := decl.Value.Position()
	if hasDeclaredType {
		typePos = decl.Type.Position()
	}
	if !a.checkRuntimeType(typePos, declared, "a global variable") {
		sym.failed = true
		return false
	}
	if !a.checkGlobalType(sym.hir, declared, typePos) {
		sym.failed = true
		return false
	}
	value, err := a.evalConst(expr)
	if err != nil {
		a.reportConstEvalError(expr.Position(), fmt.Sprintf("cannot evaluate initializer of global variable `%s`", sym.hir.Name), err)
		sym.failed = true
		return false
	}
	sym.hir.Type = declared
	sym.hir.HasInit = true
	sym.hir.Init = value
	sym.resolved = true
	return true
}

func (a *Analyzer) checkGlobalType(global *hir.Global, typ types.Type, pos reader.Position) bool {
	if !a.typeCtx.IsCopy(typ) {
		a.reporter.Report(report.NewError(
			pos, report.InvalidGlobalType,
			"global variable `%s` has non-Copy type `%s`", global.Name, typ,
		).WithHelp("global variables require a Copy type; use a local binding for owning values"))
		return false
	}
	return true
}

func isABICompatibleGlobalType(ctx *types.Context, t types.Type) bool {
	return isABIValueType(ctx, t)
}
