// Package dataflow 提供与具体 IR/分析无关的格、循环不动点与 CFG 数据流求解骨架。
// move/borrow 等分析共享循环收敛与分支合并逻辑，后续 ?/arena 等 CFG 分析可直接复用。
package dataflow

// Lattice 描述一个有限高度数据流格上的基本操作。
// Join 必须接受空切片并返回格的底元素（表示不可达/未初始化状态）。
type Lattice[S any] struct {
	Clone func(S) S
	Equal func(a, b S) bool
	Join  func(states []S) S
	// Alive 可选；返回 false 表示状态不可达，可用于提前终止循环迭代。
	Alive func(S) bool
}

func (l Lattice[S]) clone(state S) S {
	if l.Clone == nil {
		return state
	}
	return l.Clone(state)
}

func (l Lattice[S]) equal(a, b S) bool {
	if l.Equal == nil {
		panic("dataflow: lattice has no Equal")
	}
	return l.Equal(a, b)
}

func (l Lattice[S]) join(states []S) S {
	if l.Join == nil {
		panic("dataflow: lattice has no Join")
	}
	return l.Join(states)
}

func (l Lattice[S]) alive(state S) bool {
	if l.Alive == nil {
		return true
	}
	return l.Alive(state)
}

// SolveLoop 在结构化循环上迭代不动点：
// 每轮用当前 header 状态执行 step，返回循环退出状态 exits 与回边状态 backs；
// 有限循环的下一轮 header 由入口状态与所有回边合并得到，无限循环只由回边合并得到。
// 返回值是所有退出路径合并后的状态。
func SolveLoop[S any](lat Lattice[S], entry S, infinite bool, maxIterations int, step func(header S) (exits []S, backs []S)) S {
	if maxIterations <= 0 {
		maxIterations = 64
	}
	header := lat.clone(entry)
	var finalExits []S
	for iter := 0; iter < maxIterations; iter++ {
		exits, backs := step(lat.clone(header))
		var next S
		if !infinite {
			inputs := make([]S, 0, len(backs)+1)
			inputs = append(inputs, lat.clone(entry))
			inputs = append(inputs, backs...)
			next = lat.join(inputs)
		} else {
			next = lat.join(backs)
		}
		finalExits = exits
		if lat.equal(next, header) {
			header = next
			break
		}
		header = next
		if !lat.alive(header) {
			break
		}
	}
	return lat.join(finalExits)
}

// Block 描述一个 CFG 基本块及其后继。
type Block struct {
	Succ []int
}

type CFG struct {
	Entry  int
	Blocks []Block
}

// Transfer 根据基本块入口状态计算出口状态。
type Transfer[S any] func(block int, in S) S

// SolveCFG 用确定性工作队列求解前向数据流不动点，返回每个基本块的入口状态。
// 不可达块得到 Join(nil)（底元素）。此函数不产生诊断，调用方应在收敛后统一检查状态。
func SolveCFG[S any](lat Lattice[S], cfg CFG, transfer Transfer[S], entryIn S) []S {
	n := len(cfg.Blocks)
	if n == 0 {
		return nil
	}
	if cfg.Entry < 0 || cfg.Entry >= n {
		panic("dataflow: invalid CFG entry")
	}
	incoming := make([][]S, n)
	incoming[cfg.Entry] = append(incoming[cfg.Entry], lat.clone(entryIn))
	inState := make([]S, n)
	hasIn := make([]bool, n)
	inState[cfg.Entry] = lat.join(incoming[cfg.Entry])
	hasIn[cfg.Entry] = true

	queue := []int{cfg.Entry}
	queued := make([]bool, n)
	queued[cfg.Entry] = true
	for len(queue) > 0 {
		block := queue[0]
		queue = queue[1:]
		queued[block] = false
		out := transfer(block, lat.clone(inState[block]))
		for _, succ := range cfg.Blocks[block].Succ {
			if succ < 0 || succ >= n {
				panic("dataflow: invalid CFG successor")
			}
			incoming[succ] = append(incoming[succ], lat.clone(out))
			nextIn := lat.join(incoming[succ])
			changed := !hasIn[succ] || !lat.equal(nextIn, inState[succ])
			inState[succ] = nextIn
			hasIn[succ] = true
			if changed && !queued[succ] {
				queue = append(queue, succ)
				queued[succ] = true
			}
		}
	}
	bottom := lat.join(nil)
	result := make([]S, n)
	for i := range result {
		if hasIn[i] {
			result[i] = inState[i]
		} else {
			result[i] = lat.clone(bottom)
		}
	}
	return result
}
