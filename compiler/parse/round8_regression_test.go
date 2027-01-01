package parse_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseRecursionDepthLimits(t *testing.T) {
	type recursionCase struct {
		name       string
		source     func(depth int) string
		validDepth int
		errorDepth int
		checkValid func(ast.TypeExpr) bool
	}
	prefix := "type B<T> = T\ntype X = B::<"
	typeAlias := func(arg string) string { return prefix + arg + ">\n" }
	cases := []recursionCase{
		{
			name: "reference then nested parens",
			source: func(depth int) string {
				return typeAlias("&" + strings.Repeat("(", depth) + "i32" + strings.Repeat(")", depth))
			},
			validDepth: 1021,
			errorDepth: 1022,
			checkValid: func(arg ast.TypeExpr) bool {
				ref, ok := arg.(*ast.RefType)
				if !ok {
					return false
				}
				elem, ok := ref.Elem.(*ast.TypeName)
				return ok && elem.Name.Text == "i32"
			},
		},
		{
			name: "repeated reference tokens",
			source: func(depth int) string {
				return typeAlias(strings.Repeat("& ", depth) + "i32")
			},
			validDepth: 1022,
			errorDepth: 1023,
			checkValid: func(arg ast.TypeExpr) bool {
				ref, ok := arg.(*ast.RefType)
				return ok && ref.Elem != nil
			},
		},
		{
			name: "nested array types",
			source: func(depth int) string {
				return typeAlias(strings.Repeat("[2]", depth) + "i32")
			},
			validDepth: 1022,
			errorDepth: 1023,
			checkValid: func(arg ast.TypeExpr) bool {
				array, ok := arg.(*ast.ArrayType)
				return ok && array.Elem != nil
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source(tc.validDepth))
			if len(diags) != 0 {
				t.Fatalf("valid depth %d: unexpected diagnostics: %+v", tc.validDepth, diags)
			}
			if len(file.Decls) != 2 {
				t.Fatalf("valid depth %d: declarations = %#v, want type B and type X", tc.validDepth, file.Decls)
			}
			decl, ok := file.Decls[1].(*ast.TypeDecl)
			if !ok || decl.Name.Text != "X" {
				t.Fatalf("valid depth %d: second declaration = %#v, want type X", tc.validDepth, file.Decls[1])
			}
			outer, ok := decl.Underlying.(*ast.TypeName)
			if !ok || outer.Name.Text != "B" || len(outer.Args) != 1 {
				t.Fatalf("valid depth %d: underlying = %#v, want B with one argument", tc.validDepth, decl.Underlying)
			}
			if !tc.checkValid(outer.Args[0]) {
				t.Fatalf("valid depth %d: argument = %T (%#v), want expected recursive type", tc.validDepth, outer.Args[0], outer.Args[0])
			}

			file, diags = parseSource(tc.source(tc.errorDepth))
			if len(diags) != 1 || diags[0].Code != report.NestingLimit {
				t.Fatalf("error depth %d: diagnostics = %+v, want one nesting-limit", tc.errorDepth, diags)
			}
			if !strings.Contains(diags[0].Message, "limit") {
				t.Fatalf("error depth %d: diagnostic = %+v, want limit message", tc.errorDepth, diags[0])
			}
			if len(file.Decls) != 1 {
				t.Fatalf("error depth %d: declarations = %#v, want only the valid type B declaration", tc.errorDepth, file.Decls)
			}
		})
	}

	t.Run("over-limit exact issue forms and stack safety", func(t *testing.T) {
		const deep = 5000
		cases := []struct {
			name   string
			source string
		}{
			{
				name:   "reference then nested parens over limit",
				source: "type B<T> = T\ntype X = B::<&" + strings.Repeat("(", deep) + "i32" + strings.Repeat(")", deep) + ">\n",
			},
			{
				name:   "contiguous ampersands over limit",
				source: "type B<T> = T\ntype X = B::<" + strings.Repeat("&", deep) + "i32>\n",
			},
			{
				name:   "nested arrays over limit",
				source: "type B<T> = T\ntype X = B::<" + strings.Repeat("[2]", deep) + "i32>\n",
			},
			{
				name:   "expression grouping over limit",
				source: "fn main() {\n    let x = " + strings.Repeat("(", deep) + "1" + strings.Repeat(")", deep) + "\n}\n",
			},
			{
				name:   "unary recursion over limit",
				source: "fn main() {\n    let x = " + strings.Repeat("!", deep) + "true\n}\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				start := time.Now()
				_, diags := parseSource(tc.source)
				if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
					t.Fatalf("parsing over-limit recursion took %s, want <%s", elapsed, parsePerfDeadline())
				}
				if len(diags) != 1 || diags[0].Code != report.NestingLimit {
					t.Fatalf("diagnostics = %+v, want one nesting-limit", diags)
				}
			})
		}

		// A valid deeper-looking input still parses without hitting the shared limit.
		valid := "type B<T> = T\ntype X = B::<" + strings.Repeat("&", 1000) + "i32>\n"
		file, diags := parseSource(valid)
		if len(diags) != 0 {
			t.Fatalf("valid contiguous references: unexpected diagnostics: %+v", diags)
		}
		if len(file.Decls) != 2 {
			t.Fatalf("valid contiguous references: declarations = %#v, want type B and type X", file.Decls)
		}
		outer, ok := file.Decls[1].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if !ok || outer.Name.Text != "B" || len(outer.Args) != 1 {
			t.Fatalf("valid contiguous references: underlying = %#v, want B with one argument", file.Decls[1].(*ast.TypeDecl).Underlying)
		}
		if _, ok := outer.Args[0].(*ast.RefType); !ok {
			t.Fatalf("valid contiguous references: argument = %T, want reference type", outer.Args[0])
		}
	})
}

func TestParseTypeArgLookaheadBlankLinesBoundedTime(t *testing.T) {
	cases := []struct {
		name       string
		source     string
		wantDiags  int
		wantCode   report.Code
		wantParses bool
	}{
		{
			name:       "blank lines before closer are valid",
			source:     "type X = A::<B::<i32>" + strings.Repeat("\n", 50000) + ">\n",
			wantDiags:  0,
			wantParses: true,
		},
		{
			name:      "blank lines before EOF fail once",
			source:    "type X = A::<B::<i32>" + strings.Repeat("\n", 100000) + "\n",
			wantDiags: 1,
			wantCode:  report.ExpectedToken,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			file, diags := parseSource(tc.source)
			if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing %d-token newline run took %s, want <%s", len(tc.source), elapsed, parsePerfDeadline())
			}
			if len(diags) != tc.wantDiags {
				t.Fatalf("diagnostics = %+v, want %d", diags, tc.wantDiags)
			}
			if tc.wantParses {
				if len(file.Decls) != 1 {
					t.Fatalf("declarations = %#v, want one type declaration", file.Decls)
				}
				decl, ok := file.Decls[0].(*ast.TypeDecl)
				if !ok || decl.Name.Text != "X" {
					t.Fatalf("declaration = %#v, want type X", file.Decls[0])
				}
			} else if tc.wantCode != "" && diags[0].Code != tc.wantCode {
				t.Fatalf("diagnostic = %+v, want code %s", diags[0], tc.wantCode)
			}
		})
	}
}

func TestParseQuestionNewlineBeforePrefixOperatorStartsStatement(t *testing.T) {
	file, diags := parseSource("fn main() {\n    let x: bool = opt?\n    !x\n}\n")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	fn, ok := file.Decls[0].(*ast.FnDecl)
	if !ok || len(fn.Body.Stmts) != 2 {
		t.Fatalf("statements = %#v, want let statement plus `!x` statement", file.Decls[0])
	}
	let, ok := fn.Body.Stmts[0].(*ast.LetStmt)
	if !ok {
		t.Fatalf("first statement = %T, want let", fn.Body.Stmts[0])
	}
	if _, ok := let.Value.(*ast.TryExpr); !ok {
		t.Fatalf("let value = %T, want try expression", let.Value)
	}
	stmt, ok := fn.Body.Stmts[1].(*ast.ExprStmt)
	if !ok {
		t.Fatalf("second statement = %T, want expression statement", fn.Body.Stmts[1])
	}
	unary, ok := stmt.Value.(*ast.UnaryExpr)
	if !ok || unary.Op.Kind != token.Bang {
		t.Fatalf("second statement value = %#v, want unary `!`", stmt.Value)
	}
}

func TestParseLongMalformedGenericInTraitBound(t *testing.T) {
	source := "trait Tr<T> {}\ntype C<T: Tr::<" + strings.Repeat("& ", 3000) + "i32>> = T\n"
	start := time.Now()
	_, diags := parseSource(source)
	if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing long malformed bound generic took %s, want <%s", elapsed, parsePerfDeadline())
	}
	if len(diags) == 0 {
		t.Fatal("expected a diagnostic for over-limit bound generic arguments")
	}
	for _, diag := range diags {
		if diag.Code == report.NestingLimit {
			return
		}
	}
	t.Fatalf("diagnostics = %+v, want nesting-limit", diags)
}

func TestParseNestedGenericNewlineLookaheadBoundedTime(t *testing.T) {
	const depth = 1000
	const newlines = 1000
	source := "type X = " + strings.Repeat("A::<", depth) + "i32" +
		strings.Repeat(">"+strings.Repeat("\n", newlines), depth) + "\n"
	start := time.Now()
	file, diags := parseSource(source)
	if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing %d nested generics with %d-token newline runs took %s, want <%s", depth, newlines, elapsed, parsePerfDeadline())
	}
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(file.Decls) != 1 {
		t.Fatalf("declarations = %#v, want one type declaration", file.Decls)
	}
	if decl, ok := file.Decls[0].(*ast.TypeDecl); !ok || decl.Name.Text != "X" {
		t.Fatalf("declaration = %#v, want type X", file.Decls[0])
	}
}

func TestParseOverLimitStructuredRecursionBounded(t *testing.T) {
	const deep = 5000
	nestedPattern := "_"
	for i := 0; i < deep; i++ {
		nestedPattern = "(" + nestedPattern + ", _)"
	}
	var commaArgs strings.Builder
	commaArgs.WriteString("type T = A::<")
	for i := 0; i < 20000; i++ {
		if i > 0 {
			commaArgs.WriteString(", ")
		}
		commaArgs.WriteString("i32")
	}
	commaArgs.WriteString(">\n")
	cases := []struct {
		name     string
		source   string
		wantCode report.Code
	}{
		{
			name:     "nested blocks",
			source:   "fn main(){" + strings.Repeat("{", deep) + strings.Repeat("}", deep) + "}",
			wantCode: report.NestingLimit,
		},
		{
			name:     "nested tuple patterns",
			source:   "fn main() { match 1 { " + nestedPattern + " => 0 } }",
			wantCode: report.NestingLimit,
		},
		{
			name:     "else if chain",
			source:   "fn main() { if true {}" + strings.Repeat(" else if true {}", deep) + " }",
			wantCode: report.NestingLimit,
		},
		{
			name:     "long comma separated type arguments",
			source:   commaArgs.String(),
			wantCode: report.InvalidTypeArguments,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wantMessage string
			for run := 0; run < 2; run++ {
				start := time.Now()
				_, diags := parseSource(tc.source)
				if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
					t.Fatalf("run %d parsing over-limit recursion took %s, want <%s", run, elapsed, parsePerfDeadline())
				}
				if len(diags) != 1 || diags[0].Code != tc.wantCode {
					t.Fatalf("run %d diagnostics = %+v, want one %s", run, diags, tc.wantCode)
				}
				if !strings.Contains(diags[0].Message, "limit") {
					t.Fatalf("run %d diagnostic = %+v, want limit message", run, diags[0])
				}
				if run == 0 {
					wantMessage = diags[0].Message
					continue
				}
				if diags[0].Message != wantMessage {
					t.Fatalf("run %d diagnostic message = %q, want deterministic %q", run, diags[0].Message, wantMessage)
				}
			}
		})
	}
}
