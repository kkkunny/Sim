package analyze

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) inCompileTimeContext() bool {
	return a.constMode || a.compileTimeDepth > 0
}

// typeContainsCompileTimeOnly 递归报告类型是否包含只能在编译期存在的类型值类型。
func typeContainsCompileTimeOnly(t types.Type) bool {
	return typeContainsCompileTimeOnlyVisited(t, make(map[types.Type]bool))
}

func typeContainsCompileTimeOnlyVisited(t types.Type, visiting map[types.Type]bool) bool {
	if t == nil || visiting[t] {
		return false
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t := t.(type) {
	case types.MetaType:
		return true
	case *types.Nominal:
		for _, arg := range t.TypeArgs {
			if typeContainsCompileTimeOnlyVisited(arg, visiting) {
				return true
			}
		}
		if t.Underlying != nil {
			return typeContainsCompileTimeOnlyVisited(t.Underlying, visiting)
		}
	case *types.Tuple:
		for _, elem := range t.Elems {
			if typeContainsCompileTimeOnlyVisited(elem, visiting) {
				return true
			}
		}
	case *types.Array:
		return typeContainsCompileTimeOnlyVisited(t.Elem, visiting)
	case *types.Struct:
		for _, field := range t.Fields {
			if typeContainsCompileTimeOnlyVisited(field.Type, visiting) {
				return true
			}
		}
	case *types.Enum:
		for _, variant := range t.Variants {
			if variant.Type != nil && typeContainsCompileTimeOnlyVisited(variant.Type, visiting) {
				return true
			}
		}
	case *types.Ref:
		return typeContainsCompileTimeOnlyVisited(t.Elem, visiting)
	case *types.Function:
		for _, param := range t.Params {
			if typeContainsCompileTimeOnlyVisited(param, visiting) {
				return true
			}
		}
		return typeContainsCompileTimeOnlyVisited(t.Result, visiting)
	}
	return false
}

func functionUsesCompileTimeTypes(fn *hir.Function) bool {
	if fn == nil {
		return false
	}
	if typeContainsCompileTimeOnly(fn.Result) {
		return true
	}
	for _, param := range fn.Params {
		if param != nil && typeContainsCompileTimeOnly(param.Local.Type) {
			return true
		}
	}
	return false
}

func (a *Analyzer) markCompileTimeFunction(fn *hir.Function) {
	if fn != nil && functionUsesCompileTimeTypes(fn) {
		fn.CompileTimeOnly = true
	}
}

func typeValueExpr(pos reader.Position, t types.Type) hir.Expr {
	return &hir.ConstRef{
		Pos:   pos,
		Type:  types.MetaType{},
		Value: hir.ConstValue{Kind: hir.ConstType, Type: t},
	}
}

func (a *Analyzer) resolveConstTypeValueExpr(expr ast.Expr) types.Type {
	prevMode := a.constMode
	prevScope := a.scope
	mark := a.reporter.Mark()
	a.constMode = true
	a.scope = nil
	h, typ := a.analyzeExprWith(expr, expectation{typ: types.MetaType{}})
	a.constMode = prevMode
	a.scope = prevScope
	if h == nil || typ == nil || mark.Changed() {
		return nil
	}
	if !types.Equal(typ, types.MetaType{}) {
		return nil
	}
	value, err := a.evalConst(h)
	if err != nil {
		a.reportConstEvalError(expr.Position(), "cannot evaluate type value expression", err)
		return nil
	}
	if value.Kind != hir.ConstType || value.Type == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.ConstEvalError,
			"const type expression does not evaluate to a type value",
		).WithHelp("return or produce a type such as `i32`"))
		return nil
	}
	return value.Type
}

func (a *Analyzer) constTypeValueFromHIR(c *hir.Const, pos reader.Position) types.Type {
	if c == nil {
		return nil
	}
	if !types.Equal(c.Type, types.MetaType{}) {
		a.reporter.Report(report.NewError(
			pos, report.UnknownType,
			"constant `%s` is not a type value", c.Name,
		).WithHelp("declare it as `const %s: type = ...` to store a type", c.Name))
		return nil
	}
	if c.Value.Kind != hir.ConstType || c.Value.Type == nil {
		a.reporter.Report(report.NewError(
			pos, report.ConstEvalError,
			"constant `%s` does not contain a type value", c.Name,
		))
		return nil
	}
	return c.Value.Type
}

func (a *Analyzer) runtimeCompileTimeTypeError(pos reader.Position, typ types.Type, what string) {
	a.reporter.Report(report.NewError(
		pos, report.ConstEvalError,
		"compile-time-only type `%s` cannot be used in %s", typ, what,
	).WithHelp("type values only exist in compile-time contexts such as `const` initializers and type aliases"))
}

func (a *Analyzer) checkRuntimeType(pos reader.Position, typ types.Type, what string) bool {
	if typ == nil || !typeContainsCompileTimeOnly(typ) {
		return true
	}
	if a.inCompileTimeContext() {
		return true
	}
	a.runtimeCompileTimeTypeError(pos, typ, what)
	return false
}

func (a *Analyzer) reportRuntimeTypeValue(pos reader.Position, typ types.Type) {
	a.reporter.Report(report.NewError(
		pos, report.ConstEvalError,
		"type value cannot be used in a runtime position",
	).WithHelp("%s", fmt.Sprintf("value has compile-time-only type `%s`; use it inside `const` or a type alias only", typ)))
}

func (a *Analyzer) looksLikeTypeValueName(name string) bool {
	if _, ok := types.Builtin(name); ok {
		return true
	}
	if _, ok := a.globTypes[name]; ok {
		return true
	}
	if _, ok := a.typeSymbols[name]; ok {
		return true
	}
	if _, ok := a.genericTypes[name]; ok {
		return true
	}
	if _, ok := a.globGenericTypes[name]; ok {
		return true
	}
	if prelude.IsBuiltinTypeName(name) || prelude.IsGenericName(name) {
		return true
	}
	return false
}

func (a *Analyzer) tryTypeValueIdent(name token.Token) (hir.Expr, types.Type, bool) {
	if !a.looksLikeTypeValueName(name.Text) {
		return nil, nil, false
	}
	typ := a.resolveTypeRef(name, nil)
	if typ == nil {
		return nil, nil, true
	}
	return typeValueExpr(name.Pos, typ), types.MetaType{}, true
}

func (a *Analyzer) tryQualifiedEnumUnitVariant(e *ast.PathExpr) (hir.Expr, types.Type, bool) {
	if e == nil || len(e.Path) < 4 {
		return nil, nil, false
	}
	exp, typeTok, ok := a.resolveExternalPackage(e.Path[:len(e.Path)-1])
	if !ok || exp == nil {
		return nil, nil, false
	}
	variantTok := e.Path[len(e.Path)-1]
	if tmpl := exp.GenericTypes[typeTok.Text]; tmpl != nil && tmpl.decl != nil && tmpl.decl.Enum != nil {
		return nil, nil, false
	}
	decl, ok := exp.Types[typeTok.Text]
	if !ok {
		return nil, nil, false
	}
	if !decl.Pub {
		a.reporter.Report(report.NewError(
			pathPosition(e.Path[:len(e.Path)-1]), report.PrivateItem,
			"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
		).WithHelp("mark the type with `pub` or use it inside its declaring package"))
		return nil, nil, true
	}
	_, en, ok := types.AsEnum(decl.Type)
	if !ok {
		return nil, nil, false
	}
	idx := en.VariantIndex(variantTok.Text)
	if idx < 0 {
		diag := report.NewError(
			variantTok.Pos, report.UnknownVariant,
			"enum `%s` has no variant `%s`", decl.Type, variantTok.Text,
		)
		candidates := enumVariantCandidates(en)
		a.addDidYouMean(diag, variantTok.Text, candidates)
		addAvailableNames(diag, "variants of this enum", candidates)
		a.reporter.Report(diag)
		return nil, nil, true
	}
	if en.Variants[idx].Type != nil {
		a.reporter.Report(report.NewError(
			e.Position(), report.VariantArgCount,
			"payload variant `%s` requires one argument", strings.Join(tokenTexts(e.Path), "::"),
		).WithHelp("construct it as `%s(value)`", strings.Join(tokenTexts(e.Path), "::")))
		return nil, nil, true
	}
	typ := decl.Type
	return &hir.EnumLit{Pos: e.Position(), Type: typ, VariantIndex: idx}, typ, true
}

func (a *Analyzer) tryTypeValuePath(e *ast.PathExpr) (hir.Expr, types.Type, bool) {
	if e == nil || len(e.Path) == 0 {
		return nil, nil, false
	}
	if len(e.Path) == 1 {
		if len(e.TypeArgs) > 0 {
			typ := a.resolveTypeRef(e.Path[0], e.TypeArgs)
			if typ == nil {
				return nil, nil, true
			}
			return typeValueExpr(e.Position(), typ), types.MetaType{}, true
		}
		return a.tryTypeValueIdent(e.Path[0])
	}
	if result, typ, handled := a.tryQualifiedEnumUnitVariant(e); handled {
		return result, typ, handled
	}
	exp, nameTok, ok := a.resolveExternalPackage(e.Path)
	if !ok {
		return nil, nil, false
	}
	_, isGeneric := exp.GenericTypes[nameTok.Text]
	_, isType := exp.Types[nameTok.Text]
	if !isGeneric && !isType {
		return nil, nil, false
	}
	tp := &ast.TypePath{Segments: e.Path, Args: e.TypeArgs}
	typ := a.resolveTypeExprAt(tp, typePosForbidden)
	if typ == nil {
		return nil, nil, true
	}
	return typeValueExpr(e.Position(), typ), types.MetaType{}, true
}
