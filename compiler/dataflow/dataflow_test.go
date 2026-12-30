package dataflow_test

import (
	"sort"
	"testing"

	"github.com/kkkunny/Sim/compiler/dataflow"
)

// setState 是集合并集格，用于验证共享求解器。
type setState map[int]bool

func cloneSet(s setState) setState {
	out := make(setState, len(s))
	for k := range s {
		out[k] = true
	}
	return out
}

func joinSets(states []setState) setState {
	out := make(setState)
	for _, s := range states {
		for k := range s {
			out[k] = true
		}
	}
	return out
}

func equalSets(a, b setState) bool {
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

var setLattice = dataflow.Lattice[setState]{
	Clone: cloneSet,
	Equal: equalSets,
	Join:  joinSets,
}

func TestSolveLoopReportsNonConvergence(t *testing.T) {
	result := dataflow.SolveLoop(setLattice, setState{0: true}, false, 16, func(header setState) ([]setState, []setState) {
		backs := []setState{cloneSet(header)}
		backs[0][len(header)] = true
		return []setState{cloneSet(header)}, backs
	})
	if result.Converged {
		t.Fatal("unbounded growing loop should not report convergence")
	}
	if result.Iterations != 16 {
		t.Fatalf("iterations = %d, want 16", result.Iterations)
	}
	if !result.Exits[0] {
		t.Fatalf("loop exit state = %v, want entry retained", result.Exits)
	}
}

func TestSolveLoopConvergesBeyond64Iterations(t *testing.T) {
	// 状态逐步加入 1..90；验证 >64 轮循环仍可在显式上限内收敛。
	step := func(header setState) ([]setState, []setState) {
		body := cloneSet(header)
		for i := 1; i <= 90; i++ {
			if !body[i] {
				body[i] = true
				break
			}
		}
		return []setState{cloneSet(header)}, []setState{body}
	}
	result := dataflow.SolveLoop(setLattice, setState{0: true}, false, 256, step)
	if !result.Converged || result.Iterations <= 64 {
		t.Fatalf("result = converged=%v iterations=%d, want convergence after 64 iterations", result.Converged, result.Iterations)
	}
	for i := 0; i <= 90; i++ {
		if !result.Exits[i] {
			t.Fatalf("exit state missing %d: %v", i, result.Exits)
		}
	}
}

func TestSolveLoopFiniteLatticeConverges(t *testing.T) {
	// 状态表示是否已观察过 1 与 2；回边逐步补齐，最多两轮收敛。
	step := func(header setState) ([]setState, []setState) {
		body := cloneSet(header)
		if !body[1] {
			body[1] = true
		} else if !body[2] {
			body[2] = true
		}
		return []setState{cloneSet(header)}, []setState{body}
	}
	result := dataflow.SolveLoop(setLattice, setState{0: true}, false, 10, step)
	if !result.Converged {
		t.Fatal("finite loop should converge")
	}
	got := result.Exits
	if len(got) != 3 || !got[0] || !got[1] || !got[2] {
		t.Fatalf("loop exit state = %v, want {0,1,2}", got)
	}
}

func TestSolveCFGDiamondJoin(t *testing.T) {
	cfg := dataflow.CFG{
		Entry: 0,
		Blocks: []dataflow.Block{
			{Succ: []int{1, 2}},
			{Succ: []int{3}},
			{Succ: []int{3}},
			{},
		},
	}
	got, converged := dataflow.SolveCFG(setLattice, cfg, func(block int, in setState) setState {
		out := cloneSet(in)
		switch block {
		case 1:
			out[10] = true
		case 2:
			out[20] = true
		case 3:
			out[30] = true
		}
		return out
	}, setState{0: true})
	if !converged {
		t.Fatal("diamond CFG should converge")
	}
	if !got[0][0] || len(got[3]) != 3 || !got[3][0] || !got[3][10] || !got[3][20] {
		t.Fatalf("CFG in-states = %v, want join of branch states at merge block", got)
	}
}

func TestSolveCFGWorklistConvergesOnLoop(t *testing.T) {
	cfg := dataflow.CFG{
		Entry: 0,
		Blocks: []dataflow.Block{
			{Succ: []int{1}},
			{Succ: []int{1, 2}},
			{},
		},
	}
	steps := 0
	got, converged := dataflow.SolveCFG(setLattice, cfg, func(block int, in setState) setState {
		steps++
		out := cloneSet(in)
		if block == 1 && !out[1] {
			out[1] = true
		}
		if block == 1 && out[1] && !out[2] {
			out[2] = true
		}
		return out
	}, setState{0: true})
	if !converged {
		t.Fatal("loop CFG should converge")
	}
	keys := make([]int, 0, len(got[2]))
	for k := range got[2] {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	if len(keys) != 3 || keys[0] != 0 || keys[1] != 1 || keys[2] != 2 {
		t.Fatalf("exit state keys = %v, want [0 1 2]", keys)
	}
	if steps > 10 {
		t.Fatalf("worklist did not converge quickly: %d transfer steps", steps)
	}
}
