package analyze

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/dataflow"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// Move 检查是纯静态的所有权状态分析：非 Copy 类型的值在按值使用时被移动，
// 源 place 进入未初始化状态；支持字段/元组/常量数组下标的精确部分移动与重新初始化。
// 代码生成仍然只处理已经通过检查的 HIR，不需要运行期所有权标记或 GC。

type moveStepKind uint8

const (
	moveFieldStep moveStepKind = iota + 1
	moveTupleStep
	moveArrayStep
)

type moveStep struct {
	kind  moveStepKind
	index uint64
	name  string // 仅用于字段的诊断显示
}

type movePlace struct {
	local *hir.Local
	steps []moveStep
}

type uninitEntry struct {
	steps []moveStep
	pos   reader.Position
}

type uninitSet map[string]uninitEntry

type moveState struct {
	reachable bool
	uninit    map[*hir.Local]uninitSet
}

func newMoveState() *moveState {
	return &moveState{reachable: true, uninit: make(map[*hir.Local]uninitSet)}
}

func (s *moveState) clone() *moveState {
	if s == nil {
		// 与 joinMoveStates(nil) 的底元素保持一致：nil 表示不可达状态。
		return &moveState{reachable: false, uninit: make(map[*hir.Local]uninitSet)}
	}
	out := &moveState{reachable: s.reachable, uninit: make(map[*hir.Local]uninitSet, len(s.uninit))}
	for local, set := range s.uninit {
		if len(set) == 0 {
			continue
		}
		copied := make(uninitSet, len(set))
		for key, entry := range set {
			copied[key] = entry
		}
		out.uninit[local] = copied
	}
	return out
}

func (s *moveState) equal(other *moveState) bool {
	if s == nil || other == nil {
		return s == other
	}
	if s.reachable != other.reachable {
		return false
	}
	if len(s.uninit) != len(other.uninit) {
		return false
	}
	for local, set := range s.uninit {
		otherSet := other.uninit[local]
		if len(set) != len(otherSet) {
			return false
		}
		for key, entry := range set {
			otherEntry, ok := otherSet[key]
			if !ok || entry.pos != otherEntry.pos {
				return false
			}
		}
	}
	return true
}

// joinMoveStates 合并多个可达路径：某 place 只有在所有路径都已初始化时才算已初始化，
// 因此未初始化集合取并集，并按路径前缀关系归一化（祖先未初始化覆盖后代）。
func joinMoveStates(states []*moveState) *moveState {
	var reachable []*moveState
	for _, s := range states {
		if s != nil && s.reachable {
			reachable = append(reachable, s)
		}
	}
	if len(reachable) == 0 {
		return &moveState{reachable: false, uninit: make(map[*hir.Local]uninitSet)}
	}
	result := &moveState{reachable: true, uninit: make(map[*hir.Local]uninitSet)}
	locals := make(map[*hir.Local]bool)
	for _, s := range reachable {
		for local := range s.uninit {
			locals[local] = true
		}
	}
	for local := range locals {
		var entries []uninitEntry
		for _, s := range reachable {
			for _, entry := range s.uninit[local] {
				entries = append(entries, entry)
			}
		}
		if len(entries) == 0 {
			continue
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if len(entries[i].steps) != len(entries[j].steps) {
				return len(entries[i].steps) < len(entries[j].steps)
			}
			ki, kj := moveStepsKey(entries[i].steps), moveStepsKey(entries[j].steps)
			if ki != kj {
				return ki < kj
			}
			return entries[i].pos.Begin < entries[j].pos.Begin
		})
		set := make(uninitSet)
		for _, entry := range entries {
			subsumed := false
			for _, kept := range set {
				if moveStepsPrefix(kept.steps, entry.steps) {
					subsumed = true
					break
				}
			}
			if subsumed {
				continue
			}
			set[moveStepsKey(entry.steps)] = entry
		}
		if len(set) != 0 {
			result.uninit[local] = set
		}
	}
	return result
}

var moveLattice = dataflow.Lattice[*moveState]{
	Clone: func(s *moveState) *moveState { return s.clone() },
	Equal: func(a, b *moveState) bool { return a.equal(b) },
	Join:  joinMoveStates,
	Alive: func(s *moveState) bool { return s != nil && s.reachable },
}

func moveStepsKey(steps []moveStep) string {
	if len(steps) == 0 {
		return ""
	}
	var b strings.Builder
	for i, step := range steps {
		if i > 0 {
			b.WriteByte('/')
		}
		switch step.kind {
		case moveFieldStep:
			fmt.Fprintf(&b, "f%d", step.index)
		case moveTupleStep:
			fmt.Fprintf(&b, "t%d", step.index)
		case moveArrayStep:
			fmt.Fprintf(&b, "a%d", step.index)
		}
	}
	return b.String()
}

func moveStepsEqual(a, b []moveStep) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].kind != b[i].kind || a[i].index != b[i].index {
			return false
		}
	}
	return true
}

func moveStepsPrefix(prefix, full []moveStep) bool {
	if len(prefix) > len(full) {
		return false
	}
	for i := range prefix {
		if prefix[i].kind != full[i].kind || prefix[i].index != full[i].index {
			return false
		}
	}
	return true
}

func appendMoveSteps(steps []moveStep, extra ...moveStep) []moveStep {
	out := make([]moveStep, 0, len(steps)+len(extra))
	out = append(out, steps...)
	out = append(out, extra...)
	return out
}

func placeDisplay(p movePlace) string {
	if p.local == nil {
		return "<value>"
	}
	var b strings.Builder
	b.WriteString(p.local.Name)
	for _, step := range p.steps {
		switch step.kind {
		case moveFieldStep:
			b.WriteByte('.')
			if step.name != "" {
				b.WriteString(step.name)
			} else {
				fmt.Fprintf(&b, "%d", step.index)
			}
		case moveTupleStep, moveArrayStep:
			fmt.Fprintf(&b, "[%d]", step.index)
		}
	}
	return b.String()
}

type moveLoop struct {
	breakStates    []*moveState
	continueStates []*moveState
}

type moveChecker struct {
	reporter    *report.Reporter
	typeCtx     *types.Context
	analyzer    *Analyzer
	trait       *hir.Trait
	assumptions *validationAssumptions
	loops       []*moveLoop
	constIdx    map[*hir.IndexExpr]constantIndexResult
}

func (c *moveChecker) isCopy(t types.Type) bool {
	if c.analyzer != nil {
		return c.analyzer.isCopyForOwnershipWithAssumptions(t, c.trait, c.assumptions)
	}
	return c.typeCtx != nil && c.typeCtx.IsCopy(t)
}

// ownershipTraitForFunction 查找函数（或其闭包父链）所属的 trait 声明上下文，
// 使默认方法体验证在最终 move/borrow/closure 检查阶段仍能应用 Self 与关联类型约束。
func (a *Analyzer) ownershipTraitForFunction(fn *hir.Function) *hir.Trait {
	if a == nil || fn == nil {
		return nil
	}
	if a.ownershipTraitCache != nil {
		if cached, ok := a.ownershipTraitCache[fn]; ok {
			return cached
		}
	}
	seen := make(map[*hir.Function]bool)
	var found *hir.Trait
	for cur := fn; cur != nil && !seen[cur]; cur = a.closureParents[cur] {
		seen[cur] = true
		if trait := a.findOwnershipMethodTrait(cur); trait != nil {
			found = trait
			break
		}
	}
	if a.ownershipTraitCache != nil {
		a.ownershipTraitCache[fn] = found
	}
	return found
}

func (a *Analyzer) findOwnershipMethodTrait(fn *hir.Function) *hir.Trait {
	if a == nil || fn == nil {
		return nil
	}
	match := func(trait *hir.Trait) *hir.Trait {
		if trait == nil {
			return nil
		}
		for _, method := range trait.Methods {
			if method != nil && method.Fn == fn {
				return trait
			}
		}
		return nil
	}
	if a.pkg != nil {
		for _, trait := range a.pkg.Traits {
			if found := match(trait); found != nil {
				return found
			}
		}
	}
	for _, trait := range sortedGenericTraitInstances(a) {
		if found := match(trait); found != nil {
			return found
		}
	}
	for _, trait := range a.globTraits {
		if found := match(trait); found != nil {
			return found
		}
	}
	return nil
}

// isCopyForOwnership 判断所有权检查中的 Copy 语义；在 trait 默认方法体验证阶段，
// 抽象 Self 与 Self::Item 分别从 trait 父约束和关联类型约束获得 Copy 信息。
func (a *Analyzer) isCopyForOwnership(t types.Type, trait *hir.Trait) bool {
	return a.isCopyForOwnershipWithAssumptions(t, trait, nil)
}

func (a *Analyzer) isCopyForOwnershipWithAssumptions(t types.Type, trait *hir.Trait, assumptions *validationAssumptions) bool {
	if a == nil || t == nil {
		return false
	}
	if a.typeCtx != nil && a.typeCtx.IsCopy(t) {
		return true
	}
	copyKey := hir.TraitKey{PackagePath: prelude.PackagePath, Name: "Copy", Builtin: true}
	if a.assumptionsImplyTraitKey(assumptions, t, copyKey) {
		return true
	}
	if a.isCopyUnderAssumptions(t, assumptions) {
		return true
	}
	if a.traitParamBoundCopy(trait, t) {
		return true
	}
	switch x := t.(type) {
	case types.Bool, types.Int, types.Float, types.Unit, types.MetaType:
		return true
	case types.Str, types.Never:
		return false
	case types.Self:
		return trait != nil && a.traitIsOrExtendsCopy(trait)
	case *types.Projection:
		return a.projectionIsCopyForOwnership(x, trait)
	case *types.Ref:
		return x != nil && !x.Mutable
	case *types.Tuple:
		if x == nil {
			return false
		}
		for _, elem := range x.Elems {
			if !a.isCopyForOwnershipWithAssumptions(elem, trait, assumptions) {
				return false
			}
		}
		return true
	case *types.Array:
		return x != nil && a.isCopyForOwnershipWithAssumptions(x.Elem, trait, assumptions)
	case *types.Nominal:
		if x == nil {
			return false
		}
		info := a.typeCtx.NominalInfo(x)
		if info.Opaque || info.Copy {
			return true
		}
		if info.CopyIfArgs {
			if len(x.TypeArgs) == 0 {
				return false
			}
			for _, arg := range x.TypeArgs {
				if !a.isCopyForOwnershipWithAssumptions(arg, trait, assumptions) {
					return false
				}
			}
			return true
		}
		return false
	default:
		return false
	}
}

func (a *Analyzer) projectionIsCopyForOwnership(p *types.Projection, trait *hir.Trait) bool {
	if a == nil || p == nil {
		return false
	}
	checkAssoc := func(tr *hir.Trait) bool {
		if tr == nil {
			return false
		}
		for _, assoc := range tr.AssocTypes {
			if assoc == nil || assoc.Name != p.Name {
				continue
			}
			for _, boundKey := range assoc.Bounds {
				if isCopyTrait(boundKey) {
					return true
				}
				if parent := a.traitByKey(boundKey); parent != nil && a.traitIsOrExtendsCopy(parent) {
					return true
				}
			}
		}
		return false
	}
	if checkAssoc(trait) {
		return true
	}
	if p.Trait != "" {
		pkgPath, name := "", p.Trait
		if idx := strings.LastIndex(p.Trait, "::"); idx >= 0 {
			pkgPath = p.Trait[:idx]
			name = p.Trait[idx+2:]
		}
		if tr := a.traitByKey(hir.TraitKey{PackagePath: pkgPath, Name: name}); checkAssoc(tr) {
			return true
		}
		if a.pkg != nil {
			for _, tr := range a.pkg.Traits {
				if tr != nil && tr.PackagePath == pkgPath && tr.Name == name && checkAssoc(tr) {
					return true
				}
			}
		}
		for _, tr := range sortedGenericTraitInstances(a) {
			if tr != nil && tr.PackagePath == pkgPath && tr.Name == name && checkAssoc(tr) {
				return true
			}
		}
		for _, tr := range a.globTraits {
			if tr != nil && tr.PackagePath == pkgPath && tr.Name == name && checkAssoc(tr) {
				return true
			}
		}
	}
	return false
}

func (a *Analyzer) traitParamBoundCopy(trait *hir.Trait, t types.Type) bool {
	if a == nil || trait == nil || t == nil || len(trait.GenericArgs) == 0 {
		return false
	}
	tmpl := a.findGenericTraitTemplateByName(trait.PackagePath, trait.Name)
	if tmpl == nil || tmpl.builtin || tmpl.decl == nil || len(tmpl.params) == 0 {
		return false
	}
	subst := make(map[string]types.Type, len(tmpl.params))
	limit := len(trait.GenericArgs)
	if len(tmpl.params) < limit {
		limit = len(tmpl.params)
	}
	for i := 0; i < limit; i++ {
		if tmpl.params[i] != nil {
			subst[tmpl.params[i].Name.Text] = trait.GenericArgs[i]
		}
	}
	for i := 0; i < limit; i++ {
		param := tmpl.params[i]
		if param == nil || param.IsConst || !types.Equal(trait.GenericArgs[i], t) {
			continue
		}
		if a.typeParamHasCopyBound(tmpl.owner, param, subst) {
			return true
		}
		for _, constraint := range tmpl.where {
			if constraint == nil || !typeExprIsNamedParam(constraint.Type, param.Name.Text) {
				continue
			}
			for _, ref := range constraint.Bounds {
				if a.traitRefIsCopyFrom(tmpl.owner, ref, subst) {
					return true
				}
			}
		}
	}
	return false
}

type constantIndexResult struct {
	index uint64
	ok    bool
}

type useMode uint8

const (
	useValue useMode = iota
	useCallee
	useBorrow
)

type accessKind uint8

const (
	accessPlace accessKind = iota
	accessRvalue
	accessBorrowed
	accessRuntimeIndex
)

type exprAccess struct {
	kind  accessKind
	place movePlace
	base  *movePlace
	typ   types.Type
}

func (c *moveChecker) checkPackage(pkg *hir.Package) {
	if pkg == nil {
		return
	}
	seen := make(map[*hir.Function]bool)
	for _, fn := range pkg.Functions {
		c.checkFunction(fn, seen)
	}
	for _, fn := range pkg.HiddenFunctions {
		c.checkFunction(fn, seen)
	}
}

func (c *moveChecker) checkFunction(fn *hir.Function, seen map[*hir.Function]bool) {
	if fn == nil || fn.Body == nil || seen[fn] {
		return
	}
	seen[fn] = true
	if c.analyzer != nil {
		c.trait = c.analyzer.ownershipTraitForFunction(fn)
		c.assumptions = c.analyzer.ownershipAssumptionsForFunction(fn)
	}
	state := newMoveState()
	// 参数和函数入口绑定都视为已初始化。
	c.checkBlock(fn.Body, state)
}

func (c *moveChecker) checkBlock(block *hir.Block, state *moveState) {
	if block == nil {
		return
	}
	for _, stmt := range block.Stmts {
		if !state.reachable {
			return
		}
		c.checkStmt(stmt, state)
	}
}

func (c *moveChecker) checkStmt(stmt hir.Stmt, state *moveState) {
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		c.checkBlock(s.Block, state)
	case *hir.LetStmt:
		if s.Init != nil {
			c.evalExpr(s.Init, state, useValue)
		}
		if state.reachable && s.Local != nil {
			c.initLocal(s.Local, state)
		}
	case *hir.DiscardStmt:
		if s.Value != nil {
			c.evalExpr(s.Value, state, useValue)
		}
	case *hir.ExprStmt:
		if s.Value != nil {
			c.evalExpr(s.Value, state, useValue)
		}
	case *hir.ReturnStmt:
		if s.Value != nil {
			c.evalExpr(s.Value, state, useValue)
		}
		state.reachable = false
	case *hir.BreakStmt:
		if s.Value != nil {
			c.evalExpr(s.Value, state, useValue)
		}
		if state.reachable && len(c.loops) > 0 {
			loop := c.loops[len(c.loops)-1]
			loop.breakStates = append(loop.breakStates, state.clone())
		}
		state.reachable = false
	case *hir.ContinueStmt:
		if state.reachable && len(c.loops) > 0 {
			loop := c.loops[len(c.loops)-1]
			loop.continueStates = append(loop.continueStates, state.clone())
		}
		state.reachable = false
	}
}

func (c *moveChecker) initLocal(local *hir.Local, state *moveState) {
	if local == nil || state == nil {
		return
	}
	delete(state.uninit, local)
}

func (c *moveChecker) evalExpr(expr hir.Expr, state *moveState, mode useMode) {
	if expr == nil || state == nil || !state.reachable {
		return
	}
	switch e := expr.(type) {
	case *hir.IntLit, *hir.FloatLit, *hir.BoolLit, *hir.StrLit, *hir.ConstRef,
		*hir.GlobalRef, *hir.FunctionValueExpr:
		return
	case *hir.FnExpr:
		c.evalClosureCreation(e, state)
		return
	case *hir.CaptureRef:
		c.evalCaptureRef(e, state, mode)
		return
	case *hir.LocalRef, *hir.FieldExpr, *hir.IndexExpr, *hir.DerefExpr:
		access := c.accessExpr(expr, state)
		if !state.reachable {
			return
		}
		c.applyAccess(access, expr.Position(), state, mode)
		if mode == useValue && access.kind == accessPlace &&
			access.typ != nil && !c.isCopy(access.typ) {
			markHIRMove(expr)
		}
	case *hir.BorrowExpr:
		access := c.accessExpr(e.Value, state)
		if !state.reachable {
			return
		}
		c.checkAccessInitialized(access, e.Value.Position(), state)
	case *hir.CallExpr:
		if e.CalleeValue != nil {
			c.evalExpr(e.CalleeValue, state, useCallee)
			if !state.reachable {
				return
			}
		}
		for _, arg := range e.Args {
			c.evalExpr(arg, state, useValue)
			if !state.reachable {
				return
			}
		}
	case *hir.AssignExpr:
		// 求值顺序：先右值，再目标 place；复合赋值目标 place 只求值一次。
		if e.Value != nil {
			c.evalExpr(e.Value, state, useValue)
			if !state.reachable {
				return
			}
		}
		if e.Target == nil {
			return
		}
		if e.Compound == nil {
			c.assignTarget(e.Target, state)
			return
		}
		access := c.accessExpr(e.Target, state)
		if !state.reachable {
			return
		}
		targetType := access.typ
		if targetType == nil {
			targetType = e.TargetType
		}
		moveOld := e.Compound.Kind == hir.CompoundAssignTrait &&
			e.Compound.Receiver == hir.ReceiverValue &&
			targetType != nil && !c.isCopy(targetType)
		mode := useBorrow
		if moveOld {
			mode = useValue
		}
		c.applyAccess(access, e.Target.Position(), state, mode)
		if !state.reachable {
			return
		}
		switch access.kind {
		case accessPlace:
			// 运算结果写回同一 place：旧值读取后该 place 重新处于已初始化状态。
			c.initializePlace(access.place, state)
		case accessRuntimeIndex:
			// 运行期下标写入无法确定覆盖了哪个元素，保守保留已有未初始化标记。
		}
	case *hir.BinaryExpr:
		c.evalExpr(e.Left, state, useValue)
		if !state.reachable {
			return
		}
		c.evalExpr(e.Right, state, useValue)
	case *hir.LogicalExpr:
		c.evalExpr(e.Left, state, useValue)
		if !state.reachable {
			return
		}
		leftState := state.clone()
		rightState := state.clone()
		c.evalExpr(e.Right, rightState, useValue)
		*state = *moveLattice.Join([]*moveState{leftState, rightState})
	case *hir.UnaryExpr:
		c.evalExpr(e.Operand, state, useValue)
	case *hir.CastExpr:
		c.evalExpr(e.Value, state, useValue)
	case *hir.TupleLit:
		for _, elem := range e.Elems {
			c.evalExpr(elem, state, useValue)
			if !state.reachable {
				return
			}
		}
	case *hir.ArrayLit:
		for _, elem := range e.Elems {
			c.evalExpr(elem, state, useValue)
			if !state.reachable {
				return
			}
		}
	case *hir.StructLit:
		for _, idx := range structEvalOrder(e) {
			c.evalExpr(e.Fields[idx], state, useValue)
			if !state.reachable {
				return
			}
		}
	case *hir.EnumLit:
		if e.Payload != nil {
			c.evalExpr(e.Payload, state, useValue)
		}
	case *hir.IfExpr:
		c.evalExpr(e.Cond, state, useValue)
		if !state.reachable {
			return
		}
		base := state.clone()
		thenState := base.clone()
		c.checkBlock(e.Then, thenState)
		elseState := base.clone()
		if e.Else != nil {
			c.evalExpr(e.Else, elseState, useValue)
		}
		*state = *moveLattice.Join([]*moveState{thenState, elseState})
	case *hir.MatchExpr:
		c.evalMatch(e, state)
	case *hir.ForExpr:
		c.evalFor(e, state)
	case *hir.BlockExpr:
		c.checkBlock(e.Block, state)
	}
}

func (c *moveChecker) captureSourcePlace(cap *hir.Capture) *movePlace {
	if cap == nil {
		return nil
	}
	if cap.SourceLocal != nil {
		return &movePlace{local: cap.SourceLocal}
	}
	if cap.SourceCapture != nil && cap.SourceCapture.PlaceLocal != nil {
		return &movePlace{local: cap.SourceCapture.PlaceLocal}
	}
	return nil
}

func (c *moveChecker) evalClosureCreation(e *hir.FnExpr, state *moveState) {
	if e == nil || e.Function == nil || state == nil || !state.reachable {
		return
	}
	for _, cap := range e.Function.Captures {
		place := c.captureSourcePlace(cap)
		if place == nil || place.local == nil {
			continue
		}
		if cap.Mode == hir.CaptureMove {
			c.movePlace(*place, e.Position(), state)
		} else {
			c.requirePlaceInitialized(*place, e.Position(), state)
		}
	}
}

func (c *moveChecker) evalCaptureRef(e *hir.CaptureRef, state *moveState, mode useMode) {
	if e == nil || e.Capture == nil || state == nil || !state.reachable {
		return
	}
	switch e.Capture.Mode {
	case hir.CaptureCopy:
		if mode == useValue && e.Type != nil && !c.isCopy(e.Type) {
			c.reporter.Report(report.NewError(
				e.Position(), report.InvalidMove,
				"cannot move out of copied capture of type `%s`", e.Type,
			))
		}
	case hir.CaptureMove:
		if e.Capture.PlaceLocal == nil {
			return
		}
		access := exprAccess{
			kind:  accessPlace,
			place: movePlace{local: e.Capture.PlaceLocal},
			typ:   e.Type,
		}
		c.applyAccess(access, e.Position(), state, mode)
		if mode == useValue && e.Type != nil && !c.isCopy(e.Type) {
			e.Move = true
		}
	case hir.CaptureShared, hir.CaptureMut:
		access := exprAccess{kind: accessBorrowed, typ: e.Type}
		c.applyAccess(access, e.Position(), state, mode)
	default:
		// 尚未分析模式时按只读处理。
	}
}

func (c *moveChecker) assignTarget(target hir.Expr, state *moveState) *hir.Local {
	if target == nil || !state.reachable {
		return nil
	}
	access := c.accessExpr(target, state)
	if !state.reachable {
		return nil
	}
	switch access.kind {
	case accessPlace:
		c.initializePlace(access.place, state)
		return access.place.local
	case accessRuntimeIndex:
		// 运行期下标只写入未知的一个元素：不能清除其它元素/整体的未初始化标记。
		// 若数组此前完全初始化，写入后仍完全初始化；保持状态不变即可。
		return nil
	case accessBorrowed, accessRvalue:
		// 通过引用字段赋值或其它非所有权 place：不改变当前函数的本地初始化状态。
	}
	return nil
}

func (c *moveChecker) accessExpr(expr hir.Expr, state *moveState) exprAccess {
	if expr == nil || state == nil || !state.reachable {
		return exprAccess{kind: accessRvalue}
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local == nil {
			return exprAccess{kind: accessRvalue}
		}
		return exprAccess{
			kind:  accessPlace,
			place: movePlace{local: e.Local},
			typ:   e.Local.Type,
		}
	case *hir.CaptureRef:
		if e.Capture == nil {
			return exprAccess{kind: accessRvalue}
		}
		switch e.Capture.Mode {
		case hir.CaptureCopy, hir.CaptureMove:
			if e.Capture.PlaceLocal == nil {
				return exprAccess{kind: accessRvalue, typ: e.Type}
			}
			return exprAccess{
				kind:  accessPlace,
				place: movePlace{local: e.Capture.PlaceLocal},
				typ:   e.Type,
			}
		case hir.CaptureShared, hir.CaptureMut:
			return exprAccess{kind: accessBorrowed, typ: e.Type}
		default:
			return exprAccess{kind: accessRvalue, typ: e.Type}
		}
	case *hir.DerefExpr:
		c.evalExpr(e.Value, state, useBorrow)
		if !state.reachable {
			return exprAccess{kind: accessRvalue}
		}
		return exprAccess{kind: accessBorrowed, typ: e.Type}
	case *hir.FieldExpr:
		base := c.accessExpr(e.Base, state)
		if !state.reachable {
			return exprAccess{kind: accessRvalue}
		}
		if e.AutoDeref {
			c.checkAccessInitialized(base, e.Base.Position(), state)
			return exprAccess{kind: accessBorrowed, typ: e.Type}
		}
		switch base.kind {
		case accessPlace:
			steps := appendMoveSteps(base.place.steps, moveStep{
				kind: moveFieldStep, index: uint64(e.FieldIndex), name: e.Field,
			})
			return exprAccess{
				kind:  accessPlace,
				place: movePlace{local: base.place.local, steps: steps},
				typ:   e.Type,
			}
		case accessBorrowed:
			return exprAccess{kind: accessBorrowed, typ: e.Type}
		case accessRuntimeIndex:
			return exprAccess{kind: accessBorrowed, typ: e.Type}
		default:
			return exprAccess{kind: accessRvalue, typ: e.Type}
		}
	case *hir.IndexExpr:
		base := c.accessExpr(e.Base, state)
		if !state.reachable {
			return exprAccess{kind: accessRvalue}
		}
		if !e.IsTuple && e.Index != nil {
			c.evalExpr(e.Index, state, useValue)
			if !state.reachable {
				return exprAccess{kind: accessRvalue}
			}
		}
		if base.kind == accessPlace {
			if e.IsTuple {
				steps := appendMoveSteps(base.place.steps, moveStep{
					kind: moveTupleStep, index: uint64(e.TupleIndex),
				})
				return exprAccess{
					kind:  accessPlace,
					place: movePlace{local: base.place.local, steps: steps},
					typ:   e.Type,
				}
			}
			if index, ok := c.constantArrayIndex(e); ok {
				steps := appendMoveSteps(base.place.steps, moveStep{
					kind: moveArrayStep, index: index,
				})
				return exprAccess{
					kind:  accessPlace,
					place: movePlace{local: base.place.local, steps: steps},
					typ:   e.Type,
				}
			}
			if e.Type != nil && c.isCopy(e.Type) {
				c.requirePlaceInitialized(base.place, e.Base.Position(), state)
				return exprAccess{kind: accessRvalue, typ: e.Type}
			}
			basePlace := base.place
			return exprAccess{kind: accessRuntimeIndex, typ: e.Type, base: &basePlace}
		}
		if base.kind == accessBorrowed || base.kind == accessRuntimeIndex {
			return exprAccess{kind: accessBorrowed, typ: e.Type}
		}
		return exprAccess{kind: accessRvalue, typ: e.Type}
	default:
		c.evalExpr(expr, state, useValue)
		return exprAccess{kind: accessRvalue, typ: exprType(expr)}
	}
}

func (c *moveChecker) constantArrayIndex(e *hir.IndexExpr) (uint64, bool) {
	if e == nil {
		return 0, false
	}
	if c.constIdx != nil {
		if cached, ok := c.constIdx[e]; ok {
			return cached.index, cached.ok
		}
	}
	index, ok := constantArrayIndex(e.Index)
	if c.constIdx != nil {
		c.constIdx[e] = constantIndexResult{index: index, ok: ok}
	}
	return index, ok
}

func constantArrayIndex(expr hir.Expr) (uint64, bool) {
	if expr == nil {
		return 0, false
	}
	value, err := consteval.Eval(expr)
	if err != nil || value.Kind != hir.ConstInt {
		return 0, false
	}
	return value.Int, true
}

func markHIRMove(expr hir.Expr) {
	switch e := expr.(type) {
	case *hir.LocalRef:
		e.Move = true
	case *hir.FieldExpr:
		e.Move = true
	case *hir.IndexExpr:
		e.Move = true
	case *hir.CaptureRef:
		e.Move = true
	}
}

func exprType(expr hir.Expr) types.Type {
	switch e := expr.(type) {
	case *hir.IntLit:
		return e.Type
	case *hir.BoolLit:
		return types.BoolType
	case *hir.FloatLit:
		return e.Type
	case *hir.StrLit:
		return e.Type
	case *hir.ConstRef:
		return e.Type
	case *hir.GlobalRef:
		return e.Type
	case *hir.LocalRef:
		if e.Local != nil {
			return e.Local.Type
		}
	case *hir.FunctionValueExpr:
		return e.Type
	case *hir.FnExpr:
		return e.Type
	case *hir.CaptureRef:
		return e.Type
	case *hir.CallExpr:
		return e.Type
	case *hir.BinaryExpr:
		return e.Type
	case *hir.ForExpr:
		return e.Type
	case *hir.MatchExpr:
		return e.Type
	case *hir.LogicalExpr:
		return e.Type
	case *hir.IndexExpr:
		return e.Type
	case *hir.ArrayLit:
		return e.Type
	case *hir.TupleLit:
		return e.Type
	case *hir.StructLit:
		return e.Type
	case *hir.EnumLit:
		return e.Type
	case *hir.FieldExpr:
		return e.Type
	case *hir.BorrowExpr:
		return e.Type
	case *hir.DerefExpr:
		return e.Type
	case *hir.CastExpr:
		return e.Type
	case *hir.UnaryExpr:
		return e.Type
	case *hir.BlockExpr:
		return e.Type
	case *hir.IfExpr:
		return e.Type
	}
	return nil
}

func (c *moveChecker) applyAccess(access exprAccess, pos reader.Position, state *moveState, mode useMode) {
	if !state.reachable {
		return
	}
	switch access.kind {
	case accessPlace:
		if mode == useValue && access.typ != nil && !c.isCopy(access.typ) {
			c.movePlace(access.place, pos, state)
		} else {
			c.requirePlaceInitialized(access.place, pos, state)
		}
	case accessBorrowed:
		if mode == useValue && access.typ != nil && !c.isCopy(access.typ) {
			c.reporter.Report(report.NewError(
				pos, report.InvalidMove,
				"cannot move out of borrowed content of type `%s`", access.typ,
			).WithHelp("clone the value or use a value owned by the current scope"))
		}
	case accessRuntimeIndex:
		if mode == useValue {
			c.reporter.Report(report.NewError(
				pos, report.InvalidMove,
				"cannot move out of array element with a runtime index",
			).WithHelp("use a constant index, or reinitialize the whole array"))
		} else if access.base != nil {
			c.requirePlaceInitialized(*access.base, pos, state)
		}
	}
}

func (c *moveChecker) checkAccessInitialized(access exprAccess, pos reader.Position, state *moveState) {
	if !state.reachable {
		return
	}
	switch access.kind {
	case accessPlace:
		c.requirePlaceInitialized(access.place, pos, state)
	case accessRuntimeIndex:
		if access.base != nil {
			c.requirePlaceInitialized(*access.base, pos, state)
		}
	}
}

func (c *moveChecker) movePlace(place movePlace, pos reader.Position, state *moveState) {
	if !state.reachable || place.local == nil {
		return
	}
	if entry, relation, ok := c.blockingEntry(state, place); ok {
		c.reportUseAfterMove(pos, place, entry, relation)
		return
	}
	set := state.uninit[place.local]
	if set == nil {
		set = make(uninitSet)
		state.uninit[place.local] = set
	}
	entry := uninitEntry{steps: append([]moveStep(nil), place.steps...), pos: pos}
	set[moveStepsKey(place.steps)] = entry
}

func (c *moveChecker) requirePlaceInitialized(place movePlace, pos reader.Position, state *moveState) bool {
	if !state.reachable || place.local == nil {
		return true
	}
	if entry, relation, ok := c.blockingEntry(state, place); ok {
		c.reportUseAfterMove(pos, place, entry, relation)
		return false
	}
	return true
}

type uninitRelation uint8

const (
	uninitWhole uninitRelation = iota
	uninitPartial
)

func (c *moveChecker) blockingEntry(state *moveState, place movePlace) (uninitEntry, uninitRelation, bool) {
	set := state.uninit[place.local]
	if len(set) == 0 {
		return uninitEntry{}, uninitWhole, false
	}
	var ancestors []uninitEntry
	var descendants []uninitEntry
	for _, entry := range set {
		if moveStepsPrefix(entry.steps, place.steps) {
			ancestors = append(ancestors, entry)
		} else if moveStepsPrefix(place.steps, entry.steps) {
			descendants = append(descendants, entry)
		}
	}
	sortEntries := func(entries []uninitEntry) {
		sort.SliceStable(entries, func(i, j int) bool {
			if len(entries[i].steps) != len(entries[j].steps) {
				return len(entries[i].steps) < len(entries[j].steps)
			}
			return moveStepsKey(entries[i].steps) < moveStepsKey(entries[j].steps)
		})
	}
	if len(ancestors) > 0 {
		sortEntries(ancestors)
		return ancestors[0], uninitWhole, true
	}
	if len(descendants) > 0 {
		sortEntries(descendants)
		return descendants[0], uninitPartial, true
	}
	return uninitEntry{}, uninitWhole, false
}

func (c *moveChecker) reportUseAfterMove(pos reader.Position, place movePlace, entry uninitEntry, relation uninitRelation) {
	var diag *report.Diagnostic
	if relation == uninitPartial {
		diag = report.NewError(
			pos, report.UseAfterMove,
			"use of partially moved value `%s`", placeDisplay(place),
		)
	} else {
		diag = report.NewError(
			pos, report.UseAfterMove,
			"use of moved value `%s`", placeDisplay(place),
		)
	}
	if entry.pos.Source != nil {
		movedPlace := movePlace{local: place.local, steps: entry.steps}
		diag.WithLabel(entry.pos, "`%s` was moved here", placeDisplay(movedPlace))
	}
	diag.WithHelp("reinitialize the value before using it, or do not move from this place")
	c.reporter.Report(diag)
}

func (c *moveChecker) initializePlace(place movePlace, state *moveState) {
	if !state.reachable || place.local == nil {
		return
	}
	set := state.uninit[place.local]
	if len(set) == 0 {
		return
	}
	var ancestor *uninitEntry
	for _, entry := range set {
		if len(entry.steps) < len(place.steps) && moveStepsPrefix(entry.steps, place.steps) {
			copied := entry
			ancestor = &copied
			break
		}
	}
	if ancestor != nil {
		delete(set, moveStepsKey(ancestor.steps))
		if len(set) == 0 {
			delete(state.uninit, place.local)
		}
		typ := moveTypeAt(place.local.Type, ancestor.steps)
		expanded := false
		if typ != nil {
			expanded = c.expandUninitForInit(state, place.local, ancestor.steps, typ, ancestor.pos, place.steps)
		}
		if !expanded {
			// 无法枚举子元素的容器（超大数组或未知类型）不能假装其它元素已初始化；
			// 恢复祖先未初始化标记做保守建模。
			set = state.uninit[place.local]
			if set == nil {
				set = make(uninitSet)
				state.uninit[place.local] = set
			}
			for key, entry := range set {
				if len(entry.steps) > len(ancestor.steps) && moveStepsPrefix(ancestor.steps, entry.steps) {
					delete(set, key)
				}
			}
			set[moveStepsKey(ancestor.steps)] = *ancestor
			return
		}
		set = state.uninit[place.local]
		for key, entry := range set {
			if moveStepsPrefix(place.steps, entry.steps) {
				delete(set, key)
			}
		}
		if len(set) == 0 {
			delete(state.uninit, place.local)
		}
		return
	}
	for key, entry := range set {
		if moveStepsPrefix(place.steps, entry.steps) {
			delete(set, key)
		}
	}
	if len(set) == 0 {
		delete(state.uninit, place.local)
	}
}

type moveChild struct {
	step moveStep
	typ  types.Type
}

// expandUninitForInit 将祖先未初始化标记展开到所有其它子元素，并返回是否能完整枚举。
// 返回 false 时调用方必须保留保守的祖先标记，避免丢失未初始化元素信息。
func (c *moveChecker) expandUninitForInit(state *moveState, local *hir.Local, baseSteps []moveStep, baseType types.Type, pos reader.Position, target []moveStep) bool {
	children := moveChildren(baseType)
	if children == nil {
		return false
	}
	for _, child := range children {
		full := appendMoveSteps(baseSteps, child.step)
		if len(full) <= len(target) && moveStepsPrefix(full, target) {
			if len(full) == len(target) {
				continue
			}
			if !c.expandUninitForInit(state, local, full, child.typ, pos, target) {
				return false
			}
			continue
		}
		set := state.uninit[local]
		if set == nil {
			set = make(uninitSet)
			state.uninit[local] = set
		}
		set[moveStepsKey(full)] = uninitEntry{steps: full, pos: pos}
	}
	return true
}

func moveChildren(t types.Type) []moveChild {
	if t == nil {
		return nil
	}
	if _, st, ok := types.AsStruct(t); ok {
		children := make([]moveChild, 0, len(st.Fields))
		for i, field := range st.Fields {
			children = append(children, moveChild{
				step: moveStep{kind: moveFieldStep, index: uint64(i), name: field.Name},
				typ:  field.Type,
			})
		}
		return children
	}
	switch t := t.(type) {
	case *types.Tuple:
		children := make([]moveChild, 0, len(t.Elems))
		for i, elem := range t.Elems {
			children = append(children, moveChild{
				step: moveStep{kind: moveTupleStep, index: uint64(i)},
				typ:  elem,
			})
		}
		return children
	case *types.Array:
		if t.Length == 0 || t.Length > 4096 {
			return nil
		}
		children := make([]moveChild, 0, t.Length)
		for i := uint64(0); i < t.Length; i++ {
			children = append(children, moveChild{
				step: moveStep{kind: moveArrayStep, index: i},
				typ:  t.Elem,
			})
		}
		return children
	}
	return nil
}

func moveTypeAt(root types.Type, steps []moveStep) types.Type {
	t := root
	for _, step := range steps {
		if t == nil {
			return nil
		}
		switch step.kind {
		case moveFieldStep:
			_, st, ok := types.AsStruct(t)
			if !ok || step.index >= uint64(len(st.Fields)) {
				return nil
			}
			t = st.Fields[step.index].Type
		case moveTupleStep:
			tuple, ok := t.(*types.Tuple)
			if !ok || step.index >= uint64(len(tuple.Elems)) {
				return nil
			}
			t = tuple.Elems[step.index]
		case moveArrayStep:
			arr, ok := t.(*types.Array)
			if !ok {
				return nil
			}
			t = arr.Elem
		}
	}
	return t
}

func (c *moveChecker) evalMatch(expr *hir.MatchExpr, state *moveState) {
	if !state.reachable {
		return
	}
	var source *movePlace
	access := c.accessExpr(expr.Scrutinee, state)
	if !state.reachable {
		return
	}
	switch access.kind {
	case accessPlace:
		if c.requirePlaceInitialized(access.place, expr.Scrutinee.Position(), state) {
			p := access.place
			source = &p
		}
	case accessRuntimeIndex:
		if access.base != nil {
			c.requirePlaceInitialized(*access.base, expr.Scrutinee.Position(), state)
		}
	}
	var armStates []*moveState
	for _, arm := range expr.Arms {
		armState := state.clone()
		moved := c.applyPattern(arm.Pattern, expr.ScrutineeType, source, armState)
		if moved && source == nil && access.kind == accessBorrowed {
			c.reporter.Report(report.NewError(
				expr.Scrutinee.Position(), report.InvalidMove,
				"cannot move out of borrowed content of type `%s`", expr.ScrutineeType,
			).WithHelp("clone the value or use a value owned by the current scope"))
		}
		if moved && source == nil && access.kind == accessRuntimeIndex &&
			expr.ScrutineeType != nil && !c.isCopy(expr.ScrutineeType) {
			c.reporter.Report(report.NewError(
				expr.Scrutinee.Position(), report.InvalidMove,
				"cannot move out of array element with a runtime index",
			).WithHelp("use a constant index, or reinitialize the whole array"))
		}
		if arm.Value != nil {
			c.evalExpr(arm.Value, armState, useValue)
		}
		armStates = append(armStates, armState)
	}
	if len(expr.Arms) == 0 {
		state.reachable = false
		return
	}
	*state = *moveLattice.Join(armStates)
}

func (c *moveChecker) applyPattern(pattern hir.Pattern, typ types.Type, source *movePlace, state *moveState) bool {
	if pattern == nil {
		return false
	}
	switch p := pattern.(type) {
	case *hir.WildcardPattern, *hir.LiteralPattern:
		return false
	case *hir.BindingPattern:
		if p.Local != nil {
			c.initLocal(p.Local, state)
		}
		if typ != nil && !c.isCopy(typ) {
			if source != nil {
				c.movePlace(*source, p.Pos, state)
			}
			return true
		}
		return false
	case *hir.TuplePattern:
		var elemTypes []types.Type
		if tuple, ok := typ.(*types.Tuple); ok {
			elemTypes = tuple.Elems
		}
		moved := false
		for i, elem := range p.Elems {
			var child *movePlace
			if source != nil {
				steps := appendMoveSteps(source.steps, moveStep{kind: moveTupleStep, index: uint64(i)})
				child = &movePlace{local: source.local, steps: steps}
			}
			var elemType types.Type
			if i < len(elemTypes) {
				elemType = elemTypes[i]
			}
			if c.applyPattern(elem, elemType, child, state) {
				moved = true
			}
		}
		return moved
	case *hir.VariantPattern:
		if p.Payload == nil {
			return false
		}
		var payloadType types.Type
		if _, en, ok := types.AsEnum(p.EnumType); ok &&
			p.VariantIndex >= 0 && p.VariantIndex < len(en.Variants) {
			payloadType = en.Variants[p.VariantIndex].Type
		}
		moved := c.applyPattern(p.Payload, payloadType, nil, state)
		if moved {
			if source != nil {
				c.movePlace(*source, p.Pos, state)
			}
			return true
		}
		return false
	}
	return false
}

func (c *moveChecker) evalFor(expr *hir.ForExpr, state *moveState) {
	if !state.reachable {
		return
	}
	step := func(header *moveState) ([]*moveState, []*moveState) {
		var exits []*moveState
		var backs []*moveState

		condState := header.clone()
		if !expr.Infinite {
			c.evalExpr(expr.Cond, condState, useValue)
			if condState.reachable {
				// 条件为假时退出循环的路径。
				exits = append(exits, condState.clone())
			}
		}
		if condState.reachable || expr.Infinite {
			bodyState := condState.clone()
			if expr.Infinite {
				bodyState = header.clone()
			}
			loop := &moveLoop{}
			c.loops = append(c.loops, loop)
			c.checkBlock(expr.Body, bodyState)
			c.loops = c.loops[:len(c.loops)-1]
			if bodyState.reachable {
				backs = append(backs, bodyState)
			}
			backs = append(backs, loop.continueStates...)
			exits = append(exits, loop.breakStates...)
		}
		return exits, backs
	}
	// 迭代阶段不输出诊断，避免未收敛中间状态的陈旧标签进入诊断收集器。
	prevReporter := c.reporter
	c.reporter = report.NewReporter()
	result := dataflow.SolveLoop(moveLattice, state, maxAnalysisLoopIterations, step)
	c.reporter = prevReporter
	if !result.Converged {
		c.reporter.Report(report.NewError(
			expr.Position(), report.UseAfterMove,
			"internal error: move analysis did not converge for loop",
		))
		*state = *result.Exits
		return
	}
	// 在收敛后的 header 上执行一次带真实诊断收集器的转移，得到最终退出状态与稳定标签。
	finalExits, _ := step(result.Header)
	*state = *joinMoveStates(finalExits)
}

func (a *Analyzer) checkMoves(pkg *hir.Package) {
	checker := &moveChecker{
		reporter: a.reporter,
		typeCtx:  a.typeCtx,
		analyzer: a,
		constIdx: make(map[*hir.IndexExpr]constantIndexResult),
	}
	checker.checkPackage(pkg)
}
