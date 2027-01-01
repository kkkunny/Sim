package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// registerHiddenFunction 是所有真实隐藏函数（闭包、零值占位、泛型实例化、
// 合成 impl 方法与内建辅助）的唯一登记入口。句柄只在这里追加到
// Analyzer.hiddenFunctions；稍后由 syncHiddenFunctions 以指针去重后写入所属包，
// 避免同一函数在实例化路径和包收尾处被重复登记。
//
// 在默认方法体验证上下文（validationOnlyDepth > 0）中生成的所有辅助函数都只
// 进入 validationFunctions，不进入代码生成；若之后同一缓存实例被真实代码再次
// 使用，则通过 promoteValidationFunctionGraph 将其整个可达图提升为真实隐藏函数。
func (a *Analyzer) registerHiddenFunction(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	if a.hiddenFunctionSeen == nil {
		a.hiddenFunctionSeen = make(map[*hir.Function]bool)
	}
	if a.hiddenFunctionSeen[fn] {
		// 已经进入真实隐藏函数集合；若仍被标记为验证专用，清理标记。
		if a.validationOnlyActive != nil {
			delete(a.validationOnlyActive, fn)
		}
		return
	}
	if a.inValidationOnlyContext() {
		a.registerValidationOnlyFunction(fn)
		return
	}
	if a.validationOnlyActive != nil && a.validationOnlyActive[fn] {
		a.promoteValidationFunctionGraph(fn)
		return
	}
	a.appendRealHiddenFunction(fn)
}

func (a *Analyzer) appendRealHiddenFunction(fn *hir.Function) {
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

// enterValidationOnlyContext 进入默认方法体验证专用上下文；返回的函数恢复之前深度。
func (a *Analyzer) enterValidationOnlyContext() func() {
	if a == nil {
		return func() {}
	}
	saved := a.validationOnlyDepth
	a.validationOnlyDepth = saved + 1
	return func() { a.validationOnlyDepth = saved }
}

func (a *Analyzer) inValidationOnlyContext() bool {
	return a != nil && a.validationOnlyDepth > 0
}

// registerValidationOnlyFunction 登记只用于默认方法体验证、不会进入代码生成的隐藏函数。
func (a *Analyzer) registerValidationOnlyFunction(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	if a.hiddenFunctionSeen != nil && a.hiddenFunctionSeen[fn] {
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
	if a == nil || fn == nil {
		return false
	}
	if a.validationOnlyDepth > 0 {
		return true
	}
	return a.validationOnlyActive != nil && a.validationOnlyActive[fn]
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

// markValidationMethod 记录在验证上下文生成的隐藏方法，供收尾时剥离元数据。
func (a *Analyzer) markValidationMethod(method *hir.Method) {
	if a == nil || method == nil || !a.inValidationOnlyContext() || a.genericImplStore == nil {
		return
	}
	if a.genericImplStore.validationMethods == nil {
		a.genericImplStore.validationMethods = make(map[*hir.Method]bool)
	}
	a.genericImplStore.validationMethods[method] = true
}

// markValidationImpl 记录在验证上下文生成的隐藏 impl，供收尾时剥离元数据。
func (a *Analyzer) markValidationImpl(impl *hir.TraitImpl) {
	if a == nil || impl == nil || !a.inValidationOnlyContext() || a.genericImplStore == nil {
		return
	}
	if a.genericImplStore.validationImpls == nil {
		a.genericImplStore.validationImpls = make(map[*hir.TraitImpl]bool)
	}
	a.genericImplStore.validationImpls[impl] = true
}

func (a *Analyzer) isValidationOnlyMethod(method *hir.Method) bool {
	if a == nil || method == nil || a.genericImplStore == nil || a.genericImplStore.validationMethods == nil {
		return false
	}
	return a.genericImplStore.validationMethods[method]
}

func (a *Analyzer) isValidationOnlyImpl(impl *hir.TraitImpl) bool {
	if a == nil || impl == nil || a.genericImplStore == nil || a.genericImplStore.validationImpls == nil {
		return false
	}
	return a.genericImplStore.validationImpls[impl]
}

func (a *Analyzer) clearValidationMethodMarker(method *hir.Method) {
	if a == nil || method == nil || a.genericImplStore == nil || a.genericImplStore.validationMethods == nil {
		return
	}
	delete(a.genericImplStore.validationMethods, method)
}

func (a *Analyzer) clearValidationImplMarker(impl *hir.TraitImpl) {
	if a == nil || impl == nil || a.genericImplStore == nil || a.genericImplStore.validationImpls == nil {
		return
	}
	delete(a.genericImplStore.validationImpls, impl)
}

func (a *Analyzer) clearValidationMetadataForFunction(fn *hir.Function) {
	if a == nil || fn == nil || a.genericImplStore == nil {
		return
	}
	store := a.genericImplStore
	if store.validationMethods != nil {
		for method := range store.validationMethods {
			if method != nil && method.Fn == fn {
				delete(store.validationMethods, method)
			}
		}
	}
	if store.validationImpls != nil {
		for impl := range store.validationImpls {
			if impl == nil {
				continue
			}
			for _, method := range impl.Methods {
				if method != nil && method.Fn == fn {
					delete(store.validationImpls, impl)
					break
				}
			}
		}
	}
}

// filterValidationMetadata 从包/全局视图剥离未被真实使用提升的验证期方法与 impl。
func (a *Analyzer) filterValidationMetadata() {
	if a == nil || a.genericImplStore == nil {
		return
	}
	store := a.genericImplStore
	if len(store.validationMethods) == 0 && len(store.validationImpls) == 0 {
		return
	}
	filterMethods := func(methods []*hir.Method) []*hir.Method {
		if len(methods) == 0 {
			return methods
		}
		out := make([]*hir.Method, 0, len(methods))
		for _, method := range methods {
			if method == nil || a.isValidationOnlyMethod(method) {
				continue
			}
			out = append(out, method)
		}
		return out
	}
	filterImpls := func(impls []*hir.TraitImpl) []*hir.TraitImpl {
		if len(impls) == 0 {
			return impls
		}
		out := make([]*hir.TraitImpl, 0, len(impls))
		for _, impl := range impls {
			if impl == nil || a.isValidationOnlyImpl(impl) {
				continue
			}
			if impl.Methods != nil && len(store.validationMethods) > 0 {
				for name, method := range impl.Methods {
					if method != nil && a.isValidationOnlyMethod(method) {
						delete(impl.Methods, name)
					}
				}
			}
			out = append(out, impl)
		}
		return out
	}
	if a.pkg != nil {
		a.pkg.Methods = filterMethods(a.pkg.Methods)
		a.pkg.Impls = filterImpls(a.pkg.Impls)
	}
	a.globalMethods = filterMethods(a.globalMethods)
	a.globalImpls = filterImpls(a.globalImpls)
}

func (a *Analyzer) functionIndexForValidation() map[hir.SymbolKey]*hir.Function {
	index := make(map[hir.SymbolKey]*hir.Function)
	add := func(fn *hir.Function) {
		if fn != nil {
			index[fn.Key()] = fn
		}
	}
	addMethod := func(method *hir.Method) {
		if method != nil {
			add(method.Fn)
		}
	}
	addImpl := func(impl *hir.TraitImpl) {
		if impl == nil {
			return
		}
		for _, method := range impl.Methods {
			addMethod(method)
		}
	}
	if a == nil {
		return index
	}
	if a.pkg != nil {
		for _, fn := range a.pkg.Functions {
			add(fn)
		}
		for _, fn := range a.pkg.HiddenFunctions {
			add(fn)
		}
		for _, tr := range a.pkg.Traits {
			if tr == nil {
				continue
			}
			for _, method := range tr.Methods {
				if method != nil {
					add(method.Fn)
				}
			}
		}
		for _, method := range a.pkg.Methods {
			addMethod(method)
		}
		for _, impl := range a.pkg.Impls {
			addImpl(impl)
		}
	}
	for _, fn := range a.hiddenFunctions {
		add(fn)
	}
	for _, fn := range a.validationFunctions {
		add(fn)
	}
	for _, method := range a.globalMethods {
		addMethod(method)
	}
	for _, impl := range a.globalImpls {
		addImpl(impl)
	}
	for _, instances := range a.genericFnInstances {
		for _, fn := range instances {
			add(fn)
		}
	}
	for _, instances := range a.genericMethodInstances {
		for _, method := range instances {
			addMethod(method)
		}
	}
	for _, instances := range a.genericImplInstances {
		for _, impl := range instances {
			addImpl(impl)
		}
	}
	return index
}

func (a *Analyzer) resolveFunctionReference(key hir.SymbolKey, index map[hir.SymbolKey]*hir.Function) *hir.Function {
	if fn := index[key]; fn != nil {
		return fn
	}
	if a != nil && a.symbols != nil {
		if fn, ok := a.symbols.Function(key); ok {
			return fn
		}
	}
	return nil
}

func (a *Analyzer) functionDependencies(fn *hir.Function, index map[hir.SymbolKey]*hir.Function) []*hir.Function {
	if fn == nil {
		return nil
	}
	var deps []*hir.Function
	addKey := func(key hir.SymbolKey) {
		if dep := a.resolveFunctionReference(key, index); dep != nil {
			deps = append(deps, dep)
		}
	}
	hir.WalkFunction(fn, hir.Visitor{
		Expr: func(expr hir.Expr) {
			switch e := expr.(type) {
			case *hir.FunctionValueExpr:
				if e != nil {
					addKey(e.Target)
				}
			case *hir.CallExpr:
				if e != nil {
					addKey(e.Callee)
				}
			case *hir.AssignExpr:
				if e != nil && e.Compound != nil {
					addKey(e.Compound.Callee)
				}
			case *hir.FnExpr:
				if e != nil && e.Function != nil {
					deps = append(deps, e.Function)
				}
			}
		},
	})
	return deps
}

// promoteValidationFunctionGraph 把某个验证期缓存函数及其可达的验证专用依赖
// 提升为真实隐藏函数，并清理其验证元数据标记。
func (a *Analyzer) promoteValidationFunctionGraph(fn *hir.Function) {
	a.promoteValidationFunctionGraphWithIndex(fn, nil)
}

func (a *Analyzer) promoteValidationFunctionGraphWithIndex(fn *hir.Function, index map[hir.SymbolKey]*hir.Function) {
	if a == nil || fn == nil {
		return
	}
	if index == nil {
		index = a.functionIndexForValidation()
	}
	queue := []*hir.Function{fn}
	seen := make(map[*hir.Function]bool)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil || seen[cur] {
			continue
		}
		seen[cur] = true
		if a.validationOnlyActive == nil || !a.validationOnlyActive[cur] {
			continue
		}
		delete(a.validationOnlyActive, cur)
		a.clearValidationMetadataForFunction(cur)
		if !a.hiddenFunctionSeen[cur] {
			a.appendRealHiddenFunction(cur)
		}
		if a.symbols != nil {
			a.symbols.AddFunction(cur)
		}
		for _, dep := range a.functionDependencies(cur, index) {
			if dep != nil && a.validationOnlyActive[dep] && !seen[dep] {
				queue = append(queue, dep)
			}
		}
	}
}

// syncHiddenFunctions 把当前分析器登记的真实隐藏函数同步到所属包。
// 使用指针去重作为防御，确保跨包实例化或多次收尾不会把同一函数重复加入。
// 引用抽象 Self/Self::Projection 的函数以及验证专用可达图不进入代码生成，
// 防止验证期产物或仅由无效/验证函数引用的孤儿闭包泄漏到 LIR。
func (a *Analyzer) syncHiddenFunctions() {
	if a == nil || a.pkg == nil {
		return
	}
	index := a.functionIndexForValidation()

	// 真实根：顶层函数、trait 方法、非验证期生成的 impl/固有方法。
	// 只从这些真实根沿调用图可达的隐藏函数受保护，验证根可达的其余节点会被剥离。
	var realRoots []*hir.Function
	addMethodRoot := func(method *hir.Method) {
		if method == nil || method.Fn == nil || a.isValidationOnlyMethod(method) || a.validationOnlyActive[method.Fn] {
			return
		}
		realRoots = append(realRoots, method.Fn)
	}
	addImplRoots := func(impls []*hir.TraitImpl) {
		for _, impl := range impls {
			if impl == nil || a.isValidationOnlyImpl(impl) {
				continue
			}
			for _, method := range impl.Methods {
				addMethodRoot(method)
			}
		}
	}
	for _, fn := range a.pkg.Functions {
		if fn != nil {
			realRoots = append(realRoots, fn)
		}
	}
	for _, tr := range a.pkg.Traits {
		if tr == nil {
			continue
		}
		for _, method := range tr.Methods {
			if method == nil || method.Fn == nil || a.isValidationOnlyFunction(method.Fn) {
				continue
			}
			realRoots = append(realRoots, method.Fn)
		}
	}
	for _, method := range a.pkg.Methods {
		addMethodRoot(method)
	}
	addImplRoots(a.pkg.Impls)
	for _, method := range a.globalMethods {
		addMethodRoot(method)
	}
	addImplRoots(a.globalImpls)

	realProtected := make(map[*hir.Function]bool)
	queue := append([]*hir.Function(nil), realRoots...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil || realProtected[cur] {
			continue
		}
		realProtected[cur] = true
		for _, dep := range a.functionDependencies(cur, index) {
			if dep != nil && !realProtected[dep] {
				queue = append(queue, dep)
			}
		}
	}
	// 若某个验证期缓存实例被真实根直接引用，先提升它的整个可达图。
	for fn := range realProtected {
		if a.validationOnlyActive != nil && a.validationOnlyActive[fn] {
			a.promoteValidationFunctionGraphWithIndex(fn, index)
		}
	}

	hiddenSet := make(map[*hir.Function]bool)
	for _, fn := range a.hiddenFunctions {
		if fn != nil {
			hiddenSet[fn] = true
		}
	}
	for _, fn := range a.pkg.HiddenFunctions {
		if fn != nil {
			hiddenSet[fn] = true
		}
	}

	var invalidRoots []*hir.Function
	for _, fn := range a.hiddenFunctions {
		if fn == nil {
			continue
		}
		if (a.validationOnlyActive != nil && a.validationOnlyActive[fn]) || functionContainsAbstractSelf(fn) {
			invalidRoots = append(invalidRoots, fn)
		}
	}
	for _, fn := range a.validationFunctions {
		if fn != nil && a.validationOnlyActive != nil && a.validationOnlyActive[fn] {
			invalidRoots = append(invalidRoots, fn)
		}
	}

	pruneSet := make(map[*hir.Function]bool)
	queue = queue[:0]
	for _, fn := range invalidRoots {
		if fn == nil {
			continue
		}
		abstract := functionContainsAbstractSelf(fn)
		validationActive := a.validationOnlyActive != nil && a.validationOnlyActive[fn]
		if !abstract && !validationActive {
			continue
		}
		if realProtected[fn] && !abstract {
			continue
		}
		if pruneSet[fn] {
			continue
		}
		pruneSet[fn] = true
		queue = append(queue, fn)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range a.functionDependencies(cur, index) {
			if dep == nil || pruneSet[dep] {
				continue
			}
			abstract := functionContainsAbstractSelf(dep)
			validationActive := a.validationOnlyActive != nil && a.validationOnlyActive[dep]
			if realProtected[dep] && !abstract {
				continue
			}
			if !hiddenSet[dep] && !validationActive && !abstract {
				// 停在真实顶层函数/真实方法上，不剥离用户声明。
				continue
			}
			pruneSet[dep] = true
			queue = append(queue, dep)
		}
	}

	filtered := make([]*hir.Function, 0, len(a.hiddenFunctions))
	for _, fn := range a.hiddenFunctions {
		if fn == nil || pruneSet[fn] || (a.validationOnlyActive != nil && a.validationOnlyActive[fn]) || functionContainsAbstractSelf(fn) {
			continue
		}
		filtered = append(filtered, fn)
	}
	a.hiddenFunctions = filtered

	filteredPkg := make([]*hir.Function, 0, len(a.pkg.HiddenFunctions))
	for _, fn := range a.pkg.HiddenFunctions {
		if fn == nil || pruneSet[fn] || (a.validationOnlyActive != nil && a.validationOnlyActive[fn]) || functionContainsAbstractSelf(fn) {
			continue
		}
		filteredPkg = append(filteredPkg, fn)
	}
	a.pkg.HiddenFunctions = appendUniqueFunctions(filteredPkg, filtered...)
	a.filterValidationMetadata()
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

func typeContainsAbstractSelf(t types.Type) bool {
	if t == nil {
		return false
	}
	return types.ContainsType(t, types.AllEdges, func(current types.Type) bool {
		switch current.(type) {
		case types.Self, *types.Projection:
			return true
		}
		return false
	})
}

func functionContainsAbstractSelf(fn *hir.Function) bool {
	if fn == nil {
		return false
	}
	if typeContainsAbstractSelf(fn.Result) {
		return true
	}
	found := false
	checkType := func(t types.Type) {
		if !found && typeContainsAbstractSelf(t) {
			found = true
		}
	}
	checkFunctionType := func(t *types.Function) {
		if !found && t != nil && typeContainsAbstractSelf(t) {
			found = true
		}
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
	hir.WalkFunction(fn, hir.Visitor{
		Function: func(current *hir.Function) {
			if current != nil && current != fn && typeContainsAbstractSelf(current.Result) {
				found = true
			}
		},
		Block: func(block *hir.Block) {
			if block != nil {
				checkType(block.Type)
			}
		},
		Local: func(local *hir.Local) {
			if local != nil {
				checkType(local.Type)
			}
		},
		Capture: func(capture *hir.Capture) {
			if capture != nil {
				checkType(capture.Type)
			}
		},
		Stmt: func(stmt hir.Stmt) {
			if found || stmt == nil {
				return
			}
			switch s := stmt.(type) {
			case *hir.DiscardStmt:
				checkType(s.Type)
			case *hir.ExprStmt:
				checkType(s.Type)
			}
		},
		Pattern: func(pattern hir.Pattern) {
			if found || pattern == nil {
				return
			}
			switch p := pattern.(type) {
			case *hir.LiteralPattern:
				checkType(p.Type)
			case *hir.VariantPattern:
				checkType(p.EnumType)
			}
		},
		Expr: func(expr hir.Expr) {
			if found || expr == nil {
				return
			}
			switch e := expr.(type) {
			case *hir.BlockExpr:
				checkType(e.Type)
			case *hir.IfExpr:
				checkType(e.Type)
			case *hir.StrLit:
				checkType(e.Type)
			case *hir.ConstRef:
				checkType(e.Type)
			case *hir.GlobalRef:
				checkType(e.Type)
			case *hir.FunctionValueExpr:
				checkType(e.Type)
			case *hir.CallExpr:
				checkType(e.Type)
				checkFunctionType(e.CalleeType)
			case *hir.AssignExpr:
				checkType(e.TargetType)
				if e.Compound != nil {
					checkFunctionType(e.Compound.CalleeType)
				}
			case *hir.BinaryExpr:
				checkType(e.Type)
				checkType(e.OperandType)
			case *hir.ForExpr:
				checkType(e.Type)
			case *hir.MatchExpr:
				checkType(e.ScrutineeType)
				checkType(e.Type)
			case *hir.LogicalExpr:
				checkType(e.Type)
			case *hir.IndexExpr:
				checkType(e.BaseType)
				checkType(e.Type)
			case *hir.ArrayLit:
				checkType(e.Type)
			case *hir.TupleLit:
				checkType(e.Type)
			case *hir.StructLit:
				checkType(e.Type)
			case *hir.EnumLit:
				checkType(e.Type)
			case *hir.FieldExpr:
				checkType(e.BaseType)
				checkType(e.Type)
			case *hir.BorrowExpr:
				checkType(e.Type)
			case *hir.DerefExpr:
				checkType(e.Type)
			case *hir.CastExpr:
				checkType(e.Source)
				checkType(e.Type)
			case *hir.UnaryExpr:
				checkType(e.Type)
			case *hir.FnExpr:
				checkType(e.Type)
			case *hir.CaptureRef:
				checkType(e.Type)
			}
		},
	})
	return found
}
