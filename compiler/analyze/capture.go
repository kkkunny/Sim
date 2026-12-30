package analyze

import (
	"sort"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

type capUse uint8

const (
	capUseValue capUse = iota
	capUseBorrowShared
	capUseBorrowMut
	capUseTarget
	capUseCallee
	capUseRefValue
)

type capRequirement struct {
	read     bool
	mut      bool
	moved    bool
	bodyMove bool
}

func (a *Analyzer) analyzeClosures(pkg *hir.Package) {
	if pkg == nil {
		return
	}
	var closures []*hir.Function
	seen := make(map[*hir.Function]bool)
	add := func(fn *hir.Function) {
		if fn == nil || fn.Body == nil || seen[fn] {
			return
		}
		seen[fn] = true
		if _, ok := a.closureParents[fn]; ok {
			closures = append(closures, fn)
		}
	}
	for _, fn := range pkg.HiddenFunctions {
		add(fn)
	}
	if len(closures) == 0 {
		// 仍然需要验证非闭包函数中的受限值（虽然无闭包时通常没有）。
		a.validateClosureEscapes(pkg, closures)
		return
	}
	closureSet := make(map[*hir.Function]bool, len(closures))
	for _, fn := range closures {
		closureSet[fn] = true
	}
	a.computeClosureEscapes(pkg, closureSet)

	// 先处理最深层闭包，再处理外层闭包（限制捕获传播依赖内层模式）。
	sort.SliceStable(closures, func(i, j int) bool {
		return a.closureDepth(closures[i]) > a.closureDepth(closures[j])
	})
	for _, fn := range closures {
		a.resolveClosureCaptures(fn)
	}
	a.finalizeRestrictedValues(pkg, closures)
	a.validateClosureEscapes(pkg, closures)
}

func (a *Analyzer) closureDepth(fn *hir.Function) int {
	depth := 0
	for cur := fn; cur != nil; {
		parent := a.closureParents[cur]
		if parent == nil {
			break
		}
		depth++
		cur = parent
		if depth > 128 {
			break
		}
	}
	return depth
}

// computeClosureEscapes 标记闭包值是否逃逸出当前函数（返回、存入聚合/字段、作为实参传递）。
func (a *Analyzer) computeClosureEscapes(pkg *hir.Package, closureSet map[*hir.Function]bool) {
	var functions []*hir.Function
	functions = append(functions, pkg.Functions...)
	functions = append(functions, pkg.HiddenFunctions...)
	localClosures := make(map[*hir.Local]map[*hir.Function]bool)
	var collectBlockTail func(*hir.Block, func(hir.Expr))
	globalClosures := func(expr hir.Expr, localMap map[*hir.Local]map[*hir.Function]bool) map[*hir.Function]bool {
		out := make(map[*hir.Function]bool)
		var collect func(hir.Expr)
		collect = func(e hir.Expr) {
			if e == nil {
				return
			}
			switch e := e.(type) {
			case *hir.FnExpr:
				if e.Function != nil {
					out[e.Function] = true
				}
			case *hir.LocalRef:
				if e.Local != nil {
					for fn := range localMap[e.Local] {
						out[fn] = true
					}
					for fn := range localClosures[e.Local] {
						out[fn] = true
					}
				}
			case *hir.CastExpr:
				collect(e.Value)
			case *hir.BlockExpr:
				collectBlockTail(e.Block, collect)
			case *hir.IfExpr:
				collectBlockTail(e.Then, collect)
				collect(e.Else)
			case *hir.MatchExpr:
				for _, arm := range e.Arms {
					collect(arm.Value)
				}
			case *hir.ForExpr:
				if e.Infinite {
					forEachLoopBreakValue(e.Body, collect)
				}
			}
		}
		collect(expr)
		return out
	}
	collectBlockTail = func(block *hir.Block, collect func(hir.Expr)) {
		if block == nil {
			return
		}
		for i := len(block.Stmts) - 1; i >= 0; i-- {
			switch s := block.Stmts[i].(type) {
			case *hir.ExprStmt:
				collect(s.Value)
				return
			case *hir.BlockStmt:
				collectBlockTail(s.Block, collect)
				return
			default:
				return
			}
		}
	}
	// 收集局部变量持有的闭包值，迭代到不动点。
	for iter := 0; iter < 32; iter++ {
		changed := false
		var visit func(fn *hir.Function)
		visit = func(fn *hir.Function) {
			var walkBlock func(*hir.Block)
			walkStmt := func(stmt hir.Stmt) {}
			var walkExpr func(hir.Expr)
			mergeInto := func(local *hir.Local, set map[*hir.Function]bool) {
				if local == nil || len(set) == 0 {
					return
				}
				dst := localClosures[local]
				if dst == nil {
					dst = make(map[*hir.Function]bool)
					localClosures[local] = dst
				}
				for c := range set {
					if !dst[c] {
						dst[c] = true
						changed = true
					}
				}
			}
			walkBlock = func(block *hir.Block) {
				if block == nil {
					return
				}
				for _, stmt := range block.Stmts {
					walkStmt(stmt)
				}
			}
			walkStmt = func(stmt hir.Stmt) {
				switch s := stmt.(type) {
				case *hir.BlockStmt:
					walkBlock(s.Block)
				case *hir.LetStmt:
					walkExpr(s.Init)
					if s.Local != nil {
						mergeInto(s.Local, globalClosures(s.Init, nil))
					}
				case *hir.DiscardStmt:
					walkExpr(s.Value)
				case *hir.ExprStmt:
					walkExpr(s.Value)
				case *hir.ReturnStmt:
					walkExpr(s.Value)
				case *hir.BreakStmt:
					walkExpr(s.Value)
				}
			}
			walkExpr = func(expr hir.Expr) {
				if expr == nil {
					return
				}
				switch e := expr.(type) {
				case *hir.BlockExpr:
					walkBlock(e.Block)
				case *hir.IfExpr:
					walkExpr(e.Cond)
					walkBlock(e.Then)
					walkExpr(e.Else)
				case *hir.ForExpr:
					walkExpr(e.Cond)
					walkBlock(e.Body)
				case *hir.MatchExpr:
					walkExpr(e.Scrutinee)
					scrutineeClosures := globalClosures(e.Scrutinee, localClosures)
					for _, arm := range e.Arms {
						forEachPatternBindingLocal(arm.Pattern, func(local *hir.Local) {
							if len(scrutineeClosures) > 0 {
								mergeInto(local, scrutineeClosures)
							}
						})
						walkExpr(arm.Value)
					}
				case *hir.CallExpr:
					walkExpr(e.CalleeValue)
					for _, arg := range e.Args {
						walkExpr(arg)
					}
				case *hir.AssignExpr:
					walkExpr(e.Value)
					if lr, ok := e.Target.(*hir.LocalRef); ok && lr.Local != nil {
						mergeInto(lr.Local, globalClosures(e.Value, nil))
					}
					walkExpr(e.Target)
				case *hir.BinaryExpr:
					walkExpr(e.Left)
					walkExpr(e.Right)
				case *hir.LogicalExpr:
					walkExpr(e.Left)
					walkExpr(e.Right)
				case *hir.UnaryExpr:
					walkExpr(e.Operand)
				case *hir.CastExpr:
					walkExpr(e.Value)
				case *hir.TupleLit:
					for _, x := range e.Elems {
						walkExpr(x)
					}
				case *hir.ArrayLit:
					for _, x := range e.Elems {
						walkExpr(x)
					}
				case *hir.StructLit:
					for _, x := range e.Fields {
						walkExpr(x)
					}
				case *hir.EnumLit:
					walkExpr(e.Payload)
				case *hir.FieldExpr:
					walkExpr(e.Base)
				case *hir.BorrowExpr:
					walkExpr(e.Value)
				case *hir.DerefExpr:
					walkExpr(e.Value)
				case *hir.IndexExpr:
					walkExpr(e.Base)
					walkExpr(e.Index)
				}
			}
			walkBlock(fn.Body)
		}
		for _, fn := range functions {
			visit(fn)
		}
		if !changed {
			break
		}
	}
	// 标记逃逸位置：按上下文传播值是否逃逸，局部赋值/循环 break 只在结果真正逃逸时标记。
	var markBlock func(*hir.Block, bool, bool)
	var markStmt func(hir.Stmt, bool)
	var markExprImpl func(hir.Expr, bool, bool)
	markClosures := func(set map[*hir.Function]bool) {
		for fn := range set {
			if closureSet[fn] {
				fn.Escapes = true
			}
		}
	}
	markBlock = func(block *hir.Block, escaping, breakEscaping bool) {
		if block == nil {
			return
		}
		for i, stmt := range block.Stmts {
			if i == len(block.Stmts)-1 {
				switch s := stmt.(type) {
				case *hir.ExprStmt:
					markExprImpl(s.Value, escaping, breakEscaping)
					continue
				case *hir.BlockStmt:
					markBlock(s.Block, escaping, breakEscaping)
					continue
				}
			}
			markStmt(stmt, breakEscaping)
		}
	}
	markStmt = func(stmt hir.Stmt, breakEscaping bool) {
		switch s := stmt.(type) {
		case *hir.BlockStmt:
			markBlock(s.Block, false, breakEscaping)
		case *hir.LetStmt:
			markExprImpl(s.Init, false, breakEscaping)
		case *hir.DiscardStmt:
			markExprImpl(s.Value, false, breakEscaping)
		case *hir.ExprStmt:
			markExprImpl(s.Value, false, breakEscaping)
		case *hir.ReturnStmt:
			markExprImpl(s.Value, true, false)
		case *hir.BreakStmt:
			markExprImpl(s.Value, breakEscaping, breakEscaping)
		}
	}
	markExprImpl = func(expr hir.Expr, escaping, breakEscaping bool) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *hir.FnExpr:
			if escaping && e.Function != nil && closureSet[e.Function] {
				e.Function.Escapes = true
			}
		case *hir.LocalRef:
			if escaping && e.Local != nil {
				markClosures(localClosures[e.Local])
			}
		case *hir.CaptureRef:
			if escaping && e.Capture != nil {
				if e.Capture.SourceLocal != nil {
					markClosures(localClosures[e.Capture.SourceLocal])
				}
				if e.Capture.OriginLocal != nil {
					markClosures(localClosures[e.Capture.OriginLocal])
				}
			}
		case *hir.CastExpr:
			markExprImpl(e.Value, escaping, breakEscaping)
		case *hir.BlockExpr:
			markBlock(e.Block, escaping, breakEscaping)
		case *hir.IfExpr:
			markExprImpl(e.Cond, false, breakEscaping)
			markBlock(e.Then, escaping, breakEscaping)
			markExprImpl(e.Else, escaping, breakEscaping)
		case *hir.MatchExpr:
			markExprImpl(e.Scrutinee, false, breakEscaping)
			for _, arm := range e.Arms {
				markExprImpl(arm.Value, escaping, breakEscaping)
			}
		case *hir.ForExpr:
			markExprImpl(e.Cond, false, breakEscaping)
			loopBreakEscaping := escaping && e.Infinite
			markBlock(e.Body, false, loopBreakEscaping)
		case *hir.CallExpr:
			markExprImpl(e.CalleeValue, false, breakEscaping)
			for _, arg := range e.Args {
				markExprImpl(arg, true, breakEscaping)
			}
		case *hir.AssignExpr:
			if lr, ok := e.Target.(*hir.LocalRef); ok && lr.Local != nil {
				// 存入局部变量的闭包不会立即逃逸；后续使用该局部变量时再按其上下文标记。
				markExprImpl(e.Value, false, breakEscaping)
				markExprImpl(e.Target, false, breakEscaping)
				return
			}
			markExprImpl(e.Value, true, breakEscaping)
			markExprImpl(e.Target, false, breakEscaping)
		case *hir.BinaryExpr:
			markExprImpl(e.Left, escaping, breakEscaping)
			markExprImpl(e.Right, escaping, breakEscaping)
		case *hir.LogicalExpr:
			markExprImpl(e.Left, false, breakEscaping)
			markExprImpl(e.Right, false, breakEscaping)
		case *hir.UnaryExpr:
			markExprImpl(e.Operand, escaping, breakEscaping)
		case *hir.TupleLit:
			for _, x := range e.Elems {
				markExprImpl(x, true, breakEscaping)
			}
		case *hir.ArrayLit:
			for _, x := range e.Elems {
				markExprImpl(x, true, breakEscaping)
			}
		case *hir.StructLit:
			for _, idx := range structEvalOrder(e) {
				markExprImpl(e.Fields[idx], true, breakEscaping)
			}
		case *hir.EnumLit:
			markExprImpl(e.Payload, true, breakEscaping)
		case *hir.FieldExpr:
			markExprImpl(e.Base, false, breakEscaping)
		case *hir.BorrowExpr:
			markExprImpl(e.Value, false, breakEscaping)
		case *hir.DerefExpr:
			markExprImpl(e.Value, false, breakEscaping)
		case *hir.IndexExpr:
			markExprImpl(e.Base, false, breakEscaping)
			markExprImpl(e.Index, false, breakEscaping)
		}
	}
	for _, fn := range functions {
		markBlock(fn.Body, false, false)
	}
}

func (a *Analyzer) resolveClosureCaptures(fn *hir.Function) {
	if fn == nil || fn.Body == nil {
		return
	}
	reqMap := make(map[*hir.Capture]*capRequirement)
	for _, cap := range fn.Captures {
		reqMap[cap] = &capRequirement{}
	}
	// 传播嵌套闭包对外层捕获的需求。
	var propagateNested func(hir.Expr)
	var propagateBlock func(*hir.Block)
	propagateNested = func(expr hir.Expr) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *hir.FnExpr:
			if e.Function != nil {
				for _, innerCap := range e.Function.Captures {
					if innerCap.SourceCapture == nil {
						continue
					}
					r := reqMap[innerCap.SourceCapture]
					if r == nil {
						continue
					}
					switch innerCap.Mode {
					case hir.CaptureMove:
						r.moved = true
						r.bodyMove = true
					case hir.CaptureMut:
						r.mut = true
					default:
						r.read = true
					}
				}
			}
		case *hir.BlockExpr:
			propagateBlock(e.Block)
		case *hir.IfExpr:
			propagateNested(e.Cond)
			propagateBlock(e.Then)
			propagateNested(e.Else)
		case *hir.ForExpr:
			propagateNested(e.Cond)
			propagateBlock(e.Body)
		case *hir.MatchExpr:
			propagateNested(e.Scrutinee)
			for _, arm := range e.Arms {
				propagateNested(arm.Value)
			}
		case *hir.CallExpr:
			propagateNested(e.CalleeValue)
			for _, arg := range e.Args {
				propagateNested(arg)
			}
		case *hir.AssignExpr:
			propagateNested(e.Target)
			propagateNested(e.Value)
		case *hir.BinaryExpr:
			propagateNested(e.Left)
			propagateNested(e.Right)
		case *hir.LogicalExpr:
			propagateNested(e.Left)
			propagateNested(e.Right)
		case *hir.UnaryExpr:
			propagateNested(e.Operand)
		case *hir.CastExpr:
			propagateNested(e.Value)
		case *hir.TupleLit:
			for _, x := range e.Elems {
				propagateNested(x)
			}
		case *hir.ArrayLit:
			for _, x := range e.Elems {
				propagateNested(x)
			}
		case *hir.StructLit:
			for _, x := range e.Fields {
				propagateNested(x)
			}
		case *hir.EnumLit:
			propagateNested(e.Payload)
		case *hir.FieldExpr:
			propagateNested(e.Base)
		case *hir.BorrowExpr:
			propagateNested(e.Value)
		case *hir.DerefExpr:
			propagateNested(e.Value)
		case *hir.IndexExpr:
			propagateNested(e.Base)
			propagateNested(e.Index)
		}
	}
	propagateBlock = func(block *hir.Block) {
		if block == nil {
			return
		}
		for _, stmt := range block.Stmts {
			switch s := stmt.(type) {
			case *hir.BlockStmt:
				propagateBlock(s.Block)
			case *hir.LetStmt:
				propagateNested(s.Init)
			case *hir.DiscardStmt:
				propagateNested(s.Value)
			case *hir.ExprStmt:
				propagateNested(s.Value)
			case *hir.ReturnStmt:
				propagateNested(s.Value)
			case *hir.BreakStmt:
				propagateNested(s.Value)
			}
		}
	}
	propagateBlock(fn.Body)
	a.scanCaptureUsesBlock(fn.Body, reqMap)

	for _, cap := range fn.Captures {
		r := reqMap[cap]
		if r == nil {
			r = &capRequirement{}
		}
		switch t := cap.Type.(type) {
		case *types.Ref:
			if t.Mutable {
				cap.Mode = hir.CaptureMove
			} else {
				cap.Mode = hir.CaptureCopy
			}
		default:
			switch {
			case r.moved:
				cap.Mode = hir.CaptureMove
			case r.mut:
				cap.Mode = hir.CaptureMut
			case a.typeCtx.IsCopy(cap.Type):
				cap.Mode = hir.CaptureCopy
			case fn.Escapes:
				cap.Mode = hir.CaptureMove
			default:
				cap.Mode = hir.CaptureShared
			}
		}
		cap.PlaceLocal = &hir.Local{
			Name: cap.Name,
			Type: cap.Type,
			Pos:  cap.OriginLocal.Pos,
		}
		if cap.Mode == hir.CaptureMove && r.bodyMove {
			fn.Once = true
		}
	}
}

func (a *Analyzer) addCapReq(reqMap map[*hir.Capture]*capRequirement, cap *hir.Capture, use capUse, typ types.Type) {
	if cap == nil {
		return
	}
	r := reqMap[cap]
	if r == nil {
		r = &capRequirement{}
		reqMap[cap] = r
	}
	if _, isRef := cap.Type.(*types.Ref); isRef {
		r.read = true
		if use == capUseTarget || use == capUseBorrowMut {
			r.mut = true
		}
		return
	}
	switch use {
	case capUseTarget, capUseBorrowMut:
		r.mut = true
	case capUseBorrowShared, capUseCallee, capUseRefValue:
		r.read = true
	case capUseValue:
		if typ == nil {
			typ = cap.Type
		}
		if a.typeCtx.IsCopy(typ) {
			r.read = true
		} else {
			r.moved = true
			r.bodyMove = true
		}
	}
}

func capturePlaceRoot(expr hir.Expr) (*hir.Capture, bool) {
	root, ok := unwrapPlaceRoot(expr).(*hir.CaptureRef)
	if !ok {
		return nil, false
	}
	return root.Capture, true
}

func (a *Analyzer) scanCaptureUsesBlock(block *hir.Block, reqMap map[*hir.Capture]*capRequirement) {
	if block == nil {
		return
	}
	for _, stmt := range block.Stmts {
		a.scanCaptureUsesStmt(stmt, reqMap)
	}
}

func (a *Analyzer) scanCaptureUsesStmt(stmt hir.Stmt, reqMap map[*hir.Capture]*capRequirement) {
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		a.scanCaptureUsesBlock(s.Block, reqMap)
	case *hir.LetStmt:
		a.scanCaptureUsesExpr(s.Init, capUseValue, reqMap)
	case *hir.DiscardStmt:
		a.scanCaptureUsesExpr(s.Value, capUseValue, reqMap)
	case *hir.ExprStmt:
		a.scanCaptureUsesExpr(s.Value, capUseValue, reqMap)
	case *hir.ReturnStmt:
		a.scanCaptureUsesExpr(s.Value, capUseValue, reqMap)
	case *hir.BreakStmt:
		a.scanCaptureUsesExpr(s.Value, capUseValue, reqMap)
	}
}

func (a *Analyzer) scanCaptureUsesBlockValue(block *hir.Block, ctx capUse, reqMap map[*hir.Capture]*capRequirement) {
	if block == nil {
		return
	}
	for i, stmt := range block.Stmts {
		if i == len(block.Stmts)-1 {
			switch s := stmt.(type) {
			case *hir.ExprStmt:
				a.scanCaptureUsesExpr(s.Value, ctx, reqMap)
				continue
			case *hir.BlockStmt:
				a.scanCaptureUsesBlockValue(s.Block, ctx, reqMap)
				continue
			}
		}
		a.scanCaptureUsesStmt(stmt, reqMap)
	}
}

func (a *Analyzer) scanCapturePlaceSubExprs(expr hir.Expr, reqMap map[*hir.Capture]*capRequirement) {
	switch e := expr.(type) {
	case *hir.FieldExpr:
		a.scanCapturePlaceSubExprs(e.Base, reqMap)
	case *hir.IndexExpr:
		a.scanCapturePlaceSubExprs(e.Base, reqMap)
		a.scanCaptureUsesExpr(e.Index, capUseValue, reqMap)
	case *hir.DerefExpr:
		a.scanCaptureUsesExpr(e.Value, capUseRefValue, reqMap)
	}
}

func (a *Analyzer) scanCaptureUsesExpr(expr hir.Expr, ctx capUse, reqMap map[*hir.Capture]*capRequirement) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *hir.FnExpr:
		return
	case *hir.CaptureRef:
		a.addCapReq(reqMap, e.Capture, ctx, e.Type)
	case *hir.FieldExpr:
		if e.AutoDeref {
			a.scanCaptureUsesExpr(e.Base, capUseRefValue, reqMap)
			return
		}
		if cap, ok := capturePlaceRoot(e); ok {
			a.scanCapturePlaceSubExprs(e, reqMap)
			a.addCapReq(reqMap, cap, ctx, e.Type)
			return
		}
		a.scanCaptureUsesExpr(e.Base, capUseRefValue, reqMap)
	case *hir.IndexExpr:
		if cap, ok := capturePlaceRoot(e); ok {
			a.scanCapturePlaceSubExprs(e, reqMap)
			a.addCapReq(reqMap, cap, ctx, e.Type)
			return
		}
		a.scanCaptureUsesExpr(e.Base, capUseValue, reqMap)
		a.scanCaptureUsesExpr(e.Index, capUseValue, reqMap)
	case *hir.DerefExpr:
		a.scanCaptureUsesExpr(e.Value, capUseRefValue, reqMap)
	case *hir.BorrowExpr:
		use := capUseBorrowShared
		if ref, ok := e.Type.(*types.Ref); ok && ref.Mutable {
			use = capUseBorrowMut
		}
		a.scanCaptureUsesExpr(e.Value, use, reqMap)
	case *hir.AssignExpr:
		a.scanCaptureUsesExpr(e.Value, capUseValue, reqMap)
		a.scanCaptureUsesExpr(e.Target, capUseTarget, reqMap)
	case *hir.CallExpr:
		a.scanCaptureUsesExpr(e.CalleeValue, capUseCallee, reqMap)
		for _, arg := range e.Args {
			a.scanCaptureUsesExpr(arg, capUseValue, reqMap)
		}
	case *hir.BinaryExpr:
		a.scanCaptureUsesExpr(e.Left, capUseValue, reqMap)
		a.scanCaptureUsesExpr(e.Right, capUseValue, reqMap)
	case *hir.LogicalExpr:
		a.scanCaptureUsesExpr(e.Left, capUseValue, reqMap)
		a.scanCaptureUsesExpr(e.Right, capUseValue, reqMap)
	case *hir.UnaryExpr:
		a.scanCaptureUsesExpr(e.Operand, capUseValue, reqMap)
	case *hir.CastExpr:
		a.scanCaptureUsesExpr(e.Value, ctx, reqMap)
	case *hir.TupleLit:
		for _, elem := range e.Elems {
			a.scanCaptureUsesExpr(elem, capUseValue, reqMap)
		}
	case *hir.ArrayLit:
		for _, elem := range e.Elems {
			a.scanCaptureUsesExpr(elem, capUseValue, reqMap)
		}
	case *hir.StructLit:
		for _, field := range e.Fields {
			a.scanCaptureUsesExpr(field, capUseValue, reqMap)
		}
	case *hir.EnumLit:
		a.scanCaptureUsesExpr(e.Payload, capUseValue, reqMap)
	case *hir.BlockExpr:
		a.scanCaptureUsesBlockValue(e.Block, ctx, reqMap)
	case *hir.IfExpr:
		a.scanCaptureUsesExpr(e.Cond, capUseValue, reqMap)
		a.scanCaptureUsesBlockValue(e.Then, ctx, reqMap)
		a.scanCaptureUsesExpr(e.Else, ctx, reqMap)
	case *hir.MatchExpr:
		a.scanCaptureUsesExpr(e.Scrutinee, capUseValue, reqMap)
		for _, arm := range e.Arms {
			a.scanCaptureUsesExpr(arm.Value, ctx, reqMap)
		}
	case *hir.ForExpr:
		a.scanCaptureUsesExpr(e.Cond, capUseValue, reqMap)
		a.scanCaptureUsesBlock(e.Body, reqMap)
	}
}

func (a *Analyzer) finalizeRestrictedValues(pkg *hir.Package, closures []*hir.Function) {
	localRestricted := make(map[*hir.Local]bool)
	closureSet := make(map[*hir.Function]bool)
	for _, fn := range closures {
		closureSet[fn] = true
	}
	var functions []*hir.Function
	functions = append(functions, pkg.Functions...)
	functions = append(functions, pkg.HiddenFunctions...)
	for iter := 0; iter < 32; iter++ {
		a.restrictedLocals = localRestricted
		changed := false
		for _, fn := range functions {
			var markBlock func(*hir.Block)
			var markExpr func(hir.Expr)
			var visitExpr func(hir.Expr)
			visitExpr = func(expr hir.Expr) {
				if expr == nil {
					return
				}
				switch e := expr.(type) {
				case *hir.FnExpr:
					if e.Function != nil && e.Function.Restricted && e.Function.Body == nil {
						changed = true
					}
				case *hir.BlockExpr:
					markBlock(e.Block)
				case *hir.IfExpr:
					visitExpr(e.Cond)
					markBlock(e.Then)
					visitExpr(e.Else)
				case *hir.ForExpr:
					visitExpr(e.Cond)
					markBlock(e.Body)
				case *hir.MatchExpr:
					restrictedScrutinee := a.isRestrictedExpr(e.Scrutinee)
					visitExpr(e.Scrutinee)
					for _, arm := range e.Arms {
						if restrictedScrutinee {
							forEachPatternBindingLocal(arm.Pattern, func(local *hir.Local) {
								if !localRestricted[local] {
									localRestricted[local] = true
									changed = true
								}
							})
						}
						visitExpr(arm.Value)
					}
				case *hir.CallExpr:
					visitExpr(e.CalleeValue)
					for _, arg := range e.Args {
						visitExpr(arg)
					}
				case *hir.AssignExpr:
					if lr, ok := e.Target.(*hir.LocalRef); ok && lr.Local != nil && a.isRestrictedExpr(e.Value) && !localRestricted[lr.Local] {
						localRestricted[lr.Local] = true
						changed = true
					}
					visitExpr(e.Target)
					visitExpr(e.Value)
				case *hir.BinaryExpr:
					visitExpr(e.Left)
					visitExpr(e.Right)
				case *hir.LogicalExpr:
					visitExpr(e.Left)
					visitExpr(e.Right)
				case *hir.UnaryExpr:
					visitExpr(e.Operand)
				case *hir.CastExpr:
					visitExpr(e.Value)
				case *hir.TupleLit:
					for _, elem := range e.Elems {
						visitExpr(elem)
					}
				case *hir.ArrayLit:
					for _, elem := range e.Elems {
						visitExpr(elem)
					}
				case *hir.StructLit:
					for _, field := range e.Fields {
						visitExpr(field)
					}
				case *hir.EnumLit:
					visitExpr(e.Payload)
				case *hir.FieldExpr:
					visitExpr(e.Base)
				case *hir.BorrowExpr:
					visitExpr(e.Value)
				case *hir.DerefExpr:
					visitExpr(e.Value)
				case *hir.IndexExpr:
					visitExpr(e.Base)
					visitExpr(e.Index)
				}
			}
			markExpr = func(expr hir.Expr) { visitExpr(expr) }
			markBlock = func(block *hir.Block) {
				if block == nil {
					return
				}
				for _, stmt := range block.Stmts {
					switch s := stmt.(type) {
					case *hir.BlockStmt:
						markBlock(s.Block)
					case *hir.LetStmt:
						if s.Local != nil && a.isRestrictedExpr(s.Init) && !localRestricted[s.Local] {
							localRestricted[s.Local] = true
							changed = true
						}
						markExpr(s.Init)
					case *hir.DiscardStmt:
						markExpr(s.Value)
					case *hir.ExprStmt:
						markExpr(s.Value)
					case *hir.ReturnStmt:
						markExpr(s.Value)
					case *hir.BreakStmt:
						markExpr(s.Value)
					}
				}
			}
			markBlock(fn.Body)
		}
		for _, fn := range closures {
			for _, cap := range fn.Captures {
				valueRestricted := false
				if _, isRef := cap.Type.(*types.Ref); isRef {
					valueRestricted = true
				}
				if cap.SourceLocal != nil && localRestricted[cap.SourceLocal] {
					valueRestricted = true
				}
				if cap.OriginLocal != nil && localRestricted[cap.OriginLocal] {
					valueRestricted = true
				}
				if cap.SourceCapture != nil && cap.SourceCapture.ValueRestricted {
					valueRestricted = true
				}
				if valueRestricted && !cap.ValueRestricted {
					cap.ValueRestricted = true
					changed = true
				}
				restricted := valueRestricted || cap.Mode == hir.CaptureShared || cap.Mode == hir.CaptureMut
				if restricted && !cap.Restricted {
					cap.Restricted = true
					changed = true
				}
				if cap.Restricted && !fn.Restricted {
					fn.Restricted = true
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	a.restrictedLocals = localRestricted
}

func (a *Analyzer) validateClosureEscapes(pkg *hir.Package, closures []*hir.Function) {
	var functions []*hir.Function
	functions = append(functions, pkg.Functions...)
	functions = append(functions, pkg.HiddenFunctions...)
	var walkExpr func(hir.Expr)
	var walkBlock func(*hir.Block)
	var walkStmt func(hir.Stmt)
	walkExpr = func(expr hir.Expr) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *hir.StructLit:
			for _, field := range e.Fields {
				if a.isRestrictedExpr(field) {
					a.reportRestrictedEscape(field.Position(), "be stored in a struct field")
				}
				walkExpr(field)
			}
		case *hir.TupleLit:
			for _, elem := range e.Elems {
				if a.isRestrictedExpr(elem) {
					a.reportRestrictedEscape(elem.Position(), "be stored in a tuple")
				}
				walkExpr(elem)
			}
		case *hir.ArrayLit:
			for _, elem := range e.Elems {
				if a.isRestrictedExpr(elem) {
					a.reportRestrictedEscape(elem.Position(), "be stored in an array")
				}
				walkExpr(elem)
			}
		case *hir.EnumLit:
			if a.isRestrictedExpr(e.Payload) {
				a.reportRestrictedEscape(e.Payload.Position(), "be stored in an enum payload")
			}
			walkExpr(e.Payload)
		case *hir.CallExpr:
			if e.CalleeValue != nil {
				walkExpr(e.CalleeValue)
			}
			for _, arg := range e.Args {
				if a.isRestrictedExpr(arg) {
					a.reportRestrictedEscape(arg.Position(), "be passed to another function")
				}
				walkExpr(arg)
			}
		case *hir.AssignExpr:
			if e.Value != nil && !isLocalRefTarget(e.Target) && a.isRestrictedExpr(e.Value) {
				a.reportRestrictedEscape(e.Value.Position(), "be stored in a field or container")
			}
			walkExpr(e.Target)
			walkExpr(e.Value)
		case *hir.BlockExpr:
			walkBlock(e.Block)
		case *hir.IfExpr:
			walkExpr(e.Cond)
			walkBlock(e.Then)
			walkExpr(e.Else)
		case *hir.ForExpr:
			walkExpr(e.Cond)
			walkBlock(e.Body)
		case *hir.MatchExpr:
			walkExpr(e.Scrutinee)
			for _, arm := range e.Arms {
				walkExpr(arm.Value)
			}
		case *hir.BinaryExpr:
			walkExpr(e.Left)
			walkExpr(e.Right)
		case *hir.LogicalExpr:
			walkExpr(e.Left)
			walkExpr(e.Right)
		case *hir.UnaryExpr:
			walkExpr(e.Operand)
		case *hir.CastExpr:
			walkExpr(e.Value)
		case *hir.FieldExpr:
			walkExpr(e.Base)
		case *hir.BorrowExpr:
			walkExpr(e.Value)
		case *hir.DerefExpr:
			walkExpr(e.Value)
		case *hir.IndexExpr:
			walkExpr(e.Base)
			walkExpr(e.Index)
		}
	}
	walkBlock = func(block *hir.Block) {
		if block == nil {
			return
		}
		for _, stmt := range block.Stmts {
			walkStmt(stmt)
		}
	}
	walkStmt = func(stmt hir.Stmt) {
		switch s := stmt.(type) {
		case *hir.BlockStmt:
			walkBlock(s.Block)
		case *hir.LetStmt:
			walkExpr(s.Init)
		case *hir.DiscardStmt:
			walkExpr(s.Value)
		case *hir.ExprStmt:
			walkExpr(s.Value)
		case *hir.ReturnStmt:
			if a.isRestrictedExpr(s.Value) {
				a.reportRestrictedEscape(s.Value.Position(), "be returned from the current function")
			}
			walkExpr(s.Value)
		case *hir.BreakStmt:
			walkExpr(s.Value)
		}
	}
	for _, fn := range functions {
		walkBlock(fn.Body)
	}
}

func isLocalRefTarget(expr hir.Expr) bool {
	_, ok := expr.(*hir.LocalRef)
	return ok
}
