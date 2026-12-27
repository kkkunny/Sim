package analyze

import (
	"sort"
	"strconv"
	"strings"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func matchCoverage(typ types.Type, arms []*hir.MatchArm) (string, bool) {
	rows := make([][]hir.Pattern, len(arms))
	for i, arm := range arms {
		rows[i] = []hir.Pattern{arm.Pattern}
	}
	witness, missing := missingPatterns(rows, []types.Type{typ})
	if !missing {
		return "", true
	}
	return formatPatternWitness(witness), false
}

func formatPatternWitness(w []string) string {
	if len(w) == 0 {
		return "_"
	}
	return w[0]
}

func isWildcardPattern(p hir.Pattern) bool {
	switch p.(type) {
	case nil, *hir.WildcardPattern, *hir.BindingPattern:
		return true
	default:
		return false
	}
}

type patternCtor struct {
	arity      int
	fieldTypes []types.Type
	render     func([]string) string
	match      func(hir.Pattern) []hir.Pattern
}

func missingPatterns(rows [][]hir.Pattern, columnTypes []types.Type) ([]string, bool) {
	if len(columnTypes) == 0 {
		if len(rows) == 0 {
			return nil, true
		}
		return nil, false
	}
	headType := columnTypes[0]
	tailTypes := columnTypes[1:]
	ctors := patternConstructors(headType, rows)
	if len(ctors) == 0 {
		// 空 enum 没有任何取值，因此无需模式覆盖。
		return nil, false
	}
	for _, ctor := range ctors {
		specialized := specializePatternRows(rows, ctor)
		specTypes := make([]types.Type, 0, ctor.arity+len(tailTypes))
		specTypes = append(specTypes, ctor.fieldTypes...)
		specTypes = append(specTypes, tailTypes...)
		witness, missing := missingPatterns(specialized, specTypes)
		if !missing {
			continue
		}
		fields := witness[:ctor.arity]
		tail := witness[ctor.arity:]
		result := make([]string, 0, len(columnTypes))
		result = append(result, ctor.render(fields))
		result = append(result, tail...)
		return result, true
	}
	return nil, false
}

func specializePatternRows(rows [][]hir.Pattern, ctor patternCtor) [][]hir.Pattern {
	result := make([][]hir.Pattern, 0, len(rows))
	for _, row := range rows {
		head := row[0]
		tail := row[1:]
		if isWildcardPattern(head) {
			specialized := make([]hir.Pattern, 0, ctor.arity+len(tail))
			for i := 0; i < ctor.arity; i++ {
				specialized = append(specialized, nil)
			}
			specialized = append(specialized, tail...)
			result = append(result, specialized)
			continue
		}
		fields := ctor.match(head)
		if fields == nil {
			continue
		}
		specialized := make([]hir.Pattern, 0, ctor.arity+len(tail))
		specialized = append(specialized, fields...)
		specialized = append(specialized, tail...)
		result = append(result, specialized)
	}
	return result
}

func patternConstructors(typ types.Type, rows [][]hir.Pattern) []patternCtor {
	if enumNominal, en, ok := types.AsEnum(typ); ok {
		enumName := typ.String()
		if enumNominal != nil {
			enumName = enumNominal.Name
		}
		ctors := make([]patternCtor, 0, len(en.Variants))
		for i, variant := range en.Variants {
			index := i
			arity := 0
			var fieldTypes []types.Type
			if variant.Type != nil {
				arity = 1
				fieldTypes = []types.Type{variant.Type}
			}
			display := enumName + "::" + variant.Name
			ctor := patternCtor{
				arity:      arity,
				fieldTypes: fieldTypes,
				match: func(p hir.Pattern) []hir.Pattern {
					vp, ok := p.(*hir.VariantPattern)
					if !ok || vp.VariantIndex != index {
						return nil
					}
					if arity == 0 {
						return []hir.Pattern{}
					}
					return []hir.Pattern{vp.Payload}
				},
			}
			if arity == 0 {
				ctor.render = func([]string) string { return display }
			} else {
				ctor.render = func(fields []string) string {
					return display + "(" + strings.Join(fields, ", ") + ")"
				}
			}
			ctors = append(ctors, ctor)
		}
		return ctors
	}
	if tuple, ok := typ.(*types.Tuple); ok {
		arity := len(tuple.Elems)
		ctor := patternCtor{
			arity:      arity,
			fieldTypes: tuple.Elems,
			match: func(p hir.Pattern) []hir.Pattern {
				tp, ok := p.(*hir.TuplePattern)
				if !ok || len(tp.Elems) != arity {
					return nil
				}
				if arity == 0 {
					return []hir.Pattern{}
				}
				return tp.Elems
			},
		}
		if arity == 0 {
			ctor.render = func([]string) string { return "()" }
		} else {
			ctor.render = func(fields []string) string {
				return "(" + strings.Join(fields, ", ") + ")"
			}
		}
		return []patternCtor{ctor}
	}
	if types.Equal(typ, types.BoolType) {
		return []patternCtor{
			boolPatternCtor(true),
			boolPatternCtor(false),
		}
	}
	return scalarPatternConstructors(rows)
}

func boolPatternCtor(value bool) patternCtor {
	display := "false"
	if value {
		display = "true"
	}
	return patternCtor{
		arity: 0,
		render: func([]string) string {
			return display
		},
		match: func(p hir.Pattern) []hir.Pattern {
			lp, ok := p.(*hir.LiteralPattern)
			if !ok || lp.Kind != hir.PatternBool || lp.Bool != value {
				return nil
			}
			return []hir.Pattern{}
		},
	}
}

func scalarLiteralKey(lp *hir.LiteralPattern) string {
	switch lp.Kind {
	case hir.PatternInt:
		return "int:" + strconv.FormatUint(lp.Int, 10)
	case hir.PatternFloat:
		return "float:" + strconv.FormatFloat(lp.Float, 'g', -1, 64)
	case hir.PatternStr:
		return "str:" + strconv.Quote(lp.Str)
	case hir.PatternBool:
		if lp.Bool {
			return "bool:true"
		}
		return "bool:false"
	default:
		return ""
	}
}

func scalarLiteralDisplay(lp *hir.LiteralPattern) string {
	switch lp.Kind {
	case hir.PatternStr:
		return strconv.Quote(lp.Str)
	case hir.PatternFloat:
		return strconv.FormatFloat(lp.Float, 'g', -1, 64)
	case hir.PatternBool:
		if lp.Bool {
			return "true"
		}
		return "false"
	default:
		return strconv.FormatUint(lp.Int, 10)
	}
}

func scalarPatternConstructors(rows [][]hir.Pattern) []patternCtor {
	byKey := make(map[string]*hir.LiteralPattern)
	for _, row := range rows {
		lp, ok := row[0].(*hir.LiteralPattern)
		if !ok || lp.Kind == hir.PatternBool {
			continue
		}
		key := scalarLiteralKey(lp)
		if _, exists := byKey[key]; !exists {
			byKey[key] = lp
		}
	}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ctors := make([]patternCtor, 0, len(keys)+1)
	for _, key := range keys {
		literal := byKey[key]
		display := scalarLiteralDisplay(literal)
		ctor := patternCtor{
			arity: 0,
			render: func([]string) string {
				return display
			},
			match: func(p hir.Pattern) []hir.Pattern {
				lp, ok := p.(*hir.LiteralPattern)
				if !ok || scalarLiteralKey(lp) != key {
					return nil
				}
				return []hir.Pattern{}
			},
		}
		ctors = append(ctors, ctor)
	}
	ctors = append(ctors, patternCtor{
		arity: 0,
		render: func([]string) string {
			return "_"
		},
		match: func(hir.Pattern) []hir.Pattern {
			return nil
		},
	})
	return ctors
}
