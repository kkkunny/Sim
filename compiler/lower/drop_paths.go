package lower

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// partialDropPaths 收集函数体内可能触发部分 drop 路径操作的投影路径。
// 路径按根局部量/捕获/临时根表达式分组；drop 树只沿这些路径展开，其余子树
// 保持折叠的整块析构胶水节点，避免共享 DAG 类型按路径指数级膨胀。
type partialDropPaths struct {
	locals   map[*hir.Local][][]dropStep
	captures map[*hir.Capture][][]dropStep
	exprs    map[hir.Expr][][]dropStep
	matches  map[*hir.MatchExpr][][]dropStep
}

func appendDropPathStep(path []dropStep, step dropStep) []dropStep {
	out := make([]dropStep, len(path)+1)
	copy(out, path)
	out[len(path)] = step
	return out
}

func appendDropPathPrefix(prefix, suffix []dropStep) []dropStep {
	out := make([]dropStep, len(prefix)+len(suffix))
	copy(out, prefix)
	copy(out[len(prefix):], suffix)
	return out
}

// dropPathForExpr 从字段/下标投影链提取根到 expr 的 drop 路径。
// 自动解引用或显式解引用会引入 ProjDeref，drop 树不跟踪这类路径，直接忽略。
func dropPathForExpr(expr hir.Expr) (steps []dropStep, local *hir.Local, capture *hir.Capture, rootExpr hir.Expr, ok bool) {
	if expr == nil {
		return nil, nil, nil, nil, false
	}
	var reversed []dropStep
	cur := expr
	for cur != nil {
		switch e := cur.(type) {
		case *hir.FieldExpr:
			if e == nil || e.AutoDeref {
				return nil, nil, nil, nil, false
			}
			reversed = append(reversed, dropStep{kind: dropPathField, index: uint64(e.FieldIndex)})
			cur = e.Base
		case *hir.IndexExpr:
			if e == nil {
				return nil, nil, nil, nil, false
			}
			if e.IsTuple {
				reversed = append(reversed, dropStep{kind: dropPathTuple, index: uint64(e.TupleIndex)})
			} else {
				reversed = append(reversed, dropStep{kind: dropPathArray})
			}
			cur = e.Base
		case *hir.LocalRef:
			if e == nil || e.Local == nil {
				return nil, nil, nil, nil, false
			}
			for i := len(reversed) - 1; i >= 0; i-- {
				steps = append(steps, reversed[i])
			}
			return steps, e.Local, nil, nil, true
		case *hir.CaptureRef:
			if e == nil || e.Capture == nil {
				return nil, nil, nil, nil, false
			}
			for i := len(reversed) - 1; i >= 0; i-- {
				steps = append(steps, reversed[i])
			}
			return steps, nil, e.Capture, nil, true
		case *hir.DerefExpr:
			return nil, nil, nil, nil, false
		default:
			for i := len(reversed) - 1; i >= 0; i-- {
				steps = append(steps, reversed[i])
			}
			return steps, nil, nil, cur, true
		}
	}
	return nil, nil, nil, nil, false
}

func collectPatternDropPaths(tctx *types.Context, pattern hir.Pattern, typ types.Type, base []dropStep, out *[][]dropStep) {
	if pattern == nil || typ == nil {
		return
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		localType := typ
		if p.Local != nil && p.Local.Type != nil {
			localType = p.Local.Type
		}
		if !tctx.IsCopy(localType) {
			*out = append(*out, append([]dropStep(nil), base...))
		}
	case *hir.TuplePattern:
		tuple, ok := typ.(*types.Tuple)
		if !ok {
			return
		}
		for i, elem := range p.Elems {
			if i >= len(tuple.Elems) {
				break
			}
			child := appendDropPathStep(base, dropStep{kind: dropPathTuple, index: uint64(i)})
			collectPatternDropPaths(tctx, elem, tuple.Elems[i], child, out)
		}
	case *hir.VariantPattern:
		if p.Payload == nil {
			return
		}
		enumType := p.EnumType
		if enumType == nil {
			enumType = typ
		}
		_, en, ok := types.AsEnum(enumType)
		if !ok || p.VariantIndex < 0 || p.VariantIndex >= len(en.Variants) {
			return
		}
		variant := en.Variants[p.VariantIndex]
		if variant.Type == nil {
			return
		}
		if patternMovesValue(tctx, p.Payload, variant.Type) {
			*out = append(*out, append([]dropStep(nil), base...))
		}
	}
}

func (l *lowerer) partialDropPaths(fn *hir.Function) *partialDropPaths {
	if fn == nil {
		return &partialDropPaths{}
	}
	if cached, ok := l.partialDropPathCache[fn]; ok {
		return cached
	}
	paths := &partialDropPaths{
		locals:   make(map[*hir.Local][][]dropStep),
		captures: make(map[*hir.Capture][][]dropStep),
		exprs:    make(map[hir.Expr][][]dropStep),
		matches:  make(map[*hir.MatchExpr][][]dropStep),
	}
	addPlacePath := func(expr hir.Expr) {
		steps, local, capture, rootExpr, ok := dropPathForExpr(expr)
		if !ok {
			return
		}
		switch {
		case local != nil:
			paths.locals[local] = append(paths.locals[local], steps)
		case capture != nil:
			paths.captures[capture] = append(paths.captures[capture], steps)
		case rootExpr != nil:
			paths.exprs[rootExpr] = append(paths.exprs[rootExpr], steps)
		}
	}
	addPatternPaths := func(prefix []dropStep, local *hir.Local, capture *hir.Capture, rootExpr hir.Expr, patterns [][]dropStep) {
		for _, suffix := range patterns {
			combined := appendDropPathPrefix(prefix, suffix)
			switch {
			case local != nil:
				paths.locals[local] = append(paths.locals[local], combined)
			case capture != nil:
				paths.captures[capture] = append(paths.captures[capture], combined)
			case rootExpr != nil:
				paths.exprs[rootExpr] = append(paths.exprs[rootExpr], combined)
			}
		}
	}
	hir.WalkFunction(fn, hir.Visitor{Expr: func(expr hir.Expr) {
		switch e := expr.(type) {
		case *hir.FieldExpr:
			if e != nil {
				addPlacePath(e)
			}
		case *hir.IndexExpr:
			if e != nil {
				addPlacePath(e)
			}
		case *hir.AssignExpr:
			if e != nil && e.Target != nil {
				addPlacePath(e.Target)
			}
		case *hir.MatchExpr:
			if e == nil || e.Scrutinee == nil {
				return
			}
			var patternPaths [][]dropStep
			for _, arm := range e.Arms {
				if arm == nil || arm.Pattern == nil {
					continue
				}
				collectPatternDropPaths(l.tctx, arm.Pattern, e.ScrutineeType, nil, &patternPaths)
			}
			if len(patternPaths) == 0 {
				return
			}
			paths.matches[e] = append(paths.matches[e], patternPaths...)
			switch e.Scrutinee.(type) {
			case *hir.FieldExpr, *hir.IndexExpr:
				steps, local, capture, rootExpr, ok := dropPathForExpr(e.Scrutinee)
				if ok {
					addPatternPaths(steps, local, capture, rootExpr, patternPaths)
				}
			case *hir.LocalRef:
				root, _ := e.Scrutinee.(*hir.LocalRef)
				if root != nil && root.Local != nil {
					addPatternPaths(nil, root.Local, nil, nil, patternPaths)
				}
			case *hir.CaptureRef:
				root, _ := e.Scrutinee.(*hir.CaptureRef)
				if root != nil && root.Capture != nil {
					addPatternPaths(nil, nil, root.Capture, nil, patternPaths)
				}
			}
		}
	}})
	l.partialDropPathCache[fn] = paths
	return paths
}

func (f *funcLowerer) partialPathsForExpr(expr hir.Expr) [][]dropStep {
	if expr == nil {
		return nil
	}
	return f.l.partialDropPaths(f.hirFn).exprs[expr]
}

func (f *funcLowerer) dropPathsForLocal(local *hir.Local) [][]dropStep {
	if paths, ok := f.localDropPaths[local]; ok {
		return paths
	}
	return f.l.partialDropPaths(f.hirFn).locals[local]
}
