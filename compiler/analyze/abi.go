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

func isABIReprCStruct(t types.Type) bool {
	n, ok := t.(*types.Nominal)
	return ok && n != nil && n.ReprC
}

func isABIOpaqueType(t types.Type) bool {
	n, ok := t.(*types.Nominal)
	return ok && n != nil && n.Opaque
}

func isABIValueType(t types.Type) bool {
	return isABIScalarType(t) || isABIReprCStruct(t) || isABIOpaqueType(t)
}

func isABIFieldType(t types.Type) bool {
	return isABIValueType(t)
}

func isABIRefParamType(t types.Type) bool {
	_, ok := t.(*types.Ref)
	return ok
}

func isABIFunctionPointerParamType(t types.Type) bool {
	if isABIValueType(t) {
		return true
	}
	if _, ok := t.(types.Str); ok {
		return true
	}
	return isABIRefParamType(t)
}

func isABIFunctionPointerType(ft *types.Function) bool {
	if ft == nil {
		return false
	}
	for _, param := range ft.Params {
		if !isABIFunctionPointerParamType(param) {
			return false
		}
	}
	return isABIValueType(ft.Result) || types.Equal(ft.Result, types.UnitType)
}

func isABIParamType(t types.Type) bool {
	if isABIValueType(t) {
		return true
	}
	if _, ok := t.(types.Str); ok {
		return true
	}
	if isABIRefParamType(t) {
		return true
	}
	if ft, ok := t.(*types.Function); ok {
		return isABIFunctionPointerType(ft)
	}
	return false
}

func isABIReturnType(t types.Type) bool {
	return isABIValueType(t) || types.Equal(t, types.UnitType)
}

func (a *Analyzer) validateReprCStructFields(sym *typeSymbol, decl *ast.TypeDecl, underlying types.Type) {
	st, ok := underlying.(*types.Struct)
	if !ok || decl.Struct == nil {
		return
	}
	for i, astField := range decl.Struct.Fields {
		if i >= len(st.Fields) || astField == nil {
			continue
		}
		fieldType := st.Fields[i].Type
		if isABIFieldType(fieldType) {
			continue
		}
		a.reporter.Report(report.NewError(
			astField.Type.Position(), report.InvalidABIType,
			"`@repr(c)` struct `%s` field `%s` has ABI-incompatible type `%s`", sym.hir.Name, st.Fields[i].Name, fieldType,
		).WithHelp("`@repr(c)` struct fields must be scalar values, `@repr(c)` structs, or `@opaque` handles"))
	}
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
		if isABIParamType(param.Local.Type) {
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
		return "function pointer types at the ABI boundary must have ABI-compatible value parameters and a value or unit return type"
	}
	return "C ABI functions support scalar values, unit returns, @repr(c) structs, @opaque handles, and ABI-compatible function pointer parameters"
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
		return
	}
}
