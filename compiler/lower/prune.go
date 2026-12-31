package lower

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
)

func isStdPackagePath(path string) bool {
	return path == "std" || strings.HasPrefix(path, "std/")
}

// pruneUnusedStdCode 删除标准库包中未被非标准库代码可达的函数与全局变量，
// 避免未被调用的标准库实现污染项目编译单元。
func pruneUnusedStdCode(program *lir.Program) {
	if program == nil {
		return
	}
	funcs := make(map[symbol.Key]*lir.Function)
	globals := make(map[symbol.Key]*lir.Global)
	var roots []symbol.Key
	for _, pkg := range program.Packages {
		if pkg == nil {
			continue
		}
		for _, fn := range pkg.Functions {
			if fn == nil {
				continue
			}
			funcs[fn.Symbol] = fn
			if !isStdPackagePath(pkg.Path) {
				roots = append(roots, fn.Symbol)
			}
		}
		for _, g := range pkg.Globals {
			if g != nil {
				globals[g.Symbol] = g
			}
		}
	}
	reachableFuncs := make(map[symbol.Key]bool)
	reachableGlobals := make(map[symbol.Key]bool)
	queue := append([]symbol.Key(nil), roots...)
	for _, sym := range program.DropGlues {
		if !reachableFuncs[sym] {
			queue = append(queue, sym)
		}
	}
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		if reachableFuncs[key] {
			continue
		}
		fn := funcs[key]
		if fn == nil {
			continue
		}
		reachableFuncs[key] = true
		refs, globalsRef := lirFunctionReferences(fn)
		for _, ref := range refs {
			if !reachableFuncs[ref] {
				queue = append(queue, ref)
			}
		}
		for g := range globalsRef {
			reachableGlobals[g] = true
		}
	}
	for _, pkg := range program.Packages {
		if pkg == nil || !isStdPackagePath(pkg.Path) {
			continue
		}
		keptFuncs := pkg.Functions[:0]
		for _, fn := range pkg.Functions {
			if fn != nil && reachableFuncs[fn.Symbol] {
				keptFuncs = append(keptFuncs, fn)
			}
		}
		pkg.Functions = keptFuncs
		keptGlobals := pkg.Globals[:0]
		for _, g := range pkg.Globals {
			if g != nil && reachableGlobals[g.Symbol] {
				keptGlobals = append(keptGlobals, g)
			}
		}
		pkg.Globals = keptGlobals
	}
	program.InvalidateGlobalIndex()
}

func placeReferences(place lir.Place, outGlobals map[symbol.Key]bool) {
	if place.IsGlobal {
		outGlobals[place.Global] = true
	}
}

func operandReferences(op lir.Operand, funcs map[symbol.Key]bool, globals map[symbol.Key]bool) {
	switch op.Kind {
	case lir.OperandFunction:
		funcs[op.Function] = true
	case lir.OperandPlace:
		placeReferences(op.Place, globals)
	}
}

func rvalueReferences(rv lir.Rvalue, funcs map[symbol.Key]bool, globals map[symbol.Key]bool) {
	switch r := rv.(type) {
	case *lir.Use:
		operandReferences(r.Value, funcs, globals)
	case *lir.Binary:
		operandReferences(r.Left, funcs, globals)
		operandReferences(r.Right, funcs, globals)
	case *lir.Unary:
		operandReferences(r.Operand, funcs, globals)
	case *lir.Cast:
		operandReferences(r.Value, funcs, globals)
	case *lir.Aggregate:
		for _, elem := range r.Elems {
			operandReferences(elem, funcs, globals)
		}
	case *lir.EnumConstruct:
		if r.Payload != nil {
			operandReferences(*r.Payload, funcs, globals)
		}
	case *lir.Borrow:
		placeReferences(r.Place, globals)
	case *lir.StringEqual:
		operandReferences(r.Left, funcs, globals)
		operandReferences(r.Right, funcs, globals)
	case *lir.StringLen:
		operandReferences(r.Value, funcs, globals)
	case *lir.StringClone:
		operandReferences(r.Value, funcs, globals)
	case *lir.StringConcat:
		operandReferences(r.Left, funcs, globals)
		operandReferences(r.Right, funcs, globals)
	case *lir.StringCompare:
		operandReferences(r.Left, funcs, globals)
		operandReferences(r.Right, funcs, globals)
	case *lir.StringByte:
		operandReferences(r.Value, funcs, globals)
		operandReferences(r.Index, funcs, globals)
	case *lir.StringFromByte:
		operandReferences(r.Value, funcs, globals)
	case *lir.IntToStr:
		operandReferences(r.Value, funcs, globals)
	case *lir.FloatToStr:
		operandReferences(r.Value, funcs, globals)
	case *lir.AddrOf:
		placeReferences(r.Place, globals)
	case *lir.FnAddr:
		funcs[r.Target] = true
	case *lir.ClosureValue:
		funcs[r.Target] = true
		operandReferences(r.Env, funcs, globals)
	case *lir.HeapAlloc:
		operandReferences(r.Value, funcs, globals)
	}
}

func lirFunctionReferences(fn *lir.Function) ([]symbol.Key, map[symbol.Key]bool) {
	refs := make(map[symbol.Key]bool)
	globals := make(map[symbol.Key]bool)
	addOperand := func(op lir.Operand) {
		operandReferences(op, refs, globals)
	}
	for _, block := range fn.Blocks {
		if block == nil {
			continue
		}
		for _, inst := range block.Insts {
			switch i := inst.(type) {
			case *lir.Assign:
				placeReferences(i.Dest, globals)
				if i.Value != nil {
					rvalueReferences(i.Value, refs, globals)
				}
			case *lir.Call:
				refs[i.Callee] = true
				for _, arg := range i.Args {
					addOperand(arg)
				}
				if i.Dest != nil {
					placeReferences(*i.Dest, globals)
				}
			case *lir.CallIndirect:
				addOperand(i.Callee)
				for _, arg := range i.Args {
					addOperand(arg)
				}
				if i.Dest != nil {
					placeReferences(*i.Dest, globals)
				}
			case *lir.CallRaw:
				addOperand(i.Callee)
				for _, arg := range i.Args {
					addOperand(arg)
				}
				if i.Dest != nil {
					placeReferences(*i.Dest, globals)
				}
			case *lir.HeapFree:
				addOperand(i.Pointer)
			case *lir.StringDrop:
				placeReferences(i.Place, globals)
			}
		}
		switch t := block.Term.(type) {
		case *lir.Branch:
			addOperand(t.Cond)
		case *lir.Return:
			if t.Value != nil {
				addOperand(*t.Value)
			}
		}
	}
	out := make([]symbol.Key, 0, len(refs))
	for key := range refs {
		out = append(out, key)
	}
	return out, globals
}
