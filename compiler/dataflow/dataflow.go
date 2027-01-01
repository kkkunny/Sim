// Package dataflow 提供与具体 IR/分析无关的格、循环不动点与 CFG 数据流求解骨架。
// move/borrow 等分析共享循环收敛与分支合并逻辑，后续 ?/arena 等 CFG 分析可直接复用。
package dataflow

import "sort"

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

// LoopResult 是循环不动点求解结果。
// Converged 为 false 表示达到迭代上限仍未收敛。
type LoopResult[S any] struct {
	Exits      S
	Header     S
	Iterations int
	Converged  bool
}

// SolveLoop 在结构化循环上迭代前向/通用不动点：
// 每轮用当前 header 状态执行 step，返回循环退出状态 exits 与回边状态 backs；
// 下一轮 header 始终由入口状态与所有回边合并得到（无限循环也要保留入口，
// 否则只有首轮可达的退出路径会丢失）。返回值包含最后一次转移的退出状态合并、
// 最后一次转移使用的 header 状态（收敛时即不动点状态），以及是否收敛。
func SolveLoop[S any](lat Lattice[S], entry S, infinite bool, maxIterations int, step func(header S) (exits []S, backs []S)) LoopResult[S] {
	_ = infinite
	return solveLoop(lat, entry, true, maxIterations, step)
}

// SolveLoopBackward 在结构化循环上求解后向不动点（如活跃性分析）：
// 下一轮 header 只由回边合并得到，不把入口状态重新注入。入口只用于首轮迭代与
// 初始化，避免将循环之后的状态持续当作循环体内的活跃状态。
func SolveLoopBackward[S any](lat Lattice[S], entry S, maxIterations int, step func(header S) (exits []S, backs []S)) LoopResult[S] {
	return solveLoop(lat, entry, false, maxIterations, step)
}

func solveLoop[S any](lat Lattice[S], entry S, includeEntry bool, maxIterations int, step func(header S) (exits []S, backs []S)) LoopResult[S] {
	if maxIterations <= 0 {
		maxIterations = 4096
	}
	header := lat.clone(entry)
	lastInput := lat.clone(entry)
	var finalExits []S
	iterations := 0
	converged := false
	for iterations < maxIterations {
		iterations++
		lastInput = header
		exits, backs := step(lat.clone(header))
		inputs := make([]S, 0, len(backs)+1)
		if includeEntry {
			inputs = append(inputs, lat.clone(entry))
		}
		inputs = append(inputs, backs...)
		next := lat.join(inputs)
		finalExits = exits
		if lat.equal(next, header) {
			header = next
			lastInput = next
			converged = true
			break
		}
		header = next
		if !lat.alive(header) {
			// 下一轮 header 不可达时直接终止：结果必须是已收敛到不可达状态，
			// 不能继续返回上一轮仍存活的 header 或退出状态。
			lastInput = lat.clone(header)
			finalExits = []S{lat.join(nil)}
			converged = true
			break
		}
	}
	return LoopResult[S]{
		Exits:      lat.join(finalExits),
		Header:     lastInput,
		Iterations: iterations,
		Converged:  converged,
	}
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

// SolveCFG 用确定性工作队列求解前向数据流不动点，返回每个基本块的入口状态
// 以及是否在步数预算内收敛。每条 CFG 边只保留最新的出口状态，不累积历史状态。
// 不可达块得到 Join(nil)（底元素）。此函数不产生诊断，调用方应在收敛后统一检查状态。
func SolveCFG[S any](lat Lattice[S], cfg CFG, transfer Transfer[S], entryIn S) ([]S, bool) {
	n := len(cfg.Blocks)
	if n == 0 {
		return nil, true
	}
	if cfg.Entry < 0 || cfg.Entry >= n {
		panic("dataflow: invalid CFG entry")
	}
	// edges[block][pred] 保存前驱 pred 最近一次 transfer 的出口状态。
	edges := make([]map[int]S, n)
	inState := make([]S, n)
	hasIn := make([]bool, n)
	bottom := lat.join(nil)

	joinInputs := func(block int) S {
		inputs := make([]S, 0, len(edges[block])+1)
		if block == cfg.Entry {
			inputs = append(inputs, lat.clone(entryIn))
		}
		preds := make([]int, 0, len(edges[block]))
		for pred := range edges[block] {
			preds = append(preds, pred)
		}
		sort.Ints(preds)
		for _, pred := range preds {
			inputs = append(inputs, lat.clone(edges[block][pred]))
		}
		if len(inputs) == 0 {
			return lat.clone(bottom)
		}
		return lat.join(inputs)
	}

	inState[cfg.Entry] = joinInputs(cfg.Entry)
	hasIn[cfg.Entry] = true
	queue := []int{cfg.Entry}
	queued := make([]bool, n)
	queued[cfg.Entry] = true
	maxSteps := 4096 * (n + 1)
	steps := 0
	for len(queue) > 0 {
		if steps >= maxSteps {
			result := make([]S, n)
			for i := range result {
				if hasIn[i] {
					result[i] = inState[i]
				} else {
					result[i] = lat.clone(bottom)
				}
			}
			return result, false
		}
		steps++
		block := queue[0]
		queue = queue[1:]
		queued[block] = false
		out := transfer(block, lat.clone(inState[block]))
		for _, succ := range cfg.Blocks[block].Succ {
			if succ < 0 || succ >= n {
				panic("dataflow: invalid CFG successor")
			}
			if edges[succ] == nil {
				edges[succ] = make(map[int]S)
			}
			edges[succ][block] = lat.clone(out)
			nextIn := joinInputs(succ)
			changed := !hasIn[succ] || !lat.equal(nextIn, inState[succ])
			inState[succ] = nextIn
			hasIn[succ] = true
			if changed && !queued[succ] {
				queue = append(queue, succ)
				queued[succ] = true
			}
		}
	}
	result := make([]S, n)
	for i := range result {
		if hasIn[i] {
			result[i] = inState[i]
		} else {
			result[i] = lat.clone(bottom)
		}
	}
	return result, true
}
