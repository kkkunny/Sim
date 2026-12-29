package analyze

import (
	"fmt"
	"reflect"
	"sort"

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
		return newBorrowState()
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
	out.tempScopes = append([]int(nil), reachable[0].tempScopes...)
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
			out.tempScope[id] = scope
		}
	}
	return out
}

func borrowStatesEqual(a, b *borrowState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.reachable == b.reachable &&
		reflect.DeepEqual(a.refs, b.refs) &&
		reflect.DeepEqual(a.active, b.active) &&
		reflect.DeepEqual(a.holders, b.holders) &&
		reflect.DeepEqual(a.tempScope, b.tempScope) &&
		reflect.DeepEqual(a.tempScopes, b.tempScopes)
}

type borrowLoop struct {
	breakStates    []*borrowState
	continueStates []*borrowState
}

type borrowChecker struct {
	reporter        *report.Reporter
	live            *liveChecker
	siteLoan        map[*hir.BorrowExpr]int
	infos           map[int]*loanInfo
	nextLoanID      int
	nextTempScope   int
	loops           []*borrowLoop
	captureLoan     map[*hir.Capture]int
	captureLocal    map[*hir.Capture]*hir.Local
	modeCaptureLoan map[*hir.Capture]int
	captureSiteLoan map[*hir.Capture]int
	scopes          *lexicalScopes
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
			live:            lc,
			siteLoan:        make(map[*hir.BorrowExpr]int),
			infos:           make(map[int]*loanInfo),
			captureLoan:     make(map[*hir.Capture]int),
			captureLocal:    make(map[*hir.Capture]*hir.Local),
			modeCaptureLoan: make(map[*hir.Capture]int),
			captureSiteLoan: make(map[*hir.Capture]int),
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

func (c *borrowChecker) checkFunction(fn *hir.Function) {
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
	c.nextLoanID++
	id := c.nextLoanID
	c.infos[id] = &loanInfo{
		id:      id,
		places:  []borrowPlace{place},
		mutable: mutable,
		parents: append([]int(nil), parents...),
		pos:     pos,
	}
	return id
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

func (c *borrowChecker) releaseDeadRefs(s *borrowState, live liveSet) {
	if s == nil || live == nil {
		return
	}
	for local, loans := range s.refs {
		if live[local] {
			continue
		}
		delete(s.refs, local)
		for loan := range loans {
			c.removeHolder(s, local, loan)
		}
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

func borrowPlacesName(places []borrowPlace) string {
	if len(places) == 0 {
		return "<value>"
	}
	return borrowPlaceName(places[0])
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
			other := c.infos[otherID]
			if other == nil || !placesOverlapLists(info.places, other.places) {
				continue
			}
			if c.isAncestor(otherID, id) {
				continue
			}
			if c.isAncestor(id, otherID) {
				if write || info.mutable || other.mutable {
					c.reportRefConflict(pos, info.places[0], other, write)
					return false
				}
				continue
			}
			if mode == accessRead && !info.mutable && !other.mutable {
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
			_ = c.evalExpr(e.Index, s)
		}
		var step *moveStep
		if e.IsTuple {
			st := moveStep{kind: moveTupleStep, index: uint64(e.TupleIndex)}
			step = &st
		} else if idx, ok := constantArrayIndex(e.Index); ok {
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
	case *hir.LocalRef, *hir.FieldExpr, *hir.IndexExpr, *hir.DerefExpr:
		return true
	default:
		return false
	}
}

func (c *borrowChecker) exprIsRef(expr hir.Expr) bool {
	if expr == nil {
		return false
	}
	_, ok := exprType(expr).(*types.Ref)
	return ok
}

func (c *borrowChecker) evalExpr(expr hir.Expr, s *borrowState) borrowRefValue {
	if expr == nil || s == nil || !s.reachable {
		return borrowRefValue{}
	}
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
		rhs := c.evalExpr(e.Value, s)
		if s.reachable {
			if live, ok := c.live.exprLiveOut[e.Value]; ok && !c.exprIsRef(e.Value) {
				c.releaseDeadRefs(s, live)
			}
			c.checkAssignTarget(e, s, rhs)
		}
	case *hir.CallExpr:
		if e.CalleeValue != nil {
			_ = c.evalExpr(e.CalleeValue, s)
		}
		c.pushTempScope(s)
		for _, arg := range e.Args {
			_ = c.evalExpr(arg, s)
		}
		c.popTempScope(s)
		if !c.exprIsRef(e) {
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
		*s = *joinBorrowStates([]*borrowState{s, base})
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
		for _, field := range e.Fields {
			_ = c.evalExpr(field, s)
		}
	case *hir.EnumLit:
		if e.Payload != nil {
			_ = c.evalExpr(e.Payload, s)
		}
	case *hir.BlockExpr:
		result = c.checkBlock(e.Block, s, c.exprIsRef(e))
	case *hir.IfExpr:
		_ = c.evalExpr(e.Cond, s)
		base := s.clone()
		thenState := base.clone()
		thenVal := c.checkBlock(e.Then, thenState, c.exprIsRef(e))
		elseState := base.clone()
		elseVal := borrowRefValue{}
		if e.Else != nil {
			elseVal = c.evalExpr(e.Else, elseState)
		}
		*s = *joinBorrowStates([]*borrowState{thenState, elseState})
		if c.exprIsRef(e) {
			result = thenVal
			result.merge(elseVal)
		}
	case *hir.MatchExpr:
		_ = c.evalExpr(e.Scrutinee, s)
		var armStates []*borrowState
		for _, arm := range e.Arms {
			armState := s.clone()
			val := borrowRefValue{}
			if arm.Value != nil {
				val = c.evalExpr(arm.Value, armState)
			}
			if c.exprIsRef(e) {
				result.merge(val)
			}
			armStates = append(armStates, armState)
		}
		if len(armStates) == 0 {
			s.reachable = false
		} else {
			*s = *joinBorrowStates(armStates)
		}
	case *hir.ForExpr:
		c.evalFor(e, s)
	}
	if s != nil && s.reachable && !c.exprIsRef(expr) {
		if live, ok := c.live.exprLiveOut[expr]; ok {
			c.releaseDeadRefs(s, live)
		}
	}
	return result
}

func (c *borrowChecker) loanForSite(expr *hir.BorrowExpr, places []borrowPlace, mutable bool, parents map[int]bool) int {
	if id, ok := c.siteLoan[expr]; ok {
		info := c.infos[id]
		if info != nil {
			for _, p := range places {
				duplicate := false
				for _, existing := range info.places {
					if existing.local == p.local && moveStepsEqual(existing.steps, p.steps) {
						duplicate = true
						break
					}
				}
				if !duplicate {
					info.places = append(info.places, p)
				}
			}
			for pid := range parents {
				found := false
				for _, existing := range info.parents {
					if existing == pid {
						found = true
						break
					}
				}
				if !found {
					info.parents = append(info.parents, pid)
				}
			}
		}
		return id
	}
	id := c.nextLoanID + 1
	c.nextLoanID = id
	info := &loanInfo{
		id:      id,
		places:  append([]borrowPlace(nil), places...),
		mutable: mutable,
		pos:     expr.Position(),
	}
	for pid := range parents {
		info.parents = append(info.parents, pid)
	}
	sort.Ints(info.parents)
	c.infos[id] = info
	c.siteLoan[expr] = id
	return id
}

func (c *borrowChecker) evalCaptureRef(e *hir.CaptureRef, s *borrowState) borrowRefValue {
	result := borrowRefValue{}
	if e == nil || e.Capture == nil || s == nil {
		return result
	}
	cap := e.Capture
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
			if cap.SourceLocal != nil {
				for id := range s.refs[cap.SourceLocal] {
					c.markTemp(s, id)
					result.add(id)
				}
			} else if cap.SourceCapture != nil {
				if loans := c.captureSourceLoans(cap.SourceCapture); len(loans) > 0 {
					for id := range loans {
						c.markTemp(s, id)
						result.add(id)
					}
				}
			}
		case hir.CaptureMove:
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
	id, exists := c.captureSiteLoan[cap]
	if !exists {
		id = c.newLoanInfo(places[0], mutable, nil, pos)
		c.captureSiteLoan[cap] = id
		if info := c.infos[id]; info != nil {
			info.places = append([]borrowPlace(nil), places...)
			for pid := range parents {
				info.parents = append(info.parents, pid)
			}
			sort.Ints(info.parents)
		}
	} else if info := c.infos[id]; info != nil {
		for _, p := range places {
			dup := false
			for _, existing := range info.places {
				if existing.local == p.local && moveStepsEqual(existing.steps, p.steps) {
					dup = true
					break
				}
			}
			if !dup {
				info.places = append(info.places, p)
			}
		}
		for pid := range parents {
			found := false
			for _, existing := range info.parents {
				if existing == pid {
					found = true
					break
				}
			}
			if !found {
				info.parents = append(info.parents, pid)
			}
		}
	}
	info := c.infos[id]
	if info == nil {
		return id, true
	}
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

func (c *borrowChecker) checkBlockValue(block *hir.Block, s *borrowState) borrowRefValue {
	return c.checkBlock(block, s, true)
}

func (c *borrowChecker) checkExprStmtValue(stmt *hir.ExprStmt, s *borrowState) borrowRefValue {
	if stmt == nil || stmt.Value == nil || s == nil || !s.reachable {
		return borrowRefValue{}
	}
	val := c.evalExpr(stmt.Value, s)
	if live, ok := c.live.stmtLiveOut[stmt]; ok {
		c.releaseDeadRefs(s, live)
	}
	return val
}

func (c *borrowChecker) checkStmt(stmt hir.Stmt, s *borrowState) {
	if stmt == nil || s == nil || !s.reachable {
		return
	}
	switch st := stmt.(type) {
	case *hir.BlockStmt:
		_ = c.checkBlock(st.Block, s, false)
	case *hir.LetStmt:
		c.pushTempScope(s)
		val := borrowRefValue{}
		if st.Init != nil {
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
		c.popTempScope(s)
		s.reachable = false
	case *hir.BreakStmt:
		c.pushTempScope(s)
		if st.Value != nil {
			_ = c.evalExpr(st.Value, s)
		}
		c.popTempScope(s)
		if s.reachable && len(c.loops) > 0 {
			loop := c.loops[len(c.loops)-1]
			loop.breakStates = append(loop.breakStates, s.clone())
		}
		s.reachable = false
	case *hir.ContinueStmt:
		if s.reachable && len(c.loops) > 0 {
			loop := c.loops[len(c.loops)-1]
			loop.continueStates = append(loop.continueStates, s.clone())
		}
		s.reachable = false
	case *hir.DropStmt:
	}
}

func (c *borrowChecker) evalFor(expr *hir.ForExpr, s *borrowState) {
	if expr == nil || s == nil || !s.reachable {
		return
	}
	entry := s.clone()
	header := entry.clone()
	var finalExits []*borrowState
	for iter := 0; iter < 64; iter++ {
		var exits []*borrowState
		var backs []*borrowState
		condState := header.clone()
		if !expr.Infinite {
			_ = c.evalExpr(expr.Cond, condState)
			if condState.reachable {
				exits = append(exits, condState.clone())
			}
		}
		if condState.reachable || expr.Infinite {
			bodyState := condState.clone()
			if expr.Infinite {
				bodyState = header.clone()
			}
			loop := &borrowLoop{}
			c.loops = append(c.loops, loop)
			_ = c.checkBlock(expr.Body, bodyState, false)
			c.loops = c.loops[:len(c.loops)-1]
			if bodyState.reachable {
				backs = append(backs, bodyState)
			}
			backs = append(backs, loop.continueStates...)
			exits = append(exits, loop.breakStates...)
		}
		if !expr.Infinite {
			nextInputs := []*borrowState{entry.clone()}
			nextInputs = append(nextInputs, backs...)
			nextHeader := joinBorrowStates(nextInputs)
			finalExits = exits
			if borrowStatesEqual(nextHeader, header) {
				header = nextHeader
				break
			}
			header = nextHeader
			if !header.reachable {
				break
			}
			continue
		}
		nextHeader := joinBorrowStates(backs)
		finalExits = exits
		if borrowStatesEqual(nextHeader, header) {
			header = nextHeader
			break
		}
		header = nextHeader
		if !header.reachable {
			break
		}
	}
	*s = *joinBorrowStates(finalExits)
}
