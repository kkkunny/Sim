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

type enumVariantRef struct {
	typ             types.Type
	enum            *types.Enum
	index           int
	variant         types.EnumVariant
	pos             reader.Position
	genericTemplate *genericType
}

func (a *Analyzer) lookupNamedType(name string) (types.Type, bool) {
	if sym, ok := a.typeSymbols[name]; ok {
		if sym.generic != nil {
			return nil, true
		}
		return a.resolveTypeSymbol(sym, sym.decl.Name.Pos), true
	}
	if _, ok := a.genericTypes[name]; ok {
		return nil, true
	}
	if t, ok := a.globTypes[name]; ok {
		return t, true
	}
	if typ, ok := prelude.BuiltinType(a.typeCtx, name); ok {
		return typ, true
	}
	return nil, false
}

func (a *Analyzer) hasNamedType(name string) bool {
	if _, ok := a.typeSymbols[name]; ok {
		return true
	}
	if _, ok := a.genericTypes[name]; ok {
		return true
	}
	if _, ok := a.globGenericTypes[name]; ok {
		return true
	}
	_, ok := a.globTypes[name]
	return ok
}

func (a *Analyzer) isEnumPath(path []token.Token) bool {
	switch {
	case len(path) == 2:
		return a.hasNamedType(path[0].Text) || prelude.IsBuiltinTypeName(path[0].Text) ||
			(prelude.IsGenericName(path[0].Text) && !a.hasNamedType(path[0].Text))
	case len(path) >= 3:
		exp, typeTok, _, ok := a.resolveExternalEnumPath(path)
		if !ok || exp == nil {
			return false
		}
		if _, ok := exp.Types[typeTok.Text]; ok {
			return true
		}
		_, ok = exp.GenericTypes[typeTok.Text]
		return ok
	default:
		return false
	}
}

func (a *Analyzer) isPreludeEnumPath(path []token.Token) bool {
	return len(path) == 2 && prelude.IsGenericName(path[0].Text) && !a.hasNamedType(path[0].Text)
}

func (a *Analyzer) reportUnknownPreludeVariant(base string, variantTok token.Token) {
	diag := report.NewError(
		variantTok.Pos, report.UnknownVariant,
		"enum `%s` has no variant `%s`", base, variantTok.Text,
	)
	candidates := prelude.VariantNames(base)
	a.addDidYouMean(diag, variantTok.Text, candidates)
	addAvailableNames(diag, "variants of this enum", candidates)
	a.reporter.Report(diag)
}

func (a *Analyzer) analyzePreludeVariantValue(expr *ast.PathExpr, expected types.Type) (hir.Expr, types.Type) {
	base := expr.Path[0].Text
	variantTok := expr.Path[1]
	idx, ok := prelude.VariantTemplate(base, variantTok.Text)
	if !ok {
		a.reportUnknownPreludeVariant(base, variantTok)
		return nil, nil
	}
	display := strings.Join(tokenTexts(expr.Path), "::")
	n, en, matched := prelude.GenericInstance(expected, base)
	if !matched {
		arity, _ := prelude.GenericArity(base)
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeArgumentInference,
			"cannot infer all %d type argument(s) of `%s`", arity, display,
		).WithHelp("add a type annotation such as `%s::<...>`", base))
		return nil, nil
	}
	if en.Variants[idx].Type != nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` requires one argument", display,
		).WithHelp("construct it as `%s(value)`", display))
		return nil, nil
	}
	return &hir.EnumLit{
		Pos:          expr.Position(),
		Type:         n,
		VariantIndex: idx,
	}, n
}

func (a *Analyzer) analyzePreludeConstruction(expr *ast.CallExpr, path []token.Token, expected types.Type) (hir.Expr, types.Type) {
	base := path[0].Text
	variantTok := path[1]
	desc, descOK := prelude.LookupGenericEnum(base)
	templateIdx, ok := prelude.VariantTemplate(base, variantTok.Text)
	if !ok {
		a.reportUnknownPreludeVariant(base, variantTok)
		return nil, nil
	}
	display := strings.Join(tokenTexts(path), "::")

	if n, en, matched := prelude.GenericInstance(expected, base); matched {
		variant := en.Variants[templateIdx]
		if variant.Type == nil {
			a.reporter.Report(report.NewError(
				expr.Position(), report.VariantArgCount,
				"unit variant `%s` does not take a payload", display,
			).WithHelp("write `%s` without parentheses", display))
			return nil, nil
		}
		if len(expr.Args) != 1 {
			a.reporter.Report(report.NewError(
				expr.Position(), report.VariantArgCount,
				"payload variant `%s` expects one argument, found %d", display, len(expr.Args),
			).WithHelp("pass exactly one payload argument"))
			return nil, nil
		}
		mark := a.reporter.Mark()
		payload, payloadType := a.analyzeExprWith(expr.Args[0], expectation{
			typ:    variant.Type,
			pos:    a.variantPos(en, templateIdx),
			reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, variant.Type),
			code:   report.ArgumentTypeMismatch,
		})
		if payload == nil || payloadType == nil || mark.Changed() {
			return nil, nil
		}
		if !types.Equal(payloadType, variant.Type) {
			a.reportTypeMismatch(expr.Args[0].Position(), expectation{
				typ:    variant.Type,
				pos:    a.variantPos(en, templateIdx),
				reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, variant.Type),
				code:   report.ArgumentTypeMismatch,
			}, payloadType)
			return nil, nil
		}
		if typeContainsForbiddenRef(payloadType) {
			a.reportReferenceEscape(expr.Args[0].Position(), "reference type is not allowed in enum payload")
			return nil, nil
		}
		return &hir.EnumLit{
			Pos:          expr.Position(),
			Type:         n,
			VariantIndex: templateIdx,
			Payload:      payload,
		}, n
	}

	if !descOK {
		return nil, nil
	}
	variantDesc := desc.Variants[templateIdx]
	// 无匹配的期望类型时，Unit 变体无法推断类型实参。
	if !variantDesc.HasPayload() {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"unit variant `%s` does not take a payload", display,
		).WithHelp("write `%s` without parentheses", display))
		return nil, nil
	}
	if !desc.InferFromPayload {
		// 多类型参数枚举无法从单个负载推断其余类型实参。
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeArgumentInference,
			"cannot infer all type arguments of `%s`", display,
		).WithHelp("add an expected `%s::<%s>` type at this position", desc.Name, strings.Join(desc.TypeParams, ", ")))
		return nil, nil
	}
	if len(expr.Args) != 1 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` expects one argument, found %d", display, len(expr.Args),
		).WithHelp("pass exactly one payload argument"))
		return nil, nil
	}
	payload, payloadType := a.analyzeExpr(expr.Args[0], nil)
	if payload == nil || payloadType == nil {
		return nil, nil
	}
	if typeContainsForbiddenRef(payloadType) {
		a.reportReferenceEscape(expr.Args[0].Position(), "reference type is not allowed in enum payload")
		return nil, nil
	}
	instance, _ := prelude.Instantiate(a.typeCtx, desc.Name, []types.Type{payloadType})
	return &hir.EnumLit{
		Pos:          expr.Position(),
		Type:         instance,
		VariantIndex: templateIdx,
		Payload:      payload,
	}, instance
}

func enumVariantCandidates(en *types.Enum) []string {
	names := make([]string, len(en.Variants))
	for i, variant := range en.Variants {
		names[i] = variant.Name
	}
	return names
}

func (a *Analyzer) resolveEnumVariantPath(path []token.Token, pos reader.Position) (enumVariantRef, bool) {
	var enumType types.Type
	var variantTok token.Token
	switch len(path) {
	case 2:
		var exists bool
		enumType, exists = a.lookupNamedType(path[0].Text)
		if !exists {
			a.reporter.Report(report.NewError(
				pos, report.UnknownPath,
				"unknown enum type `%s`", path[0].Text,
			))
			return enumVariantRef{}, false
		}
		if enumType == nil {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.NotEnum,
				"type `%s` is not an enum", path[0].Text,
			).WithHelp("enum constructors use `Enum::Variant` on an enum type"))
			return enumVariantRef{}, false
		}
		variantTok = path[1]
	default:
		exp, typeTok, variant, ok := a.resolveExternalEnumPath(path)
		if !ok {
			a.reporter.Report(report.NewError(
				pathPosition(path), report.UnknownPath,
				"unknown package path `%s`", joinTokenText(path[:len(path)-2], "::"),
			))
			return enumVariantRef{}, false
		}
		if tmpl, ok := exp.GenericTypes[typeTok.Text]; ok && tmpl != nil {
			if tmpl.decl != nil && !tmpl.decl.Pub {
				a.reporter.Report(report.NewError(
					pathPosition(path[:len(path)-1]), report.PrivateItem,
					"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
				).WithHelp("mark the type with `pub` or use it inside its declaring package"))
				return enumVariantRef{}, false
			}
			// 泛型枚举路径由 genericEnumTemplateForPath 处理；到此处说明它不是枚举模板。
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.NotEnum,
				"type `%s` is not an enum", genericTypeTemplateDisplayName(tmpl),
			).WithHelp("enum constructors use `Enum::Variant` on an enum type"))
			return enumVariantRef{}, false
		}
		decl, ok := exp.Types[typeTok.Text]
		if !ok {
			diag := report.NewError(
				pathPosition(path[:len(path)-1]), report.UnknownPath,
				"package `%s` has no type `%s`", exp.Path, typeTok.Text,
			)
			names := mapKeys(exp.Types)
			a.addDidYouMean(diag, typeTok.Text, names)
			addAvailableNames(diag, "types in this package", names)
			a.reporter.Report(diag)
			return enumVariantRef{}, false
		}
		if !decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(path[:len(path)-1]), report.PrivateItem,
				"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return enumVariantRef{}, false
		}
		enumType = decl.Type
		variantTok = variant
	}

	_, en, ok := types.AsEnum(enumType)
	if !ok {
		a.reporter.Report(report.NewError(
			pathPosition(path[:len(path)-1]), report.NotEnum,
			"type `%s` is not an enum", enumType,
		).WithHelp("enum constructors use `Enum::Variant` on an enum type"))
		return enumVariantRef{}, false
	}
	idx := en.VariantIndex(variantTok.Text)
	if idx < 0 {
		diag := report.NewError(
			variantTok.Pos, report.UnknownVariant,
			"enum `%s` has no variant `%s`", enumType, variantTok.Text,
		)
		candidates := enumVariantCandidates(en)
		a.addDidYouMean(diag, variantTok.Text, candidates)
		addAvailableNames(diag, "variants of this enum", candidates)
		a.reporter.Report(diag)
		return enumVariantRef{}, false
	}
	return enumVariantRef{
		typ:     enumType,
		enum:    en,
		index:   idx,
		variant: en.Variants[idx],
		pos:     a.variantPos(en, idx),
	}, true
}

// findExternalEnumPath 将 `pkg::...::Type::Variant`（含单段包路径与 import 别名）
// 拆为外部包导出表与类型/变体 token。
func (a *Analyzer) findExternalEnumPath(path []token.Token) (*packageExports, token.Token, token.Token, bool) {
	return a.resolveExternalEnumPath(path)
}

func (a *Analyzer) resolveExternalEnumVariantRef(exp *packageExports, typeTok, variantTok token.Token, pos reader.Position) (enumVariantRef, bool) {
	if tmpl, ok := exp.GenericTypes[typeTok.Text]; ok && tmpl != nil {
		if !tmpl.decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition([]token.Token{typeTok}), report.PrivateItem,
				"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return enumVariantRef{}, false
		}
		if tmpl.decl.Enum == nil {
			a.reporter.Report(report.NewError(
				pathPosition([]token.Token{typeTok}), report.NotEnum,
				"type `%s` is not an enum", genericTypeTemplateDisplayName(tmpl),
			).WithHelp("enum constructors use `Enum::Variant` on an enum type"))
			return enumVariantRef{}, false
		}
		return enumVariantRef{genericTemplate: tmpl}, true
	}
	exported, ok := exp.Types[typeTok.Text]
	if !ok {
		return enumVariantRef{}, false
	}
	if !exported.Pub {
		a.reporter.Report(report.NewError(
			pathPosition([]token.Token{typeTok}), report.PrivateItem,
			"type `%s` in package `%s` is private", typeTok.Text, exp.Path,
		).WithHelp("mark the type with `pub` or use it inside its declaring package"))
		return enumVariantRef{}, false
	}
	enumType := exported.Type
	_, en, isEnum := types.AsEnum(enumType)
	if !isEnum {
		a.reporter.Report(report.NewError(
			pathPosition([]token.Token{typeTok}), report.NotEnum,
			"type `%s` is not an enum", enumType,
		).WithHelp("enum constructors use `Enum::Variant` on an enum type"))
		return enumVariantRef{}, false
	}
	idx := en.VariantIndex(variantTok.Text)
	if idx < 0 {
		diag := report.NewError(
			variantTok.Pos, report.UnknownVariant,
			"enum `%s` has no variant `%s`", enumType, variantTok.Text,
		)
		candidates := enumVariantCandidates(en)
		a.addDidYouMean(diag, variantTok.Text, candidates)
		addAvailableNames(diag, "variants of this enum", candidates)
		a.reporter.Report(diag)
		return enumVariantRef{}, false
	}
	return enumVariantRef{
		typ: enumType, enum: en, index: idx, variant: en.Variants[idx], pos: a.variantPos(en, idx),
	}, true
}

// tryQualifiedExternalEnumValue 解析 `pkg::...::Type::Variant` 形式的跨包 enum 单元变体值。
func (a *Analyzer) tryQualifiedExternalEnumValue(expr *ast.PathExpr, expected types.Type) (hir.Expr, types.Type, bool) {
	exp, typeTok, variantTok, ok := a.findExternalEnumPath(expr.Path)
	if !ok {
		return nil, nil, false
	}
	ref, resolved := a.resolveExternalEnumVariantRef(exp, typeTok, variantTok, expr.Position())
	if !resolved {
		return nil, nil, false
	}
	if ref.genericTemplate != nil {
		if ref.genericTemplate.decl.Enum == nil {
			return nil, nil, false
		}
		value, typ := a.analyzeGenericEnumVariantValue(expr, ref.genericTemplate, expected)
		return value, typ, true
	}
	display := strings.Join(tokenTexts(expr.Path), "::")
	if ref.variant.Type != nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` requires one argument", display,
		).WithHelp("construct it as `%s(value)`", display))
		return nil, nil, true
	}
	return &hir.EnumLit{Pos: expr.Position(), Type: ref.typ, VariantIndex: ref.index}, ref.typ, true
}

func (a *Analyzer) analyzeEnumVariantValue(expr *ast.PathExpr, expected types.Type) (hir.Expr, types.Type) {
	if a.isPreludeEnumPath(expr.Path) {
		return a.analyzePreludeVariantValue(expr, expected)
	}
	if tmpl, matched := a.genericEnumTemplateForPath(expr.Path); matched {
		if tmpl == nil {
			return nil, nil
		}
		return a.analyzeGenericEnumVariantValue(expr, tmpl, expected)
	}
	ref, ok := a.resolveEnumVariantPath(expr.Path, expr.Position())
	if !ok {
		return nil, nil
	}
	display := strings.Join(tokenTexts(expr.Path), "::")
	if ref.variant.Type != nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` requires one argument", display,
		).WithHelp("construct it as `%s(value)`", display))
		return nil, nil
	}
	return &hir.EnumLit{
		Pos:          expr.Position(),
		Type:         ref.typ,
		VariantIndex: ref.index,
	}, ref.typ
}

func (a *Analyzer) analyzeEnumConstruction(expr *ast.CallExpr, path []token.Token, typeArgs []ast.TypeExpr, expected types.Type) (hir.Expr, types.Type) {
	if a.isPreludeEnumPath(path) {
		return a.analyzePreludeConstruction(expr, path, expected)
	}
	if tmpl, matched := a.genericEnumTemplateForPath(path); matched {
		if tmpl == nil {
			return nil, nil
		}
		return a.analyzeGenericEnumConstruction(expr, path, tmpl, typeArgs, expected)
	}
	ref, ok := a.resolveEnumVariantPath(path, expr.Position())
	if !ok {
		return nil, nil
	}
	display := strings.Join(tokenTexts(path), "::")
	if ref.variant.Type == nil {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"unit variant `%s` does not take a payload", display,
		).WithHelp("write `%s` without parentheses", display))
		return nil, nil
	}
	if len(expr.Args) != 1 {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"payload variant `%s` expects one argument, found %d", display, len(expr.Args),
		).WithHelp("pass exactly one payload argument; use a tuple for multi-value payloads"))
		return nil, nil
	}
	mark := a.reporter.Mark()
	payload, payloadType := a.analyzeExprWith(expr.Args[0], expectation{
		typ:    ref.variant.Type,
		pos:    ref.pos,
		reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, ref.variant.Type),
		code:   report.ArgumentTypeMismatch,
	})
	if payload == nil || payloadType == nil || mark.Changed() {
		return nil, nil
	}
	if !types.Equal(payloadType, ref.variant.Type) {
		a.reportTypeMismatch(expr.Args[0].Position(), expectation{
			typ:    ref.variant.Type,
			pos:    ref.pos,
			reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, ref.variant.Type),
			code:   report.ArgumentTypeMismatch,
		}, payloadType)
		return nil, nil
	}
	if a.isRestrictedExpr(payload) {
		a.reportRestrictedEscape(expr.Args[0].Position(), "be stored in an enum payload")
		return nil, nil
	}
	return &hir.EnumLit{
		Pos:          expr.Position(),
		Type:         ref.typ,
		VariantIndex: ref.index,
		Payload:      payload,
	}, ref.typ
}
