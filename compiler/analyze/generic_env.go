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
	globImpls   []*hir.TraitImpl
	globMethods []*hir.Method

	validationOnlyDepth int
}

func (a *Analyzer) enterInstantiation(requester *Analyzer) *instantiationEnv {
	env := &instantiationEnv{
		owner:               a,
		requester:           requester,
		resolution:          a.captureTypeResolution(),
		fn:                  a.currentFunction,
		loops:               a.loops,
		constMode:           a.constMode,
		boundTraits:         a.boundTraits,
		globImpls:           a.globalImpls,
		globMethods:         a.globalMethods,
		validationOnlyDepth: a.validationOnlyDepth,
	}
	a.restoreTypeResolution(typeResolutionState{})
	a.currentFunction = nil
	a.loops = nil
	a.constMode = false
	if requester != nil && requester.validationOnlyDepth > a.validationOnlyDepth {
		a.validationOnlyDepth = requester.validationOnlyDepth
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
	if env.cross {
		env.requester.globalImpls = mergeTraitImpls(env.requester.globalImpls, a.globalImpls)
		env.requester.globalMethods = mergeMethods(env.requester.globalMethods, a.globalMethods)
		a.globalImpls = env.globImpls
		a.globalMethods = env.globMethods
	}
	a.restoreTypeResolution(env.resolution)
	a.currentFunction = env.fn
	a.loops = env.loops
	a.constMode = env.constMode
	a.boundTraits = env.boundTraits
	a.validationOnlyDepth = env.validationOnlyDepth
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
