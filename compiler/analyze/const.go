package analyze

import (
	"errors"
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
	constMode           bool
	compileTimeDepth    int
	validationOnlyDepth int
	resolution          typeResolutionState
}

// enterRuntimeBodyContext 在按需分析待处理方法体前保存并清除调用方的编译期与泛型上下文，
// 避免 const 求值期间分析运行期方法体时泄漏 constMode / 编译期深度 / 类型替换 / trait/impl 信息。
func (a *Analyzer) enterRuntimeBodyContext() compileTimeContext {
	ctx := compileTimeContext{
		constMode:           a.constMode,
		compileTimeDepth:    a.compileTimeDepth,
		validationOnlyDepth: a.validationOnlyDepth,
		resolution:          a.captureTypeResolution(),
	}
	a.constMode = false
	a.compileTimeDepth = 0
	a.restoreTypeResolution(typeResolutionState{})
	return ctx
}

func (a *Analyzer) restoreCompileTimeContext(ctx compileTimeContext) {
	a.constMode = ctx.constMode
	a.compileTimeDepth = ctx.compileTimeDepth
	a.validationOnlyDepth = ctx.validationOnlyDepth
	a.restoreTypeResolution(ctx.resolution)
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

func (a *Analyzer) hasPendingImplMethodDecl(decl *ast.FnDecl) bool {
	if decl == nil {
		return false
	}
	for _, item := range a.pendingImplMethods {
		if item.decl != decl || item.method == nil || item.method.Fn == nil {
			continue
		}
		if item.method.Fn.Body != nil {
			continue
		}
		if a.fnBodyStates[item.method.Fn] == fnBodyUnvisited {
			return true
		}
	}
	return false
}

func (a *Analyzer) analyzePendingTraitMethod(item pendingTraitMethod) {
	if item.method == nil || item.method.Fn == nil {
		return
	}
	fn := item.method.Fn
	if fn.Body != nil || a.fnBodyStates[fn] != fnBodyUnvisited {
		return
	}
	// 默认 trait 方法体在合成 impl 方法分析后无需再以 trait 占位签名重复分析，
	// 否则同一源声明会生成两份隐藏闭包。若合成 impl 尚未分析则先交给它分析。
	if item.decl != nil && (a.analyzedImplMethodDecls[item.decl] || a.hasPendingImplMethodDecl(item.decl)) {
		return
	}
	a.fnBodyStates[fn] = fnBodyAnalyzing
	// 非泛型 trait 的默认方法体只用于通用语义验证：嵌套闭包不得进入代码生成，
	// 方法体本身通过 validationBody 在最终 move/borrow/closure 检查阶段参与检查。
	a.markValidationOnlyActive(fn)
	savedAssumptions := a.typeAssumptions
	a.typeAssumptions = a.buildTraitAssumptions(item.trait, item.method.Where)
	defer func() { a.typeAssumptions = savedAssumptions }()
	ctx := a.enterRuntimeBodyContext()
	a.currentTrait = item.trait
	body := a.analyzeFunctionBody(item.decl, fn)
	a.restoreCompileTimeContext(ctx)
	if body == nil {
		a.clearValidationActive(fn)
		a.fnBodyStates[fn] = fnBodyFailed
		return
	}
	fn.Body = body
	a.fnBodyStates[fn] = fnBodyDone
	a.registerValidationBody(fn)
}

func (a *Analyzer) analyzePendingImplMethod(item pendingImplMethod) {
	if item.method == nil || item.method.Fn == nil {
		return
	}
	fn := item.method.Fn
	if item.decl != nil {
		if a.analyzedImplMethodDecls == nil {
			a.analyzedImplMethodDecls = make(map[*ast.FnDecl]bool)
		}
		a.analyzedImplMethodDecls[item.decl] = true
	}
	if fn.Body != nil || a.fnBodyStates[fn] != fnBodyUnvisited {
		return
	}
	a.fnBodyStates[fn] = fnBodyAnalyzing
	ctx := a.enterRuntimeBodyContext()
	a.currentImpl = item.impl
	a.implSelf = item.selfType
	a.currentTrait = item.trait
	a.typeSubst = item.subst
	savedAssumptions := a.typeAssumptions
	var implWhere []hir.TraitConstraint
	if item.impl != nil && a.concreteImplWhere != nil {
		implWhere = a.concreteImplWhere[item.impl]
	}
	methodName := item.method.Name
	if methodName == "" && item.decl != nil {
		methodName = item.decl.Name.Text
	}
	a.typeAssumptions = a.implMethodBodyAssumptions(item.trait, item.impl, item.selfType, item.decl, methodName, item.fromTraitDefault, implWhere, item.implWhere)
	body := a.analyzeFunctionBody(item.decl, fn)
	a.typeAssumptions = savedAssumptions
	a.restoreCompileTimeContext(ctx)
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

var errConstAnalysisDiagnostics = errors.New("compile-time evaluation skipped after analysis diagnostics")

func (a *Analyzer) evalConst(expr hir.Expr) (hir.ConstValue, error) {
	mark := a.reporter.Mark()
	ev := consteval.NewEvaluator(consteval.DefaultLimits)
	ev.SetFunctionResolver(a.constFunctionResolver)
	value, err := ev.Eval(expr)
	if mark.Changed() {
		return hir.ConstValue{}, errConstAnalysisDiagnostics
	}
	return value, err
}

func (a *Analyzer) reportConstEvalError(pos reader.Position, context string, err error) {
	if errors.Is(err, errConstAnalysisDiagnostics) {
		return
	}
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
	restoreScope := a.swapConstScope()
	expr, actual := a.analyzeExprWith(sym.decl.Value, expectation{
		typ:    sym.hir.Type,
		pos:    sym.decl.Type.Position(),
		reason: fmt.Sprintf("constant `%s` is declared with type `%s` here", sym.hir.Name, sym.hir.Type),
	})
	restoreScope()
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
