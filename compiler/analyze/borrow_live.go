package analyze

import (
	"github.com/kkkunny/Sim/compiler/dataflow"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

type liveSet map[*hir.Local]bool

func newLiveSet() liveSet { return make(liveSet) }

func cloneLive(s liveSet) liveSet {
	out := make(liveSet, len(s))
	for k := range s {
		out[k] = true
	}
	return out
}

func liveAdd(s liveSet, local *hir.Local) {
	if local != nil {
		s[local] = true
	}
}

func liveUnion(a, b liveSet) liveSet {
	out := make(liveSet, len(a)+len(b))
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func liveRemove(s liveSet, local *hir.Local) {
	delete(s, local)
}

func liveEqual(a, b liveSet) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

type liveCtx struct {
	breakLive    liveSet
	continueLive liveSet
}

type liveChecker struct {
	stmtLiveOut map[hir.Stmt]liveSet
	stmtLiveIn  map[hir.Stmt]liveSet
	exprLiveOut map[hir.Expr]liveSet
	exprLiveIn  map[hir.Expr]liveSet
}

func newLiveChecker() *liveChecker {
	return &liveChecker{
		stmtLiveOut: make(map[hir.Stmt]liveSet),
		stmtLiveIn:  make(map[hir.Stmt]liveSet),
		exprLiveOut: make(map[hir.Expr]liveSet),
		exprLiveIn:  make(map[hir.Expr]liveSet),
	}
}

func isRefLocal(local *hir.Local) bool {
	if local == nil || local.Type == nil {
		return false
	}
	switch local.Type.(type) {
	case *types.Ref, *types.Function:
		return true
	default:
		return false
	}
}

func (lc *liveChecker) computeFunction(fn *hir.Function) {
	if fn == nil || fn.Body == nil {
		return
	}
	lc.stmtLiveOut = make(map[hir.Stmt]liveSet)
	lc.stmtLiveIn = make(map[hir.Stmt]liveSet)
	lc.exprLiveOut = make(map[hir.Expr]liveSet)
	lc.exprLiveIn = make(map[hir.Expr]liveSet)
	ctx := liveCtx{breakLive: newLiveSet(), continueLive: newLiveSet()}
	lc.block(fn.Body, newLiveSet(), ctx)
}

func (lc *liveChecker) recordExpr(expr hir.Expr, out liveSet) {
	if expr == nil {
		return
	}
	lc.exprLiveOut[expr] = cloneLive(out)
}

func (lc *liveChecker) recordStmt(stmt hir.Stmt, out liveSet) {
	if stmt == nil {
		return
	}
	lc.stmtLiveOut[stmt] = cloneLive(out)
}

func (lc *liveChecker) block(block *hir.Block, liveOut liveSet, ctx liveCtx) liveSet {
	if block == nil {
		return cloneLive(liveOut)
	}
	cur := cloneLive(liveOut)
	for i := len(block.Stmts) - 1; i >= 0; i-- {
		cur = lc.stmt(block.Stmts[i], cur, ctx)
	}
	return cur
}

func (lc *liveChecker) stmt(stmt hir.Stmt, liveOut liveSet, ctx liveCtx) liveSet {
	in := lc.stmtInner(stmt, liveOut, ctx)
	if stmt != nil {
		lc.stmtLiveIn[stmt] = cloneLive(in)
	}
	return in
}

func (lc *liveChecker) stmtInner(stmt hir.Stmt, liveOut liveSet, ctx liveCtx) liveSet {
	if stmt == nil {
		return cloneLive(liveOut)
	}
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		lc.recordStmt(stmt, liveOut)
		return lc.block(s.Block, liveOut, ctx)
	case *hir.LetStmt:
		lc.recordStmt(stmt, liveOut)
		out := cloneLive(liveOut)
		liveRemove(out, s.Local)
		if s.Init == nil {
			return out
		}
		return lc.expr(s.Init, out, ctx)
	case *hir.DiscardStmt:
		lc.recordStmt(stmt, liveOut)
		if s.Value == nil {
			return cloneLive(liveOut)
		}
		out := liveOut
		if !exprFlow(s.Value).canFallthrough {
			out = newLiveSet()
		}
		return lc.expr(s.Value, out, ctx)
	case *hir.ExprStmt:
		lc.recordStmt(stmt, liveOut)
		if s.Value == nil {
			return cloneLive(liveOut)
		}
		out := liveOut
		if !exprFlow(s.Value).canFallthrough {
			out = newLiveSet()
		}
		return lc.expr(s.Value, out, ctx)
	case *hir.ReturnStmt:
		lc.recordStmt(stmt, newLiveSet())
		if s.Value == nil {
			return newLiveSet()
		}
		return lc.expr(s.Value, newLiveSet(), ctx)
	case *hir.BreakStmt:
		out := cloneLive(ctx.breakLive)
		lc.recordStmt(stmt, out)
		if s.Value == nil {
			return out
		}
		return lc.expr(s.Value, out, ctx)
	case *hir.ContinueStmt:
		out := cloneLive(ctx.continueLive)
		lc.recordStmt(stmt, out)
		return out
	default:
		lc.recordStmt(stmt, liveOut)
		return cloneLive(liveOut)
	}
}

func (lc *liveChecker) expr(expr hir.Expr, liveOut liveSet, ctx liveCtx) liveSet {
	in := lc.exprInner(expr, liveOut, ctx)
	if expr != nil {
		lc.exprLiveIn[expr] = cloneLive(in)
	}
	return in
}

func (lc *liveChecker) exprInner(expr hir.Expr, liveOut liveSet, ctx liveCtx) liveSet {
	if expr == nil {
		return cloneLive(liveOut)
	}
	switch expr.(type) {
	case *hir.BlockExpr, *hir.IfExpr, *hir.MatchExpr, *hir.ForExpr:
		if !exprFlow(expr).canFallthrough {
			liveOut = newLiveSet()
		}
	}
	lc.recordExpr(expr, liveOut)
	switch e := expr.(type) {
	case *hir.IntLit, *hir.FloatLit, *hir.BoolLit, *hir.StrLit, *hir.ConstRef, *hir.GlobalRef,
		*hir.FunctionValueExpr, *hir.CaptureRef:
		return cloneLive(liveOut)
	case *hir.FnExpr:
		out := cloneLive(liveOut)
		if e.Function != nil {
			for _, cap := range e.Function.Captures {
				if cap != nil && cap.SourceLocal != nil && cap.SourceLocal.Type != nil {
					liveAdd(out, cap.SourceLocal)
				}
			}
		}
		return out
	case *hir.LocalRef:
		out := cloneLive(liveOut)
		if isRefLocal(e.Local) {
			liveAdd(out, e.Local)
		}
		return out
	case *hir.FieldExpr:
		return lc.place(e, liveOut, ctx)
	case *hir.IndexExpr:
		out := cloneLive(liveOut)
		if !e.IsTuple && e.Index != nil {
			out = lc.expr(e.Index, out, ctx)
		}
		return lc.place(e.Base, out, ctx)
	case *hir.DerefExpr:
		return lc.expr(e.Value, liveOut, ctx)
	case *hir.BorrowExpr:
		return lc.place(e.Value, liveOut, ctx)
	case *hir.AssignExpr:
		out := cloneLive(liveOut)
		if lr, ok := e.Target.(*hir.LocalRef); ok && isRefLocal(lr.Local) {
			liveRemove(out, lr.Local)
		}
		targetOut := lc.placeWithTarget(e.Target, out, ctx, true)
		if e.Value == nil {
			return targetOut
		}
		return lc.expr(e.Value, targetOut, ctx)
	case *hir.CallExpr:
		out := cloneLive(liveOut)
		// callee 与实参引用的函数/引用局部在实参求值与调用完成期间仍被调用使用，
		// 包括间接解引用、if/match/block 等表达式中的局部；不能因为某个操作数
		// 求值结束就被当作死亡而释放其捕获借用或底层借用。
		lc.addCallRefLocalsLive(out, e.CalleeValue)
		for _, arg := range e.Args {
			lc.addCallRefLocalsLive(out, arg)
		}
		for i := len(e.Args) - 1; i >= 0; i-- {
			out = lc.expr(e.Args[i], out, ctx)
		}
		if e.CalleeValue != nil {
			out = lc.expr(e.CalleeValue, out, ctx)
		}
		return out
	case *hir.BinaryExpr:
		out := lc.expr(e.Right, liveOut, ctx)
		return lc.expr(e.Left, out, ctx)
	case *hir.LogicalExpr:
		out := lc.expr(e.Right, liveOut, ctx)
		return lc.expr(e.Left, out, ctx)
	case *hir.UnaryExpr:
		return lc.expr(e.Operand, liveOut, ctx)
	case *hir.CastExpr:
		return lc.expr(e.Value, liveOut, ctx)
	case *hir.TupleLit:
		out := cloneLive(liveOut)
		for i := len(e.Elems) - 1; i >= 0; i-- {
			out = lc.expr(e.Elems[i], out, ctx)
		}
		return out
	case *hir.ArrayLit:
		out := cloneLive(liveOut)
		for i := len(e.Elems) - 1; i >= 0; i-- {
			out = lc.expr(e.Elems[i], out, ctx)
		}
		return out
	case *hir.StructLit:
		out := cloneLive(liveOut)
		order := structEvalOrder(e)
		for i := len(order) - 1; i >= 0; i-- {
			out = lc.expr(e.Fields[order[i]], out, ctx)
		}
		return out
	case *hir.EnumLit:
		if e.Payload == nil {
			return cloneLive(liveOut)
		}
		return lc.expr(e.Payload, liveOut, ctx)
	case *hir.BlockExpr:
		return lc.block(e.Block, liveOut, ctx)
	case *hir.IfExpr:
		thenOut := liveOut
		if !blockFlow(e.Then).canFallthrough {
			thenOut = newLiveSet()
		}
		thenIn := lc.block(e.Then, thenOut, ctx)
		elseIn := cloneLive(liveOut)
		if e.Else != nil {
			elseOut := liveOut
			if !exprFlow(e.Else).canFallthrough {
				elseOut = newLiveSet()
			}
			elseIn = lc.expr(e.Else, elseOut, ctx)
		}
		condOut := liveUnion(thenIn, elseIn)
		if e.Cond == nil {
			return condOut
		}
		return lc.expr(e.Cond, condOut, ctx)
	case *hir.MatchExpr:
		armUnion := newLiveSet()
		for _, arm := range e.Arms {
			armOut := liveOut
			if arm.Value != nil && !exprFlow(arm.Value).canFallthrough {
				armOut = newLiveSet()
			}
			armIn := newLiveSet()
			if arm.Value != nil {
				armIn = lc.expr(arm.Value, armOut, ctx)
			} else {
				armIn = cloneLive(armOut)
			}
			for _, local := range patternRefLocals(arm.Pattern) {
				liveRemove(armIn, local)
			}
			armUnion = liveUnion(armUnion, armIn)
		}
		if e.Scrutinee == nil {
			return armUnion
		}
		return lc.expr(e.Scrutinee, armUnion, ctx)
	case *hir.ForExpr:
		return lc.forExpr(e, liveOut, ctx)
	}
	return cloneLive(liveOut)
}

func isLoanCarryingType(t types.Type) bool {
	switch t.(type) {
	case *types.Ref, *types.Function:
		return true
	default:
		return false
	}
}

// addCallRefLocalsLive 只把真正产生调用参数值/被调用值的引用或函数局部标记为
// 调用期间活跃。嵌套在 `inner(r)`、`*r` 等未携带引用结果子表达式中的局部只需
// 活跃到其求值结束，不能因为外层调用的其他实参仍在求值而被错误延长借用区域。
func (lc *liveChecker) addCallRefLocalsLive(out liveSet, expr hir.Expr) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local != nil && isRefLocal(e.Local) {
			liveAdd(out, e.Local)
		}
	case *hir.BlockExpr:
		lc.addBlockResultRefLocalsLive(out, e.Block)
	case *hir.IfExpr:
		lc.addBlockResultRefLocalsLive(out, e.Then)
		lc.addCallRefLocalsLive(out, e.Else)
	case *hir.MatchExpr:
		for _, arm := range e.Arms {
			if arm != nil {
				lc.addCallRefLocalsLive(out, arm.Value)
			}
		}
	case *hir.ForExpr:
		if e.Infinite {
			forEachLoopBreakValue(e.Body, func(value hir.Expr) {
				lc.addCallRefLocalsLive(out, value)
			})
		}
	case *hir.CastExpr:
		if isLoanCarryingType(exprType(e)) {
			lc.addCallRefLocalsLive(out, e.Value)
		}
	case *hir.DerefExpr:
		// 解引用得到普通值时（如 `*r` 产生 i32）只是读取；只有结果本身仍是
		// 引用/函数值时（如间接调用 `(*rf)(...)`）才需要保留底层引用局部。
		if isLoanCarryingType(exprType(e)) {
			lc.addCallRefLocalsLive(out, e.Value)
		}
	case *hir.FieldExpr:
		if isLoanCarryingType(exprType(e)) {
			lc.addCallRefLocalsLive(out, e.Base)
		}
	case *hir.IndexExpr:
		if isLoanCarryingType(exprType(e)) {
			lc.addCallRefLocalsLive(out, e.Base)
		}
	}
}

func (lc *liveChecker) addBlockResultRefLocalsLive(out liveSet, block *hir.Block) {
	if block == nil {
		return
	}
	for i := len(block.Stmts) - 1; i >= 0; i-- {
		switch s := block.Stmts[i].(type) {
		case *hir.ExprStmt:
			lc.addCallRefLocalsLive(out, s.Value)
			return
		case *hir.BlockStmt:
			lc.addBlockResultRefLocalsLive(out, s.Block)
			return
		default:
			return
		}
	}
}

func patternRefLocals(pattern hir.Pattern) []*hir.Local {
	var out []*hir.Local
	hir.WalkPattern(pattern, hir.Visitor{
		Pattern: func(pattern hir.Pattern) {
			if binding, ok := pattern.(*hir.BindingPattern); ok && isRefLocal(binding.Local) {
				out = append(out, binding.Local)
			}
		},
	})
	return out
}

func (lc *liveChecker) place(expr hir.Expr, liveOut liveSet, ctx liveCtx) liveSet {
	return lc.placeWithTarget(expr, liveOut, ctx, false)
}

func (lc *liveChecker) placeWithTarget(expr hir.Expr, liveOut liveSet, ctx liveCtx, assignmentTarget bool) liveSet {
	in := lc.placeInner(expr, liveOut, ctx, assignmentTarget)
	if expr != nil {
		lc.exprLiveIn[expr] = cloneLive(in)
	}
	return in
}

func (lc *liveChecker) placeInner(expr hir.Expr, liveOut liveSet, ctx liveCtx, assignmentTarget bool) liveSet {
	if expr == nil {
		return cloneLive(liveOut)
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		out := cloneLive(liveOut)
		// 读取/借用引用或函数局部（其 place 被取用）时，局部持有的借用
		// 必须保持活跃；赋值目标除外，因为赋值会结束旧值的借用区域。
		if !assignmentTarget && isRefLocal(e.Local) {
			liveAdd(out, e.Local)
		}
		return out
	case *hir.FieldExpr:
		lc.recordExpr(expr, liveOut)
		if e.AutoDeref {
			return lc.expr(e.Base, liveOut, ctx)
		}
		return lc.placeWithTarget(e.Base, liveOut, ctx, false)
	case *hir.IndexExpr:
		lc.recordExpr(expr, liveOut)
		out := cloneLive(liveOut)
		if !e.IsTuple && e.Index != nil {
			out = lc.expr(e.Index, out, ctx)
		}
		return lc.placeWithTarget(e.Base, out, ctx, false)
	case *hir.DerefExpr:
		lc.recordExpr(expr, liveOut)
		return lc.expr(e.Value, liveOut, ctx)
	default:
		return lc.expr(expr, liveOut, ctx)
	}
}

type liveLoopState struct {
	cond liveSet
	body liveSet
}

func cloneLiveLoopState(s liveLoopState) liveLoopState {
	return liveLoopState{cond: cloneLive(s.cond), body: cloneLive(s.body)}
}

func equalLiveLoopState(a, b liveLoopState) bool {
	return liveEqual(a.cond, b.cond) && liveEqual(a.body, b.body)
}

func joinLiveLoopStates(states []liveLoopState) liveLoopState {
	var out liveLoopState
	conds := make([]liveSet, 0, len(states))
	bodies := make([]liveSet, 0, len(states))
	for _, s := range states {
		conds = append(conds, s.cond)
		bodies = append(bodies, s.body)
	}
	out.cond = newLiveSet()
	out.body = newLiveSet()
	for _, c := range conds {
		out.cond = liveUnion(out.cond, c)
	}
	for _, b := range bodies {
		out.body = liveUnion(out.body, b)
	}
	return out
}

var liveLoopLattice = dataflow.Lattice[liveLoopState]{
	Clone: cloneLiveLoopState,
	Equal: equalLiveLoopState,
	Join:  joinLiveLoopStates,
}

var liveLattice = dataflow.Lattice[liveSet]{
	Clone: cloneLive,
	Equal: liveEqual,
	Join: func(states []liveSet) liveSet {
		out := newLiveSet()
		for _, s := range states {
			out = liveUnion(out, s)
		}
		return out
	},
}

func (lc *liveChecker) allSeenLive() liveSet {
	out := newLiveSet()
	for _, s := range lc.exprLiveOut {
		out = liveUnion(out, s)
	}
	for _, s := range lc.stmtLiveOut {
		out = liveUnion(out, s)
	}
	return out
}

func (lc *liveChecker) forExpr(e *hir.ForExpr, liveOut liveSet, ctx liveCtx) liveSet {
	after := cloneLive(liveOut)
	if !e.Infinite {
		step := func(header liveLoopState) (exits []liveLoopState, backs []liveLoopState) {
			condOut := liveUnion(header.body, after)
			condIn := lc.expr(e.Cond, condOut, ctx)
			bodyCtx := liveCtx{breakLive: after, continueLive: condIn}
			bodyIn := lc.block(e.Body, condIn, bodyCtx)
			next := liveLoopState{cond: condIn, body: bodyIn}
			return nil, []liveLoopState{next}
		}
		entry := liveLoopState{cond: cloneLive(after), body: cloneLive(after)}
		result := dataflow.SolveLoopBackward(liveLoopLattice, entry, maxAnalysisLoopIterations, step)
		if !result.Converged {
			// 保守回退：无法收敛时把所有已观测局部视为活跃，避免漏报借用冲突。
			return lc.allSeenLive()
		}
		header := result.Header
		condOut := liveUnion(header.body, after)
		condIn := lc.expr(e.Cond, condOut, ctx)
		bodyCtx := liveCtx{breakLive: after, continueLive: condIn}
		_ = lc.block(e.Body, condIn, bodyCtx)
		return condIn
	}
	step := func(header liveSet) (exits []liveSet, backs []liveSet) {
		bodyCtx := liveCtx{breakLive: after, continueLive: header}
		bodyIn := lc.block(e.Body, header, bodyCtx)
		return nil, []liveSet{bodyIn}
	}
	result := dataflow.SolveLoopBackward(liveLattice, after, maxAnalysisLoopIterations, step)
	if !result.Converged {
		return lc.allSeenLive()
	}
	bodyIn := result.Header
	bodyCtx := liveCtx{breakLive: after, continueLive: bodyIn}
	_ = lc.block(e.Body, bodyIn, bodyCtx)
	return bodyIn
}
