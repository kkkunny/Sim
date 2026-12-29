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
		return flowInfo{canBreak: true}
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
	case *hir.DropStmt:
		return flowInfo{canFallthrough: true}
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
		return exprFlow(e.Value)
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
		for _, field := range e.Fields {
			cur = seqFlow(cur, exprFlow(field))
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
