package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

// isRestrictedExpr 报告表达式是否产生受限值（引用或捕获了受限值的闭包）。
func (a *Analyzer) isRestrictedExpr(expr hir.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *hir.FnExpr:
		return e.Function != nil && e.Function.Restricted
	case *hir.LocalRef:
		return e.Local != nil && a.restrictedLocals[e.Local]
	case *hir.CaptureRef:
		return e.Capture != nil && e.Capture.ValueRestricted
	case *hir.CastExpr:
		return a.isRestrictedExpr(e.Value)
	case *hir.BlockExpr:
		return a.isRestrictedBlockValue(e.Block)
	case *hir.IfExpr:
		return a.isRestrictedBlockValue(e.Then) || a.isRestrictedExpr(e.Else)
	case *hir.MatchExpr:
		for _, arm := range e.Arms {
			if a.isRestrictedExpr(arm.Value) {
				return true
			}
		}
		return false
	case *hir.ForExpr:
		if !e.Infinite {
			return false
		}
		restricted := false
		forEachLoopBreakValue(e.Body, func(value hir.Expr) {
			if !restricted && a.isRestrictedExpr(value) {
				restricted = true
			}
		})
		return restricted
	default:
		return false
	}
}

func (a *Analyzer) isRestrictedBlockValue(block *hir.Block) bool {
	if block == nil {
		return false
	}
	for i := len(block.Stmts) - 1; i >= 0; i-- {
		switch s := block.Stmts[i].(type) {
		case *hir.ExprStmt:
			return a.isRestrictedExpr(s.Value)
		case *hir.BlockStmt:
			return a.isRestrictedBlockValue(s.Block)
		default:
			return false
		}
	}
	return false
}

func (a *Analyzer) reportRestrictedEscape(pos reader.Position, reason string) {
	if pos.Source == nil {
		pos = reader.Position{}
	}
	a.reporter.Report(reportReferenceEscape(pos, "restricted closure cannot %s", reason))
}

func reportReferenceEscape(pos reader.Position, format string, args ...any) *report.Diagnostic {
	return report.NewError(pos, report.ReferenceEscape, format, args...).
		WithHelp("a closure that captures a reference cannot escape the current function; use an owned value, an arena handle, or a scoped callback")
}
