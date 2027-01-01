package parse_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseNestedGenericLongSuffixLookaheadBoundedTime(t *testing.T) {
	const depth = 400
	const segments = 1000
	var b strings.Builder
	b.WriteString("type X = ")
	for i := 0; i < depth; i++ {
		b.WriteString("A::<")
	}
	b.WriteString("i32")
	for i := 0; i < depth; i++ {
		b.WriteString(", ")
		for j := 0; j < segments; j++ {
			if j > 0 {
				b.WriteString("::")
			}
			b.WriteString("p")
		}
		b.WriteString(">")
	}
	start := time.Now()
	file, diags := parseSource(b.String())
	if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing %d nested generics with %d-segment suffixes took %s, want <%s",
			depth, segments, elapsed, parsePerfDeadline())
	}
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
	cur := decl.Underlying
	for i := 0; i < depth; i++ {
		name, ok := cur.(*ast.TypeName)
		if !ok || name.Name.Text != "A" || len(name.Args) != 2 {
			t.Fatalf("level %d underlying = %#v, want A with two arguments", i, cur)
		}
		path, ok := name.Args[1].(*ast.TypePath)
		if !ok || len(path.Segments) != segments {
			t.Fatalf("level %d second argument = %#v, want path with %d segments", i, name.Args[1], segments)
		}
		cur = name.Args[0]
	}
	if inner, ok := cur.(*ast.TypeName); !ok || inner.Name.Text != "i32" {
		t.Fatalf("innermost argument = %#v, want i32", cur)
	}
}

func TestParseComparisonConstArgNewlineRHSStartsExpressions(t *testing.T) {
	cases := []struct {
		name   string
		source string
		check  func(t *testing.T, right ast.Expr)
	}{
		{
			name:   "block",
			source: "type X = Buffer::<1 >\n{ 0 }>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.BlockExpr); !ok {
					t.Fatalf("right operand = %T, want block expression", right)
				}
			},
		},
		{
			name:   "borrow",
			source: "type X = Buffer::<1 >\n&a>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.BorrowExpr); !ok {
					t.Fatalf("right operand = %T, want borrow expression", right)
				}
			},
		},
		{
			name:   "array",
			source: "type X = Buffer::<1 >\n[0]>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.ArrayLit); !ok {
					t.Fatalf("right operand = %T, want array literal", right)
				}
			},
		},
		{
			name:   "match",
			source: "type X = Buffer::<1 >\nmatch 0 { _ => 1 }>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.MatchExpr); !ok {
					t.Fatalf("right operand = %T, want match expression", right)
				}
			},
		},
		{
			name:   "for",
			source: "type X = Buffer::<1 >\nfor {}>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.ForExpr); !ok {
					t.Fatalf("right operand = %T, want for expression", right)
				}
			},
		},
		{
			name:   "fn",
			source: "type X = Buffer::<1 >\nfn() {}>",
			check: func(t *testing.T, right ast.Expr) {
				if _, ok := right.(*ast.FnExpr); !ok {
					t.Fatalf("right operand = %T, want function expression", right)
				}
			},
		},
		{
			name:   "const",
			source: "type X = Buffer::<1 >\nconst 2>",
			check: func(t *testing.T, right ast.Expr) {
				value, ok := right.(*ast.ConstExpr)
				if !ok {
					t.Fatalf("right operand = %T, want const expression", right)
				}
				if lit, ok := value.Value.(*ast.IntegerLit); !ok || lit.Value.Text != "2" {
					t.Fatalf("const operand = %#v, want integer 2", value.Value)
				}
			},
		},
		{
			name:   "type value",
			source: "type X = Buffer::<1 >\ntype>",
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

	t.Run("path argument comparison before const", func(t *testing.T) {
		file, diags := parseSource("type X = C::<a >\nconst 1>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if underlying.Name.Text != "C" || len(underlying.Args) != 1 {
			t.Fatalf("underlying = %#v, want C with one argument", underlying)
		}
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		cmp, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("const argument = %#v, want `>` comparison", constArg.Value)
		}
		if left, ok := cmp.Left.(*ast.IdentExpr); !ok || left.Name.Text != "a" {
			t.Fatalf("comparison left = %#v, want identifier a", cmp.Left)
		}
		if _, ok := cmp.Right.(*ast.ConstExpr); !ok {
			t.Fatalf("comparison right = %#v, want const expression", cmp.Right)
		}
	})

	t.Run("newline declaration keywords remain declarations after closer", func(t *testing.T) {
		source := "type A = Buffer::<i32 >\nconst C: i32 = 1\ntype D = Buffer::<i32 >\nfn main() {}\ntype E = Buffer::<i32 >\ntype F = i32\n"
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		var names []string
		for _, decl := range file.Decls {
			names = append(names, decl.DeclName().Text)
		}
		want := []string{"A", "C", "D", "main", "E", "F"}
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

func TestParseTypeArgBlankLineKeywords(t *testing.T) {
	cases := []struct {
		name   string
		source string
		check  func(t *testing.T, arg ast.TypeExpr)
	}{
		{
			name:   "const",
			source: "type X = A::<B::<i32>,\n\nconst 1>",
			check: func(t *testing.T, arg ast.TypeExpr) {
				constArg, ok := arg.(*ast.ConstArgExpr)
				if !ok {
					t.Fatalf("second argument = %T, want const argument", arg)
				}
				value, ok := constArg.Value.(*ast.ConstExpr)
				if !ok {
					t.Fatalf("second argument value = %T, want const expression", constArg.Value)
				}
				if lit, ok := value.Value.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
					t.Fatalf("const operand = %#v, want integer 1", value.Value)
				}
			},
		},
		{
			name:   "fn",
			source: "type X = A::<B::<i32>,\n\nfn() {}>",
			check: func(t *testing.T, arg ast.TypeExpr) {
				constArg, ok := arg.(*ast.ConstArgExpr)
				if !ok {
					t.Fatalf("second argument = %T, want const argument", arg)
				}
				if _, ok := constArg.Value.(*ast.FnExpr); !ok {
					t.Fatalf("second argument value = %T, want function expression", constArg.Value)
				}
			},
		},
		{
			name:   "type",
			source: "type X = A::<B::<i32>,\n\ntype>",
			check: func(t *testing.T, arg ast.TypeExpr) {
				name, ok := arg.(*ast.TypeName)
				if !ok || name.Name.Kind != token.Type {
					t.Fatalf("second argument = %#v, want type keyword name", arg)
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
			if len(file.Decls) != 1 {
				t.Fatalf("declarations = %#v, want one type declaration", file.Decls)
			}
			outer, ok := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
			if !ok || outer.Name.Text != "A" || len(outer.Args) != 2 {
				t.Fatalf("underlying = %#v, want A with two arguments", file.Decls[0].(*ast.TypeDecl).Underlying)
			}
			inner, ok := outer.Args[0].(*ast.TypeName)
			if !ok || inner.Name.Text != "B" || len(inner.Args) != 1 {
				t.Fatalf("first argument = %#v, want B<i32>", outer.Args[0])
			}
			tc.check(t, outer.Args[1])
		})
	}
}

func TestParseLimitFailureRecoverySkipsDeclarationKeywordsInOpenGenericList(t *testing.T) {
	source := "type X=Outer::<" + strings.Repeat("(", 1100) + "1" +
		strings.Repeat(")", 1100) + "\nfn main(){}\n>\ntype Y=i32\n"
	file, diags := parseSource(source)
	if len(diags) != 1 || diags[0].Code != report.InvalidTypeArguments {
		t.Fatalf("diagnostics = %+v, want one invalid-type-arguments", diags)
	}
	if len(file.Decls) != 1 {
		t.Fatalf("declarations = %#v, want only recovered type Y", file.Decls)
	}
	decl, ok := file.Decls[0].(*ast.TypeDecl)
	if !ok || decl.Name.Text != "Y" {
		t.Fatalf("declaration = %#v, want type Y", file.Decls[0])
	}
}
