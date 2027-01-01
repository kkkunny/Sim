package analyze

import (
	"sort"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// validationRegistry 在项目内所有分析器之间共享验证期隐藏函数的归属、激活状态
// 与真实隐藏函数标记，使跨包泛型实例提升、剪枝与元数据清理看到同一张图。
type validationRegistry struct {
	active           map[*hir.Function]bool
	owner            map[*hir.Function]*Analyzer
	realHidden       map[*hir.Function]bool
	analyzers        []*Analyzer
	analyzerIndex    map[*Analyzer]int
	dirty            map[*Analyzer]bool
	promotionVersion uint64
}

func newValidationRegistry() *validationRegistry {
	return &validationRegistry{
		active:        make(map[*hir.Function]bool),
		owner:         make(map[*hir.Function]*Analyzer),
		realHidden:    make(map[*hir.Function]bool),
		analyzerIndex: make(map[*Analyzer]int),
		dirty:         make(map[*Analyzer]bool),
	}
}

func (r *validationRegistry) registerAnalyzer(a *Analyzer) {
	if r == nil || a == nil {
		return
	}
	for _, existing := range r.analyzers {
		if existing == a {
			return
		}
	}
	if r.analyzerIndex == nil {
		r.analyzerIndex = make(map[*Analyzer]int)
	}
	r.analyzerIndex[a] = len(r.analyzers)
	r.analyzers = append(r.analyzers, a)
}

func (r *validationRegistry) ownerOf(fn *hir.Function) *Analyzer {
	if r == nil || fn == nil {
		return nil
	}
	if owner := r.owner[fn]; owner != nil {
		return owner
	}
	for _, a := range r.analyzers {
		if a == nil {
			continue
		}
		if a.hiddenFunctionSeen[fn] || a.validationFunctionSeen[fn] || a.isValidationActive(fn) {
			r.owner[fn] = a
			return a
		}
	}
	return nil
}

func (r *validationRegistry) functionIndex() map[hir.SymbolKey]*hir.Function {
	index := make(map[hir.SymbolKey]*hir.Function)
	if r == nil {
		return index
	}
	for _, a := range r.analyzers {
		if a == nil {
			continue
		}
		for key, fn := range a.functionIndexForValidation() {
			if fn != nil {
				if _, exists := index[key]; !exists {
					index[key] = fn
				}
			}
		}
	}
	return index
}

func (a *Analyzer) ensureValidationRegistry() *validationRegistry {
	if a == nil {
		return nil
	}
	if a.validationRegistry == nil {
		a.validationRegistry = newValidationRegistry()
		a.validationRegistry.registerAnalyzer(a)
	}
	return a.validationRegistry
}

func (a *Analyzer) markValidationOnlyActive(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	reg := a.ensureValidationRegistry()
	if reg.owner[fn] == nil {
		reg.owner[fn] = a
	}
	reg.active[fn] = true
}

func (a *Analyzer) isValidationActive(fn *hir.Function) bool {
	if a == nil || fn == nil {
		return false
	}
	if a.validationRegistry != nil {
		return a.validationRegistry.active[fn]
	}
	return false
}

func (a *Analyzer) clearValidationActive(fn *hir.Function) {
	if a == nil || fn == nil {
		return
	}
	if a.validationRegistry != nil {
		delete(a.validationRegistry.active, fn)
	}
}

func (r *validationRegistry) markDirty(a *Analyzer) {
	if r == nil || a == nil {
		return
	}
	if r.dirty == nil {
		r.dirty = make(map[*Analyzer]bool)
	}
	r.dirty[a] = true
}

func (r *validationRegistry) takeDirty() []*Analyzer {
	if r == nil || len(r.dirty) == 0 {
		return nil
	}
	out := make([]*Analyzer, 0, len(r.dirty))
	for a := range r.dirty {
		out = append(out, a)
	}
	clear(r.dirty)
	indexOf := func(a *Analyzer) int {
		if idx, ok := r.analyzerIndex[a]; ok {
			return idx
		}
		return len(r.analyzers) + 1
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].packagePath != out[j].packagePath {
			return out[i].packagePath < out[j].packagePath
		}
		if gi, gj := indexOf(out[i]), indexOf(out[j]); gi != gj {
			return gi < gj
		}
		return false
	})
	return out
}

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
		reg := a.ensureValidationRegistry()
		delete(reg.active, fn)
		if reg != nil {
			reg.realHidden[fn] = true
		}
		return
	}
	if a.inValidationOnlyContext() {
		a.registerValidationOnlyFunction(fn)
		return
	}
	if a.isValidationActive(fn) {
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
	reg := a.ensureValidationRegistry()
	reg.markDirty(a)
	reg.realHidden[fn] = true
	if reg.owner[fn] == nil {
		reg.owner[fn] = a
	}
	delete(reg.active, fn)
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
	a.markValidationOnlyActive(fn)
}

func (a *Analyzer) isValidationOnlyFunction(fn *hir.Function) bool {
	if a == nil || fn == nil {
		return false
	}
	if a.validationOnlyDepth > 0 {
		return true
	}
	return a.isValidationActive(fn)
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

// markValidationGenericMethod 记录在验证上下文由实例化泛型 impl 生成的泛型方法模板，
// 供查找/实例化时重新校验所属 impl 约束并在收尾元数据过滤时剥离。
func (a *Analyzer) markValidationGenericMethod(gm *genericMethod) {
	if a == nil || gm == nil || !a.inValidationOnlyContext() || a.genericImplStore == nil {
		return
	}
	if a.genericImplStore.validationGenericMethods == nil {
		a.genericImplStore.validationGenericMethods = make(map[*genericMethod]bool)
	}
	a.genericImplStore.validationGenericMethods[gm] = true
}

func (a *Analyzer) isValidationOnlyGenericMethod(gm *genericMethod) bool {
	if a == nil || gm == nil || a.genericImplStore == nil || a.genericImplStore.validationGenericMethods == nil {
		return false
	}
	return a.genericImplStore.validationGenericMethods[gm]
}

func (a *Analyzer) clearValidationGenericMethodMarker(gm *genericMethod) {
	if a == nil || gm == nil || a.genericImplStore == nil || a.genericImplStore.validationGenericMethods == nil {
		return
	}
	delete(a.genericImplStore.validationGenericMethods, gm)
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
	pruneSyntheticAssumptionKeys(a)
	if len(store.validationMethods) == 0 && len(store.validationImpls) == 0 && len(store.validationGenericMethods) == 0 {
		return
	}
	if len(store.validationGenericMethods) > 0 {
		if a.genericMethodStore != nil {
			filtered := a.genericMethodStore.methods[:0]
			for _, gm := range a.genericMethodStore.methods {
				if gm == nil || a.isValidationOnlyGenericMethod(gm) {
					continue
				}
				filtered = append(filtered, gm)
			}
			a.genericMethodStore.methods = filtered
		}
		for gm := range store.validationGenericMethods {
			if gm == nil {
				continue
			}
			delete(a.genericMethodAssumptionKeys, gm)
			if gm.owner != nil && gm.owner != a && gm.owner.genericMethodAssumptionKeys != nil {
				delete(gm.owner.genericMethodAssumptionKeys, gm)
			}
		}
		clear(store.validationGenericMethods)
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
	walkHIRFunctionFields(fn, hirFunctionReflectHooks{
		onSymbol: func(key hir.SymbolKey) {
			if dep := a.resolveFunctionReference(key, index); dep != nil {
				deps = append(deps, dep)
			}
		},
		onNestedFunction: func(nested *hir.Function) {
			if nested != nil {
				deps = append(deps, nested)
			}
		},
	})
	return deps
}

// promoteValidationFunctionGraph 把某个验证期缓存函数及其跨包可达的验证专用依赖
// 提升为真实隐藏函数，按函数所属分析器登记并清理验证元数据标记。
func (a *Analyzer) promoteValidationFunctionGraph(fn *hir.Function) {
	a.promoteValidationFunctionGraphWithIndex(fn, nil)
}

func (a *Analyzer) promoteValidationFunctionGraphWithIndex(fn *hir.Function, index map[hir.SymbolKey]*hir.Function) {
	if a == nil || fn == nil {
		return
	}
	reg := a.ensureValidationRegistry()
	if index == nil {
		index = reg.functionIndex()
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
		if !reg.active[cur] {
			continue
		}
		owner := reg.ownerOf(cur)
		if owner == nil {
			owner = a
			reg.owner[cur] = owner
		}
		delete(reg.active, cur)
		owner.clearValidationMetadataForFunction(cur)
		if !owner.hiddenFunctionSeen[cur] {
			owner.appendRealHiddenFunction(cur)
		} else {
			reg.realHidden[cur] = true
			reg.markDirty(owner)
		}
		if owner.symbols != nil {
			owner.symbols.AddFunction(cur)
		}
		reg.promotionVersion++
		for _, dep := range owner.functionDependencies(cur, index) {
			if dep != nil && reg.active[dep] && !seen[dep] {
				queue = append(queue, dep)
			}
		}
	}
}

// syncHiddenFunctions 把当前分析器登记的真实隐藏函数同步到所属包。
// 使用指针去重作为防御，确保跨包实例化或多次收尾不会把同一函数重复加入。
// 引用抽象 Self/Self::Projection 的函数以及验证专用可达图不进入代码生成，
// 防止验证期产物或仅由无效/验证函数引用的孤儿闭包泄漏到 LIR。
func (a *Analyzer) syncHiddenFunctions() bool {
	if a == nil || a.pkg == nil {
		return false
	}
	reg := a.ensureValidationRegistry()
	oldVersion := reg.promotionVersion
	oldHiddenLen := len(a.hiddenFunctions)
	oldPkgHiddenLen := len(a.pkg.HiddenFunctions)
	index := reg.functionIndex()
	abstractCache := make(map[*hir.Function]bool)
	isAbstract := func(fn *hir.Function) bool {
		if fn == nil {
			return false
		}
		if value, ok := abstractCache[fn]; ok {
			return value
		}
		value := functionContainsAbstractSelf(fn)
		abstractCache[fn] = value
		return value
	}

	// 真实根：顶层函数、trait 方法、非验证期生成的 impl/固有方法。
	// 只从这些真实根沿调用图可达的隐藏函数受保护，验证根可达的其余节点会被剥离。
	var realRoots []*hir.Function
	addMethodRoot := func(method *hir.Method) {
		if method == nil || method.Fn == nil || a.isValidationOnlyMethod(method) || reg.active[method.Fn] {
			return
		}
		realRoots = append(realRoots, method.Fn)
	}
	addImplRoots := func(impls []*hir.TraitImpl) {
		for _, impl := range impls {
			if impl == nil || a.isValidationOnlyImpl(impl) {
				continue
			}
			names := make([]string, 0, len(impl.Methods))
			for name := range impl.Methods {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				addMethodRoot(impl.Methods[name])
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
	var realProtectedOrder []*hir.Function
	queue := append([]*hir.Function(nil), realRoots...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil || realProtected[cur] {
			continue
		}
		realProtected[cur] = true
		realProtectedOrder = append(realProtectedOrder, cur)
		for _, dep := range a.functionDependencies(cur, index) {
			if dep != nil && !realProtected[dep] {
				queue = append(queue, dep)
			}
		}
	}
	// 若某个验证期缓存实例被真实根直接引用，按确定顺序先提升它的整个可达图。
	promoteCandidates := make([]*hir.Function, 0)
	for _, fn := range realProtectedOrder {
		if reg.active[fn] {
			promoteCandidates = append(promoteCandidates, fn)
		}
	}
	sort.SliceStable(promoteCandidates, func(i, j int) bool {
		return promotionFunctionOrderKey(promoteCandidates[i]) < promotionFunctionOrderKey(promoteCandidates[j])
	})
	for _, fn := range promoteCandidates {
		if reg.active[fn] {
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
		if reg.active[fn] || isAbstract(fn) {
			invalidRoots = append(invalidRoots, fn)
		}
	}
	for _, fn := range a.validationFunctions {
		if fn != nil && reg.active[fn] {
			invalidRoots = append(invalidRoots, fn)
		}
	}

	pruneSet := make(map[*hir.Function]bool)
	queue = queue[:0]
	for _, fn := range invalidRoots {
		if fn == nil {
			continue
		}
		abstract := isAbstract(fn)
		validationActive := reg.active[fn]
		if !abstract && !validationActive {
			continue
		}
		if reg.realHidden[fn] && !abstract {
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
			abstract := isAbstract(dep)
			validationActive := reg.active[dep]
			if !abstract && (reg.realHidden[dep] || realProtected[dep]) {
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
		if fn == nil || pruneSet[fn] || reg.active[fn] || isAbstract(fn) {
			continue
		}
		filtered = append(filtered, fn)
	}
	a.hiddenFunctions = filtered

	filteredPkg := make([]*hir.Function, 0, len(a.pkg.HiddenFunctions))
	for _, fn := range a.pkg.HiddenFunctions {
		if fn == nil || pruneSet[fn] || reg.active[fn] || isAbstract(fn) {
			continue
		}
		filteredPkg = append(filteredPkg, fn)
	}
	a.pkg.HiddenFunctions = appendUniqueFunctions(filteredPkg, filtered...)
	changed := reg.promotionVersion != oldVersion || len(a.hiddenFunctions) != oldHiddenLen || len(a.pkg.HiddenFunctions) != oldPkgHiddenLen
	return changed
}

// syncValidationHiddenFunctions 以脏分析器工作队列同步所有包的隐藏函数视图。
// 跨包提升会把新隐藏函数追加到其他分析器，因而被标记为脏并重新同步，直到
// 工作队列为空；promotion 严格缩小 active/增加 realHidden 集合，保证有限步收敛。
// 若异常输入导致超过确定性上界，返回 false 并清空工作队列而不是 panic。
func syncValidationHiddenFunctions(analyzers []*Analyzer, reg *validationRegistry) bool {
	if reg == nil {
		return true
	}
	total := 0
	for _, a := range analyzers {
		if a == nil {
			continue
		}
		reg.markDirty(a)
		total += len(a.hiddenFunctions) + len(a.validationFunctions) + len(a.hiddenFunctionSeen) + len(a.validationFunctionSeen)
		if a.pkg != nil {
			total += len(a.pkg.HiddenFunctions) + len(a.pkg.Methods) + len(a.pkg.Impls)
		}
	}
	limit := 4*total + 4*len(analyzers) + 32
	processed := 0
	for {
		dirty := reg.takeDirty()
		if len(dirty) == 0 {
			return true
		}
		for _, a := range dirty {
			if a == nil {
				continue
			}
			processed++
			if processed > limit {
				clear(reg.dirty)
				return false
			}
			a.syncHiddenFunctions()
		}
	}
}

func promotionFunctionOrderKey(fn *hir.Function) string {
	if fn == nil {
		return ""
	}
	return fn.PackagePath + "::" + fn.Name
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
	return functionContainsAbstractSelfSeen(fn, make(map[*hir.Function]bool))
}

func functionContainsAbstractSelfSeen(fn *hir.Function, seen map[*hir.Function]bool) bool {
	if fn == nil || seen[fn] {
		return false
	}
	seen[fn] = true
	found := false
	walkHIRFunctionFields(fn, hirFunctionReflectHooks{
		onType: func(t types.Type) {
			if !found && typeContainsAbstractSelf(t) {
				found = true
			}
		},
		onNestedFunction: func(nested *hir.Function) {
			if !found && nested != nil && functionContainsAbstractSelfSeen(nested, seen) {
				found = true
			}
		},
	})
	return found
}
