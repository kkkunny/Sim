package parse_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseMixedTupleTypeArgElements(t *testing.T) {
	cases := []struct {
		name        string
		source      string
		firstBorrow bool
	}{
		{
			name:        "expression then reference type",
			source:      "type Pair<A, B> = A\ntype P = Pair::<(1, &T)>\nfn main() {}",
			firstBorrow: false,
		},
		{
			name:        "reference type then expression",
			source:      "type Pair<A, B> = A\ntype P = Pair::<(&T, 1)>\nfn main() {}",
			firstBorrow: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			decl, ok := file.Decls[1].(*ast.TypeDecl)
			if !ok {
				t.Fatalf("second declaration = %T, want type alias", file.Decls[1])
			}
			underlying, ok := decl.Underlying.(*ast.TypeName)
			if !ok || underlying.Name.Text != "Pair" || len(underlying.Args) != 1 {
				t.Fatalf("underlying = %#v, want Pair with one argument", decl.Underlying)
			}
			arg := underlying.Args[0]
			if arg == nil {
				t.Fatal("mixed tuple type argument is nil")
			}
			constArg, ok := arg.(*ast.ConstArgExpr)
			if !ok {
				t.Fatalf("argument = %T, want const tuple expression", arg)
			}
			tuple, ok := constArg.Value.(*ast.TupleLit)
			if !ok || len(tuple.Elems) != 2 {
				t.Fatalf("const argument = %#v, want 2-element tuple literal", constArg.Value)
			}
			if tc.firstBorrow {
				if _, ok := tuple.Elems[0].(*ast.BorrowExpr); !ok {
					t.Fatalf("first element = %T, want borrow expression", tuple.Elems[0])
				}
				if _, ok := tuple.Elems[1].(*ast.IntegerLit); !ok {
					t.Fatalf("second element = %T, want integer literal", tuple.Elems[1])
				}
			} else {
				if _, ok := tuple.Elems[0].(*ast.IntegerLit); !ok {
					t.Fatalf("first element = %T, want integer literal", tuple.Elems[0])
				}
				if _, ok := tuple.Elems[1].(*ast.BorrowExpr); !ok {
					t.Fatalf("second element = %T, want borrow expression", tuple.Elems[1])
				}
			}

			reporter := report.NewReporter()
			analyze.AnalyzePackages([]analyze.PackageInput{{Path: "", File: file}}, reporter)
			analysisDiags := reporter.Diagnostics()
			if len(analysisDiags) == 0 {
				t.Fatal("analysis accepted mixed tuple type argument without a diagnostic")
			}
			found := false
			for _, diag := range analysisDiags {
				if diag.Code == report.InvalidTypeArguments {
					found = true
				}
			}
			if !found {
				t.Fatalf("analysis diagnostics = %+v, want invalid-type-arguments", analysisDiags)
			}
		})
	}
}

func TestParseTypeArgsDoNotConsumeEnclosingClosers(t *testing.T) {
	t.Run("call argument before comma", func(t *testing.T) {
		file, diags := parseSource("fn main() { foo(f::<i32>(1), 2) }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		call := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.ExprStmt).Value.(*ast.CallExpr)
		if callee, ok := call.Callee.(*ast.IdentExpr); !ok || callee.Name.Text != "foo" {
			t.Fatalf("callee = %#v, want foo", call.Callee)
		}
		if len(call.Args) != 2 {
			t.Fatalf("foo arguments = %#v, want 2", call.Args)
		}
		inner, ok := call.Args[0].(*ast.CallExpr)
		if !ok {
			t.Fatalf("first argument = %T, want call", call.Args[0])
		}
		if callee, ok := inner.Callee.(*ast.IdentExpr); !ok || callee.Name.Text != "f" {
			t.Fatalf("inner callee = %#v, want f", inner.Callee)
		}
		if len(inner.TypeArgs) != 1 {
			t.Fatalf("inner type arguments = %#v, want 1", inner.TypeArgs)
		}
		if typ, ok := inner.TypeArgs[0].(*ast.TypeName); !ok || typ.Name.Text != "i32" {
			t.Fatalf("inner type argument = %#v, want i32", inner.TypeArgs[0])
		}
		if len(inner.Args) != 1 {
			t.Fatalf("inner call arguments = %#v, want 1", inner.Args)
		}
		if lit, ok := inner.Args[0].(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
			t.Fatalf("inner call argument = %#v, want 1", inner.Args[0])
		}
		if lit, ok := call.Args[1].(*ast.IntegerLit); !ok || lit.Value.Text != "2" {
			t.Fatalf("second argument = %#v, want 2", call.Args[1])
		}
	})

	t.Run("space before call arguments", func(t *testing.T) {
		file, diags := parseSource("fn main() { let x: i32 = f::<i32> (1) }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		call, ok := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value.(*ast.CallExpr)
		if !ok {
			t.Fatalf("value = %T, want call", file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value)
		}
		if callee, ok := call.Callee.(*ast.IdentExpr); !ok || callee.Name.Text != "f" {
			t.Fatalf("callee = %#v, want f", call.Callee)
		}
		if len(call.TypeArgs) != 1 || len(call.Args) != 1 {
			t.Fatalf("call = %#v, want one type argument and one call argument", call)
		}
	})

	t.Run("nested generic before call arguments", func(t *testing.T) {
		file, diags := parseSource("fn main() { let x: i32 = f::<Bar::<i32>>(1) }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		call := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value.(*ast.CallExpr)
		if len(call.TypeArgs) != 1 {
			t.Fatalf("type arguments = %#v, want 1", call.TypeArgs)
		}
		bar, ok := call.TypeArgs[0].(*ast.TypeName)
		if !ok || bar.Name.Text != "Bar" || len(bar.Args) != 1 {
			t.Fatalf("type argument = %#v, want Bar<i32>", call.TypeArgs[0])
		}
		if inner, ok := bar.Args[0].(*ast.TypeName); !ok || inner.Name.Text != "i32" {
			t.Fatalf("nested type argument = %#v, want i32", bar.Args[0])
		}
		if len(call.Args) != 1 {
			t.Fatalf("call arguments = %#v, want 1", call.Args)
		}
	})

	t.Run("array element before comma", func(t *testing.T) {
		file, diags := parseSource("fn main() { let x = [f::<i32>(), 2] }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		array, ok := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value.(*ast.ArrayLit)
		if !ok || len(array.Elems) != 2 {
			t.Fatalf("value = %#v, want 2-element array", file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value)
		}
		call, ok := array.Elems[0].(*ast.CallExpr)
		if !ok || len(call.TypeArgs) != 1 || len(call.Args) != 0 {
			t.Fatalf("first element = %#v, want zero-argument generic call", array.Elems[0])
		}
		if lit, ok := array.Elems[1].(*ast.IntegerLit); !ok || lit.Value.Text != "2" {
			t.Fatalf("second element = %#v, want 2", array.Elems[1])
		}
	})

	t.Run("tuple element before comma", func(t *testing.T) {
		file, diags := parseSource("fn main() { let x = (f::<i32>() + 1 && true, 2) }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		tuple, ok := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value.(*ast.TupleLit)
		if !ok || len(tuple.Elems) != 2 {
			t.Fatalf("value = %#v, want 2-element tuple", file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value)
		}
		and, ok := tuple.Elems[0].(*ast.BinaryExpr)
		if !ok || and.Op.Kind != token.AndAnd {
			t.Fatalf("first element = %#v, want logical and", tuple.Elems[0])
		}
		add, ok := and.Left.(*ast.BinaryExpr)
		if !ok || add.Op.Kind != token.Plus {
			t.Fatalf("logical-and left = %#v, want addition", and.Left)
		}
		call, ok := add.Left.(*ast.CallExpr)
		if !ok || len(call.TypeArgs) != 1 || len(call.Args) != 0 {
			t.Fatalf("addition left = %#v, want zero-argument generic call", add.Left)
		}
		if lit, ok := tuple.Elems[1].(*ast.IntegerLit); !ok || lit.Value.Text != "2" {
			t.Fatalf("second element = %#v, want 2", tuple.Elems[1])
		}
	})

	t.Run("nested generic call in const argument", func(t *testing.T) {
		file, diags := parseSource("type X = Buffer::<size::<i32>()>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if underlying.Name.Text != "Buffer" || len(underlying.Args) != 1 {
			t.Fatalf("underlying = %#v, want Buffer with one argument", underlying)
		}
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		call, ok := constArg.Value.(*ast.CallExpr)
		if !ok || len(call.TypeArgs) != 1 || len(call.Args) != 0 {
			t.Fatalf("const argument = %#v, want generic call size::<i32>()", constArg.Value)
		}
		if callee, ok := call.Callee.(*ast.IdentExpr); !ok || callee.Name.Text != "size" {
			t.Fatalf("callee = %#v, want size", call.Callee)
		}
	})

	t.Run("cast with nested generic type before addition", func(t *testing.T) {
		file, diags := parseSource("type X = Buffer::<x as Wrapper::<i32> + 1>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		add, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || add.Op.Kind != token.Plus {
			t.Fatalf("const argument = %#v, want addition", constArg.Value)
		}
		cast, ok := add.Left.(*ast.CastExpr)
		if !ok {
			t.Fatalf("addition left = %T, want cast", add.Left)
		}
		wrapper, ok := cast.Type.(*ast.TypeName)
		if !ok || wrapper.Name.Text != "Wrapper" || len(wrapper.Args) != 1 {
			t.Fatalf("cast type = %#v, want Wrapper<i32>", cast.Type)
		}
	})

	t.Run("nested comparison and generic call arguments", func(t *testing.T) {
		for _, source := range []string{
			"fn main() { foo::<Inner::<2 > 0>, i32>(1) }",
			"type X = Outer::<size::<i32>(), Inner::<2 > 0>>",
			"type X = Outer::<Buffer::<N > (1)>>",
			"type X = Buffer::<f::<i32>() > 0>",
		} {
			if _, diags := parseSource(source); len(diags) != 0 {
				t.Fatalf("%q: unexpected diagnostics: %+v", source, diags)
			}
		}
	})
}

func TestParseDeepNestedConstTypeArgsIsFast(t *testing.T) {
	const depth = 40
	var b strings.Builder
	b.WriteString("type T = Z::<")
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, "1 + A%d::<", i)
	}
	b.WriteString("1")
	for i := 0; i < depth+1; i++ {
		b.WriteString(">")
	}
	start := time.Now()
	_, diags := parseSource(b.String())
	elapsed := time.Since(start)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing depth-%d nested const type arguments took %s, want <%s", depth, elapsed, parsePerfDeadline())
	}
}

func TestParseComparisonConstArgRHSStartsExpressions(t *testing.T) {
	cases := []struct {
		name   string
		source string
		check  func(t *testing.T, right ast.Expr)
	}{
		{
			name:   "block",
			source: "type X = Buffer::<1 > { 0 }>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.BlockExpr); !ok {
					t.Fatalf("right operand = %T, want block expression", right)
				}
			},
		},
		{
			name:   "borrow",
			source: "type X = Buffer::<1 > &a>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.BorrowExpr); !ok {
					t.Fatalf("right operand = %T, want borrow expression", right)
				}
			},
		},
		{
			name:   "array",
			source: "type X = Buffer::<1 > [0]>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.ArrayLit); !ok {
					t.Fatalf("right operand = %T, want array literal", right)
				}
			},
		},
		{
			name:   "match",
			source: "type X = Buffer::<1 > match 0 { _ => 1 }>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.MatchExpr); !ok {
					t.Fatalf("right operand = %T, want match expression", right)
				}
			},
		},
		{
			name:   "for",
			source: "type X = Buffer::<1 > for {}>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.ForExpr); !ok {
					t.Fatalf("right operand = %T, want for expression", right)
				}
			},
		},
		{
			name:   "fn",
			source: "type X = Buffer::<1 > fn() {}>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.FnExpr); !ok {
					t.Fatalf("right operand = %T, want function expression", right)
				}
			},
		},
		{
			name:   "type value",
			source: "type X = Buffer::<1 > type>",
			check: func(t *testing.T, right ast.Expr) {
				ident, ok := right.(*ast.IdentExpr)
				if !ok || ident.Name.Kind != token.Type {
					t.Fatalf("right operand = %#v, want type value identifier", right)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
			if underlying.Name.Text != "Buffer" || len(underlying.Args) != 1 {
				t.Fatalf("underlying = %#v, want Buffer with one argument", underlying)
			}
			constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
			if !ok {
				t.Fatalf("argument = %T, want const argument", underlying.Args[0])
			}
			cmp, ok := constArg.Value.(*ast.BinaryExpr)
			if !ok || cmp.Op.Kind != token.Gt {
				t.Fatalf("const argument = %#v, want `>` comparison", constArg.Value)
			}
			if lit, ok := cmp.Left.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
				t.Fatalf("comparison left = %#v, want integer 1", cmp.Left)
			}
			tc.check(t, cmp.Right)
		})
	}
}

func TestParseGreedyConstArgSurfacesChainedComparisonDiagnostic(t *testing.T) {
	check := func(t *testing.T, source string) {
		t.Helper()
		_, diags := parseSource(source)
		if len(diags) != 1 || diags[0].Code != report.ChainedComparison {
			t.Fatalf("%q: diagnostics = %+v, want one chained-comparison", source, diags)
		}
		want := strings.Index(source, "> 1")
		if want < 0 {
			t.Fatalf("%q: test source has no second comparison operator", source)
		}
		if diags[0].Position.Begin != want || diags[0].Position.End != want+1 {
			t.Fatalf("%q: diagnostic span = %d:%d, want %d:%d",
				source, diags[0].Position.Begin, diags[0].Position.End, want, want+1)
		}
	}

	check(t, "type X = Buffer::<N > 0 > 1>")
	check(t, "type X = Buffer::<(N > 0 > 1)>")
	check(t, "type X = Outer::<Buffer::<N > 0 > 1>>")

	fallbackCases := []string{
		"fn main() { let x: i32 = f::<i32>(1) > 2 }",
		"fn main() { foo(f::<i32>(1) > 2, 3) }",
		"type X = Outer::<Buffer::<N > (1)>>",
	}
	for _, source := range fallbackCases {
		if _, diags := parseSource(source); len(diags) != 0 {
			t.Fatalf("%q: unexpected diagnostics: %+v", source, diags)
		}
	}
}

func TestParseSpeculativeTypeArgsRestoreState(t *testing.T) {
	source := "fn main() { foo(f::<i32>(1), 2) }\nfn broken( {"
	_, diags := parseSource(source)
	if len(diags) == 0 {
		t.Fatal("expected diagnostics for broken declaration")
	}
	line := strings.Index(source, "fn broken")
	for _, diag := range diags {
		if diag.Position.Begin < line {
			t.Fatalf("stale diagnostic from speculative parse before broken declaration: %+v", diag)
		}
		if diag.Code != report.ExpectedToken {
			t.Fatalf("diagnostic = %+v, want expected-token", diag)
		}
	}
}
