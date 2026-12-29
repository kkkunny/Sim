package analyze

import "github.com/kkkunny/Sim/compiler/hir"

type lexicalScopes struct {
	locals  map[*hir.Local]int
	parents map[int]int
	next    int
}

func collectLexicalScopes(fn *hir.Function) *lexicalScopes {
	ls := &lexicalScopes{
		locals:  make(map[*hir.Local]int),
		parents: make(map[int]int),
	}
	if fn == nil {
		return ls
	}
	root := ls.newScope(-1)
	for _, param := range fn.Params {
		if param != nil && param.Local != nil {
			ls.locals[param.Local] = root
		}
	}
	ls.block(fn.Body, root)
	return ls
}

func (ls *lexicalScopes) newScope(parent int) int {
	ls.next++
	ls.parents[ls.next] = parent
	return ls.next
}

func (ls *lexicalScopes) contains(outer, inner int) bool {
	for cur := inner; cur != -1 && cur != 0; cur = ls.parents[cur] {
		if cur == outer {
			return true
		}
		if next := ls.parents[cur]; next == cur {
			break
		}
	}
	return false
}

func (ls *lexicalScopes) block(block *hir.Block, scope int) {
	if block == nil {
		return
	}
	for _, stmt := range block.Stmts {
		ls.stmt(stmt, scope)
	}
}

func (ls *lexicalScopes) stmt(stmt hir.Stmt, scope int) {
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		child := ls.newScope(scope)
		ls.block(s.Block, child)
	case *hir.LetStmt:
		ls.expr(s.Init, scope)
		if s.Local != nil {
			ls.locals[s.Local] = scope
		}
	case *hir.DiscardStmt:
		ls.expr(s.Value, scope)
	case *hir.ExprStmt:
		ls.expr(s.Value, scope)
	case *hir.ReturnStmt:
		ls.expr(s.Value, scope)
	case *hir.BreakStmt:
		ls.expr(s.Value, scope)
	case *hir.ContinueStmt:
	case *hir.DropStmt:
	}
}

func (ls *lexicalScopes) expr(expr hir.Expr, scope int) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *hir.BlockExpr:
		child := ls.newScope(scope)
		ls.block(e.Block, child)
	case *hir.IfExpr:
		ls.expr(e.Cond, scope)
		thenScope := ls.newScope(scope)
		ls.block(e.Then, thenScope)
		ls.expr(e.Else, scope)
	case *hir.ForExpr:
		ls.expr(e.Cond, scope)
		bodyScope := ls.newScope(scope)
		ls.block(e.Body, bodyScope)
	case *hir.MatchExpr:
		ls.expr(e.Scrutinee, scope)
		for _, arm := range e.Arms {
			armScope := ls.newScope(scope)
			collectScopedPatternLocals(arm.Pattern, armScope, ls)
			ls.expr(arm.Value, armScope)
		}
	case *hir.CallExpr:
		ls.expr(e.CalleeValue, scope)
		for _, arg := range e.Args {
			ls.expr(arg, scope)
		}
	case *hir.AssignExpr:
		ls.expr(e.Target, scope)
		ls.expr(e.Value, scope)
	case *hir.BinaryExpr:
		ls.expr(e.Left, scope)
		ls.expr(e.Right, scope)
	case *hir.LogicalExpr:
		ls.expr(e.Left, scope)
		ls.expr(e.Right, scope)
	case *hir.UnaryExpr:
		ls.expr(e.Operand, scope)
	case *hir.CastExpr:
		ls.expr(e.Value, scope)
	case *hir.TupleLit:
		for _, elem := range e.Elems {
			ls.expr(elem, scope)
		}
	case *hir.ArrayLit:
		for _, elem := range e.Elems {
			ls.expr(elem, scope)
		}
	case *hir.StructLit:
		for _, field := range e.Fields {
			ls.expr(field, scope)
		}
	case *hir.EnumLit:
		ls.expr(e.Payload, scope)
	case *hir.FieldExpr:
		ls.expr(e.Base, scope)
	case *hir.BorrowExpr:
		ls.expr(e.Value, scope)
	case *hir.DerefExpr:
		ls.expr(e.Value, scope)
	case *hir.IndexExpr:
		ls.expr(e.Base, scope)
		ls.expr(e.Index, scope)
	}
}

func collectScopedPatternLocals(pattern hir.Pattern, scope int, ls *lexicalScopes) {
	if pattern == nil {
		return
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		if p.Local != nil {
			ls.locals[p.Local] = scope
		}
	case *hir.TuplePattern:
		for _, elem := range p.Elems {
			collectScopedPatternLocals(elem, scope, ls)
		}
	case *hir.VariantPattern:
		collectScopedPatternLocals(p.Payload, scope, ls)
	}
}
