package analyze

import (
	"fmt"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

type enumVariantRef struct {
	typ     types.Type
	enum    *types.Enum
	index   int
	variant types.EnumVariant
}

func (a *Analyzer) lookupNamedType(name string) (types.Type, bool) {
	if sym, ok := a.typeSymbols[name]; ok {
		return a.resolveTypeSymbol(sym, sym.decl.Name.Pos), true
	}
	if t, ok := a.globTypes[name]; ok {
		return t, true
	}
	if name == "Ordering" {
		return types.PreludeOrdering(), true
	}
	return nil, false
}

func (a *Analyzer) hasNamedType(name string) bool {
	if _, ok := a.typeSymbols[name]; ok {
		return true
	}
	_, ok := a.globTypes[name]
	return ok
}

func (a *Analyzer) isEnumPath(path []token.Token) bool {
	switch len(path) {
	case 2:
		return a.hasNamedType(path[0].Text) || path[0].Text == "Ordering" ||
			(types.IsPreludeGenericName(path[0].Text) && !a.hasNamedType(path[0].Text))
	case 3:
		_, ok := a.imports[path[0].Text]
		return ok
	default:
		return false
	}
}

func (a *Analyzer) isPreludeEnumPath(path []token.Token) bool {
	return len(path) == 2 && types.IsPreludeGenericName(path[0].Text) && !a.hasNamedType(path[0].Text)
}

func preludeVariantNames(name string) []string {
	switch name {
	case "Option":
		return []string{"None", "Some"}
	case "Result":
		return []string{"Ok", "Err"}
	default:
		return nil
	}
}

func preludeVariantTemplate(name, variant string) (int, bool) {
	switch name {
	case "Option":
		if variant == "None" {
			return 0, true
		}
		if variant == "Some" {
			return 1, true
		}
	case "Result":
		if variant == "Ok" {
			return 0, true
		}
		if variant == "Err" {
			return 1, true
		}
	}
	return 0, false
}

func preludeInstanceOf(t types.Type, want string) (*types.Nominal, *types.Enum, bool) {
	n, ok := t.(*types.Nominal)
	if !ok || n.GenericKey == "" || n.Name != want || len(n.TypeArgs) == 0 {
		return nil, nil, false
	}
	en, ok := n.Underlying.(*types.Enum)
	if !ok {
		return nil, nil, false
	}
	return n, en, true
}

func (a *Analyzer) reportUnknownPreludeVariant(base string, variantTok token.Token) {
	diag := report.NewError(
		variantTok.Pos, report.UnknownVariant,
		"enum `%s` has no variant `%s`", base, variantTok.Text,
	)
	candidates := preludeVariantNames(base)
	a.addDidYouMean(diag, variantTok.Text, candidates)
	addAvailableNames(diag, "variants of this enum", candidates)
	a.reporter.Report(diag)
}

func (a *Analyzer) analyzePreludeVariantValue(expr *ast.PathExpr, expected types.Type) (hir.Expr, types.Type) {
	base := expr.Path[0].Text
	variantTok := expr.Path[1]
	idx, ok := preludeVariantTemplate(base, variantTok.Text)
	if !ok {
		a.reportUnknownPreludeVariant(base, variantTok)
		return nil, nil
	}
	display := strings.Join(tokenTexts(expr.Path), "::")
	n, en, matched := preludeInstanceOf(expected, base)
	if !matched {
		arity, _ := types.PreludeGenericArity(base)
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeArgumentInference,
			"cannot infer all %d type argument(s) of `%s`", arity, display,
		).WithHelp("add a type annotation such as `%s<...>`", base))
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
	templateIdx, ok := preludeVariantTemplate(base, variantTok.Text)
	if !ok {
		a.reportUnknownPreludeVariant(base, variantTok)
		return nil, nil
	}
	display := strings.Join(tokenTexts(path), "::")

	if n, en, matched := preludeInstanceOf(expected, base); matched {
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
			pos:    variant.Pos,
			reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, variant.Type),
			code:   report.ArgumentTypeMismatch,
		})
		if payload == nil || payloadType == nil || mark.Changed() {
			return nil, nil
		}
		if !types.Equal(payloadType, variant.Type) {
			a.reportTypeMismatch(expr.Args[0].Position(), expectation{
				typ:    variant.Type,
				pos:    variant.Pos,
				reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, variant.Type),
				code:   report.ArgumentTypeMismatch,
			}, payloadType)
			return nil, nil
		}
		if typeContainsForbiddenRef(payloadType) {
			a.reportReferenceEscape(expr.Args[0].Position(), "reference type is not allowed in enum payload")
			return nil, nil
		}
		if a.isRestrictedExpr(payload) {
			a.reportRestrictedEscape(expr.Args[0].Position(), "be stored in an enum payload")
			return nil, nil
		}
		return &hir.EnumLit{
			Pos:          expr.Position(),
			Type:         n,
			VariantIndex: templateIdx,
			Payload:      payload,
		}, n
	}

	// 无匹配的期望类型时，Unit 变体无法推断类型实参。
	if base == "Option" && variantTok.Text == "None" {
		a.reporter.Report(report.NewError(
			expr.Position(), report.VariantArgCount,
			"unit variant `%s` does not take a payload", display,
		).WithHelp("write `%s` without parentheses", display))
		return nil, nil
	}
	switch base {
	case "Result":
		// Result 的错误类型或成功类型无法从单个负载推断。
		a.reporter.Report(report.NewError(
			expr.Position(), report.TypeArgumentInference,
			"cannot infer all type arguments of `%s`", display,
		).WithHelp("add an expected `Result<T, E>` type at this position"))
		return nil, nil
	case "Option":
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
		if a.isRestrictedExpr(payload) {
			a.reportRestrictedEscape(expr.Args[0].Position(), "be stored in an enum payload")
			return nil, nil
		}
		instance, _ := types.InstantiatePreludeGeneric("Option", []types.Type{payloadType})
		return &hir.EnumLit{
			Pos:          expr.Position(),
			Type:         instance,
			VariantIndex: templateIdx,
			Payload:      payload,
		}, instance
	}
	return nil, nil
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
			return enumVariantRef{}, false
		}
		variantTok = path[1]
	case 3:
		exp, ok := a.imports[path[0].Text]
		if !ok {
			a.reporter.Report(report.NewError(
				pos, report.UnknownPath,
				"unknown package alias `%s`", path[0].Text,
			))
			return enumVariantRef{}, false
		}
		decl, ok := exp.Types[path[1].Text]
		if !ok {
			diag := report.NewError(
				pathPosition(path[:2]), report.UnknownPath,
				"package `%s` has no type `%s`", exp.Path, path[1].Text,
			)
			names := mapKeys(exp.Types)
			a.addDidYouMean(diag, path[1].Text, names)
			addAvailableNames(diag, "types in this package", names)
			a.reporter.Report(diag)
			return enumVariantRef{}, false
		}
		if !decl.Pub {
			a.reporter.Report(report.NewError(
				pathPosition(path[:2]), report.PrivateItem,
				"type `%s` in package `%s` is private", path[1].Text, exp.Path,
			).WithHelp("mark the type with `pub` or use it inside its declaring package"))
			return enumVariantRef{}, false
		}
		enumType = decl.Type
		variantTok = path[2]
	default:
		return enumVariantRef{}, false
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
	}, true
}

func (a *Analyzer) analyzeEnumVariantValue(expr *ast.PathExpr, expected types.Type) (hir.Expr, types.Type) {
	if a.isPreludeEnumPath(expr.Path) {
		return a.analyzePreludeVariantValue(expr, expected)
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

func (a *Analyzer) analyzeEnumConstruction(expr *ast.CallExpr, path []token.Token, expected types.Type) (hir.Expr, types.Type) {
	if a.isPreludeEnumPath(path) {
		return a.analyzePreludeConstruction(expr, path, expected)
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
		pos:    ref.variant.Pos,
		reason: fmt.Sprintf("payload of variant `%s` has type `%s` here", display, ref.variant.Type),
		code:   report.ArgumentTypeMismatch,
	})
	if payload == nil || payloadType == nil || mark.Changed() {
		return nil, nil
	}
	if !types.Equal(payloadType, ref.variant.Type) {
		a.reportTypeMismatch(expr.Args[0].Position(), expectation{
			typ:    ref.variant.Type,
			pos:    ref.variant.Pos,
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
