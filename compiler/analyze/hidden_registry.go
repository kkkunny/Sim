package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// registerHiddenFunction 是所有真实隐藏函数（闭包、零值占位、泛型实例化、
// 合成 impl 方法与内建辅助）的唯一登记入口。句柄只在这里追加到
// Analyzer.hiddenFunctions；稍后由 syncHiddenFunctions 以指针去重后写入所属包，
// 避免同一函数在实例化路径和包收尾处被重复登记。
func (a *Analyzer) registerHiddenFunction(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	if a.hiddenFunctionSeen == nil {
		a.hiddenFunctionSeen = make(map[*hir.Function]bool)
	}
	if a.hiddenFunctionSeen[fn] {
		return
	}
	a.hiddenFunctionSeen[fn] = true
	a.hiddenFunctions = append(a.hiddenFunctions, fn)
	a.hasNewFunctions = true
}

// syncHiddenFunctions 把当前分析器登记的真实隐藏函数同步到所属包。
// 使用指针去重作为防御，确保跨包实例化或多次收尾不会把同一函数重复加入。
// 引用抽象 Self 的隐藏函数不进入代码生成，防止验证期产物泄漏到 LIR。
func (a *Analyzer) syncHiddenFunctions() {
	if a == nil || a.pkg == nil {
		return
	}
	filtered := make([]*hir.Function, 0, len(a.hiddenFunctions))
	for _, fn := range a.hiddenFunctions {
		if fn == nil || functionContainsAbstractSelf(fn) {
			continue
		}
		filtered = append(filtered, fn)
	}
	a.pkg.HiddenFunctions = appendUniqueFunctions(a.pkg.HiddenFunctions, filtered...)
}

func appendUniqueFunctions(dst []*hir.Function, src ...*hir.Function) []*hir.Function {
	if len(src) == 0 {
		return dst
	}
	seen := make(map[*hir.Function]bool, len(dst)+len(src))
	for _, fn := range dst {
		if fn != nil {
			seen[fn] = true
		}
	}
	for _, fn := range src {
		if fn == nil || seen[fn] {
			continue
		}
		seen[fn] = true
		dst = append(dst, fn)
	}
	return dst
}

// registerValidationOnlyFunction 登记只用于默认方法体验证、不会进入代码生成的隐藏函数。
func (a *Analyzer) registerValidationOnlyFunction(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	if a.validationFunctionSeen == nil {
		a.validationFunctionSeen = make(map[*hir.Function]bool)
	}
	if !a.validationFunctionSeen[fn] {
		a.validationFunctionSeen[fn] = true
		a.validationFunctions = append(a.validationFunctions, fn)
	}
	if a.validationOnlyActive == nil {
		a.validationOnlyActive = make(map[*hir.Function]bool)
	}
	a.validationOnlyActive[fn] = true
}

func (a *Analyzer) isValidationOnlyFunction(fn *hir.Function) bool {
	return a != nil && fn != nil && a.validationOnlyActive[fn]
}

// registerValidationBody 登记一个待最终检查的默认方法验证函数体；
// 同一函数指针与来源声明只登记一次，且不进入 pkg.HiddenFunctions。
func (a *Analyzer) registerValidationBody(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	a.registerValidationOnlyFunction(fn)
	a.hasNewFunctions = true
}

// installValidationFunctions 临时把仅验证函数并入包的隐藏函数视图，供
// analyzeClosures/checkMoves/checkBorrows 复用；返回的 restore 在最终检查后剥离它们。
func (a *Analyzer) installValidationFunctions(pkg *hir.Package) func() {
	if a == nil || pkg == nil || len(a.validationFunctions) == 0 {
		return func() {}
	}
	savedLen := len(pkg.HiddenFunctions)
	pkg.HiddenFunctions = appendUniqueFunctions(pkg.HiddenFunctions, a.validationFunctions...)
	return func() {
		if len(pkg.HiddenFunctions) > savedLen {
			pkg.HiddenFunctions = pkg.HiddenFunctions[:savedLen]
		}
	}
}

func typeContainsAbstractSelf(t types.Type) bool {
	if t == nil {
		return false
	}
	return types.ContainsType(t, types.AllEdges, func(current types.Type) bool {
		_, ok := current.(types.Self)
		return ok
	})
}

func functionContainsAbstractSelf(fn *hir.Function) bool {
	if fn == nil {
		return false
	}
	if typeContainsAbstractSelf(fn.Result) {
		return true
	}
	for _, param := range fn.Params {
		if param != nil && param.Local != nil && typeContainsAbstractSelf(param.Local.Type) {
			return true
		}
	}
	for _, capture := range fn.Captures {
		if capture != nil && typeContainsAbstractSelf(capture.Type) {
			return true
		}
	}
	found := false
	hir.WalkFunction(fn, hir.Visitor{
		Local: func(local *hir.Local) {
			if local != nil && typeContainsAbstractSelf(local.Type) {
				found = true
			}
		},
		Capture: func(capture *hir.Capture) {
			if capture != nil && typeContainsAbstractSelf(capture.Type) {
				found = true
			}
		},
		Expr: func(expr hir.Expr) {
			switch e := expr.(type) {
			case *hir.FunctionValueExpr:
				if typeContainsAbstractSelf(e.Type) {
					found = true
				}
			case *hir.FnExpr:
				if typeContainsAbstractSelf(e.Type) {
					found = true
				}
			case *hir.CallExpr:
				if typeContainsAbstractSelf(e.Type) || (e.CalleeType != nil && typeContainsAbstractSelf(e.CalleeType)) {
					found = true
				}
			}
		},
	})
	return found
}
