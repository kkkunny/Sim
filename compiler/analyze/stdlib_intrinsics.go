package analyze

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/intrinsic"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

const stdIntrinsicPrefix = intrinsic.Prefix

// stdIntrinsicSignature 返回固定签名标准库内建函数的参数与结果类型。
func (a *Analyzer) stdIntrinsicSignature(name string) ([]types.Type, types.Type, bool) {
	trimmed := strings.TrimPrefix(name, stdIntrinsicPrefix)
	sig, ok := intrinsic.Lookup(trimmed)
	if !ok {
		return nil, nil, false
	}
	convert := func(kind intrinsic.TypeKind) types.Type {
		switch kind {
		case intrinsic.StrRef:
			return a.typeCtx.Ref(types.StrType, false)
		case intrinsic.Str:
			return types.StrType
		case intrinsic.Usize:
			return types.Usize
		case intrinsic.I32:
			return types.I32
		case intrinsic.U8:
			return types.U8
		case intrinsic.I64:
			return types.I64
		case intrinsic.U64:
			return types.U64
		case intrinsic.F64:
			return types.F64
		default:
			return nil
		}
	}
	params := make([]types.Type, len(sig.Params))
	for i, kind := range sig.Params {
		params[i] = convert(kind)
	}
	return params, convert(sig.Result), true
}

func intrinsicCacheKey(name string, params []types.Type, result types.Type) string {
	parts := make([]string, len(params))
	for i, p := range params {
		parts[i] = types.Key(p)
	}
	return name + "(" + strings.Join(parts, ",") + ")->" + types.Key(result)
}

func (a *Analyzer) intrinsicFunction(name string, params []types.Type, result types.Type) *hir.Function {
	key := intrinsicCacheKey(name, params, result)
	if fn := a.intrinsicFns[key]; fn != nil {
		if !a.inHypotheticalValidationContext() && a.isValidationActive(fn) {
			a.promoteValidationFunctionGraph(fn)
		}
		return fn
	}
	fnName := fmt.Sprintf("$intrinsic$%s$%d", strings.TrimPrefix(name, stdIntrinsicPrefix), a.hiddenCounter)
	a.hiddenCounter++
	fn := &hir.Function{
		Name:           fnName,
		PackagePath:    a.packagePath,
		ExplicitResult: true,
		Result:         result,
		DisplayName:    name,
		Intrinsic:      strings.TrimPrefix(name, stdIntrinsicPrefix),
	}
	for i, paramType := range params {
		local := &hir.Local{
			Name: fmt.Sprintf("$arg%d", i),
			Type: paramType,
			Used: true,
			Pos:  fn.Pos,
		}
		fn.Params = append(fn.Params, &hir.Param{Local: local})
	}
	a.intrinsicFns[key] = fn
	a.symbols.AddFunction(fn)
	a.registerHiddenFunction(fn)
	return fn
}

func (a *Analyzer) tryAnalyzeStdIntrinsicCall(expr *ast.CallExpr, path []token.Token, expected types.Type) (hir.Expr, types.Type, bool) {
	if len(path) != 1 || !a.isStdPackage() || !strings.HasPrefix(path[0].Text, stdIntrinsicPrefix) {
		return nil, nil, false
	}
	name := path[0].Text
	if name == intrinsic.Prefix+intrinsic.ArrayClone {
		return a.analyzeArrayCloneIntrinsic(expr, expected)
	}
	if name == intrinsic.Prefix+intrinsic.OptionTake {
		return a.analyzeOptionTakeIntrinsic(expr)
	}
	if name == intrinsic.Prefix+intrinsic.ArrayWrapOptions {
		return a.analyzeArrayWrapOptionsIntrinsic(expr)
	}
	params, result, ok := a.stdIntrinsicSignature(name)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Position(), report.UnknownIdentifier,
			"unknown standard library intrinsic `%s`", name,
		))
		return nil, nil, true
	}
	fn := a.intrinsicFunction(name, params, result)
	if len(expr.Args) != len(fn.Params) {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"intrinsic `%s` expects %d argument(s), found %d", name, len(fn.Params), len(expr.Args),
		))
		return nil, nil, true
	}
	args := make([]hir.Expr, len(expr.Args))
	for i, argExpr := range expr.Args {
		param := fn.Params[i]
		value, valueType := a.analyzeExprWith(argExpr, expectation{
			typ:    param.Local.Type,
			pos:    param.Pos,
			reason: fmt.Sprintf("intrinsic `%s` parameter %d has type `%s` here", name, i+1, param.Local.Type),
			code:   report.ArgumentTypeMismatch,
		})
		if value == nil || valueType == nil {
			return nil, nil, true
		}
		value, _ = a.adaptCallRefArg(expr.Position(), value, valueType, param.Local.Type)
		args[i] = value
	}
	call := &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       args,
		Type:       fn.Result,
	}
	return call, fn.Result, true
}

// analyzeArrayCloneIntrinsic 为具体数组类型生成逐元素调用 Clone 的隐藏函数。
func (a *Analyzer) analyzeArrayCloneIntrinsic(expr *ast.CallExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	arr, ok := expected.(*types.Array)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeMismatch,
			"cannot infer array type for array clone",
		).WithHelp("annotate the target type as `[N]T`"))
		return nil, nil, true
	}
	if len(expr.Args) != 1 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"array clone expects 1 argument, found %d", len(expr.Args),
		))
		return nil, nil, true
	}
	paramType := a.typeCtx.Ref(arr, false)
	arg, argType := a.analyzeExprWith(expr.Args[0], expectation{
		typ: paramType, pos: expr.Position(), code: report.ArgumentTypeMismatch,
	})
	if arg == nil || argType == nil {
		return nil, nil, true
	}
	cloneTrait := a.lookupTraitByName("Clone")
	if cloneTrait == nil {
		a.reporter.Report(report.NewError(expr.Position(), report.UnknownTrait, "unknown trait `Clone`"))
		return nil, nil, true
	}
	impl := a.findTraitImpl(cloneTrait, arr.Elem)
	if impl == nil || impl.Methods["clone"] == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.MissingTraitImpl,
			"type `%s` does not implement trait `Clone`", arr.Elem,
		).WithHelp("implement `Clone` for `%s`", arr.Elem))
		return nil, nil, true
	}
	method := impl.Methods["clone"]
	if !a.checkMethodWhereAtCall(method, expr.Position()) {
		return nil, nil, true
	}
	key := "array_clone:" + types.Key(arr)
	fn := a.intrinsicFns[key]
	if fn != nil && !a.inHypotheticalValidationContext() && a.isValidationActive(fn) {
		a.promoteValidationFunctionGraph(fn)
	}
	if fn == nil {
		pos := expr.Position()
		selfLocal := &hir.Local{Name: "self", Pos: pos, Type: paramType, Used: true}
		fn = &hir.Function{
			Name:           fmt.Sprintf("$intrinsic$array_clone$%d", a.hiddenCounter),
			PackagePath:    a.packagePath,
			ExplicitResult: true,
			Result:         arr,
			Params:         []*hir.Param{{Local: selfLocal, Pos: pos}},
		}
		a.hiddenCounter++
		elems := make([]hir.Expr, arr.Length)
		for i := uint64(0); i < arr.Length; i++ {
			base := &hir.DerefExpr{
				Pos:     pos,
				Value:   &hir.LocalRef{Pos: pos, Local: selfLocal},
				Type:    arr,
				Mutable: false,
			}
			index := &hir.IndexExpr{
				Pos:      pos,
				Base:     base,
				BaseType: arr,
				Index:    &hir.IntLit{Pos: pos, Type: types.Usize, Value: i},
				Type:     arr.Elem,
			}
			borrow := &hir.BorrowExpr{Pos: pos, Value: index, Type: a.typeCtx.Ref(arr.Elem, false)}
			elems[i] = &hir.CallExpr{
				Pos:        pos,
				Callee:     method.Fn.Key(),
				CalleeType: a.functionTypeOf(method.Fn),
				Args:       []hir.Expr{borrow},
				Type:       arr.Elem,
			}
		}
		lit := &hir.ArrayLit{Pos: pos, Elems: elems, Type: arr}
		fn.Body = &hir.Block{
			Pos:   pos,
			Type:  types.NeverType,
			Stmts: []hir.Stmt{&hir.ReturnStmt{Pos: pos, Value: lit}},
		}
		a.intrinsicFns[key] = fn
		a.symbols.AddFunction(fn)
		a.registerHiddenFunction(fn)
	}
	call := &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       []hir.Expr{arg},
		Type:       arr,
	}
	return call, arr, true
}

func (a *Analyzer) analyzeOptionTakeIntrinsic(expr *ast.CallExpr) (hir.Expr, types.Type, bool) {
	if len(expr.Args) != 1 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"option take intrinsic expects 1 argument, found %d", len(expr.Args),
		))
		return nil, nil, true
	}
	arg, argType := a.analyzeExpr(expr.Args[0], nil)
	if arg == nil || argType == nil {
		return nil, nil, true
	}
	ref, ok := argType.(*types.Ref)
	if !ok || !ref.Mutable {
		a.reporter.Report(report.NewError(
			expr.Args[0].Position(), report.TypeMismatch,
			"option take requires a mutable reference, found `%s`", argType,
		))
		return nil, nil, true
	}
	if _, _, ok := prelude.GenericInstance(ref.Elem, prelude.OptionEnumName); !ok {
		a.reporter.Report(report.NewError(
			expr.Args[0].Position(), report.TypeMismatch,
			"option take requires `&mut Option<T>`, found `%s`", argType,
		))
		return nil, nil, true
	}
	fn := a.intrinsicFunction(intrinsic.Prefix+intrinsic.OptionTake, []types.Type{argType}, ref.Elem)
	call := &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       []hir.Expr{arg},
		Type:       ref.Elem,
	}
	return call, ref.Elem, true
}

func (a *Analyzer) analyzeArrayWrapOptionsIntrinsic(expr *ast.CallExpr) (hir.Expr, types.Type, bool) {
	if len(expr.Args) != 1 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ArgumentCount,
			"array wrap intrinsic expects 1 argument, found %d", len(expr.Args),
		))
		return nil, nil, true
	}
	arg, argType := a.analyzeExpr(expr.Args[0], nil)
	if arg == nil || argType == nil {
		return nil, nil, true
	}
	arr, ok := argType.(*types.Array)
	if !ok {
		a.reporter.Report(report.NewError(
			expr.Args[0].Position(), report.TypeMismatch,
			"array wrap intrinsic requires an array, found `%s`", argType,
		))
		return nil, nil, true
	}
	optionType, ok := prelude.Instantiate(a.typeCtx, prelude.OptionEnumName, []types.Type{arr.Elem})
	if !ok {
		return nil, nil, true
	}
	resultType := a.typeCtx.Array(arr.Length, optionType)
	fn := a.intrinsicFunction(intrinsic.Prefix+intrinsic.ArrayWrapOptions, []types.Type{argType}, resultType)
	call := &hir.CallExpr{
		Pos:        expr.Position(),
		Callee:     fn.Key(),
		CalleeType: a.functionTypeOf(fn),
		Args:       []hir.Expr{arg},
		Type:       resultType,
	}
	return call, resultType, true
}
