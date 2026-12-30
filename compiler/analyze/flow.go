package analyze

import "github.com/kkkunny/Sim/compiler/hir"

type flowInfo struct {
	canFallthrough bool
	canBreak       bool
}

func seqFlow(a, b flowInfo) flowInfo {
	if !a.canFallthrough {
		return a
	}
	return flowInfo{
		canFallthrough: b.canFallthrough,
		canBreak:       a.canBreak || b.canBreak,
	}
}

func blockFlow(block *hir.Block) flowInfo {
	cur := flowInfo{canFallthrough: true}
	for _, stmt := range block.Stmts {
		if !cur.canFallthrough {
			break
		}
		cur = seqFlow(cur, stmtFlow(stmt))
	}
	return cur
}

func stmtFlow(stmt hir.Stmt) flowInfo {
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		return blockFlow(s.Block)
	case *hir.ReturnStmt:
		return flowInfo{}
	case *hir.BreakStmt:
		_ = exprFlow(s.Value)
		return flowInfo{canFallthrough: false, canBreak: true}
	case *hir.ContinueStmt:
		return flowInfo{}
	case *hir.LetStmt:
		if s.Init == nil {
			return flowInfo{canFallthrough: true}
		}
		return exprFlow(s.Init)
	case *hir.DiscardStmt:
		if s.Value == nil {
			return flowInfo{canFallthrough: true}
		}
		return exprFlow(s.Value)
	case *hir.ExprStmt:
		return exprFlow(s.Value)
	default:
		return flowInfo{canFallthrough: true}
	}
}

func exprFlow(expr hir.Expr) flowInfo {
	switch e := expr.(type) {
	case nil:
		return flowInfo{canFallthrough: true}
	case *hir.IntLit, *hir.FloatLit, *hir.BoolLit, *hir.StrLit, *hir.ConstRef, *hir.GlobalRef,
		*hir.LocalRef, *hir.FunctionValueExpr, *hir.FnExpr, *hir.CaptureRef:
		return flowInfo{canFallthrough: true}
	case *hir.BlockExpr:
		return blockFlow(e.Block)
	case *hir.IfExpr:
		cond := exprFlow(e.Cond)
		if !cond.canFallthrough {
			return flowInfo{canBreak: cond.canBreak}
		}
		thenFlow := blockFlow(e.Then)
		elseFlow := flowInfo{canFallthrough: true}
		if e.Else != nil {
			elseFlow = exprFlow(e.Else)
		}
		return flowInfo{
			canFallthrough: thenFlow.canFallthrough || elseFlow.canFallthrough,
			canBreak:       cond.canBreak || thenFlow.canBreak || elseFlow.canBreak,
		}
	case *hir.ForExpr:
		if !e.Infinite {
			cond := exprFlow(e.Cond)
			return flowInfo{canFallthrough: cond.canFallthrough, canBreak: cond.canBreak}
		}
		body := blockFlow(e.Body)
		return flowInfo{canFallthrough: body.canBreak}
	case *hir.MatchExpr:
		scrutinee := exprFlow(e.Scrutinee)
		if !scrutinee.canFallthrough {
			return scrutinee
		}
		if len(e.Arms) == 0 {
			return flowInfo{canBreak: scrutinee.canBreak}
		}
		result := flowInfo{canBreak: scrutinee.canBreak}
		for _, arm := range e.Arms {
			flow := exprFlow(arm.Value)
			if flow.canFallthrough {
				result.canFallthrough = true
			}
			if flow.canBreak {
				result.canBreak = true
			}
		}
		return result
	case *hir.CallExpr:
		cur := flowInfo{canFallthrough: true}
		if e.CalleeValue != nil {
			cur = seqFlow(cur, exprFlow(e.CalleeValue))
		}
		for _, arg := range e.Args {
			cur = seqFlow(cur, exprFlow(arg))
		}
		return cur
	case *hir.AssignExpr:
		// 赋值先求值右值，再求值目标 place（含下标等子表达式）。
		return seqFlow(exprFlow(e.Value), exprFlow(e.Target))
	case *hir.LogicalExpr:
		return seqFlow(exprFlow(e.Left), exprFlow(e.Right))
	case *hir.BinaryExpr:
		return seqFlow(exprFlow(e.Left), exprFlow(e.Right))
	case *hir.UnaryExpr:
		return exprFlow(e.Operand)
	case *hir.CastExpr:
		return exprFlow(e.Value)
	case *hir.TupleLit:
		cur := flowInfo{canFallthrough: true}
		for _, elem := range e.Elems {
			cur = seqFlow(cur, exprFlow(elem))
		}
		return cur
	case *hir.ArrayLit:
		cur := flowInfo{canFallthrough: true}
		for _, elem := range e.Elems {
			cur = seqFlow(cur, exprFlow(elem))
		}
		return cur
	case *hir.StructLit:
		cur := flowInfo{canFallthrough: true}
		for _, idx := range structEvalOrder(e) {
			cur = seqFlow(cur, exprFlow(e.Fields[idx]))
		}
		return cur
	case *hir.EnumLit:
		return exprFlow(e.Payload)
	case *hir.FieldExpr:
		return exprFlow(e.Base)
	case *hir.BorrowExpr:
		return exprFlow(e.Value)
	case *hir.DerefExpr:
		return exprFlow(e.Value)
	case *hir.IndexExpr:
		cur := seqFlow(exprFlow(e.Base), exprFlow(e.Index))
		return cur
	default:
		return flowInfo{canFallthrough: true}
	}
}

const maxAnalysisLoopIterations = 4096

// structEvalOrder 返回 struct 字面量字段的求值下标顺序。
// HIR StructLit.Fields 始终按声明布局顺序保存，EvalOrder 为空时退化为声明顺序。
func structEvalOrder(e *hir.StructLit) []int {
	if e == nil {
		return nil
	}
	if len(e.EvalOrder) == len(e.Fields) {
		return e.EvalOrder
	}
	order := make([]int, len(e.Fields))
	for i := range order {
		order[i] = i
	}
	return order
}

// unwrapPlaceRoot 沿字段/下标投影回溯 place 根表达式；自动解引用字段不穿透引用，
// 返回 nil 表示根为引用背后的外部位置而非直接局部/捕获/全局绑定。
func unwrapPlaceRoot(expr hir.Expr) hir.Expr {
	for expr != nil {
		switch e := expr.(type) {
		case *hir.FieldExpr:
			if e.AutoDeref {
				return nil
			}
			expr = e.Base
		case *hir.IndexExpr:
			expr = e.Base
		default:
			return expr
		}
	}
	return nil
}

// forEachLoopBreakValue 只遍历直接属于给定循环体的 break 值，不进入嵌套循环体。
// 循环条件属于外层语境（for 条件在进入循环前求值），因此条件中的 break 仍归属于外层。
func forEachLoopBreakValue(block *hir.Block, visit func(hir.Expr)) {
	if block == nil || visit == nil {
		return
	}
	var walkExpr func(hir.Expr)
	var walkBlock func(*hir.Block)
	var walkStmt func(hir.Stmt)
	walkBlock = func(b *hir.Block) {
		if b == nil {
			return
		}
		for _, stmt := range b.Stmts {
			walkStmt(stmt)
		}
	}
	walkStmt = func(stmt hir.Stmt) {
		switch s := stmt.(type) {
		case *hir.BlockStmt:
			walkBlock(s.Block)
		case *hir.LetStmt:
			walkExpr(s.Init)
		case *hir.DiscardStmt:
			walkExpr(s.Value)
		case *hir.ExprStmt:
			walkExpr(s.Value)
		case *hir.ReturnStmt:
			walkExpr(s.Value)
		case *hir.BreakStmt:
			if s.Value != nil {
				visit(s.Value)
				walkExpr(s.Value)
			}
		}
	}
	walkExpr = func(expr hir.Expr) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *hir.BlockExpr:
			walkBlock(e.Block)
		case *hir.IfExpr:
			walkExpr(e.Cond)
			walkBlock(e.Then)
			walkExpr(e.Else)
		case *hir.ForExpr:
			// break 在循环条件里仍属于外层循环；循环体中的 break 属于内层。
			if !e.Infinite {
				walkExpr(e.Cond)
			}
		case *hir.MatchExpr:
			walkExpr(e.Scrutinee)
			for _, arm := range e.Arms {
				walkExpr(arm.Value)
			}
		case *hir.CallExpr:
			walkExpr(e.CalleeValue)
			for _, arg := range e.Args {
				walkExpr(arg)
			}
		case *hir.AssignExpr:
			walkExpr(e.Value)
			walkExpr(e.Target)
		case *hir.BinaryExpr:
			walkExpr(e.Left)
			walkExpr(e.Right)
		case *hir.LogicalExpr:
			walkExpr(e.Left)
			walkExpr(e.Right)
		case *hir.UnaryExpr:
			walkExpr(e.Operand)
		case *hir.CastExpr:
			walkExpr(e.Value)
		case *hir.TupleLit:
			for _, elem := range e.Elems {
				walkExpr(elem)
			}
		case *hir.ArrayLit:
			for _, elem := range e.Elems {
				walkExpr(elem)
			}
		case *hir.StructLit:
			for _, idx := range structEvalOrder(e) {
				walkExpr(e.Fields[idx])
			}
		case *hir.EnumLit:
			walkExpr(e.Payload)
		case *hir.FieldExpr:
			walkExpr(e.Base)
		case *hir.BorrowExpr:
			walkExpr(e.Value)
		case *hir.DerefExpr:
			walkExpr(e.Value)
		case *hir.IndexExpr:
			walkExpr(e.Base)
			walkExpr(e.Index)
		}
	}
	walkBlock(block)
}

// forEachPatternBindingLocal 访问模式树中的全部绑定局部。
func forEachPatternBindingLocal(pattern hir.Pattern, visit func(*hir.Local)) {
	if pattern == nil || visit == nil {
		return
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		if p.Local != nil {
			visit(p.Local)
		}
	case *hir.TuplePattern:
		for _, elem := range p.Elems {
			forEachPatternBindingLocal(elem, visit)
		}
	case *hir.VariantPattern:
		forEachPatternBindingLocal(p.Payload, visit)
	}
}
