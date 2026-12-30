package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// instantiationEnv 保存并恢复泛型模板实例化期间的 Analyzer 上下文。
// 跨包实例化时，模板所属 Analyzer 临时使用调用方的 impl/method 表进行求解，
// 结束后把新增项合并回调用方并恢复模板所属 Analyzer 自己的表，避免污染其状态。
type instantiationEnv struct {
	owner     *Analyzer
	requester *Analyzer
	cross     bool

	subst       map[string]types.Type
	fn          *hir.Function
	scope       *localScope
	trait       *hir.Trait
	impl        *hir.TraitImpl
	self        types.Type
	loops       []*loopInfo
	constMode   bool
	boundTraits map[hir.TraitKey]bool
	globImpls   []*hir.TraitImpl
	globMethods []*hir.Method
}

func (a *Analyzer) enterInstantiation(requester *Analyzer) *instantiationEnv {
	env := &instantiationEnv{
		owner:       a,
		requester:   requester,
		subst:       a.typeSubst,
		fn:          a.currentFunction,
		scope:       a.scope,
		trait:       a.currentTrait,
		impl:        a.currentImpl,
		self:        a.implSelf,
		loops:       a.loops,
		constMode:   a.constMode,
		boundTraits: a.boundTraits,
		globImpls:   a.globalImpls,
		globMethods: a.globalMethods,
	}
	a.typeSubst = nil
	a.currentFunction = nil
	a.scope = nil
	a.currentTrait = nil
	a.currentImpl = nil
	a.implSelf = nil
	a.loops = nil
	a.constMode = false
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
	a.typeSubst = env.subst
	a.currentFunction = env.fn
	a.scope = env.scope
	a.currentTrait = env.trait
	a.currentImpl = env.impl
	a.implSelf = env.self
	a.loops = env.loops
	a.constMode = env.constMode
	a.boundTraits = env.boundTraits
}

func mergeTraitImpls(dst, src []*hir.TraitImpl) []*hir.TraitImpl {
	seen := make(map[*hir.TraitImpl]bool, len(dst))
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

func mergeMethods(dst, src []*hir.Method) []*hir.Method {
	seen := make(map[*hir.Method]bool, len(dst))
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
