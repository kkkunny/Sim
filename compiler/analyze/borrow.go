package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func isBorrowPlaceSyntax(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.GroupExpr:
		return isBorrowPlaceSyntax(e.Value)
	case *ast.IdentExpr, *ast.FieldExpr, *ast.IndexExpr, *ast.DerefExpr:
		return true
	default:
		return false
	}
}

func unwrapGroupExpr(expr ast.Expr) ast.Expr {
	for {
		group, ok := expr.(*ast.GroupExpr)
		if !ok {
			return expr
		}
		expr = group.Value
	}
}

func (a *Analyzer) isNonPlaceValueName(name string) bool {
	if _, ok := a.consts[name]; ok {
		return true
	}
	if _, ok := a.globConsts[name]; ok {
		return true
	}
	if _, ok := a.functions[name]; ok {
		return true
	}
	if _, ok := a.globFunctions[name]; ok {
		return true
	}
	if _, ok := a.typeSymbols[name]; ok {
		return true
	}
	if _, ok := a.globTypes[name]; ok {
		return true
	}
	return name == "Ordering"
}

// placeRootsGlobal 报告 place 是否以全局变量为根（含字段/元素访问）。
func placeRootsGlobal(expr hir.Expr) bool {
	switch e := expr.(type) {
	case *hir.GlobalRef:
		return true
	case *hir.FieldExpr:
		return !e.AutoDeref && placeRootsGlobal(e.Base)
	case *hir.IndexExpr:
		return placeRootsGlobal(e.Base)
	default:
		return false
	}
}

func (a *Analyzer) rejectGlobalBorrow(pos reader.Position, value hir.Expr) bool {
	if !placeRootsGlobal(value) {
		return false
	}
	diag := report.NewError(
		pos, report.InvalidBorrowPlace,
		"global variables cannot be borrowed",
	).WithHelp("copy the global value into a local variable or access it directly")
	if ref, ok := value.(*hir.GlobalRef); ok && ref.Global != nil && ref.Global.NamePos.Source != nil {
		diag.WithLabel(ref.Global.NamePos, "global variable `%s` is declared here", ref.Global.Name)
	}
	a.reporter.Report(diag)
	return true
}

func (a *Analyzer) analyzeBorrow(expr *ast.BorrowExpr) (hir.Expr, types.Type) {
	if !isBorrowPlaceSyntax(expr.Value) {
		a.reporter.Report(report.NewError(
			expr.Value.Position(), report.InvalidBorrowPlace,
			"cannot borrow this expression as a place",
		).WithHelp("borrow a variable, field, array/tuple element, or dereference result"))
		return nil, nil
	}
	if id, ok := unwrapGroupExpr(expr.Value).(*ast.IdentExpr); ok {
		if _, exists := a.scope.lookup(id.Name.Text); !exists && a.isNonPlaceValueName(id.Name.Text) {
			a.reporter.Report(report.NewError(
				expr.Value.Position(), report.InvalidBorrowPlace,
				"`%s` is not a storage place and cannot be borrowed", id.Name.Text,
			).WithHelp("bind the value to a local variable first"))
			return nil, nil
		}
	}
	mark := a.reporter.Mark()
	target, targetType, _, ok := a.analyzePlace(expr.Value)
	if !ok || target == nil || targetType == nil {
		if !mark.Changed() {
			a.reporter.Report(report.NewError(
				expr.Value.Position(), report.InvalidBorrowPlace,
				"cannot borrow this expression as a place",
			).WithHelp("borrow a variable, field, array/tuple element, or dereference result"))
		}
		return nil, nil
	}
	if a.rejectGlobalBorrow(expr.Position(), target) {
		return nil, nil
	}

	if ref, ok := targetType.(*types.Ref); ok {
		if expr.Mutable && !ref.Mutable {
			a.reporter.Report(report.NewError(
				expr.Position(), report.ImmutableBorrow,
				"cannot mutably borrow through shared reference `%s`", targetType,
			).WithHelp("use a `&mut` reference to borrow mutably"))
			return nil, nil
		}
		if expr.Mutable {
			if _, isLocal := target.(*hir.LocalRef); !isLocal {
				info := a.placeMutability(target)
				if !info.mutable {
					a.reportImmutableBorrow(expr.Position(), targetType, info)
					return nil, nil
				}
			}
		}
		elem := ref.Elem
		deref := &hir.DerefExpr{Pos: target.Position(), Value: target, Type: elem, Mutable: ref.Mutable}
		resultType := &types.Ref{Elem: elem, Mutable: expr.Mutable}
		return &hir.BorrowExpr{Pos: expr.Position(), Value: deref, Type: resultType}, resultType
	}

	if expr.Mutable {
		info := a.placeMutability(target)
		if !info.mutable {
			a.reportImmutableBorrow(expr.Position(), targetType, info)
			return nil, nil
		}
	}
	resultType := &types.Ref{Elem: targetType, Mutable: expr.Mutable}
	return &hir.BorrowExpr{Pos: expr.Position(), Value: target, Type: resultType}, resultType
}

func (a *Analyzer) reportImmutableBorrow(pos reader.Position, targetType types.Type, info placeMutResult) {
	switch {
	case info.rootImmutable && info.root != nil:
		diag := report.NewError(
			pos, report.ImmutableBorrow,
			"cannot mutably borrow immutable variable `%s`", info.root.Name,
		)
		if info.root.Pos.Source != nil {
			diag.WithLabel(info.root.Pos, "`%s` is declared immutable here", info.root.Name)
			insertPos := reader.Position{Source: info.root.Pos.Source, Begin: info.root.Pos.Begin, End: info.root.Pos.Begin}
			diag.WithFix(insertPos, "mut ", "declare `%s` as mutable with `mut`", info.root.Name)
		}
		a.reporter.Report(diag)
	case info.immutableField != nil:
		field := info.immutableField
		diag := report.NewError(
			pos, report.ImmutableBorrow,
			"cannot mutably borrow immutable field `%s`", field.Name,
		)
		if field.Pos.Source != nil {
			diag.WithLabel(field.Pos, "field `%s` is declared immutable here", field.Name)
			insertPos := reader.Position{Source: field.Pos.Source, Begin: field.Pos.Begin, End: field.Pos.Begin}
			diag.WithFix(insertPos, "mut ", "declare field `%s` as mutable with `mut`", field.Name)
		}
		a.reporter.Report(diag)
	case info.sharedRef:
		a.reporter.Report(report.NewError(
			pos, report.ImmutableBorrow,
			"cannot mutably borrow through shared reference `%s`", targetType,
		).WithHelp("use a `&mut` reference to borrow mutably"))
	default:
		a.reporter.Report(report.NewError(
			pos, report.ImmutableBorrow,
			"cannot mutably borrow this place",
		).WithHelp("borrow a mutable binding or a mutable field"))
	}
}

func (a *Analyzer) analyzeDerefExpr(expr *ast.DerefExpr) (hir.Expr, types.Type) {
	value, valueType := a.analyzeExpr(expr.Value, nil)
	if value == nil || valueType == nil {
		return nil, nil
	}
	ref, ok := valueType.(*types.Ref)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Position(), report.InvalidDeref,
			"cannot dereference value of type `%s`", valueType,
		).WithHelp("`*` can only be applied to `&T` or `&mut T`"))
		return nil, nil
	}
	return &hir.DerefExpr{
		Pos:     expr.Position(),
		Value:   value,
		Type:    ref.Elem,
		Mutable: ref.Mutable,
	}, ref.Elem
}
