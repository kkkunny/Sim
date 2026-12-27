package analyze

import (
	"math"
	"strconv"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Analyzer struct {
	reporter *report.Reporter
	scope    *localScope
}

func New(reporter *report.Reporter) *Analyzer {
	return &Analyzer{reporter: reporter}
}

func (a *Analyzer) Analyze(file *ast.File) *hir.Package {
	pkg := &hir.Package{}
	defined := make(map[string]bool)
	hasMain := false

	for _, decl := range file.Decls {
		name := decl.Name.Text
		if defined[name] {
			a.reporter.Error(decl.Name.Pos, report.DuplicateFunction,
				"function %q is already defined", name)
			continue
		}
		defined[name] = true
		if name == "main" {
			hasMain = true
		}
		pkg.Functions = append(pkg.Functions, &hir.Function{
			Name:    name,
			NamePos: decl.Name.Pos,
			Pos:     decl.Position(),
			Body:    a.analyzeFunctionBody(decl.Body),
		})
	}

	if !hasMain {
		a.reporter.Error(file.EOF.Pos, report.MissingMain, "program has no 'main' function")
	}
	return pkg
}

func (a *Analyzer) analyzeFunctionBody(block *ast.Block) *hir.Block {
	scope := newLocalScope(nil)
	return a.analyzeBlock(block, scope)
}

func (a *Analyzer) analyzeBlock(block *ast.Block, scope *localScope) *hir.Block {
	prev := a.scope
	a.scope = scope
	defer func() { a.scope = prev }()

	result := &hir.Block{Pos: block.Position()}
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ast.BlockStmt:
			childScope := newLocalScope(scope)
			result.Stmts = append(result.Stmts, &hir.BlockStmt{
				Block: a.analyzeBlock(s.Block, childScope),
			})
		case *ast.LetStmt:
			if let := a.analyzeLet(s, scope); let != nil {
				result.Stmts = append(result.Stmts, let)
			}
		case *ast.ExprStmt:
			value, _ := a.analyzeExpr(s.Value, nil)
			if value != nil {
				result.Stmts = append(result.Stmts, &hir.ExprStmt{Value: value, Pos: s.Position()})
			}
		}
	}
	a.finishScope(scope)
	return result
}

func (a *Analyzer) finishScope(scope *localScope) {
	for _, b := range scope.order {
		if !b.exempt && !b.local.Used {
			a.reporter.Error(b.local.Pos, report.UnusedLocal,
				"local variable %q is never used", b.local.Name)
		}
	}
}

func (a *Analyzer) analyzeLet(stmt *ast.LetStmt, scope *localScope) *hir.LetStmt {
	errorCount := len(a.reporter.Diagnostics())

	var declared types.Type
	hasAnnotation := stmt.Type != nil
	if hasAnnotation {
		declared = a.resolveType(stmt.Type.Name)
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

	b := &binding{local: local, exempt: len(a.reporter.Diagnostics()) > errorCount}
	scope.bindings[local.Name] = b
	scope.order = append(scope.order, b)
	return &hir.LetStmt{Local: local, Init: init, Pos: stmt.Position()}
}

func (a *Analyzer) resolveType(name token.Token) types.Type {
	t, ok := types.Builtin(name.Text)
	if !ok {
		a.reporter.Error(name.Pos, report.UnknownType, "unknown type %q", name.Text)
		return nil
	}
	return t
}

func zeroExpr(t types.Type, pos reader.Position) hir.Expr {
	switch t := t.(type) {
	case types.Bool:
		return &hir.BoolLit{Pos: pos, Value: false}
	case types.Int:
		return &hir.IntLit{Pos: pos, Type: t, Value: 0}
	default:
		panic("zero value requested for a type without a zero value")
	}
}

func (a *Analyzer) analyzeExpr(expr ast.Expr, expected types.Type) (hir.Expr, types.Type) {
	var result hir.Expr
	var actual types.Type

	switch e := expr.(type) {
	case *ast.IntegerLit:
		target := types.I64
		if intType, ok := expected.(types.Int); ok {
			target = intType
		}
		value, ok := integerLiteralValue(e.Value.Text, target)
		if !ok {
			a.reporter.Error(e.Value.Pos, report.IntegerLiteralOutOfRange,
				"integer literal %q does not fit in %s", e.Value.Text, target)
		}
		result = &hir.IntLit{Pos: e.Position(), Type: target, Value: value}
		actual = target
	case *ast.BoolLit:
		result = &hir.BoolLit{Pos: e.Position(), Value: e.Value.Kind == token.True}
		actual = types.BoolType
	case *ast.IdentExpr:
		b, ok := a.scope.lookup(e.Name.Text)
		if !ok {
			a.reporter.Error(e.Name.Pos, report.UnknownIdentifier,
				"unknown identifier %q", e.Name.Text)
			return nil, nil
		}
		b.local.Used = true
		result = &hir.LocalRef{Pos: e.Position(), Local: b.local}
		actual = b.local.Type
	case *ast.AssignExpr:
		target := a.analyzeAssignTarget(e.Target)
		var rhsExpected types.Type
		if target != nil {
			rhsExpected = target.Type
		}
		value, _ := a.analyzeExpr(e.Value, rhsExpected)
		result = &hir.AssignExpr{Pos: e.Position(), Target: target, Value: value}
		actual = types.UnitType
	}

	if expected != nil && actual != nil && !types.Equal(actual, expected) {
		a.reporter.Error(expr.Position(), report.TypeMismatch,
			"expected type %s, found %s", expected, actual)
	}
	return result, actual
}

func (a *Analyzer) analyzeAssignTarget(expr ast.Expr) *hir.Local {
	ident, ok := expr.(*ast.IdentExpr)
	if !ok {
		a.reporter.Error(expr.Position(), report.InvalidAssignmentTarget,
			"left side of assignment is not assignable")
		return nil
	}
	b, ok := a.scope.lookup(ident.Name.Text)
	if !ok {
		a.reporter.Error(ident.Name.Pos, report.UnknownIdentifier,
			"unknown identifier %q", ident.Name.Text)
		return nil
	}
	b.local.Used = true
	if !b.local.Mutable {
		a.reporter.Error(ident.Position(), report.ImmutableAssignment,
			"cannot assign to immutable variable %q", b.local.Name)
	}
	return b.local
}

func integerLiteralValue(text string, target types.Int) (uint64, bool) {
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, false
	}
	if target.Signed {
		var maxValue uint64
		if target.Bits == 64 {
			maxValue = math.MaxInt64
		} else {
			maxValue = (uint64(1) << (target.Bits - 1)) - 1
		}
		if value > maxValue {
			return 0, false
		}
	} else if target.Bits < 64 {
		maxValue := (uint64(1) << target.Bits) - 1
		if value > maxValue {
			return 0, false
		}
	}
	return value, true
}
