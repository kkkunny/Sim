package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) finishScope(scope *localScope) {
	for _, b := range scope.order {
		if !b.exempt && !b.local.Used {
			a.reporter.Error(b.local.Pos, report.UnusedLocal,
				"local variable %q is never used", b.local.Name)
		}
	}
}

func (a *Analyzer) analyzeLet(stmt *ast.LetStmt, scope *localScope) *hir.LetStmt {
	mark := a.reporter.Mark()

	var declared types.Type
	hasAnnotation := stmt.Type != nil
	if hasAnnotation {
		declared = a.resolveTypeExpr(stmt.Type)
		if declared != nil && types.Equal(declared, types.UnitType) {
			a.reporter.Error(stmt.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type")
			return nil
		}
	}

	var init hir.Expr
	var initType types.Type
	if stmt.Value != nil {
		init, initType = a.analyzeExpr(stmt.Value, declared)
	}

	if hasAnnotation && declared == nil {
		return nil
	}
	if !hasAnnotation {
		if initType == nil {
			return nil
		}
		if types.Equal(initType, types.UnitType) {
			a.reporter.Error(stmt.Value.Position(), report.UnitNotStorable,
				"unit value cannot be stored in a local binding")
			return nil
		}
		declared = initType
	}
	if stmt.Value == nil {
		if !types.HasZero(declared) {
			a.reporter.Error(stmt.Type.Position(), report.MissingZeroValue,
				"type %s has no zero value; provide an initializer", declared)
			return nil
		}
		init = zeroExpr(declared, stmt.Name.Pos)
	}

	local := &hir.Local{
		Name:    stmt.Name.Text,
		Pos:     stmt.Name.Pos,
		Type:    declared,
		Mutable: stmt.Mut,
	}
	if existing, exists := scope.bindings[local.Name]; exists {
		a.reporter.Error(stmt.Name.Pos, report.DuplicateLocal,
			"local variable %q is already defined in this scope", local.Name)
		existing.exempt = true
		return nil
	}

	b := &binding{local: local, exempt: mark.Changed()}
	scope.bindings[local.Name] = b
	scope.order = append(scope.order, b)
	return &hir.LetStmt{Local: local, Init: init, Pos: stmt.Position()}
}

func zeroExpr(t types.Type, pos reader.Position) hir.Expr {
	if n, ok := t.(*types.Nominal); ok {
		if st, ok := n.Underlying.(*types.Struct); ok {
			fields := make([]hir.Expr, len(st.Fields))
			for i, field := range st.Fields {
				fields[i] = zeroExpr(field.Type, pos)
			}
			return &hir.StructLit{Pos: pos, Fields: fields, Type: t}
		}
		return zeroExpr(n.Underlying, pos)
	}
	switch t := t.(type) {
	case *types.Struct:
		fields := make([]hir.Expr, len(t.Fields))
		for i, field := range t.Fields {
			fields[i] = zeroExpr(field.Type, pos)
		}
		return &hir.StructLit{Pos: pos, Fields: fields, Type: t}
	case *types.Array:
		elems := make([]hir.Expr, t.Length)
		for i := range elems {
			elems[i] = zeroExpr(t.Elem, pos)
		}
		return &hir.ArrayLit{Pos: pos, Elems: elems, Type: t}
	case *types.Tuple:
		elems := make([]hir.Expr, len(t.Elems))
		for i, elem := range t.Elems {
			elems[i] = zeroExpr(elem, pos)
		}
		return &hir.TupleLit{Pos: pos, Elems: elems, Type: t}
	case types.Bool:
		return &hir.BoolLit{Pos: pos, Value: false}
	case types.Int:
		return &hir.IntLit{Pos: pos, Type: t, Value: 0}
	case types.Float:
		return &hir.FloatLit{Pos: pos, Type: t, Value: 0}
	case types.Str:
		return &hir.StrLit{Pos: pos, Type: t, Value: ""}
	default:
		panic("zero value requested for a type without a zero value")
	}
}

func (a *Analyzer) analyzeAssignTarget(expr ast.Expr) (hir.Expr, types.Type) {
	for {
		group, ok := expr.(*ast.GroupExpr)
		if !ok {
			break
		}
		expr = group.Value
	}
	mark := a.reporter.Mark()
	target, typ, root, ok := a.analyzePlace(expr)
	if !ok {
		if !mark.Changed() {
			a.reporter.Error(expr.Position(), report.InvalidAssignmentTarget,
				"left side of assignment is not assignable")
		}
		return nil, nil
	}
	if root != nil && !root.Mutable {
		a.reporter.Error(expr.Position(), report.ImmutableAssignment,
			"cannot assign to immutable variable %q", root.Name)
	}
	return target, typ
}
