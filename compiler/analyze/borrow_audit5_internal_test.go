package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
)

func TestBorrowAudit5JoinTempScopesKeepsCommonPrefixAndDropsScopedLoans(t *testing.T) {
	holder := &hir.Local{Name: "r"}
	shared := &hir.Local{Name: "x"}

	a := newBorrowState()
	a.tempScopes = []int{1, 2}
	a.active[10] = true
	a.tempScope[10] = 2
	a.active[11] = true
	a.tempScope[11] = 1
	a.active[12] = true
	a.holders[12] = map[*hir.Local]bool{holder: true}
	a.refs[holder] = map[int]bool{12: true}

	b := newBorrowState()
	b.tempScopes = []int{1}
	b.active[11] = true
	b.tempScope[11] = 1
	b.active[13] = true
	b.holders[13] = map[*hir.Local]bool{shared: true}

	out := joinBorrowStates([]*borrowState{a, b})
	if len(out.tempScopes) != 1 || out.tempScopes[0] != 1 {
		t.Fatalf("joined tempScopes = %v, want [1]", out.tempScopes)
	}
	if _, ok := out.tempScope[10]; ok {
		t.Fatalf("scope-2 temporary loan leaked into joined state: %v", out.tempScope)
	}
	if out.active[10] {
		t.Fatalf("dropped scope-2 loan should be deactivated, active=%v", out.active)
	}
	if out.tempScope[11] != 1 || !out.active[11] {
		t.Fatalf("common-scope loan 11 = active:%v scope:%d, want active in scope 1", out.active[11], out.tempScope[11])
	}
	if !out.active[12] || !out.active[13] {
		t.Fatalf("held loans must stay active: %v", out.active)
	}
	for id, scope := range out.tempScope {
		found := false
		for _, ts := range out.tempScopes {
			if ts == scope {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("tempScope[%d]=%d not present in tempScopes %v", id, scope, out.tempScopes)
		}
	}
}
