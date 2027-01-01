package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// typeResolutionState 保存解析类型表达式期间可能临时切换的分析器上下文。
type typeResolutionState struct {
	typeSubst    map[string]types.Type
	currentTrait *hir.Trait
	currentImpl  *hir.TraitImpl
	implSelf     types.Type
	scope        *localScope
}

func (a *Analyzer) captureTypeResolution() typeResolutionState {
	return typeResolutionState{
		typeSubst:    a.typeSubst,
		currentTrait: a.currentTrait,
		currentImpl:  a.currentImpl,
		implSelf:     a.implSelf,
		scope:        a.scope,
	}
}

func (a *Analyzer) restoreTypeResolution(state typeResolutionState) {
	a.typeSubst = state.typeSubst
	a.currentTrait = state.currentTrait
	a.currentImpl = state.currentImpl
	a.implSelf = state.implSelf
	a.scope = state.scope
}

// swapTypeResolution 保存当前类型解析上下文并安装新的替换/trait/impl/self 上下文；
// 返回的函数用于恢复保存的状态。
func (a *Analyzer) swapTypeResolution(subst map[string]types.Type, trait *hir.Trait, impl *hir.TraitImpl, self types.Type) func() {
	saved := a.captureTypeResolution()
	a.typeSubst = subst
	a.currentTrait = trait
	a.currentImpl = impl
	a.implSelf = self
	return func() { a.restoreTypeResolution(saved) }
}

// swapTypeSubst 只临时替换泛型类型参数表。
func (a *Analyzer) swapTypeSubst(subst map[string]types.Type) func() {
	saved := a.typeSubst
	a.typeSubst = subst
	return func() { a.typeSubst = saved }
}

// swapConstScope 进入常量求值作用域：启用 constMode 并清除局部变量作用域。
func (a *Analyzer) swapConstScope() func() {
	savedMode := a.constMode
	savedScope := a.scope
	a.constMode = true
	a.scope = nil
	return func() {
		a.constMode = savedMode
		a.scope = savedScope
	}
}

// swapTypeSubstAndReporter 临时替换泛型替换表并启用安静诊断报告器。
func (a *Analyzer) swapTypeSubstAndReporter(subst map[string]types.Type) func() {
	savedSubst := a.typeSubst
	savedReporter := a.reporter
	a.typeSubst = subst
	a.reporter = report.NewReporter()
	return func() {
		a.typeSubst = savedSubst
		a.reporter = savedReporter
	}
}

// swapReporter 临时替换诊断报告器。
func (a *Analyzer) swapReporter(reporter *report.Reporter) func() {
	saved := a.reporter
	a.reporter = reporter
	return func() { a.reporter = saved }
}

// swapCurrentTrait 临时替换当前 trait 上下文。
func (a *Analyzer) swapCurrentTrait(trait *hir.Trait) func() {
	saved := a.currentTrait
	a.currentTrait = trait
	return func() { a.currentTrait = saved }
}

// swapScope 临时替换局部作用域。
func (a *Analyzer) swapScope(scope *localScope) func() {
	saved := a.scope
	a.scope = scope
	return func() { a.scope = saved }
}

// swapConstMode 临时启用编译期常量求值模式，保留已有局部作用域。
func (a *Analyzer) swapConstMode() func() {
	saved := a.constMode
	a.constMode = true
	return func() { a.constMode = saved }
}
