package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
)

func assertLoanParentsInvariant(t *testing.T, c *borrowChecker) {
	t.Helper()
	for id, info := range c.infos {
		if info == nil {
			continue
		}
		seen := make(map[int]bool, len(info.parents))
		for i, parent := range info.parents {
			if parent == 0 {
				t.Fatalf("loan %d has zero parent: %v", id, info.parents)
			}
			if parent == id {
				t.Fatalf("loan %d has self parent: %v", id, info.parents)
			}
			if seen[parent] {
				t.Fatalf("loan %d has duplicate parent %d: %v", id, parent, info.parents)
			}
			seen[parent] = true
			if i > 0 && info.parents[i-1] > parent {
				t.Fatalf("loan %d parents are not sorted: %v", id, info.parents)
			}
		}
		visited := make(map[int]bool)
		var visit func(int) bool
		visit = func(node int) bool {
			if node == id {
				return true
			}
			if visited[node] {
				return false
			}
			visited[node] = true
			parent := c.infos[node]
			if parent == nil {
				return false
			}
			for _, next := range parent.parents {
				if visit(next) {
					return true
				}
			}
			return false
		}
		for _, parent := range info.parents {
			if visit(parent) {
				t.Fatalf("loan %d parents contain a cycle: %v", id, info.parents)
			}
		}
	}
}

func TestMergeLoanParentsSkipsSelfCyclesAndDuplicates(t *testing.T) {
	local := &hir.Local{Name: "x"}
	c := &borrowChecker{infos: map[int]*loanInfo{
		1: {id: 1, places: []borrowPlace{{local: local}}},
		2: {id: 2, parents: []int{1}, places: []borrowPlace{{local: local}}},
		3: {id: 3, places: []borrowPlace{{local: local}}},
	}}
	// 自依赖和会让 1 -> 2 形成环的父 loan 都必须跳过。
	c.mergeLoanParents(1, map[int]bool{0: true, 1: true, 2: true, 3: true})
	if got := c.infos[1].parents; len(got) != 1 || got[0] != 3 {
		t.Fatalf("loan 1 parents = %v, want [3]", got)
	}
	// 重复合并同一父 loan 不应产生重复边。
	c.mergeLoanParents(1, map[int]bool{3: true})
	if got := c.infos[1].parents; len(got) != 1 || got[0] != 3 {
		t.Fatalf("loan 1 parents after duplicate merge = %v, want [3]", got)
	}
	// 从 2 合并 3 继续保持无环、无自环。
	c.mergeLoanParents(2, map[int]bool{2: true, 3: true})
	if got := c.infos[2].parents; len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("loan 2 parents = %v, want [1 3]", got)
	}
	assertLoanParentsInvariant(t, c)
}
