package analyze

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

// expectation 描述表达式期望类型及其来源，用于生成带标签的类型错误
type expectation struct {
	typ    types.Type
	pos    reader.Position
	reason string
	code   report.Code
}

func (a *Analyzer) reportTypeMismatch(pos reader.Position, expected expectation, actual types.Type) {
	code := expected.code
	if code == "" {
		code = report.TypeMismatch
	}
	diag := report.NewError(
		pos, code,
		"expected type `%s`, found `%s`", expected.typ, actual,
	)
	if expected.pos.Source != nil && expected.reason != "" {
		diag.WithLabel(expected.pos, "%s", expected.reason)
	}
	if help := typeMismatchHelp(expected.typ, actual); help != "" {
		diag.WithHelp("%s", help)
	}
	a.reporter.Report(diag)
}

func typeMismatchHelp(expected, actual types.Type) string {
	expectedBase := types.Underlying(expected)
	actualBase := types.Underlying(actual)
	if isNumericType(expectedBase) && isNumericType(actualBase) {
		return "use an explicit `as` cast to convert between numeric types"
	}
	if _, ok := expectedBase.(types.Bool); ok {
		return "use a boolean expression or comparison"
	}
	if _, ok := expectedBase.(types.Unit); ok {
		return "this context expects no value; remove the trailing expression or turn it into a statement"
	}
	if _, ok := actualBase.(types.Bool); ok {
		return "there is no implicit conversion from `bool`"
	}
	return ""
}

var builtinTypeNames = append([]string{
	"bool", "i8", "i16", "i32", "i64",
	"u8", "u16", "u32", "u64", "usize", "isize",
	"f32", "f64", "str", "unit",
}, prelude.BuiltinTypeNames()...)

func (a *Analyzer) addDidYouMean(d *report.Diagnostic, name string, candidates []string) {
	if suggestion, ok := closestName(name, candidates); ok {
		d.WithHelp("did you mean `%s`?", suggestion)
	}
}

func addAvailableNames(d *report.Diagnostic, label string, names []string) {
	formatted := formatNames(names, 8)
	if formatted == "" {
		return
	}
	d.WithNote("available %s: %s", label, formatted)
}

func mapKeys[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	return names
}

func formatNames(names []string, limit int) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	seen := make([]string, 0, len(sorted))
	for _, name := range sorted {
		if name == "" || (len(seen) > 0 && seen[len(seen)-1] == name) {
			continue
		}
		seen = append(seen, name)
	}
	if len(seen) > limit {
		seen = seen[:limit]
		quoted := make([]string, len(seen))
		for i, name := range seen {
			quoted[i] = "`" + name + "`"
		}
		return strings.Join(quoted, ", ") + ", ..."
	}
	quoted := make([]string, len(seen))
	for i, name := range seen {
		quoted[i] = "`" + name + "`"
	}
	return strings.Join(quoted, ", ")
}

func closestName(name string, candidates []string) (string, bool) {
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)
	limit := utf8.RuneCountInString(name) / 2
	if limit < 1 {
		limit = 1
	}
	if limit > 2 {
		limit = 2
	}
	best := ""
	bestDist := limit + 1
	for _, candidate := range sorted {
		if candidate == "" || candidate == name {
			continue
		}
		dist := editDistance(name, candidate)
		if dist > limit {
			continue
		}
		if dist < bestDist || (dist == bestDist && candidate < best) {
			best = candidate
			bestDist = dist
		}
	}
	return best, best != ""
}

func editDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

func (s *localScope) names() []string {
	var names []string
	seen := make(map[string]bool)
	for scope := s; scope != nil; scope = scope.parent {
		for name := range scope.bindings {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

func (a *Analyzer) identifierCandidates() []string {
	var names []string
	if a.scope != nil {
		names = append(names, a.scope.names()...)
	}
	names = append(names, mapKeys(a.consts)...)
	names = append(names, mapKeys(a.globConsts)...)
	names = append(names, mapKeys(a.globals)...)
	names = append(names, mapKeys(a.globGlobals)...)
	return names
}

func (a *Analyzer) functionCandidates() []string {
	names := mapKeys(a.functions)
	names = append(names, mapKeys(a.globFunctions)...)
	return names
}

func (a *Analyzer) typeCandidates() []string {
	names := append([]string(nil), builtinTypeNames...)
	names = append(names, mapKeys(a.typeSymbols)...)
	names = append(names, mapKeys(a.globTypes)...)
	return names
}

func (a *Analyzer) packageCandidates() []string {
	var names []string
	for alias := range a.imports {
		names = append(names, alias)
	}
	for path := range a.projectPackages {
		if path == "" {
			continue
		}
		names = append(names, strings.ReplaceAll(path, "/", "::"))
	}
	return names
}

func (a *Analyzer) structFieldCandidates(st *types.Struct) []string {
	names := make([]string, 0, len(st.Fields))
	for _, field := range st.Fields {
		if field.Pub || st.PackagePath == a.packagePath {
			names = append(names, field.Name)
		}
	}
	return names
}

func functionDisplayName(fn *hir.Function) string {
	if fn.DisplayName != "" {
		return fn.DisplayName
	}
	return fn.Name
}

func functionSignature(fn *hir.Function, displayName string) string {
	params := make([]string, len(fn.Params))
	for i, param := range fn.Params {
		prefix := ""
		if param.Local.Mutable {
			prefix = "mut "
		}
		params[i] = fmt.Sprintf("%s%s: %s", prefix, param.Local.Name, param.Local.Type)
	}
	result := ""
	if fn.ExplicitResult && fn.Result != nil {
		result = " -> " + fn.Result.String()
	}
	return fmt.Sprintf("fn %s(%s)%s", displayName, strings.Join(params, ", "), result)
}
