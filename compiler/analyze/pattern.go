package analyze

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) bindPatternLocal(name token.Token, typ types.Type, scope *localScope) (*hir.Local, bool) {
	local := &hir.Local{
		Name:    name.Text,
		Pos:     name.Pos,
		Type:    typ,
		Mutable: false,
	}
	if existing, exists := scope.bindings[local.Name]; exists {
		diag := report.NewError(
			name.Pos, report.DuplicateLocal,
			"local variable `%s` is already defined in this scope", local.Name,
		)
		if existing.local.Pos.Source != nil {
			diag.WithLabel(existing.local.Pos, "first declaration is here")
		}
		a.reporter.Report(diag)
		existing.exempt = true
		return nil, false
	}
	b := &binding{local: local, owner: a.currentFunction}
	scope.bindings[local.Name] = b
	scope.order = append(scope.order, b)
	return local, true
}

func (a *Analyzer) analyzePattern(pattern ast.Pattern, expected types.Type, scope *localScope) (hir.Pattern, bool) {
	switch p := pattern.(type) {
	case *ast.WildcardPattern:
		return &hir.WildcardPattern{Pos: p.Position()}, true
	case *ast.IdentPattern:
		local, ok := a.bindPatternLocal(p.Name, expected, scope)
		if !ok {
			return nil, false
		}
		return &hir.BindingPattern{Pos: p.Position(), Local: local}, true
	case *ast.LiteralPattern:
		return a.analyzeLiteralPattern(p, expected)
	case *ast.TuplePattern:
		return a.analyzeTuplePattern(p, expected, scope)
	case *ast.VariantPattern:
		return a.analyzeVariantPattern(p, expected, scope)
	default:
		return nil, false
	}
}

func (a *Analyzer) analyzeLiteralPattern(pattern *ast.LiteralPattern, expected types.Type) (hir.Pattern, bool) {
	pos := pattern.Position()
	value := pattern.Value
	sign := pattern.Sign
	negative := sign.Kind == token.Minus
	mismatch := func() (hir.Pattern, bool) {
		diag := report.NewError(
			pos, report.PatternTypeMismatch,
			"literal pattern cannot match value of type `%s`", expected,
		).WithHelp("use a `_` or binding pattern for this type")
		a.reporter.Report(diag)
		return nil, false
	}
	switch value.Kind {
	case token.Integer:
		switch target := expected.(type) {
		case types.Int:
			var n uint64
			var ok bool
			if negative {
				n, ok = negativeIntegerLiteralValue(value, target)
			} else {
				n, ok = integerLiteralValue(value, target)
			}
			if !ok {
				a.reporter.Report(report.NewError(
					pos, report.IntegerLiteralOutOfRange,
					"integer literal `%s%s` does not fit in `%s`", sign.Text, value.Text, target,
				).WithHelp("choose a wider target type or adjust the literal value"))
				return nil, false
			}
			return &hir.LiteralPattern{
				Pos:  pos,
				Type: target,
				Kind: hir.PatternInt,
				Int:  n,
			}, true
		case types.Float:
			var f float64
			if value.Lit.IntOverflow {
				a.reporter.Report(report.NewError(
					pos, report.IntegerLiteralOutOfRange,
					"integer literal `%s%s` does not fit in `%s`", sign.Text, value.Text, target,
				).WithHelp("choose a wider target type or adjust the literal value"))
				return nil, false
			}
			var ok bool
			f, ok = integerToFloatLiteral(value.Lit.Int, negative, target)
			if !ok {
				a.reporter.Report(report.NewError(
					pos, report.IntegerLiteralOutOfRange,
					"integer literal `%s%s` cannot be represented exactly in `%s`", sign.Text, value.Text, target,
				).WithHelp("choose a wider or lower-precision target type, or use a floating-point literal"))
				return nil, false
			}
			return &hir.LiteralPattern{
				Pos:   pos,
				Type:  target,
				Kind:  hir.PatternFloat,
				Float: f,
			}, true
		default:
			return mismatch()
		}
	case token.Float:
		target, ok := expected.(types.Float)
		if !ok {
			return mismatch()
		}
		f, fits := floatLiteralValue(value, target)
		if !fits {
			a.reporter.Report(report.NewError(
				pos, report.FloatLiteralOutOfRange,
				"float literal `%s%s` is out of range for `%s`", sign.Text, value.Text, target,
			).WithHelp("choose a wider floating-point type or adjust the literal value"))
			return nil, false
		}
		if negative {
			f = -f
		}
		return &hir.LiteralPattern{
			Pos:   pos,
			Type:  target,
			Kind:  hir.PatternFloat,
			Float: f,
		}, true
	case token.Char:
		target, ok := expected.(types.Int)
		if !ok {
			return mismatch()
		}
		r := value.Lit.Char
		if !intValueFits(uint64(r), target) {
			a.reporter.Report(report.NewError(
				pos, report.IntegerLiteralOutOfRange,
				"character literal `%s` does not fit in `%s`", value.Text, target,
			).WithHelp("choose an integer type that can represent this character value"))
			return nil, false
		}
		return &hir.LiteralPattern{
			Pos:  pos,
			Type: target,
			Kind: hir.PatternInt,
			Int:  uint64(r),
		}, true
	case token.String:
		if _, ok := types.Underlying(expected).(types.Str); !ok {
			return mismatch()
		}
		return &hir.LiteralPattern{
			Pos:  pos,
			Type: expected,
			Kind: hir.PatternStr,
			Str:  value.Lit.Str,
		}, true
	case token.True, token.False:
		if !types.Equal(expected, types.BoolType) {
			return mismatch()
		}
		return &hir.LiteralPattern{
			Pos:  pos,
			Type: types.BoolType,
			Kind: hir.PatternBool,
			Bool: value.Kind == token.True,
		}, true
	default:
		return nil, false
	}
}

func (a *Analyzer) analyzeTuplePattern(pattern *ast.TuplePattern, expected types.Type, scope *localScope) (hir.Pattern, bool) {
	tuple, ok := expected.(*types.Tuple)
	if !ok {
		diag := report.NewError(
			pattern.Position(), report.PatternTypeMismatch,
			"tuple pattern cannot match value of type `%s`", expected,
		).WithHelp("use a pattern matching the tuple shape of `%s`", expected)
		a.reporter.Report(diag)
		return nil, false
	}
	if len(pattern.Elems) != len(tuple.Elems) {
		a.reporter.Report(report.NewError(
			pattern.Position(), report.PatternArgCount,
			"tuple pattern has %d element(s), but type `%s` has %d",
			len(pattern.Elems), expected, len(tuple.Elems),
		).WithHelp("match every tuple element exactly once"))
		return nil, false
	}
	elems := make([]hir.Pattern, len(pattern.Elems))
	for i, elem := range pattern.Elems {
		analyzed, ok := a.analyzePattern(elem, tuple.Elems[i], scope)
		if !ok {
			return nil, false
		}
		elems[i] = analyzed
	}
	return &hir.TuplePattern{Pos: pattern.Position(), Elems: elems}, true
}

func (a *Analyzer) analyzeVariantPattern(pattern *ast.VariantPattern, expected types.Type, scope *localScope) (hir.Pattern, bool) {
	if len(pattern.Path) == 1 {
		diag := report.NewError(
			pattern.Position(), report.InvalidPatternBinding,
			"enum variant pattern `%s` must use its full path", pattern.Path[0].Text,
		).WithHelp("write `Type::%s` or use a bare identifier as a binding", pattern.Path[0].Text)
		a.reporter.Report(diag)
		return nil, false
	}
	if a.isPreludeEnumPath(pattern.Path) {
		return a.analyzePreludeVariantPattern(pattern, expected, scope)
	}
	var ref enumVariantRef
	var ok bool
	if tmpl, matched := a.genericEnumTemplateForPath(pattern.Path); matched {
		if tmpl == nil {
			return nil, false
		}
		ref, ok = a.resolveGenericEnumVariantPath(tmpl, pattern.Path, expected, pattern.Position())
	} else {
		ref, ok = a.resolveEnumVariantPath(pattern.Path, pattern.Position())
	}
	if !ok {
		return nil, false
	}
	display := strings.Join(tokenTexts(pattern.Path), "::")
	if !types.Equal(expected, ref.typ) {
		diag := report.NewError(
			pattern.Position(), report.PatternTypeMismatch,
			"pattern for enum `%s` cannot match value of type `%s`", ref.typ, expected,
		).WithHelp("match a value of type `%s` or use `_`", ref.typ)
		a.reporter.Report(diag)
		return nil, false
	}
	if ref.variant.Type == nil {
		if pattern.HasArgs {
			a.reporter.Report(report.NewError(
				pattern.Position(), report.PatternArgCount,
				"unit variant `%s` pattern does not take a subpattern", display,
			).WithHelp("write `%s` without parentheses", display))
			return nil, false
		}
		return &hir.VariantPattern{
			Pos:          pattern.Position(),
			EnumType:     ref.typ,
			VariantIndex: ref.index,
		}, true
	}
	if !pattern.HasArgs {
		a.reporter.Report(report.NewError(
			pattern.Position(), report.PatternArgCount,
			"payload variant `%s` pattern requires one subpattern", display,
		).WithHelp("write `%s(pattern)`", display))
		return nil, false
	}
	if len(pattern.Args) != 1 {
		a.reporter.Report(report.NewError(
			pattern.Position(), report.PatternArgCount,
			"payload variant `%s` pattern expects one subpattern, found %d", display, len(pattern.Args),
		).WithHelp("pass exactly one subpattern; use a tuple pattern for tuple payloads"))
		return nil, false
	}
	payload, ok := a.analyzePattern(pattern.Args[0], ref.variant.Type, scope)
	if !ok {
		return nil, false
	}
	return &hir.VariantPattern{
		Pos:          pattern.Position(),
		EnumType:     ref.typ,
		VariantIndex: ref.index,
		Payload:      payload,
	}, true
}

func (a *Analyzer) analyzePreludeVariantPattern(pattern *ast.VariantPattern, expected types.Type, scope *localScope) (hir.Pattern, bool) {
	base := pattern.Path[0].Text
	variantTok := pattern.Path[1]
	idx, ok := prelude.VariantTemplate(base, variantTok.Text)
	if !ok {
		a.reportUnknownPreludeVariant(base, variantTok)
		return nil, false
	}
	display := strings.Join(tokenTexts(pattern.Path), "::")
	n, en, matched := prelude.GenericInstance(expected, base)
	if !matched {
		diag := report.NewError(
			pattern.Position(), report.PatternTypeMismatch,
			"pattern for enum `%s` cannot match value of type `%s`", base, expected,
		).WithHelp("match a value of type `%s` or use `_`", expected)
		a.reporter.Report(diag)
		return nil, false
	}
	variant := en.Variants[idx]
	if variant.Type == nil {
		if pattern.HasArgs {
			a.reporter.Report(report.NewError(
				pattern.Position(), report.PatternArgCount,
				"unit variant `%s` pattern does not take a subpattern", display,
			).WithHelp("write `%s` without parentheses", display))
			return nil, false
		}
		return &hir.VariantPattern{
			Pos:          pattern.Position(),
			EnumType:     n,
			VariantIndex: idx,
		}, true
	}
	if !pattern.HasArgs {
		a.reporter.Report(report.NewError(
			pattern.Position(), report.PatternArgCount,
			"payload variant `%s` pattern requires one subpattern", display,
		).WithHelp("write `%s(pattern)`", display))
		return nil, false
	}
	if len(pattern.Args) != 1 {
		a.reporter.Report(report.NewError(
			pattern.Position(), report.PatternArgCount,
			"payload variant `%s` pattern expects one subpattern, found %d", display, len(pattern.Args),
		).WithHelp("pass exactly one subpattern; use a tuple pattern for tuple payloads"))
		return nil, false
	}
	payload, ok := a.analyzePattern(pattern.Args[0], variant.Type, scope)
	if !ok {
		return nil, false
	}
	return &hir.VariantPattern{
		Pos:          pattern.Position(),
		EnumType:     n,
		VariantIndex: idx,
		Payload:      payload,
	}, true
}
