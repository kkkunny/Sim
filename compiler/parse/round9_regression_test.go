package parse_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseNestedGenericNewlineLookaheadInNestedContextsBoundedTime(t *testing.T) {
	const depth = 1000
	const newlines = 1000
	nested := strings.Repeat("A::<", depth) + "i32" +
		strings.Repeat(">"+strings.Repeat("\n", newlines), depth)
	cases := []struct {
		name   string
		source string
		check  func(t *testing.T, file *ast.File)
	}{
		{
			name:   "inside function block",
			source: "fn main() {\n    let x = " + nested + "\n}\n",
			check: func(t *testing.T, file *ast.File) {
				t.Helper()
				if len(file.Decls) != 1 {
					t.Fatalf("declarations = %#v, want one function declaration", file.Decls)
				}
				fn, ok := file.Decls[0].(*ast.FnDecl)
				if !ok || fn.Name.Text != "main" {
					t.Fatalf("declaration = %#v, want fn main", file.Decls[0])
				}
				if len(fn.Body.Stmts) != 1 {
					t.Fatalf("main statements = %#v, want one let statement", fn.Body.Stmts)
				}
				if _, ok := fn.Body.Stmts[0].(*ast.LetStmt); !ok {
					t.Fatalf("statement = %T, want let", fn.Body.Stmts[0])
				}
			},
		},
		{
			name:   "inside parentheses",
			source: "type X = (" + nested + ")\n",
			check: func(t *testing.T, file *ast.File) {
				t.Helper()
				if len(file.Decls) != 1 {
					t.Fatalf("declarations = %#v, want one type declaration", file.Decls)
				}
				decl, ok := file.Decls[0].(*ast.TypeDecl)
				if !ok || decl.Name.Text != "X" {
					t.Fatalf("declaration = %#v, want type X", file.Decls[0])
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			file, diags := parseSource(tc.source)
			if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing nested generics with newline runs took %s, want <%s", elapsed, parsePerfDeadline())
			}
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			tc.check(t, file)
		})
	}
}

func TestParseNestingLimitRecoverySuppressesCascades(t *testing.T) {
	t.Run("grouped block reports only nesting-limit", func(t *testing.T) {
		source := "fn main() { let x = " + strings.Repeat("(", 600) +
			strings.Repeat("{", 600) + strings.Repeat("}", 600) + ")\n}\n"
		start := time.Now()
		_, diags := parseSource(source)
		if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
			t.Fatalf("parsing grouped deep block took %s, want <%s", elapsed, parsePerfDeadline())
		}
		if len(diags) != 1 || diags[0].Code != report.NestingLimit {
			t.Fatalf("diagnostics = %+v, want one nesting-limit", diags)
		}
	})

	t.Run("nested if branches report only nesting-limit", func(t *testing.T) {
		source := "fn main() { " + strings.Repeat("if true { 1 } else { ", 550) +
			"2" + strings.Repeat(" } }", 550) + " }\nfn after() {}\n"
		start := time.Now()
		file, diags := parseSource(source)
		if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
			t.Fatalf("parsing deeply nested if branches took %s, want <%s", elapsed, parsePerfDeadline())
		}
		if len(diags) != 1 || diags[0].Code != report.NestingLimit {
			t.Fatalf("diagnostics = %+v, want one nesting-limit", diags)
		}
		wantAfter := false
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FnDecl); ok && fn.Name.Text == "after" {
				wantAfter = true
			}
		}
		if !wantAfter {
			t.Fatalf("declarations = %#v, want recovered fn after", file.Decls)
		}
	})

	t.Run("same-line declaration keywords in overflowed expression do not cascade", func(t *testing.T) {
		source := "type X = B::<" + strings.Repeat("const ", 1100) + "1>\ntype Y = i32\n"
		file, diags := parseSource(source)
		if len(diags) != 1 || diags[0].Code != report.NestingLimit {
			t.Fatalf("diagnostics = %+v, want one nesting-limit", diags)
		}
		wantY := false
		for _, decl := range file.Decls {
			if td, ok := decl.(*ast.TypeDecl); ok && td.Name.Text == "Y" {
				wantY = true
			}
		}
		if !wantY {
			t.Fatalf("declarations = %#v, want recovered type Y", file.Decls)
		}
	})

	t.Run("statement overflow recovers following declaration", func(t *testing.T) {
		source := "fn main() {\n    let x = " + strings.Repeat("(", 1100) + "1" +
			strings.Repeat(")", 1100) + "\n    let y = 2\n}\nfn after() {}\n"
		file, diags := parseSource(source)
		if len(diags) != 1 || diags[0].Code != report.NestingLimit {
			t.Fatalf("diagnostics = %+v, want one nesting-limit", diags)
		}
		wantAfter := false
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FnDecl); ok && fn.Name.Text == "after" {
				wantAfter = true
			}
		}
		if !wantAfter {
			t.Fatalf("declarations = %#v, want recovered fn after", file.Decls)
		}
	})
}

func TestParseLongCommaListsStayIterative(t *testing.T) {
	const count = 5000
	elements := strings.TrimSuffix(strings.Repeat("1, ", count), ", ")
	cases := []struct {
		name   string
		source string
		check  func(t *testing.T, file *ast.File)
	}{
		{
			name:   "array literal",
			source: "fn main() { let x = [" + elements + "]\n}\n",
			check: func(t *testing.T, file *ast.File) {
				t.Helper()
				let := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt)
				lit, ok := let.Value.(*ast.ArrayLit)
				if !ok || len(lit.Elems) != count {
					t.Fatalf("let value = %T, want array literal with %d elements", let.Value, count)
				}
			},
		},
		{
			name:   "tuple literal",
			source: "fn main() { let x = (" + elements + ")\n}\n",
			check: func(t *testing.T, file *ast.File) {
				t.Helper()
				let := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt)
				lit, ok := let.Value.(*ast.TupleLit)
				if !ok || len(lit.Elems) != count {
					t.Fatalf("let value = %T, want tuple literal with %d elements", let.Value, count)
				}
			},
		},
		{
			name:   "call arguments",
			source: "fn main() { f(" + elements + ") }\n",
			check: func(t *testing.T, file *ast.File) {
				t.Helper()
				call := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.ExprStmt).Value.(*ast.CallExpr)
				if len(call.Args) != count {
					t.Fatalf("call arguments = %d, want %d", len(call.Args), count)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			file, diags := parseSource(tc.source)
			if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing %d-element comma list took %s, want <%s", count, elapsed, parsePerfDeadline())
			}
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			tc.check(t, file)
		})
	}
}

func TestParseTypeArgCloserNewlineRunCandidatesBoundedTime(t *testing.T) {
	const newlines = 50000
	cases := []struct {
		name   string
		source string
	}{
		{
			name: "gt candidate",
			source: "type B<T> = T\ntype X = B::<B >" +
				strings.Repeat("\n", newlines) + "fn main() {}\n",
		},
		{
			name: "shr candidate",
			source: "type B<T> = T\ntype X = B::<B::<B >>" +
				strings.Repeat("\n", newlines) + "fn main() {}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			file, diags := parseSource(tc.source)
			if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing newline run after type-arg closer candidate took %s, want <%s", elapsed, parsePerfDeadline())
			}
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			names := make([]string, 0, len(file.Decls))
			for _, decl := range file.Decls {
				names = append(names, decl.DeclName().Text)
			}
			want := []string{"B", "X", "main"}
			if len(names) != len(want) {
				t.Fatalf("declarations = %v, want %v", names, want)
			}
			for i := range want {
				if names[i] != want[i] {
					t.Fatalf("declarations = %v, want %v", names, want)
				}
			}
		})
	}
}

func TestParseTypeArgCommaListPreservesArgsAcrossNestedBacktracking(t *testing.T) {
	source := "type X = Outer::<i32, Inner::<2 > 0>, bool>\n"
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(file.Decls) != 1 {
		t.Fatalf("declarations = %#v, want one type declaration", file.Decls)
	}
	decl, ok := file.Decls[0].(*ast.TypeDecl)
	if !ok || decl.Name.Text != "X" {
		t.Fatalf("declaration = %#v, want type X", file.Decls[0])
	}
	outer, ok := decl.Underlying.(*ast.TypeName)
	if !ok || outer.Name.Text != "Outer" || len(outer.Args) != 3 {
		t.Fatalf("underlying = %#v, want Outer with three arguments", decl.Underlying)
	}
	if first, ok := outer.Args[0].(*ast.TypeName); !ok || first.Name.Text != "i32" {
		t.Fatalf("first argument = %#v, want i32", outer.Args[0])
	}
	second, ok := outer.Args[1].(*ast.TypeName)
	if !ok || second.Name.Text != "Inner" || len(second.Args) != 1 {
		t.Fatalf("second argument = %#v, want Inner with one argument", outer.Args[1])
	}
	innerArg, ok := second.Args[0].(*ast.ConstArgExpr)
	if !ok {
		t.Fatalf("inner argument = %T, want const argument", second.Args[0])
	}
	cmp, ok := innerArg.Value.(*ast.BinaryExpr)
	if !ok || cmp.Op.Kind != token.Gt {
		t.Fatalf("inner argument value = %#v, want `>` comparison", innerArg.Value)
	}
	if third, ok := outer.Args[2].(*ast.TypeName); !ok || third.Name.Text != "bool" {
		t.Fatalf("third argument = %#v, want bool", outer.Args[2])
	}
}
