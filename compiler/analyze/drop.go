package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// hasDropImpl 报告类型自身是否实现了编译器内建的 Drop trait。
func (a *Analyzer) hasDropImpl(t types.Type) bool {
	if t == nil {
		return false
	}
	for _, impl := range a.globalImpls {
		if impl != nil && isDropTrait(impl.Trait) && types.Equal(impl.SelfType, t) {
			return true
		}
	}
	return false
}

// needsDropType 递归判断类型是否拥有需要析构的部分：实现 Drop，或字段/负载/元素需要析构。
func (a *Analyzer) needsDropType(t types.Type) bool {
	return a.needsDropTypeVisiting(t, make(map[types.Type]bool))
}

func (a *Analyzer) needsDropTypeVisiting(t types.Type, visiting map[types.Type]bool) bool {
	if t == nil || visiting[t] {
		return false
	}
	visiting[t] = true
	defer delete(visiting, t)
	if a.hasDropImpl(t) {
		return true
	}
	switch t := t.(type) {
	case *types.Nominal:
		if t.Underlying == nil {
			return false
		}
		return a.needsDropTypeVisiting(t.Underlying, visiting)
	case *types.Struct:
		for _, field := range t.Fields {
			if a.needsDropTypeVisiting(field.Type, visiting) {
				return true
			}
		}
		return false
	case *types.Enum:
		for _, variant := range t.Variants {
			if variant.Type != nil && a.needsDropTypeVisiting(variant.Type, visiting) {
				return true
			}
		}
		return false
	case *types.Tuple:
		for _, elem := range t.Elems {
			if a.needsDropTypeVisiting(elem, visiting) {
				return true
			}
		}
		return false
	case *types.Array:
		return t.Length > 0 && a.needsDropTypeVisiting(t.Elem, visiting)
	case *types.Function:
		return true
	default:
		return false
	}
}

type dropScope struct {
	locals []*hir.Local
}

type dropInserter struct {
	needsDrop   func(types.Type) bool
	scopes      []*dropScope
	loopBases   []int
	tempCounter int
}

func (a *Analyzer) insertDrops(pkg *hir.Package) {
	if pkg == nil {
		return
	}
	seen := make(map[*hir.Function]bool)
	insert := func(fn *hir.Function) {
		if fn == nil || fn.Body == nil || seen[fn] {
			return
		}
		seen[fn] = true
		d := &dropInserter{needsDrop: a.needsDropType}
		d.function(fn)
	}
	for _, fn := range pkg.Functions {
		insert(fn)
	}
	for _, fn := range pkg.HiddenFunctions {
		insert(fn)
	}
}

func (d *dropInserter) function(fn *hir.Function) {
	root := &dropScope{}
	for _, param := range fn.Params {
		if param != nil && param.Local != nil {
			root.locals = append(root.locals, param.Local)
		}
	}
	d.scopes = []*dropScope{root}
	d.block(fn.Body, root)
}

func (d *dropInserter) block(block *hir.Block, existing *dropScope) {
	if block == nil {
		return
	}
	scope := existing
	if scope == nil {
		scope = &dropScope{}
		d.scopes = append(d.scopes, scope)
	}
	// 先遍历原有语句，末尾再追加本作用域的清理，避免把新插入的 DropStmt 当作用户语句。
	for _, stmt := range block.Stmts {
		d.stmt(stmt, scope)
	}
	// 块已经通过 return/break/continue 或无限循环终止时，末尾清理不可达；
	// 提前跳转的清理已挂在对应语句上，这里不再追加死代码。
	if blockFlow(block).canFallthrough {
		for _, drop := range d.dropStmtsForScope(scope) {
			block.Stmts = append(block.Stmts, drop)
		}
	}
	if existing == nil {
		d.scopes = d.scopes[:len(d.scopes)-1]
	}
}

func (d *dropInserter) dropStmtsForScope(scope *dropScope) []*hir.DropStmt {
	if scope == nil {
		return nil
	}
	var result []*hir.DropStmt
	for i := len(scope.locals) - 1; i >= 0; i-- {
		local := scope.locals[i]
		if local == nil || !d.needsDrop(local.Type) {
			continue
		}
		result = append(result, &hir.DropStmt{Local: local, Pos: local.Pos})
	}
	return result
}

func (d *dropInserter) cleanupFrom(base int) []*hir.DropStmt {
	if base < 0 {
		base = 0
	}
	var result []*hir.DropStmt
	for i := len(d.scopes) - 1; i >= base; i-- {
		result = append(result, d.dropStmtsForScope(d.scopes[i])...)
	}
	return result
}

func (d *dropInserter) stmt(stmt hir.Stmt, scope *dropScope) {
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		d.block(s.Block, nil)
	case *hir.LetStmt:
		d.expr(s.Init)
		if s.Local != nil {
			scope.locals = append(scope.locals, s.Local)
		}
	case *hir.DiscardStmt:
		d.expr(s.Value)
	case *hir.ExprStmt:
		d.expr(s.Value)
	case *hir.ReturnStmt:
		d.expr(s.Value)
		s.Cleanup = d.cleanupFrom(0)
	case *hir.BreakStmt:
		d.expr(s.Value)
		base := 0
		if len(d.loopBases) > 0 {
			base = d.loopBases[len(d.loopBases)-1]
		}
		s.Cleanup = d.cleanupFrom(base)
	case *hir.ContinueStmt:
		base := 0
		if len(d.loopBases) > 0 {
			base = d.loopBases[len(d.loopBases)-1]
		}
		s.Cleanup = d.cleanupFrom(base)
	case *hir.DropStmt:
	}
}

func (d *dropInserter) expr(expr hir.Expr) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *hir.BlockExpr:
		d.block(e.Block, nil)
	case *hir.IfExpr:
		d.expr(e.Cond)
		d.block(e.Then, nil)
		d.expr(e.Else)
	case *hir.ForExpr:
		d.expr(e.Cond)
		base := len(d.scopes)
		d.loopBases = append(d.loopBases, base)
		d.block(e.Body, nil)
		d.loopBases = d.loopBases[:len(d.loopBases)-1]
	case *hir.MatchExpr:
		d.expr(e.Scrutinee)
		tempScope := false
		if e.ScrutineeType != nil && d.needsDrop(e.ScrutineeType) && !isOwnedPlaceExpr(e.Scrutinee) {
			d.tempCounter++
			temp := &hir.Local{
				Name: fmt.Sprintf("$match$%d", d.tempCounter),
				Pos:  e.Pos,
				Type: e.ScrutineeType,
			}
			e.ScrutineeTemp = temp
			d.scopes = append(d.scopes, &dropScope{locals: []*hir.Local{temp}})
			tempScope = true
		}
		for _, arm := range e.Arms {
			scope := &dropScope{}
			collectPatternLocals(arm.Pattern, &scope.locals)
			d.scopes = append(d.scopes, scope)
			d.expr(arm.Value)
			arm.Cleanup = d.dropStmtsForScope(scope)
			d.scopes = d.scopes[:len(d.scopes)-1]
		}
		if tempScope {
			d.scopes = d.scopes[:len(d.scopes)-1]
		}
	case *hir.CallExpr:
		d.expr(e.CalleeValue)
		for _, arg := range e.Args {
			d.expr(arg)
		}
	case *hir.AssignExpr:
		d.expr(e.Target)
		d.expr(e.Value)
	case *hir.BinaryExpr:
		d.expr(e.Left)
		d.expr(e.Right)
	case *hir.LogicalExpr:
		d.expr(e.Left)
		d.expr(e.Right)
	case *hir.UnaryExpr:
		d.expr(e.Operand)
	case *hir.CastExpr:
		d.expr(e.Value)
	case *hir.TupleLit:
		for _, elem := range e.Elems {
			d.expr(elem)
		}
	case *hir.ArrayLit:
		for _, elem := range e.Elems {
			d.expr(elem)
		}
	case *hir.StructLit:
		for _, field := range e.Fields {
			d.expr(field)
		}
	case *hir.EnumLit:
		d.expr(e.Payload)
	case *hir.FieldExpr:
		d.expr(e.Base)
	case *hir.BorrowExpr:
		d.expr(e.Value)
	case *hir.DerefExpr:
		d.expr(e.Value)
	case *hir.IndexExpr:
		d.expr(e.Base)
		d.expr(e.Index)
	case *hir.GlobalRef:
	}
}

func collectPatternLocals(pattern hir.Pattern, out *[]*hir.Local) {
	if pattern == nil {
		return
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		if p.Local != nil {
			*out = append(*out, p.Local)
		}
	case *hir.TuplePattern:
		for _, elem := range p.Elems {
			collectPatternLocals(elem, out)
		}
	case *hir.VariantPattern:
		collectPatternLocals(p.Payload, out)
	}
}

// isOwnedPlaceExpr 报告表达式是否直接指向当前函数拥有的局部 place。
// 用于判断 match 的拥有型 scrutinee 是否需要额外临时局部保存所有权。
func isOwnedPlaceExpr(expr hir.Expr) bool {
	switch e := expr.(type) {
	case *hir.LocalRef:
		return e.Local != nil
	case *hir.FieldExpr:
		return !e.AutoDeref && isOwnedPlaceExpr(e.Base)
	case *hir.IndexExpr:
		return isOwnedPlaceExpr(e.Base)
	default:
		return false
	}
}
