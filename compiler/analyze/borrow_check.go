package analyze

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/dataflow"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

type borrowPlace struct {
	local *hir.Local
	steps []moveStep
}

type loanInfo struct {
	id      int
	places  []borrowPlace
	mutable bool
	parents []int
	pos     reader.Position
}

type borrowState struct {
	reachable  bool
	refs       map[*hir.Local]map[int]bool
	active     map[int]bool
	holders    map[int]map[*hir.Local]bool
	tempScope  map[int]int
	tempScopes []int
}

func newBorrowState() *borrowState {
	return &borrowState{
		reachable: true,
		refs:      make(map[*hir.Local]map[int]bool),
		active:    make(map[int]bool),
		holders:   make(map[int]map[*hir.Local]bool),
		tempScope: make(map[int]int),
	}
}

func (s *borrowState) clone() *borrowState {
	if s == nil {
		out := newBorrowState()
		out.reachable = false
		return out
	}
	out := &borrowState{
		reachable:  s.reachable,
		refs:       make(map[*hir.Local]map[int]bool, len(s.refs)),
		active:     make(map[int]bool, len(s.active)),
		holders:    make(map[int]map[*hir.Local]bool, len(s.holders)),
		tempScope:  make(map[int]int, len(s.tempScope)),
		tempScopes: append([]int(nil), s.tempScopes...),
	}
	for local, loans := range s.refs {
		set := make(map[int]bool, len(loans))
		for id := range loans {
			set[id] = true
		}
		out.refs[local] = set
	}
	for id := range s.active {
		out.active[id] = true
	}
	for id, holders := range s.holders {
		set := make(map[*hir.Local]bool, len(holders))
		for local := range holders {
			set[local] = true
		}
		out.holders[id] = set
	}
	for id, scope := range s.tempScope {
		out.tempScope[id] = scope
	}
	return out
}

func joinBorrowStates(states []*borrowState) *borrowState {
	var reachable []*borrowState
	for _, s := range states {
		if s != nil && s.reachable {
			reachable = append(reachable, s)
		}
	}
	if len(reachable) == 0 {
		out := newBorrowState()
		out.reachable = false
		return out
	}
	out := newBorrowState()
	// 所有参与合并的状态必须处于同一临时作用域边界；只保留所有状态共有的
	// tempScopes 前缀，并丢弃仅属于已分离作用域的临时 loan 记录。
	commonScopes := append([]int(nil), reachable[0].tempScopes...)
	for _, s := range reachable[1:] {
		n := len(commonScopes)
		if len(s.tempScopes) < n {
			n = len(s.tempScopes)
		}
		i := 0
		for i < n && commonScopes[i] == s.tempScopes[i] {
			i++
		}
		commonScopes = commonScopes[:i]
	}
	out.tempScopes = commonScopes
	scopeSet := make(map[int]bool, len(commonScopes))
	for _, id := range commonScopes {
		scopeSet[id] = true
	}
	droppedTemp := make(map[int]bool)
	for _, s := range reachable {
		for local, loans := range s.refs {
			set := out.refs[local]
			if set == nil {
				set = make(map[int]bool)
				out.refs[local] = set
			}
			for id := range loans {
				set[id] = true
			}
		}
		for id := range s.active {
			out.active[id] = true
		}
		for id, holders := range s.holders {
			set := out.holders[id]
			if set == nil {
				set = make(map[*hir.Local]bool)
				out.holders[id] = set
			}
			for local := range holders {
				set[local] = true
			}
		}
		for id, scope := range s.tempScope {
			if !scopeSet[scope] {
				droppedTemp[id] = true
				continue
			}
			out.tempScope[id] = scope
		}
	}
	for id := range droppedTemp {
		if _, ok := out.tempScope[id]; ok {
			continue
		}
		if len(out.holders[id]) == 0 {
			delete(out.active, id)
		}
	}
	return out
}

func borrowStatesEqual(a, b *borrowState) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.reachable != b.reachable || len(a.refs) != len(b.refs) ||
		len(a.active) != len(b.active) || len(a.holders) != len(b.holders) ||
		len(a.tempScope) != len(b.tempScope) || len(a.tempScopes) != len(b.tempScopes) {
		return false
	}
	for local, loans := range a.refs {
		other := b.refs[local]
		if len(loans) != len(other) {
			return false
		}
		for id := range loans {
			if !other[id] {
				return false
			}
		}
	}
	for id := range a.active {
		if !b.active[id] {
			return false
		}
	}
	for id, holders := range a.holders {
		other := b.holders[id]
		if len(holders) != len(other) {
			return false
		}
		for local := range holders {
			if !other[local] {
				return false
			}
		}
	}
	for id, scope := range a.tempScope {
		other, ok := b.tempScope[id]
		if !ok || other != scope {
			return false
		}
	}
	for i, scope := range a.tempScopes {
		if b.tempScopes[i] != scope {
			return false
		}
	}
	return true
}

var borrowLattice = dataflow.Lattice[*borrowState]{
	Clone: func(s *borrowState) *borrowState { return s.clone() },
	Equal: borrowStatesEqual,
	Join:  joinBorrowStates,
	Alive: func(s *borrowState) bool { return s != nil && s.reachable },
}

type borrowBreak struct {
	state *borrowState
	value borrowRefValue
}

type borrowLoop struct {
	breaks         []borrowBreak
	continueStates []*borrowState
	tempDepth      int // 循环边界处的 tempScopes 深度，break/continue 需回卷到此层
}

type borrowChecker struct {
	reporter        *report.Reporter
	typeCtx         *types.Context
	analyzer        *Analyzer
	trait           *hir.Trait
	assumptions     *validationAssumptions
	live            *liveChecker
	siteLoan        map[*hir.BorrowExpr]map[string]int
	infos           map[int]*loanInfo
	nextLoanID      int
	nextTempScope   int
	loops           []*borrowLoop
	captureLoan     map[*hir.Capture]int
	captureLocal    map[*hir.Capture]*hir.Local
	modeCaptureLoan map[*hir.Capture]int
	captureSiteLoan map[*hir.Capture]map[string]int
	scopes          *lexicalScopes
	constIdx        map[*hir.IndexExpr]constantIndexResult
	protectedRefs   map[*hir.Local]bool
	permanentLoans  map[int]bool
	deferConflicts  bool
}

type borrowRefValue struct {
	loans map[int]bool
}

func (v borrowRefValue) clone() borrowRefValue {
	out := borrowRefValue{loans: make(map[int]bool, len(v.loans))}
	for id := range v.loans {
		out.loans[id] = true
	}
	return out
}

func (v *borrowRefValue) add(id int) {
	if v.loans == nil {
		v.loans = make(map[int]bool)
	}
	v.loans[id] = true
}

func (v *borrowRefValue) merge(other borrowRefValue) {
	for id := range other.loans {
		v.add(id)
	}
}

func (a *Analyzer) checkBorrows(pkg *hir.Package) {
	if pkg == nil || a.reporter.HasErrors() {
		return
	}
	seen := make(map[*hir.Function]bool)
	check := func(fn *hir.Function) {
		if fn == nil || fn.Body == nil || seen[fn] {
			return
		}
		seen[fn] = true
		lc := newLiveChecker()
		lc.computeFunction(fn)
		bc := &borrowChecker{
			reporter:        a.reporter,
			typeCtx:         a.typeCtx,
			analyzer:        a,
			live:            lc,
			siteLoan:        make(map[*hir.BorrowExpr]map[string]int),
			infos:           make(map[int]*loanInfo),
			captureLoan:     make(map[*hir.Capture]int),
			captureLocal:    make(map[*hir.Capture]*hir.Local),
			modeCaptureLoan: make(map[*hir.Capture]int),
			captureSiteLoan: make(map[*hir.Capture]map[string]int),
			constIdx:        make(map[*hir.IndexExpr]constantIndexResult),
			permanentLoans:  make(map[int]bool),
		}
		bc.checkFunction(fn)
	}
	for _, fn := range pkg.Functions {
		check(fn)
	}
	for _, fn := range pkg.HiddenFunctions {
		check(fn)
	}
}

func (c *borrowChecker) isCopy(t types.Type) bool {
	if c.analyzer != nil {
		return c.analyzer.isCopyForOwnershipWithAssumptions(t, c.trait, c.assumptions)
	}
	return c.typeCtx != nil && c.typeCtx.IsCopy(t)
}

func (c *borrowChecker) checkFunction(fn *hir.Function) {
	if c.analyzer != nil {
		c.trait = c.analyzer.ownershipTraitForFunction(fn)
		c.assumptions = c.analyzer.ownershipAssumptionsForFunction(fn)
	}
	c.scopes = collectLexicalScopes(fn)
	state := newBorrowState()
	// 为闭包的共享/可变借用捕获建立闭包调用期间的合成 loan。
	for _, cap := range fn.Captures {
		if cap == nil || (cap.Mode != hir.CaptureShared && cap.Mode != hir.CaptureMut) {
			continue
		}
		owner := cap.OriginLocal
		if owner == nil {
			owner = cap.PlaceLocal
		}
		if owner == nil {
			continue
		}
		pos := owner.Pos
		id := c.newLoanInfo(borrowPlace{local: owner}, cap.Mode == hir.CaptureMut, nil, pos)
		state.active[id] = true
		c.modeCaptureLoan[cap] = id
		c.permanentLoans[id] = true
	}
	// 为引用参数建立合成 loan，表示函数调用期间指向外部 place 的借用。
	for _, param := range fn.Params {
		if param == nil || param.Local == nil {
			continue
		}
		ref, ok := param.Local.Type.(*types.Ref)
		if !ok {
			continue
		}
		id := c.newLoanInfo(borrowPlace{local: param.Local}, ref.Mutable, nil, param.Local.Pos)
		state.active[id] = true
		state.holders[id] = map[*hir.Local]bool{param.Local: true}
		state.refs[param.Local] = map[int]bool{id: true}
	}
	c.pushTempScope(state)
	_ = c.checkBlock(fn.Body, state, false)
	c.popTempScope(state)
}

func (c *borrowChecker) newLoanInfo(place borrowPlace, mutable bool, parents []int, pos reader.Position) int {
	return c.newLoanInfoPlaces([]borrowPlace{place}, mutable, parents, pos)
}

func (c *borrowChecker) newLoanInfoPlaces(places []borrowPlace, mutable bool, parents []int, pos reader.Position) int {
	c.nextLoanID++
	id := c.nextLoanID
	c.infos[id] = &loanInfo{
		id:      id,
		places:  append([]borrowPlace(nil), places...),
		mutable: mutable,
		parents: append([]int(nil), parents...),
		pos:     pos,
	}
	return id
}

func (c *borrowChecker) loanStableIdentity(id int) string {
	info := c.infos[id]
	if info == nil {
		return fmt.Sprintf("id:%d", id)
	}
	parts := make([]string, len(info.places))
	for i, p := range info.places {
		parts[i] = fmt.Sprintf("%p:%s", p.local, moveStepsKey(p.steps))
	}
	sort.Strings(parts)
	mut := "0"
	if info.mutable {
		mut = "1"
	}
	return mut + ":" + strings.Join(parts, ",")
}

func (c *borrowChecker) loanSiteSignature(places []borrowPlace, mutable bool, parents map[int]bool) string {
	parts := make([]string, len(places))
	for i, p := range places {
		parts[i] = fmt.Sprintf("%p:%s", p.local, moveStepsKey(p.steps))
	}
	sort.Strings(parts)
	seenParents := make(map[string]bool, len(parents))
	parentKeys := make([]string, 0, len(parents))
	for id := range parents {
		key := c.loanStableIdentity(id)
		if seenParents[key] {
			continue
		}
		seenParents[key] = true
		parentKeys = append(parentKeys, key)
	}
	sort.Strings(parentKeys)
	var b strings.Builder
	if mutable {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	b.WriteString(strings.Join(parts, ","))
	b.WriteByte('|')
	b.WriteString(strings.Join(parentKeys, ";"))
	return b.String()
}

func (c *borrowChecker) pushTempScope(s *borrowState) {
	c.nextTempScope++
	s.tempScopes = append(s.tempScopes, c.nextTempScope)
}

func (c *borrowChecker) popTempScope(s *borrowState) {
	if s == nil || len(s.tempScopes) == 0 {
		return
	}
	id := s.tempScopes[len(s.tempScopes)-1]
	s.tempScopes = s.tempScopes[:len(s.tempScopes)-1]
	for loan, scope := range s.tempScope {
		if scope != id {
			continue
		}
		delete(s.tempScope, loan)
		c.maybeDeactivate(s, loan)
	}
}

// unwindTempScopes 将状态回卷到指定深度的临时作用域边界，并释放/停用被弹出作用域的临时 loan。
func (c *borrowChecker) unwindTempScopes(s *borrowState, depth int) {
	if s == nil {
		return
	}
	if depth < 0 {
		depth = 0
	}
	for len(s.tempScopes) > depth {
		c.popTempScope(s)
	}
}

func (c *borrowChecker) markTemp(s *borrowState, loan int) {
	if s == nil || len(s.tempScopes) == 0 {
		return
	}
	s.tempScope[loan] = s.tempScopes[len(s.tempScopes)-1]
}

func (c *borrowChecker) maybeDeactivate(s *borrowState, loan int) {
	if s == nil || !s.active[loan] {
		return
	}
	if c.permanentLoans[loan] {
		return
	}
	if len(s.holders[loan]) > 0 {
		return
	}
	if _, ok := s.tempScope[loan]; ok {
		return
	}
	delete(s.active, loan)
}

func (c *borrowChecker) removeHolder(s *borrowState, local *hir.Local, loan int) {
	if h := s.holders[loan]; h != nil {
		delete(h, local)
		if len(h) == 0 {
			delete(s.holders, loan)
		}
	}
	c.maybeDeactivate(s, loan)
}

// placeUnderActiveLoan 报告局部自身（或其 place 前缀）是否正被某个活动 loan 借用。
// 被借用的引用/函数局部持有的 loan 不能仅因局部在活跃性分析中死亡就被释放，
// 否则通过引用间接调用/访问时会丢掉其捕获借用或底层借用。
func (c *borrowChecker) placeUnderActiveLoan(s *borrowState, local *hir.Local) bool {
	if s == nil || local == nil {
		return false
	}
	for id := range s.active {
		info := c.infos[id]
		if info == nil {
			continue
		}
		for _, place := range info.places {
			if place.local == local {
				return true
			}
		}
	}
	return false
}

func (c *borrowChecker) releaseDeadRefs(s *borrowState, live liveSet) {
	if s == nil || live == nil {
		return
	}
	// 先基于调用前的活动 loan 快照确定释放集合，避免 map 遍历顺序导致
	// 相互引用局部（如 rf 借用 f）的释放结果不确定。
	var released []*hir.Local
	for local := range s.refs {
		if live[local] || c.protectedRefs[local] {
			continue
		}
		if c.placeUnderActiveLoan(s, local) {
			continue
		}
		released = append(released, local)
	}
	for _, local := range released {
		loans := s.refs[local]
		delete(s.refs, local)
		for loan := range loans {
			c.removeHolder(s, local, loan)
		}
	}
}

func (c *borrowChecker) releaseDeadRefsBeforeStmt(stmt hir.Stmt, s *borrowState) {
	if stmt == nil || s == nil || !s.reachable || c.live == nil {
		return
	}
	if liveIn, ok := c.live.stmtLiveIn[stmt]; ok {
		c.releaseDeadRefs(s, liveIn)
	}
}

func (c *borrowChecker) releaseDeadRefsBeforeExpr(expr hir.Expr, s *borrowState) {
	if expr == nil || s == nil || !s.reachable || c.live == nil {
		return
	}
	if liveIn, ok := c.live.exprLiveIn[expr]; ok {
		c.releaseDeadRefs(s, liveIn)
	}
}

func (c *borrowChecker) transferToLocal(s *borrowState, local *hir.Local, loans map[int]bool, liveAfter liveSet) {
	if s == nil || local == nil {
		return
	}
	old := s.refs[local]
	for id := range old {
		if !loans[id] {
			c.removeHolder(s, local, id)
		}
	}
	if len(loans) == 0 {
		delete(s.refs, local)
		return
	}
	set := make(map[int]bool, len(loans))
	for id := range loans {
		set[id] = true
		s.active[id] = true
		if s.holders[id] == nil {
			s.holders[id] = make(map[*hir.Local]bool)
		}
		s.holders[id][local] = true
		delete(s.tempScope, id)
		c.checkLoanOutlivesTarget(local, id, liveAfter)
	}
	s.refs[local] = set
}

func (c *borrowChecker) checkLoanOutlivesTarget(target *hir.Local, loanID int, liveAfter liveSet) {
	if c.scopes == nil || target == nil {
		return
	}
	targetScope, ok := c.scopes.locals[target]
	if !ok {
		return
	}
	if liveAfter != nil && !liveAfter[target] {
		// NLL：目标引用在赋值后不再使用，借用区域在赋值处结束。
		return
	}
	info := c.infos[loanID]
	if info == nil {
		return
	}
	for _, place := range info.places {
		if place.local == nil || place.local == target {
			continue
		}
		ownerScope, ok := c.scopes.locals[place.local]
		if !ok {
			continue
		}
		if c.scopes.contains(ownerScope, targetScope) {
			continue
		}
		diag := report.NewError(
			info.pos, report.ReferenceEscape,
			"borrow of `%s` does not live long enough for reference `%s`", place.local.Name, target.Name,
		)
		diag.WithLabel(place.local.Pos, "borrowed value `%s` is declared in an inner scope here", place.local.Name)
		diag.WithLabel(target.Pos, "reference `%s` is declared in an outer scope here", target.Name)
		diag.WithHelp("keep the borrow within the borrowed value's lexical scope, or move the owned value instead")
		c.reporter.Report(diag)
		return
	}
}

func (c *borrowChecker) moveOutRefLocal(s *borrowState, local *hir.Local, loans map[int]bool) {
	if s == nil || local == nil {
		return
	}
	for id := range loans {
		c.markTemp(s, id)
		c.removeHolder(s, local, id)
	}
	delete(s.refs, local)
}

func placesOverlap(a, b borrowPlace) bool {
	if a.local == nil || b.local == nil || a.local != b.local {
		return false
	}
	n := len(a.steps)
	if len(b.steps) < n {
		n = len(b.steps)
	}
	for i := 0; i < n; i++ {
		sa, sb := a.steps[i], b.steps[i]
		if sa.kind != sb.kind || sa.index != sb.index {
			return false
		}
	}
	return true
}

func placeOverlapsAny(places []borrowPlace, target borrowPlace) bool {
	for _, p := range places {
		if placesOverlap(p, target) {
			return true
		}
	}
	return false
}

func placesOverlapLists(a, b []borrowPlace) bool {
	for _, pa := range a {
		for _, pb := range b {
			if placesOverlap(pa, pb) {
				return true
			}
		}
	}
	return false
}

func borrowPlaceName(p borrowPlace) string {
	return placeDisplay(movePlace{local: p.local, steps: p.steps})
}

func (c *borrowChecker) sortedActive(s *borrowState) []int {
	ids := make([]int, 0, len(s.active))
	for id := range s.active {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func (c *borrowChecker) sortedLoans(loans map[int]bool) []int {
	ids := make([]int, 0, len(loans))
	for id := range loans {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func (c *borrowChecker) isAncestor(ancestor, descendant int) bool {
	if ancestor == descendant {
		return false
	}
	seen := make(map[int]bool)
	var visit func(int) bool
	visit = func(id int) bool {
		if id == ancestor {
			return true
		}
		if seen[id] {
			return false
		}
		seen[id] = true
		info := c.infos[id]
		if info == nil {
			return false
		}
		for _, parent := range info.parents {
			if visit(parent) {
				return true
			}
		}
		return false
	}
	info := c.infos[descendant]
	if info == nil {
		return false
	}
	for _, parent := range info.parents {
		if visit(parent) {
			return true
		}
	}
	return false
}

type borrowAccessMode uint8

const (
	accessRead borrowAccessMode = iota
	accessMove
	accessWrite
	accessBorrowShared
	accessBorrowMut
)

func (m borrowAccessMode) String() string {
	switch m {
	case accessRead:
		return "read"
	case accessMove:
		return "move"
	case accessWrite:
		return "write"
	case accessBorrowShared:
		return "borrow"
	case accessBorrowMut:
		return "mutably borrow"
	default:
		return "access"
	}
}

func (c *borrowChecker) reportOwnerConflict(pos reader.Position, place borrowPlace, mode borrowAccessMode, conflict *loanInfo) {
	if conflict == nil {
		return
	}
	name := borrowPlaceName(place)
	var msg string
	switch mode {
	case accessRead:
		msg = fmt.Sprintf("cannot read `%s` because it is mutably borrowed", name)
	case accessMove:
		msg = fmt.Sprintf("cannot move `%s` because it is borrowed", name)
	case accessWrite:
		msg = fmt.Sprintf("cannot assign to `%s` because it is borrowed", name)
	case accessBorrowShared:
		msg = fmt.Sprintf("cannot borrow `%s` because it is mutably borrowed", name)
	case accessBorrowMut:
		msg = fmt.Sprintf("cannot mutably borrow `%s` because it is already borrowed", name)
	default:
		msg = fmt.Sprintf("cannot access `%s` because it is borrowed", name)
	}
	kind := "shared"
	if conflict.mutable {
		kind = "mutable"
	}
	diag := report.NewError(pos, report.BorrowConflict, "%s", msg)
	diag.WithLabel(conflict.pos, "conflicting %s borrow occurs here", kind)
	diag.WithHelp("end the conflicting borrow before this access, or borrow disjoint fields")
	c.reporter.Report(diag)
}

func (c *borrowChecker) reportRefConflict(pos reader.Position, place borrowPlace, conflict *loanInfo, mutable bool) {
	if conflict == nil {
		return
	}
	kind := "shared"
	if conflict.mutable {
		kind = "mutable"
	}
	diag := report.NewError(
		pos, report.BorrowConflict,
		"cannot use reference to `%s` while another borrow is still active", borrowPlaceName(place),
	)
	diag.WithLabel(conflict.pos, "conflicting %s borrow occurs here", kind)
	if mutable {
		diag.WithHelp("wait until the conflicting borrow is no longer used, or end it earlier")
	} else {
		diag.WithHelp("end the conflicting borrow before using this reference")
	}
	c.reporter.Report(diag)
}

func (c *borrowChecker) checkOwnerAccess(s *borrowState, places []borrowPlace, mode borrowAccessMode, pos reader.Position) bool {
	if s == nil || len(places) == 0 {
		return true
	}
	for _, id := range c.sortedActive(s) {
		info := c.infos[id]
		if info == nil {
			continue
		}
		for _, place := range places {
			if !placeOverlapsAny(info.places, place) {
				continue
			}
			conflict := false
			switch mode {
			case accessRead:
				conflict = info.mutable
			case accessBorrowShared:
				conflict = info.mutable
			case accessMove, accessWrite, accessBorrowMut:
				conflict = true
			}
			if conflict {
				if c.deferConflicts {
					continue
				}
				c.reportOwnerConflict(pos, place, mode, info)
				return false
			}
		}
	}
	return true
}

func (c *borrowChecker) loanLineage(loans map[int]bool) map[int]bool {
	out := make(map[int]bool, len(loans))
	var visit func(int)
	visit = func(id int) {
		if id == 0 || out[id] {
			return
		}
		out[id] = true
		if info := c.infos[id]; info != nil {
			for _, parent := range info.parents {
				visit(parent)
			}
		}
	}
	for id := range loans {
		visit(id)
	}
	return out
}

func (c *borrowChecker) checkNewLoanConflicts(s *borrowState, places []borrowPlace, mutable bool, parents map[int]bool, pos reader.Position) bool {
	if s == nil || len(places) == 0 {
		return true
	}
	lineage := c.loanLineage(parents)
	for _, id := range c.sortedActive(s) {
		if lineage[id] {
			continue
		}
		info := c.infos[id]
		if info == nil {
			continue
		}
		for _, place := range places {
			if !placeOverlapsAny(info.places, place) {
				continue
			}
			if mutable || info.mutable {
				if c.deferConflicts {
					continue
				}
				mode := accessBorrowShared
				if mutable {
					mode = accessBorrowMut
				}
				c.reportOwnerConflict(pos, place, mode, info)
				return false
			}
		}
	}
	return true
}

func (c *borrowChecker) checkRefAccess(s *borrowState, loans map[int]bool, mode borrowAccessMode, pos reader.Position) bool {
	if s == nil || len(loans) == 0 {
		return true
	}
	write := mode == accessWrite || mode == accessMove || mode == accessBorrowMut
	for _, id := range c.sortedLoans(loans) {
		if !s.active[id] {
			continue
		}
		info := c.infos[id]
		if info == nil {
			continue
		}
		if write && !info.mutable {
			// 可变性错误通常已由 place 可变性检查报告；这里只避免放行写穿共享引用。
			continue
		}
		for _, otherID := range c.sortedActive(s) {
			if otherID == id {
				continue
			}
			if loans[otherID] && len(s.holders[otherID]) <= 1 {
				// 同一引用值在循环合并后可能携带多个备选 loan；它们不是同时持有的别名。
				continue
			}
			other := c.infos[otherID]
			if other == nil || !placesOverlapLists(info.places, other.places) {
				continue
			}
			if c.isAncestor(otherID, id) {
				continue
			}
			if c.isAncestor(id, otherID) {
				if write || info.mutable || other.mutable {
					if c.deferConflicts {
						continue
					}
					c.reportRefConflict(pos, info.places[0], other, write)
					return false
				}
				continue
			}
			if mode == accessRead && !info.mutable && !other.mutable {
				continue
			}
			if c.deferConflicts {
				continue
			}
			c.reportRefConflict(pos, info.places[0], other, write)
			return false
		}
	}
	return true
}

func (c *borrowChecker) checkRefBorrowable(s *borrowState, parents map[int]bool, places []borrowPlace, mutable bool, pos reader.Position) bool {
	if s == nil || len(parents) == 0 {
		return true
	}
	for _, pid := range c.sortedLoans(parents) {
		if !s.active[pid] {
			continue
		}
		parent := c.infos[pid]
		if parent == nil {
			continue
		}
		if mutable && !parent.mutable {
			// 可变借用共享引用由 analyzeBorrow 报告。
			continue
		}
		for _, otherID := range c.sortedActive(s) {
			if otherID == pid {
				continue
			}
			if parents[otherID] && len(s.holders[otherID]) <= 1 {
				continue
			}
			if !c.isAncestor(pid, otherID) {
				continue
			}
			child := c.infos[otherID]
			if child == nil {
				continue
			}
			if len(places) > 0 && !placesOverlapLists(child.places, places) {
				continue
			}
			if mutable || child.mutable {
				if c.deferConflicts {
					continue
				}
				c.reportOwnerConflict(pos, parent.places[0], func() borrowAccessMode {
					if mutable {
						return accessBorrowMut
					}
					return accessBorrowShared
				}(), child)
				return false
			}
		}
	}
	return true
}

type borrowPlaceResult struct {
	places     []borrowPlace
	parents    map[int]bool
	throughRef bool
	known      bool
}

func (r borrowPlaceResult) clone() borrowPlaceResult {
	out := borrowPlaceResult{
		places:     append([]borrowPlace(nil), r.places...),
		parents:    make(map[int]bool, len(r.parents)),
		throughRef: r.throughRef,
		known:      r.known,
	}
	for id := range r.parents {
		out.parents[id] = true
	}
	return out
}

func (c *borrowChecker) resolvePlace(expr hir.Expr, s *borrowState) borrowPlaceResult {
	if expr == nil || s == nil || !s.reachable {
		return borrowPlaceResult{}
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local == nil {
			return borrowPlaceResult{}
		}
		return borrowPlaceResult{
			places: []borrowPlace{{local: e.Local}},
			known:  true,
		}
	case *hir.FieldExpr:
		step := moveStep{kind: moveFieldStep, index: uint64(e.FieldIndex), name: e.Field}
		if e.AutoDeref {
			refVal := c.evalExpr(e.Base, s)
			places := c.expandPlaces(s, refVal.loans, step)
			if len(places) == 0 {
				return borrowPlaceResult{}
			}
			return borrowPlaceResult{
				places:     places,
				parents:    refVal.loans,
				throughRef: true,
				known:      true,
			}
		}
		base := c.resolvePlace(e.Base, s)
		if !base.known {
			return borrowPlaceResult{}
		}
		places := make([]borrowPlace, 0, len(base.places))
		for _, p := range base.places {
			np := borrowPlace{local: p.local, steps: append(append([]moveStep(nil), p.steps...), step)}
			places = append(places, np)
		}
		return borrowPlaceResult{
			places:     places,
			parents:    base.parents,
			throughRef: base.throughRef,
			known:      true,
		}
	case *hir.IndexExpr:
		base := c.resolvePlace(e.Base, s)
		if !base.known {
			return borrowPlaceResult{}
		}
		if !e.IsTuple && e.Index != nil {
			// 下标求值期间不能释放被索引 place 依赖的引用/loan，
			// 否则后面的访问检查会漏掉与子借用的冲突。
			protected := c.protectRefHolders(s, base.parents)
			_ = c.evalExpr(e.Index, s)
			c.protectedRefs = protected
		}
		var step *moveStep
		if e.IsTuple {
			st := moveStep{kind: moveTupleStep, index: uint64(e.TupleIndex)}
			step = &st
		} else if idx, ok := c.constantArrayIndex(e); ok {
			st := moveStep{kind: moveArrayStep, index: idx}
			step = &st
		} else {
			// 运行期下标保守视为借用整个数组。
			return borrowPlaceResult{
				places:     base.places,
				parents:    base.parents,
				throughRef: base.throughRef,
				known:      true,
			}
		}
		places := make([]borrowPlace, 0, len(base.places))
		for _, p := range base.places {
			np := borrowPlace{local: p.local, steps: append(append([]moveStep(nil), p.steps...), *step)}
			places = append(places, np)
		}
		return borrowPlaceResult{
			places:     places,
			parents:    base.parents,
			throughRef: base.throughRef,
			known:      true,
		}
	case *hir.CaptureRef:
		if e.Capture == nil {
			return borrowPlaceResult{}
		}
		switch e.Capture.Mode {
		case hir.CaptureShared, hir.CaptureMut:
			id := c.modeCaptureLoan[e.Capture]
			info := c.infos[id]
			if info == nil || len(info.places) == 0 {
				return borrowPlaceResult{}
			}
			return borrowPlaceResult{
				places:     append([]borrowPlace(nil), info.places...),
				parents:    map[int]bool{id: true},
				throughRef: true,
				known:      true,
			}
		default:
			if e.Capture.PlaceLocal == nil {
				return borrowPlaceResult{}
			}
			return borrowPlaceResult{
				places: []borrowPlace{{local: e.Capture.PlaceLocal}},
				known:  true,
			}
		}
	case *hir.DerefExpr:
		refVal := c.evalExpr(e.Value, s)
		if len(refVal.loans) == 0 {
			return borrowPlaceResult{}
		}
		places := c.expandPlaces(s, refVal.loans, moveStep{})
		if len(places) == 0 {
			return borrowPlaceResult{}
		}
		return borrowPlaceResult{
			places:     places,
			parents:    refVal.loans,
			throughRef: true,
			known:      true,
		}
	default:
		return borrowPlaceResult{}
	}
}

func (c *borrowChecker) constantArrayIndex(e *hir.IndexExpr) (uint64, bool) {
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

func (c *borrowChecker) expandPlaces(s *borrowState, loans map[int]bool, step moveStep) []borrowPlace {
	var result []borrowPlace
	hasStep := step.kind != 0
	for _, id := range c.sortedLoans(loans) {
		info := c.infos[id]
		if info == nil {
			continue
		}
		for _, p := range info.places {
			np := borrowPlace{local: p.local, steps: append([]moveStep(nil), p.steps...)}
			if hasStep {
				np.steps = append(np.steps, step)
			}
			duplicate := false
			for _, existing := range result {
				if existing.local == np.local && moveStepsEqual(existing.steps, np.steps) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				result = append(result, np)
			}
		}
	}
	return result
}

func (c *borrowChecker) checkPlaceAccess(expr hir.Expr, s *borrowState, mode borrowAccessMode) borrowPlaceResult {
	res := c.resolvePlace(expr, s)
	if !res.known {
		return res
	}
	pos := expr.Position()
	if res.throughRef {
		if mode == accessBorrowShared || mode == accessBorrowMut {
			mutable := mode == accessBorrowMut
			if !c.checkRefBorrowable(s, res.parents, res.places, mutable, pos) {
				return borrowPlaceResult{}
			}
		} else {
			if !c.checkRefAccess(s, res.parents, mode, pos) {
				return borrowPlaceResult{}
			}
		}
		return res
	}
	if mode != accessBorrowShared && mode != accessBorrowMut {
		if !c.checkOwnerAccess(s, res.places, mode, pos) {
			return borrowPlaceResult{}
		}
	}
	return res
}

func isPlaceHIR(expr hir.Expr) bool {
	switch expr.(type) {
	case *hir.LocalRef, *hir.CaptureRef, *hir.FieldExpr, *hir.IndexExpr, *hir.DerefExpr:
		return true
	default:
		return false
	}
}

// exprCarriesLoans 报告表达式结果是否可能携带需要继续传播的借用 loan
// （引用值以及携带捕获借用的闭包/函数值）。
func (c *borrowChecker) exprCarriesLoans(expr hir.Expr) bool {
	if expr == nil {
		return false
	}
	switch exprType(expr).(type) {
	case *types.Ref, *types.Function:
		return true
	default:
		return false
	}
}

// evalTempScopedExpr 在独立临时作用域中求值表达式，使条件/scrutinee 的
// 临时借用不会泄漏到后续分支，同时保留表达式结果本身携带的借用。
func (c *borrowChecker) evalTempScopedExpr(expr hir.Expr, s *borrowState) borrowRefValue {
	if expr == nil || s == nil || !s.reachable {
		return borrowRefValue{}
	}
	c.pushTempScope(s)
	val := c.evalExpr(expr, s)
	c.popTempScope(s)
	if s == nil || !s.reachable {
		return val
	}
	for id := range val.loans {
		if s.active[id] {
			continue
		}
		s.active[id] = true
		if s.holders[id] == nil {
			s.holders[id] = make(map[*hir.Local]bool)
		}
		c.markTemp(s, id)
	}
	return val
}

func (c *borrowChecker) evalExpr(expr hir.Expr, s *borrowState) borrowRefValue {
	if expr == nil || s == nil || !s.reachable {
		return borrowRefValue{}
	}
	c.releaseDeadRefsBeforeExpr(expr, s)
	var result borrowRefValue
	switch e := expr.(type) {
	case *hir.IntLit, *hir.FloatLit, *hir.BoolLit, *hir.StrLit, *hir.ConstRef, *hir.GlobalRef, *hir.FunctionValueExpr:
	case *hir.FnExpr:
		result = c.evalClosureCaptureLoans(e, s)
	case *hir.CaptureRef:
		result = c.evalCaptureRef(e, s)
	case *hir.LocalRef:
		if e.Local == nil {
			break
		}
		if _, ok := e.Local.Type.(*types.Ref); ok {
			if loans := s.refs[e.Local]; len(loans) > 0 {
				result = borrowRefValue{loans: make(map[int]bool, len(loans))}
				for id := range loans {
					result.loans[id] = true
				}
			}
			if e.Move {
				c.moveOutRefLocal(s, e.Local, result.loans)
			}
			break
		}
		if _, ok := e.Local.Type.(*types.Function); ok {
			mode := accessRead
			if e.Move {
				mode = accessMove
			}
			_ = c.checkPlaceAccess(e, s, mode)
			if loans := s.refs[e.Local]; len(loans) > 0 {
				result = borrowRefValue{loans: make(map[int]bool, len(loans))}
				for id := range loans {
					result.loans[id] = true
				}
			}
			if e.Move {
				for id := range result.loans {
					c.markTemp(s, id)
				}
				c.moveOutRefLocal(s, e.Local, result.loans)
			}
			break
		}
		mode := accessRead
		if e.Move {
			mode = accessMove
		}
		res := c.checkPlaceAccess(e, s, mode)
		_ = res
	case *hir.FieldExpr:
		mode := accessRead
		if e.Move {
			mode = accessMove
		}
		if e.AutoDeref {
			refVal := c.evalExpr(e.Base, s)
			_ = c.checkRefAccess(s, refVal.loans, accessRead, e.Position())
		} else if isPlaceHIR(e.Base) {
			_ = c.checkPlaceAccess(e, s, mode)
		} else {
			_ = c.evalExpr(e.Base, s)
		}
	case *hir.IndexExpr:
		mode := accessRead
		if e.Move {
			mode = accessMove
		}
		if isPlaceHIR(e.Base) {
			res := c.resolvePlace(e, s)
			if res.known {
				pos := e.Position()
				if res.throughRef {
					if !c.checkRefAccess(s, res.parents, mode, pos) {
						break
					}
				} else if !c.checkOwnerAccess(s, res.places, mode, pos) {
					break
				}
			} else {
				_ = c.evalExpr(e.Base, s)
				if !e.IsTuple && e.Index != nil {
					_ = c.evalExpr(e.Index, s)
				}
			}
		} else {
			_ = c.evalExpr(e.Base, s)
			if !e.IsTuple && e.Index != nil {
				_ = c.evalExpr(e.Index, s)
			}
		}
	case *hir.DerefExpr:
		refVal := c.evalExpr(e.Value, s)
		_ = c.checkRefAccess(s, refVal.loans, accessRead, e.Position())
	case *hir.BorrowExpr:
		target := c.resolvePlace(e.Value, s)
		if target.known && len(target.places) > 0 {
			refType, ok := e.Type.(*types.Ref)
			mutable := ok && refType.Mutable
			if target.throughRef {
				if !c.checkRefBorrowable(s, target.parents, target.places, mutable, e.Position()) {
					break
				}
			}
			if !c.checkNewLoanConflicts(s, target.places, mutable, target.parents, e.Position()) {
				break
			}
			id := c.loanForSite(e, target.places, mutable, target.parents)
			s.active[id] = true
			if s.holders[id] == nil {
				s.holders[id] = make(map[*hir.Local]bool)
			}
			c.markTemp(s, id)
			result.add(id)
		}
	case *hir.AssignExpr:
		c.releaseDeadRefsBeforeExpr(e.Value, s)
		rhs := c.evalExpr(e.Value, s)
		if s.reachable {
			if live, ok := c.live.exprLiveOut[e.Value]; ok {
				c.releaseDeadRefs(s, live)
			}
			if e.Compound != nil {
				// 复合赋值在右值之后求值一次目标 place，读取旧值并写回结果。
				_ = c.checkPlaceAccess(e.Target, s, accessWrite)
			} else {
				c.checkAssignTarget(e, s, rhs)
			}
		}
	case *hir.CallExpr:
		// callee 与实参共享调用临时作用域：callee 结果携带的捕获借用必须在
		// 实参求值期间保持活跃，实参临时借用则随调用结束释放。
		c.pushTempScope(s)
		calleeVal := borrowRefValue{}
		if e.CalleeValue != nil {
			calleeVal = c.evalExpr(e.CalleeValue, s)
		}
		for id := range calleeVal.loans {
			s.active[id] = true
			if s.holders[id] == nil {
				s.holders[id] = make(map[*hir.Local]bool)
			}
			c.markTemp(s, id)
		}
		for _, arg := range e.Args {
			argVal := c.evalExpr(arg, s)
			for id := range argVal.loans {
				s.active[id] = true
				if s.holders[id] == nil {
					s.holders[id] = make(map[*hir.Local]bool)
				}
				c.markTemp(s, id)
			}
		}
		c.popTempScope(s)
		if !c.exprCarriesLoans(e) {
			if live, ok := c.live.exprLiveOut[e]; ok {
				c.releaseDeadRefs(s, live)
			}
		}
	case *hir.BinaryExpr:
		_ = c.evalExpr(e.Left, s)
		_ = c.evalExpr(e.Right, s)
	case *hir.LogicalExpr:
		_ = c.evalExpr(e.Left, s)
		base := s.clone()
		_ = c.evalExpr(e.Right, base)
		*s = *borrowLattice.Join([]*borrowState{s, base})
	case *hir.UnaryExpr:
		_ = c.evalExpr(e.Operand, s)
	case *hir.CastExpr:
		result = c.evalExpr(e.Value, s)
	case *hir.TupleLit:
		for _, elem := range e.Elems {
			_ = c.evalExpr(elem, s)
		}
	case *hir.ArrayLit:
		for _, elem := range e.Elems {
			_ = c.evalExpr(elem, s)
		}
	case *hir.StructLit:
		for _, idx := range structEvalOrder(e) {
			_ = c.evalExpr(e.Fields[idx], s)
		}
	case *hir.EnumLit:
		if e.Payload != nil {
			_ = c.evalExpr(e.Payload, s)
		}
	case *hir.BlockExpr:
		result = c.checkBlock(e.Block, s, c.exprCarriesLoans(e))
	case *hir.IfExpr:
		_ = c.evalTempScopedExpr(e.Cond, s)
		base := s.clone()
		thenState := base.clone()
		thenVal := c.checkBlock(e.Then, thenState, c.exprCarriesLoans(e))
		elseState := base.clone()
		elseVal := borrowRefValue{}
		if e.Else != nil {
			elseVal = c.evalExpr(e.Else, elseState)
		}
		*s = *borrowLattice.Join([]*borrowState{thenState, elseState})
		if c.exprCarriesLoans(e) {
			result = thenVal
			result.merge(elseVal)
		}
	case *hir.MatchExpr:
		scrutVal := c.evalTempScopedExpr(e.Scrutinee, s)
		sourceRes := c.resolveMatchSource(e.Scrutinee, s)
		var sourceLocal *hir.Local
		if lr, ok := e.Scrutinee.(*hir.LocalRef); ok {
			sourceLocal = lr.Local
		}
		var armStates []*borrowState
		for _, arm := range e.Arms {
			if arm == nil {
				continue
			}
			armState := s.clone()
			c.checkMatchPatternMove(arm.Pattern, e.ScrutineeType, sourceRes, armState, e.Scrutinee.Position())
			c.applyBorrowPattern(arm.Pattern, e.ScrutineeType, scrutVal, sourceLocal, armState)
			val := borrowRefValue{}
			if arm.Value != nil {
				val = c.evalExpr(arm.Value, armState)
			}
			if c.exprCarriesLoans(e) {
				result.merge(val)
			}
			armStates = append(armStates, armState)
		}
		if len(armStates) == 0 {
			s.reachable = false
		} else {
			*s = *borrowLattice.Join(armStates)
		}
	case *hir.ForExpr:
		result = c.evalFor(e, s)
	}
	if s != nil && s.reachable && !c.exprCarriesLoans(expr) {
		if live, ok := c.live.exprLiveOut[expr]; ok {
			c.releaseDeadRefs(s, live)
		}
	}
	return result
}

// resolveMatchSource 在 scrutinee 已完成求值后解析其 place 结构，不再重复求值下标等子表达式。
// 经由引用解引用的 place 不在此返回，因为 move 检查已将其报告为非法移动。
func (c *borrowChecker) resolveMatchSource(expr hir.Expr, s *borrowState) borrowPlaceResult {
	if expr == nil || s == nil || !s.reachable {
		return borrowPlaceResult{}
	}
	switch e := expr.(type) {
	case *hir.LocalRef:
		if e.Local == nil {
			return borrowPlaceResult{}
		}
		return borrowPlaceResult{
			places: []borrowPlace{{local: e.Local}},
			known:  true,
		}
	case *hir.CaptureRef:
		if e.Capture == nil {
			return borrowPlaceResult{}
		}
		switch e.Capture.Mode {
		case hir.CaptureShared, hir.CaptureMut:
			id := c.modeCaptureLoan[e.Capture]
			info := c.infos[id]
			if info == nil || len(info.places) == 0 {
				return borrowPlaceResult{}
			}
			return borrowPlaceResult{
				places:     append([]borrowPlace(nil), info.places...),
				parents:    map[int]bool{id: true},
				throughRef: true,
				known:      true,
			}
		default:
			if e.Capture.PlaceLocal == nil {
				return borrowPlaceResult{}
			}
			return borrowPlaceResult{
				places: []borrowPlace{{local: e.Capture.PlaceLocal}},
				known:  true,
			}
		}
	case *hir.FieldExpr:
		if e.AutoDeref {
			return borrowPlaceResult{}
		}
		base := c.resolveMatchSource(e.Base, s)
		if !base.known {
			return borrowPlaceResult{}
		}
		step := moveStep{kind: moveFieldStep, index: uint64(e.FieldIndex), name: e.Field}
		places := make([]borrowPlace, 0, len(base.places))
		for _, p := range base.places {
			steps := append(append([]moveStep(nil), p.steps...), step)
			places = append(places, borrowPlace{local: p.local, steps: steps})
		}
		return borrowPlaceResult{
			places:     places,
			parents:    base.parents,
			throughRef: base.throughRef,
			known:      true,
		}
	case *hir.IndexExpr:
		base := c.resolveMatchSource(e.Base, s)
		if !base.known {
			return borrowPlaceResult{}
		}
		var step *moveStep
		if e.IsTuple {
			st := moveStep{kind: moveTupleStep, index: uint64(e.TupleIndex)}
			step = &st
		} else if idx, ok := c.constantArrayIndex(e); ok {
			st := moveStep{kind: moveArrayStep, index: idx}
			step = &st
		} else {
			return borrowPlaceResult{
				places:     base.places,
				parents:    base.parents,
				throughRef: base.throughRef,
				known:      true,
			}
		}
		places := make([]borrowPlace, 0, len(base.places))
		for _, p := range base.places {
			steps := append(append([]moveStep(nil), p.steps...), *step)
			places = append(places, borrowPlace{local: p.local, steps: steps})
		}
		return borrowPlaceResult{
			places:     places,
			parents:    base.parents,
			throughRef: base.throughRef,
			known:      true,
		}
	default:
		return borrowPlaceResult{}
	}
}

// patternMoveSteps 返回模式按值移动源 place 的相对 move 路径，与 move 检查的
// applyPattern 保持一致的移动/部分移动规则。
func (c *borrowChecker) patternMoveSteps(pattern hir.Pattern, typ types.Type, steps []moveStep) [][]moveStep {
	if pattern == nil {
		return nil
	}
	switch p := pattern.(type) {
	case *hir.WildcardPattern, *hir.LiteralPattern:
		return nil
	case *hir.BindingPattern:
		if typ != nil && !c.isCopy(typ) {
			return [][]moveStep{append([]moveStep(nil), steps...)}
		}
		return nil
	case *hir.TuplePattern:
		var elemTypes []types.Type
		if tuple, ok := typ.(*types.Tuple); ok {
			elemTypes = tuple.Elems
		}
		var out [][]moveStep
		for i, elem := range p.Elems {
			var elemType types.Type
			if i < len(elemTypes) {
				elemType = elemTypes[i]
			}
			childSteps := append(append([]moveStep(nil), steps...), moveStep{
				kind:  moveTupleStep,
				index: uint64(i),
			})
			out = append(out, c.patternMoveSteps(elem, elemType, childSteps)...)
		}
		return out
	case *hir.VariantPattern:
		if p.Payload == nil {
			return nil
		}
		var payloadType types.Type
		if _, en, ok := types.AsEnum(p.EnumType); ok &&
			p.VariantIndex >= 0 && p.VariantIndex < len(en.Variants) {
			payloadType = en.Variants[p.VariantIndex].Type
		}
		if len(c.patternMoveSteps(p.Payload, payloadType, nil)) > 0 {
			return [][]moveStep{append([]moveStep(nil), steps...)}
		}
		return nil
	}
	return nil
}

func (c *borrowChecker) checkMatchPatternMove(pattern hir.Pattern, typ types.Type, source borrowPlaceResult, s *borrowState, pos reader.Position) {
	if !source.known || len(source.places) == 0 || source.throughRef {
		return
	}
	rels := c.patternMoveSteps(pattern, typ, nil)
	if len(rels) == 0 {
		return
	}
	moved := make([]borrowPlace, 0, len(source.places)*len(rels))
	for _, base := range source.places {
		for _, rel := range rels {
			steps := make([]moveStep, 0, len(base.steps)+len(rel))
			steps = append(steps, base.steps...)
			steps = append(steps, rel...)
			moved = append(moved, borrowPlace{local: base.local, steps: steps})
		}
	}
	c.checkOwnerAccess(s, moved, accessMove, pos)
}

// applyBorrowPattern 是 move 模式应用的借用对应物：把匹配到的引用/闭包 loan 绑定到模式局部，
// 非 Copy 绑定移动时同时从源局部转移其 loan。
func (c *borrowChecker) applyBorrowPattern(pattern hir.Pattern, typ types.Type, val borrowRefValue, sourceLocal *hir.Local, state *borrowState) bool {
	if pattern == nil || state == nil {
		return false
	}
	switch p := pattern.(type) {
	case *hir.WildcardPattern, *hir.LiteralPattern:
		return false
	case *hir.BindingPattern:
		moved := typ != nil && !c.isCopy(typ)
		if p.Local != nil {
			if len(val.loans) > 0 || isRefLocal(p.Local) {
				if moved && sourceLocal != nil && len(val.loans) > 0 {
					c.moveOutRefLocal(state, sourceLocal, val.loans)
				}
				c.transferToLocal(state, p.Local, val.loans, nil)
			} else if moved {
				delete(state.refs, p.Local)
			}
		}
		return moved
	case *hir.TuplePattern:
		var elemTypes []types.Type
		if tuple, ok := typ.(*types.Tuple); ok {
			elemTypes = tuple.Elems
		}
		moved := false
		for i, elem := range p.Elems {
			var elemType types.Type
			if i < len(elemTypes) {
				elemType = elemTypes[i]
			}
			if c.applyBorrowPattern(elem, elemType, borrowRefValue{}, nil, state) {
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
		return c.applyBorrowPattern(p.Payload, payloadType, borrowRefValue{}, nil, state)
	}
	return false
}

func (c *borrowChecker) protectRefHolders(s *borrowState, loans map[int]bool) map[*hir.Local]bool {
	prev := c.protectedRefs
	if s == nil || len(loans) == 0 {
		return prev
	}
	next := make(map[*hir.Local]bool, len(prev))
	for local := range prev {
		next[local] = true
	}
	for local, refLoans := range s.refs {
		for id := range refLoans {
			if loans[id] {
				next[local] = true
				break
			}
		}
	}
	c.protectedRefs = next
	return prev
}

func (c *borrowChecker) mergeLoanParents(id int, parents map[int]bool) {
	info := c.infos[id]
	if info == nil || len(parents) == 0 {
		return
	}
	seen := make(map[int]bool, len(info.parents)+len(parents))
	for _, parent := range info.parents {
		seen[parent] = true
	}
	changed := false
	for parent := range parents {
		if parent == 0 || parent == id || seen[parent] {
			continue
		}
		if c.isAncestor(id, parent) {
			// 添加 id -> parent 会让已有依赖形成环。
			continue
		}
		seen[parent] = true
		info.parents = append(info.parents, parent)
		changed = true
	}
	if changed {
		sort.Ints(info.parents)
	}
}

func (c *borrowChecker) loanForSite(expr *hir.BorrowExpr, places []borrowPlace, mutable bool, parents map[int]bool) int {
	key := c.loanSiteSignature(places, mutable, parents)
	byKey := c.siteLoan[expr]
	if byKey == nil {
		byKey = make(map[string]int)
		c.siteLoan[expr] = byKey
	}
	if id, ok := byKey[key]; ok {
		c.mergeLoanParents(id, parents)
		return id
	}
	pids := make([]int, 0, len(parents))
	for pid := range parents {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	id := c.newLoanInfoPlaces(places, mutable, pids, expr.Position())
	byKey[key] = id
	return id
}

func (c *borrowChecker) evalCaptureRef(e *hir.CaptureRef, s *borrowState) borrowRefValue {
	result := borrowRefValue{}
	if e == nil || e.Capture == nil || s == nil {
		return result
	}
	cap := e.Capture
	// Copy/Move 捕获的值存放在闭包自己的 PlaceLocal 中；读取或移动它
	// 必须像普通局部 place 一样检查该 place 上的活动借用。
	if cap.Mode == hir.CaptureCopy || cap.Mode == hir.CaptureMove {
		if cap.PlaceLocal != nil {
			mode := accessRead
			if e.Move {
				mode = accessMove
			}
			if !c.checkOwnerAccess(s, []borrowPlace{{local: cap.PlaceLocal}}, mode, e.Position()) {
				return result
			}
		}
	}
	if ref, ok := e.Type.(*types.Ref); ok {
		id := c.captureLoanFor(cap, ref)
		if id > 0 && !s.active[id] {
			s.active[id] = true
		}
		result.add(id)
		return result
	}
	switch cap.Mode {
	case hir.CaptureShared, hir.CaptureMut:
		id := c.modeCaptureLoan[cap]
		if id > 0 && s.active[id] {
			_ = c.checkRefAccess(s, map[int]bool{id: true}, accessRead, e.Position())
		}
	}
	return result
}

func (c *borrowChecker) copyLoans(loans map[int]bool) map[int]bool {
	out := make(map[int]bool, len(loans))
	for id := range loans {
		out[id] = true
	}
	return out
}

// captureOwnerPlace 返回 Copy/Move 捕获在创建点读取或移动的源 place。
// 经由外层闭包转发的捕获，若外层自身也是 Copy/Move 捕获，则源 place 是外层捕获的 PlaceLocal。
func captureOwnerPlace(cap *hir.Capture) *hir.Local {
	if cap == nil {
		return nil
	}
	if cap.SourceLocal != nil {
		return cap.SourceLocal
	}
	if cap.SourceCapture != nil &&
		(cap.SourceCapture.Mode == hir.CaptureCopy || cap.SourceCapture.Mode == hir.CaptureMove) {
		return cap.SourceCapture.PlaceLocal
	}
	return nil
}

func (c *borrowChecker) evalClosureCaptureLoans(e *hir.FnExpr, s *borrowState) borrowRefValue {
	result := borrowRefValue{}
	if e == nil || e.Function == nil || s == nil || !s.reachable {
		return result
	}
	for _, cap := range e.Function.Captures {
		if cap == nil {
			continue
		}
		switch cap.Mode {
		case hir.CaptureCopy:
			if owner := captureOwnerPlace(cap); owner != nil {
				if !c.checkOwnerAccess(s, []borrowPlace{{local: owner}}, accessRead, e.Position()) {
					continue
				}
			}
			if cap.SourceLocal != nil {
				for id := range s.refs[cap.SourceLocal] {
					c.markTemp(s, id)
					result.add(id)
				}
			} else if cap.SourceCapture != nil {
				if src := cap.SourceCapture; src.Mode == hir.CaptureShared || src.Mode == hir.CaptureMut {
					// 从外层共享/可变捕获复制值时，需要按外层捕获的 owner loan
					// 检查读取冲突（例如外层已存在对该值的可变借用）。
					if parentID := c.modeCaptureLoan[src]; parentID > 0 && s.active[parentID] {
						if !c.checkRefAccess(s, map[int]bool{parentID: true}, accessRead, e.Position()) {
							continue
						}
					}
				}
				if loans := c.captureSourceLoans(cap.SourceCapture); len(loans) > 0 {
					for id := range loans {
						c.markTemp(s, id)
						result.add(id)
					}
				}
			}
		case hir.CaptureMove:
			if owner := captureOwnerPlace(cap); owner != nil {
				if !c.checkOwnerAccess(s, []borrowPlace{{local: owner}}, accessMove, e.Position()) {
					continue
				}
			}
			if cap.SourceLocal != nil {
				if loans := s.refs[cap.SourceLocal]; len(loans) > 0 {
					copied := c.copyLoans(loans)
					for id := range copied {
						c.markTemp(s, id)
						c.removeHolder(s, cap.SourceLocal, id)
						result.add(id)
					}
					delete(s.refs, cap.SourceLocal)
				}
			} else if cap.SourceCapture != nil {
				if loans := c.captureSourceLoans(cap.SourceCapture); len(loans) > 0 {
					for id := range loans {
						c.markTemp(s, id)
						result.add(id)
					}
				}
			}
		case hir.CaptureShared, hir.CaptureMut:
			mutable := cap.Mode == hir.CaptureMut
			if cap.SourceLocal != nil {
				places := []borrowPlace{{local: cap.SourceLocal}}
				parents := map[int]bool(nil)
				id, ok := c.siteLoanForCapture(s, cap, places, mutable, parents, e.Position())
				if ok && id > 0 {
					c.markTemp(s, id)
					result.add(id)
				}
				// 若被捕获变量本身是受限值/引用，保持其背后的 loan 活跃。
				for lid := range s.refs[cap.SourceLocal] {
					c.markTemp(s, lid)
					result.add(lid)
				}
			} else if cap.SourceCapture != nil {
				src := cap.SourceCapture
				if src.Mode == hir.CaptureShared || src.Mode == hir.CaptureMut {
					if parentID := c.modeCaptureLoan[src]; parentID > 0 {
						parent := c.infos[parentID]
						if parent != nil {
							parents := map[int]bool{parentID: true}
							id, ok := c.siteLoanForCapture(s, cap, parent.places, mutable, parents, e.Position())
							if ok && id > 0 {
								c.markTemp(s, id)
								result.add(id)
							}
						}
					}
				} else if src.PlaceLocal != nil {
					places := []borrowPlace{{local: src.PlaceLocal}}
					id, ok := c.siteLoanForCapture(s, cap, places, mutable, nil, e.Position())
					if ok && id > 0 {
						c.markTemp(s, id)
						result.add(id)
					}
				}
			}
		}
	}
	for id := range result.loans {
		c.markTemp(s, id)
	}
	return result
}

func (c *borrowChecker) captureSourceLoans(cap *hir.Capture) map[int]bool {
	if cap == nil {
		return nil
	}
	if id := c.modeCaptureLoan[cap]; id > 0 {
		return map[int]bool{id: true}
	}
	if id := c.captureLoan[cap]; id > 0 {
		return map[int]bool{id: true}
	}
	return nil
}

func (c *borrowChecker) siteLoanForCapture(s *borrowState, cap *hir.Capture, places []borrowPlace, mutable bool, parents map[int]bool, pos reader.Position) (int, bool) {
	if cap == nil || len(places) == 0 {
		return 0, false
	}
	key := c.loanSiteSignature(places, mutable, parents)
	byKey := c.captureSiteLoan[cap]
	if byKey == nil {
		byKey = make(map[string]int)
		c.captureSiteLoan[cap] = byKey
	}
	id, exists := byKey[key]
	if !exists {
		pids := make([]int, 0, len(parents))
		for pid := range parents {
			pids = append(pids, pid)
		}
		sort.Ints(pids)
		id = c.newLoanInfoPlaces(places, mutable, pids, pos)
		byKey[key] = id
	} else {
		c.mergeLoanParents(id, parents)
	}
	if !c.deferConflicts {
		lineage := c.loanLineage(parents)
		lineage[id] = true
		for _, otherID := range c.sortedActive(s) {
			if lineage[otherID] {
				continue
			}
			other := c.infos[otherID]
			if other == nil {
				continue
			}
			for _, place := range places {
				if !placeOverlapsAny(other.places, place) {
					continue
				}
				if mutable || other.mutable {
					mode := accessBorrowShared
					if mutable {
						mode = accessBorrowMut
					}
					c.reportOwnerConflict(pos, place, mode, other)
					return 0, false
				}
			}
		}
	}
	s.active[id] = true
	if s.holders[id] == nil {
		s.holders[id] = make(map[*hir.Local]bool)
	}
	return id, true
}

func (c *borrowChecker) captureLoanFor(capture *hir.Capture, ref *types.Ref) int {
	if id, ok := c.captureLoan[capture]; ok {
		return id
	}
	local := c.captureLocal[capture]
	if local == nil {
		local = &hir.Local{Name: capture.Name, Type: capture.Type}
		c.captureLocal[capture] = local
	}
	var pos reader.Position
	if capture.SourceLocal != nil {
		pos = capture.SourceLocal.Pos
	}
	id := c.newLoanInfo(borrowPlace{local: local}, ref.Mutable, nil, pos)
	c.captureLoan[capture] = id
	return id
}

func (c *borrowChecker) checkAssignTarget(e *hir.AssignExpr, s *borrowState, rhs borrowRefValue) {
	if e.Target == nil || s == nil || !s.reachable {
		return
	}
	if lr, ok := e.Target.(*hir.LocalRef); ok && lr.Local != nil {
		_, isRef := lr.Local.Type.(*types.Ref)
		_, isFn := lr.Local.Type.(*types.Function)
		if isRef || isFn {
			if isFn {
				if res := c.checkPlaceAccess(e.Target, s, accessWrite); !res.known {
					return
				}
			}
			c.transferToLocal(s, lr.Local, rhs.loans, c.live.exprLiveOut[e])
			return
		}
		c.checkPlaceAccess(e.Target, s, accessWrite)
		return
	}
	c.checkPlaceAccess(e.Target, s, accessWrite)
}

func (c *borrowChecker) checkBlock(block *hir.Block, s *borrowState, value bool) borrowRefValue {
	if block == nil || s == nil || !s.reachable {
		return borrowRefValue{}
	}
	var result borrowRefValue
	for i, stmt := range block.Stmts {
		if !s.reachable {
			break
		}
		if value && i == len(block.Stmts)-1 {
			switch st := stmt.(type) {
			case *hir.ExprStmt:
				result = c.checkExprStmtValue(st, s)
				continue
			case *hir.BlockStmt:
				result = c.checkBlock(st.Block, s, true)
				continue
			}
		}
		c.checkStmt(stmt, s)
	}
	return result
}

func (c *borrowChecker) checkExprStmtValue(stmt *hir.ExprStmt, s *borrowState) borrowRefValue {
	if stmt == nil || stmt.Value == nil || s == nil || !s.reachable {
		return borrowRefValue{}
	}
	c.releaseDeadRefsBeforeStmt(stmt, s)
	val := c.evalExpr(stmt.Value, s)
	if live, ok := c.live.stmtLiveOut[stmt]; ok {
		// 表达式结果携带的借用可能仍由源引用局部持有；在调用方接管结果前
		// 不能把这些源引用当作死亡而释放，否则后续实参求值会漏掉冲突。
		protected := c.protectRefHolders(s, val.loans)
		c.releaseDeadRefs(s, live)
		c.protectedRefs = protected
	}
	return val
}

func (c *borrowChecker) checkStmt(stmt hir.Stmt, s *borrowState) {
	if stmt == nil || s == nil || !s.reachable {
		return
	}
	c.releaseDeadRefsBeforeStmt(stmt, s)
	switch st := stmt.(type) {
	case *hir.BlockStmt:
		_ = c.checkBlock(st.Block, s, false)
	case *hir.LetStmt:
		c.pushTempScope(s)
		val := borrowRefValue{}
		if st.Init != nil {
			c.releaseDeadRefsBeforeExpr(st.Init, s)
			val = c.evalExpr(st.Init, s)
		}
		if s.reachable && st.Local != nil {
			_, isRef := st.Local.Type.(*types.Ref)
			_, isFn := st.Local.Type.(*types.Function)
			if isRef || (isFn && len(val.loans) > 0) {
				c.transferToLocal(s, st.Local, val.loans, c.live.stmtLiveOut[stmt])
			}
		}
		if live, ok := c.live.stmtLiveOut[stmt]; ok {
			c.releaseDeadRefs(s, live)
		}
		c.popTempScope(s)
	case *hir.DiscardStmt:
		c.pushTempScope(s)
		_ = c.evalExpr(st.Value, s)
		if live, ok := c.live.stmtLiveOut[stmt]; ok {
			c.releaseDeadRefs(s, live)
		}
		c.popTempScope(s)
	case *hir.ExprStmt:
		c.pushTempScope(s)
		_ = c.evalExpr(st.Value, s)
		if live, ok := c.live.stmtLiveOut[stmt]; ok {
			c.releaseDeadRefs(s, live)
		}
		c.popTempScope(s)
	case *hir.ReturnStmt:
		c.pushTempScope(s)
		if st.Value != nil {
			_ = c.evalExpr(st.Value, s)
		}
		if live, ok := c.live.stmtLiveOut[stmt]; ok {
			c.releaseDeadRefs(s, live)
		}
		c.popTempScope(s)
		s.reachable = false
	case *hir.BreakStmt:
		c.pushTempScope(s)
		val := borrowRefValue{}
		if st.Value != nil {
			val = c.evalExpr(st.Value, s)
		}
		c.popTempScope(s)
		if s.reachable {
			if live, ok := c.live.stmtLiveOut[stmt]; ok {
				c.releaseDeadRefs(s, live)
			}
			if len(c.loops) > 0 {
				loop := c.loops[len(c.loops)-1]
				// 跳出循环前先回卷到循环边界的临时作用域，避免把当前迭代的临时
				// 作用域和临时 loan 带入循环退出状态。
				c.unwindTempScopes(s, loop.tempDepth)
			}
			// break 值上的借用 loan 由循环结果携带，不能随 break 的临时作用域释放。
			for id := range val.loans {
				s.active[id] = true
				c.markTemp(s, id)
			}
			if len(c.loops) > 0 {
				loop := c.loops[len(c.loops)-1]
				loop.breaks = append(loop.breaks, borrowBreak{state: s.clone(), value: val.clone()})
			}
		}
		s.reachable = false
	case *hir.ContinueStmt:
		if s.reachable && len(c.loops) > 0 {
			loop := c.loops[len(c.loops)-1]
			c.unwindTempScopes(s, loop.tempDepth)
			loop.continueStates = append(loop.continueStates, s.clone())
		}
		s.reachable = false
	}
}

func (c *borrowChecker) evalFor(expr *hir.ForExpr, s *borrowState) borrowRefValue {
	resultValue := borrowRefValue{}
	if expr == nil || s == nil || !s.reachable {
		return resultValue
	}
	runStep := func(header *borrowState) ([]*borrowState, []*borrowState, []borrowBreak) {
		var exits []*borrowState
		var backs []*borrowState
		var breaks []borrowBreak
		condState := header.clone()
		if !expr.Infinite {
			c.pushTempScope(condState)
			c.releaseDeadRefsBeforeExpr(expr.Cond, condState)
			_ = c.evalExpr(expr.Cond, condState)
			c.popTempScope(condState)
			if condState.reachable {
				exits = append(exits, condState.clone())
			}
		}
		if condState.reachable || expr.Infinite {
			bodyState := condState.clone()
			if expr.Infinite {
				bodyState = header.clone()
			}
			loop := &borrowLoop{tempDepth: len(bodyState.tempScopes)}
			c.pushTempScope(bodyState)
			c.loops = append(c.loops, loop)
			_ = c.checkBlock(expr.Body, bodyState, false)
			c.loops = c.loops[:len(c.loops)-1]
			c.popTempScope(bodyState)
			if bodyState.reachable {
				backs = append(backs, bodyState)
			}
			backs = append(backs, loop.continueStates...)
			for _, brk := range loop.breaks {
				if brk.state != nil && brk.state.reachable {
					exits = append(exits, brk.state)
					breaks = append(breaks, brk)
				}
			}
		}
		return exits, backs, breaks
	}
	step := func(header *borrowState) ([]*borrowState, []*borrowState) {
		exits, backs, _ := runStep(header)
		return exits, backs
	}
	prevReporter := c.reporter
	prevDefer := c.deferConflicts
	c.reporter = report.NewReporter()
	c.deferConflicts = true
	result := dataflow.SolveLoop(borrowLattice, s, maxAnalysisLoopIterations, step)
	c.deferConflicts = prevDefer
	c.reporter = prevReporter
	if !result.Converged {
		c.reporter.Report(report.NewError(
			expr.Position(), report.BorrowConflict,
			"internal error: borrow analysis did not converge for loop",
		))
		*s = *result.Exits
		return resultValue
	}
	finalExits, _, finalBreaks := runStep(result.Header)
	for _, brk := range finalBreaks {
		resultValue.merge(brk.value)
	}
	*s = *joinBorrowStates(finalExits)
	return resultValue
}
