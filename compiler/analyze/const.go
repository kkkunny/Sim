package analyze

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

type constState uint8

const (
	constUnvisited constState = iota
	constEvaluating
	constDone
	constFailed
)

type fnBodyState uint8

const (
	fnBodyUnvisited fnBodyState = iota
	fnBodyAnalyzing
	fnBodyDone
	fnBodyFailed
)

type compileTimeContext struct {
	constMode        bool
	compileTimeDepth int
	scope            *localScope
}

// enterRuntimeBodyContext 在按需分析待处理方法体前保存并清除调用方的编译期上下文，
// 避免 const 求值期间分析运行期方法体时泄漏 constMode / 编译期深度。
func (a *Analyzer) enterRuntimeBodyContext() compileTimeContext {
	ctx := compileTimeContext{
		constMode:        a.constMode,
		compileTimeDepth: a.compileTimeDepth,
		scope:            a.scope,
	}
	a.constMode = false
	a.compileTimeDepth = 0
	a.scope = nil
	return ctx
}

func (a *Analyzer) restoreCompileTimeContext(ctx compileTimeContext) {
	a.constMode = ctx.constMode
	a.compileTimeDepth = ctx.compileTimeDepth
	a.scope = ctx.scope
}

func (a *Analyzer) analyzePendingFunction(decl *ast.FnDecl, fn *hir.Function) {
	if decl == nil || fn == nil {
		return
	}
	switch a.fnBodyStates[fn] {
	case fnBodyDone:
		return
	case fnBodyAnalyzing:
		return
	}
	a.fnBodyStates[fn] = fnBodyAnalyzing
	ctx := a.enterRuntimeBodyContext()
	body := a.analyzeFunctionBody(decl, fn)
	a.restoreCompileTimeContext(ctx)
	if body == nil {
		a.fnBodyStates[fn] = fnBodyFailed
		return
	}
	fn.Body = body
	a.fnBodyStates[fn] = fnBodyDone
}

func (a *Analyzer) analyzePendingTraitMethod(item pendingTraitMethod) {
	if item.method == nil || item.method.Fn == nil {
		return
	}
	fn := item.method.Fn
	if fn.Body != nil || a.fnBodyStates[fn] != fnBodyUnvisited {
		return
	}
	a.fnBodyStates[fn] = fnBodyAnalyzing
	prevTrait := a.currentTrait
	a.currentTrait = item.trait
	ctx := a.enterRuntimeBodyContext()
	body := a.analyzeFunctionBody(item.decl, fn)
	a.restoreCompileTimeContext(ctx)
	a.currentTrait = prevTrait
	if body == nil {
		a.fnBodyStates[fn] = fnBodyFailed
		return
	}
	fn.Body = body
	a.fnBodyStates[fn] = fnBodyDone
}

func (a *Analyzer) analyzePendingImplMethod(item pendingImplMethod) {
	if item.method == nil || item.method.Fn == nil {
		return
	}
	fn := item.method.Fn
	if fn.Body != nil || a.fnBodyStates[fn] != fnBodyUnvisited {
		return
	}
	a.fnBodyStates[fn] = fnBodyAnalyzing
	prevImpl := a.currentImpl
	prevSelf := a.implSelf
	prevTrait := a.currentTrait
	prevSubst := a.typeSubst
	a.currentImpl = item.impl
	a.implSelf = item.selfType
	a.currentTrait = item.trait
	a.typeSubst = item.subst
	ctx := a.enterRuntimeBodyContext()
	body := a.analyzeFunctionBody(item.decl, fn)
	a.restoreCompileTimeContext(ctx)
	a.typeSubst = prevSubst
	a.currentImpl = prevImpl
	a.implSelf = prevSelf
	a.currentTrait = prevTrait
	if body == nil {
		a.fnBodyStates[fn] = fnBodyFailed
		return
	}
	fn.Body = body
	a.fnBodyStates[fn] = fnBodyDone
}

func (a *Analyzer) takePendingImplMethod(fn *hir.Function) (pendingImplMethod, bool) {
	for i, item := range a.pendingImplMethods {
		if item.method == nil || item.method.Fn != fn {
			continue
		}
		copy(a.pendingImplMethods[i:], a.pendingImplMethods[i+1:])
		a.pendingImplMethods[len(a.pendingImplMethods)-1] = pendingImplMethod{}
		a.pendingImplMethods = a.pendingImplMethods[:len(a.pendingImplMethods)-1]
		return item, true
	}
	return pendingImplMethod{}, false
}

func (a *Analyzer) takePendingTraitMethod(fn *hir.Function) (pendingTraitMethod, bool) {
	for i, item := range a.pendingTraitMethods {
		if item.method == nil || item.method.Fn != fn {
			continue
		}
		copy(a.pendingTraitMethods[i:], a.pendingTraitMethods[i+1:])
		a.pendingTraitMethods[len(a.pendingTraitMethods)-1] = pendingTraitMethod{}
		a.pendingTraitMethods = a.pendingTraitMethods[:len(a.pendingTraitMethods)-1]
		return item, true
	}
	return pendingTraitMethod{}, false
}

// constFunctionResolver 为 const 求值按需分析同包函数体并返回函数定义。
// trait/impl 方法体在常量求值阶段尚未统一分析，这里按需补全并移出待处理队列，
// 使用户运算符 trait 的二元/复合运算也能在 const 求值中调用。
func (a *Analyzer) constFunctionResolver(key hir.SymbolKey) (*hir.Function, bool) {
	fn, ok := a.symbols.Function(key)
	if !ok || fn == nil {
		return nil, false
	}
	if fn.External || fn.Body != nil {
		return fn, true
	}
	if decl, ok := a.pendingFnDecls[fn]; ok {
		if a.fnBodyStates[fn] == fnBodyUnvisited {
			a.analyzePendingFunction(decl, fn)
		}
		return fn, true
	}
	if a.fnBodyStates[fn] != fnBodyUnvisited {
		return fn, true
	}
	if item, ok := a.takePendingImplMethod(fn); ok {
		a.analyzePendingImplMethod(item)
		return fn, true
	}
	if item, ok := a.takePendingTraitMethod(fn); ok {
		a.analyzePendingTraitMethod(item)
		return fn, true
	}
	return fn, true
}

func (a *Analyzer) evalConst(expr hir.Expr) (hir.ConstValue, error) {
	ev := consteval.NewEvaluator(consteval.DefaultLimits)
	ev.SetFunctionResolver(a.constFunctionResolver)
	return ev.Eval(expr)
}

func (a *Analyzer) reportConstEvalError(pos reader.Position, context string, err error) {
	if evalErr, ok := err.(*consteval.Error); ok && evalErr.Pos.Source != nil {
		pos = evalErr.Pos
	}
	a.reporter.Report(report.NewError(
		pos, report.ConstEvalError,
		"%s: %v", context, err,
	))
}

type constSymbol struct {
	decl         *ast.ConstDecl
	hir          *hir.Const
	attrs        declAttrInfo
	state        constState
	typeResolved bool
}

func (a *Analyzer) resolveConstType(sym *constSymbol) bool {
	if sym.typeResolved {
		return sym.hir.Type != nil && sym.state != constFailed
	}
	sym.typeResolved = true
	declared := a.resolveTypeExpr(sym.decl.Type)
	if declared != nil && types.Equal(declared, types.UnitType) {
		a.reporter.Report(report.NewError(
			sym.decl.Type.Position(), report.UnitNotReturnType,
			"unit is only allowed as a function return type",
		).WithHelp("give the constant a value type instead of `unit`"))
		declared = nil
	}
	sym.hir.Type = declared
	if declared == nil {
		sym.state = constFailed
		return false
	}
	if sym.decl.Value == nil {
		a.reporter.Report(report.NewError(
			sym.decl.Name.Pos, report.MissingConstInitializer,
			"constant `%s` requires an initializer", sym.hir.Name,
		).WithHelp("add `= value` to the constant declaration"))
		sym.state = constFailed
		return false
	}
	return true
}

func (a *Analyzer) resolveConst(sym *constSymbol) bool {
	switch sym.state {
	case constDone:
		return true
	case constFailed:
		return false
	case constEvaluating:
		a.reporter.Report(report.NewError(
			sym.hir.NamePos, report.ConstEvalError,
			"cyclic constant definition `%s`", sym.hir.Name,
		).WithHelp("break the cycle so the constant can be evaluated"))
		sym.state = constFailed
		return false
	}
	if !sym.typeResolved {
		if !a.resolveConstType(sym) {
			return false
		}
	}
	if sym.decl.Value == nil || sym.hir.Type == nil || sym.state == constFailed {
		sym.state = constFailed
		return false
	}
	mark := a.reporter.Mark()
	sym.state = constEvaluating
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	expr, actual := a.analyzeExprWith(sym.decl.Value, expectation{
		typ:    sym.hir.Type,
		pos:    sym.decl.Type.Position(),
		reason: fmt.Sprintf("constant `%s` is declared with type `%s` here", sym.hir.Name, sym.hir.Type),
	})
	a.constMode = prevMode
	a.scope = prevScope
	if expr == nil || actual == nil {
		sym.state = constFailed
		return false
	}
	if !types.Equal(actual, sym.hir.Type) {
		if !mark.Changed() {
			diag := report.NewError(
				sym.decl.Value.Position(), report.TypeMismatch,
				"constant `%s` has type `%s`, expected `%s`", sym.hir.Name, actual, sym.hir.Type,
			).WithLabel(sym.decl.Type.Position(), "constant type is declared here")
			if help := typeMismatchHelp(sym.hir.Type, actual); help != "" {
				diag.WithHelp("%s", help)
			}
			a.reporter.Report(diag)
		}
		sym.state = constFailed
		return false
	}
	value, err := a.evalConst(expr)
	if err != nil {
		a.reportConstEvalError(expr.Position(), fmt.Sprintf("cannot evaluate constant `%s`", sym.hir.Name), err)
		sym.state = constFailed
		return false
	}
	sym.hir.Value = value
	sym.state = constDone
	return true
}
