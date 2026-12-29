package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func isABIFunction(fn *hir.Function) bool {
	return fn != nil && (fn.External || fn.ExportSymbol != "")
}

func isABIScalarType(t types.Type) bool {
	switch t.(type) {
	case types.Bool, types.Int, types.Float:
		return true
	default:
		return false
	}
}

func isABIFunctionPointerType(ft *types.Function) bool {
	if ft == nil {
		return false
	}
	for _, param := range ft.Params {
		if !isABIScalarType(param) {
			return false
		}
	}
	return isABIScalarType(ft.Result) || types.Equal(ft.Result, types.UnitType)
}

func isABIParamType(t types.Type) bool {
	if isABIScalarType(t) {
		return true
	}
	if _, ok := t.(types.Str); ok {
		// str 参数的读取视图 ABI 映射在 ABI 边界特性中实现；这里先允许声明。
		return true
	}
	if ft, ok := t.(*types.Function); ok {
		return isABIFunctionPointerType(ft)
	}
	return false
}

func isABIReturnType(t types.Type) bool {
	return isABIScalarType(t) || types.Equal(t, types.UnitType)
}

func (a *Analyzer) validateABIFunction(fn *hir.Function, decl *ast.FnDecl) {
	kind := "@export"
	if fn.External {
		kind = "@import"
	}
	for i, param := range fn.Params {
		if param == nil || param.Local == nil || param.Local.Type == nil {
			continue
		}
		if isABIParamType(param.Local.Type) || typeContainsAnyRef(param.Local.Type) {
			continue
		}
		pos := param.Pos
		if i < len(decl.Params) && decl.Params[i] != nil && decl.Params[i].Name.Text == param.Local.Name {
			pos = decl.Params[i].Type.Position()
		} else {
			for _, p := range decl.Params {
				if p != nil && p.Name.Text == param.Local.Name {
					pos = p.Type.Position()
					break
				}
			}
		}
		a.reporter.Report(report.NewError(
			pos, report.InvalidABIType,
			"%s function parameter `%s` has ABI-incompatible type `%s`", kind, param.Local.Name, param.Local.Type,
		).WithHelp("%s", abiTypeHelp(param.Local.Type)))
	}
	if decl.Result != nil && fn.Result != nil && !isABIReturnType(fn.Result) {
		a.reporter.Report(report.NewError(
			decl.Result.Position(), report.InvalidABIType,
			"%s function has ABI-incompatible return type `%s`", kind, fn.Result,
		).WithHelp("%s", abiTypeHelp(fn.Result)))
	}
}

func abiTypeHelp(t types.Type) string {
	if ft, ok := t.(*types.Function); ok {
		_ = ft
		return "function pointer types at the ABI boundary must have scalar parameters and a scalar or unit return type"
	}
	return "C ABI functions currently support scalar integer, float, bool, unit return, and scalar function pointer parameters"
}

func (a *Analyzer) validateABIFunctionPointerArg(fn *hir.Function, paramType types.Type, value hir.Expr, valueType types.Type, pos reader.Position) {
	if !isABIFunction(fn) || value == nil || valueType == nil {
		return
	}
	if _, ok := paramType.(*types.Function); !ok {
		return
	}
	if !types.Equal(valueType, paramType) {
		return
	}
	fv, ok := value.(*hir.FunctionValueExpr)
	if !ok || fv.Function == nil || fv.Function.HiddenEnv {
		a.reporter.Report(report.NewError(
			pos, report.InvalidABIType,
			"ABI function pointer argument must be a named function without a captured environment",
		).WithHelp("pass a top-level function name directly; closures and indirect function values cannot cross the C ABI boundary"))
	}
}
