package dataflow_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/dataflow"
)

func TestSolveLoopInfiniteRetainsEntryExits(t *testing.T) {
	// 无限循环的首轮退出路径只依赖入口状态；入口必须参与 header 合并，
	// 否则回边初始化掉元素后会把该退出路径丢掉。
	result := dataflow.SolveLoop(setLattice, setState{0: true}, true, 16, func(header setState) ([]setState, []setState) {
		backs := cloneSet(header)
		delete(backs, 0)
		return []setState{cloneSet(header)}, []setState{backs}
	})
	if !result.Converged {
		t.Fatal("finite-height infinite loop should converge")
	}
	if !result.Exits[0] {
		t.Fatalf("loop exits = %v, want entry-only exit state retained", result.Exits)
	}
}

func TestSolveLoopBackwardDoesNotRejoinEntry(t *testing.T) {
	result := dataflow.SolveLoopBackward(setLattice, setState{0: true}, 16, func(header setState) ([]setState, []setState) {
		backs := cloneSet(header)
		delete(backs, 0)
		return nil, []setState{backs}
	})
	if !result.Converged {
		t.Fatal("backward loop should converge")
	}
	if result.Header[0] {
		t.Fatalf("backward header = %v, want entry not rejoined", result.Header)
	}
}

func TestSolveLoopDeadHeaderResetsStateAndExits(t *testing.T) {
	lat := dataflow.Lattice[setState]{
		Clone: cloneSet,
		Equal: equalSets,
		Join:  joinSets,
		Alive: func(s setState) bool { return len(s) > 0 },
	}
	result := dataflow.SolveLoopBackward(lat, setState{0: true}, 16, func(header setState) ([]setState, []setState) {
		return []setState{{1: true}}, []setState{{}}
	})
	if !result.Converged {
		t.Fatal("dead-header loop should converge")
	}
	if len(result.Header) != 0 {
		t.Fatalf("header = %v, want dead state", result.Header)
	}
	if len(result.Exits) != 0 {
		t.Fatalf("exits = %v, want bottom state", result.Exits)
	}
}
