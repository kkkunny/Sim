package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
)

// instantiationEnv 保存并恢复泛型模板实例化期间的 Analyzer 上下文。
// 跨包实例化时，模板所属 Analyzer 临时使用调用方的 impl/method 表进行求解，
// 结束后把新增项合并回调用方并恢复模板所属 Analyzer 自己的表，避免污染其状态。
type instantiationEnv struct {
	owner     *Analyzer
	requester *Analyzer
	cross     bool

	resolution  typeResolutionState
	fn          *hir.Function
	loops       []*loopInfo
	constMode   bool
	boundTraits map[hir.TraitKey]bool
	assumptions *validationAssumptions
	globImpls   []*hir.TraitImpl
	globMethods []*hir.Method

	validationOnlyDepth  int
	validationScopeStack []uint64
}

func (a *Analyzer) enterInstantiation(requester *Analyzer) *instantiationEnv {
	env := &instantiationEnv{
		owner:                a,
		requester:            requester,
		resolution:           a.captureTypeResolution(),
		fn:                   a.currentFunction,
		loops:                a.loops,
		constMode:            a.constMode,
		boundTraits:          a.boundTraits,
		assumptions:          a.typeAssumptions,
		globImpls:            a.globalImpls,
		globMethods:          a.globalMethods,
		validationOnlyDepth:  a.validationOnlyDepth,
		validationScopeStack: append([]uint64(nil), a.validationScopeStack...),
	}
	a.restoreTypeResolution(typeResolutionState{})
	a.currentFunction = nil
	a.loops = nil
	a.constMode = false
	if requester != nil && requester.validationOnlyDepth > a.validationOnlyDepth {
		a.validationOnlyDepth = requester.validationOnlyDepth
	}
	if requester != nil && requester != a && len(requester.validationScopeStack) > 0 {
		// 跨包实例化期间让模板所有者看到请求方的验证作用域，生成/查找的验证期
		// 标记归属于同一作用域；结束后由 env.restore 恢复。
		a.validationScopeStack = append(append([]uint64(nil), a.validationScopeStack...), requester.validationScopeStack...)
	}
	if requester != nil && requester != a {
		env.cross = true
		a.globalImpls = requester.globalImpls
		a.globalMethods = requester.globalMethods
	}
	return env
}

func (env *instantiationEnv) restore() {
	a := env.owner
	a.bumpValidationState()
	if env.requester != nil {
		env.requester.bumpValidationState()
	}
	if env.cross {
		newImpls := a.globalImpls
		newMethods := a.globalMethods
		env.requester.globalImpls = mergeTraitImpls(env.requester.globalImpls, newImpls)
		env.requester.globalMethods = mergeMethods(env.requester.globalMethods, newMethods)
		// 跨包实例化产生的 impl/方法属于模板所有者包，也要合并回所有者自己的全局视图，
		// 避免后续验证任务或最终检查在该分析器上看不到刚生成的条目。
		var ownedImpls []*hir.TraitImpl
		for _, impl := range newImpls {
			if impl != nil && impl.PackagePath == a.packagePath {
				ownedImpls = append(ownedImpls, impl)
			}
		}
		var ownedMethods []*hir.Method
		for _, method := range newMethods {
			if method != nil && method.PackagePath == a.packagePath {
				ownedMethods = append(ownedMethods, method)
			}
		}
		a.globalImpls = mergeTraitImpls(env.globImpls, ownedImpls)
		a.globalMethods = mergeMethods(env.globMethods, ownedMethods)
	}
	a.restoreTypeResolution(env.resolution)
	a.currentFunction = env.fn
	a.loops = env.loops
	a.constMode = env.constMode
	a.boundTraits = env.boundTraits
	a.typeAssumptions = env.assumptions
	a.validationOnlyDepth = env.validationOnlyDepth
	a.validationScopeStack = env.validationScopeStack
}

func mergeTraitImpls(dst, src []*hir.TraitImpl) []*hir.TraitImpl {
	return mergeUniquePointers(dst, src)
}

func mergeMethods(dst, src []*hir.Method) []*hir.Method {
	return mergeUniquePointers(dst, src)
}

// mergeUniquePointers 将 src 中尚未出现在 dst 里的非 nil 指针按原顺序追加到 dst。
func mergeUniquePointers[T any](dst, src []*T) []*T {
	seen := make(map[*T]bool, len(dst))
	for _, v := range dst {
		if v != nil {
			seen[v] = true
		}
	}
	for _, v := range src {
		if v == nil || seen[v] {
			continue
		}
		seen[v] = true
		dst = append(dst, v)
	}
	return dst
}
