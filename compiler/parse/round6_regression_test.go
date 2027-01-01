package parse_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseDeepMalformedParenTypeArgsIsFast(t *testing.T) {
	const depth = 6000
	source := "type X = F::<" + strings.Repeat("(", depth) + "?" + strings.Repeat(")", depth) + ">\n"
	start := time.Now()
	_, diags := parseSource(source)
	elapsed := time.Since(start)
	if elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing malformed %d-deep parenthesized type args took %s, want <%s", depth, elapsed, parsePerfDeadline())
	}
	if len(diags) == 0 {
		t.Fatal("expected diagnostics for malformed parenthesized type argument")
	}
	found := false
	for _, diag := range diags {
		if diag.Code == report.InvalidTypeArguments {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics = %+v, want an invalid-type-arguments limit diagnostic", diags)
	}
}

func TestParseValidNestedParenTypeArgs(t *testing.T) {
	cases := []string{
		"type Buffer<T> = T\ntype X = Buffer::<((((i32))))>\n",
		"type Buffer<T> = T\ntype X = Buffer::<((((1 + 2))))>\n",
		"type Buffer<T> = T\ntype X = Buffer::<" + strings.Repeat("(", 300) + "i32" + strings.Repeat(")", 300) + ">\n",
	}
	for _, source := range cases {
		if _, diags := parseSource(source); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v\nsource: %s", diags, source)
		}
	}
}

func TestParseNestedGenericCallComparison(t *testing.T) {
	cases := []struct {
		name        string
		source      string
		outerCallee string
	}{
		{
			name:        "path callee",
			source:      "type Y = Outer::<Flag::<a::<B::<C>>(0) > 1>>\ntype Next = i32\n",
			outerCallee: "a",
		},
		{
			name:        "ident callee",
			source:      "type Z = Outer::<Flag::<f::<A::<B>>(0) > 1>>\ntype Next = i32\n",
			outerCallee: "f",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			decl, ok := file.Decls[0].(*ast.TypeDecl)
			if !ok {
				t.Fatalf("first declaration = %T, want type alias", file.Decls[0])
			}
			outer, ok := decl.Underlying.(*ast.TypeName)
			if !ok || outer.Name.Text != "Outer" || len(outer.Args) != 1 {
				t.Fatalf("outer underlying = %#v, want Outer with one argument", decl.Underlying)
			}
			flag, ok := outer.Args[0].(*ast.TypeName)
			if !ok || flag.Name.Text != "Flag" || len(flag.Args) != 1 {
				t.Fatalf("outer argument = %#v, want Flag with one argument", outer.Args[0])
			}
			constArg, ok := flag.Args[0].(*ast.ConstArgExpr)
			if !ok {
				t.Fatalf("flag argument = %T, want const expression", flag.Args[0])
			}
			cmp, ok := constArg.Value.(*ast.BinaryExpr)
			if !ok || cmp.Op.Kind != token.Gt {
				t.Fatalf("flag argument value = %#v, want `>` comparison", constArg.Value)
			}
			call, ok := cmp.Left.(*ast.CallExpr)
			if !ok || len(call.TypeArgs) != 1 || len(call.Args) != 1 {
				t.Fatalf("comparison left = %#v, want generic call with one type argument and one argument", cmp.Left)
			}
			switch callee := call.Callee.(type) {
			case *ast.IdentExpr:
				if callee.Name.Text != tc.outerCallee {
					t.Fatalf("callee = %q, want %q", callee.Name.Text, tc.outerCallee)
				}
			default:
				t.Fatalf("callee = %#v, want ident callee", call.Callee)
			}
			if lit, ok := cmp.Right.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
				t.Fatalf("comparison right = %#v, want 1", cmp.Right)
			}
		})
	}
}

func TestParseAdjacentGenericClosers(t *testing.T) {
	t.Run("type parameter closer", func(t *testing.T) {
		file, diags := parseSource("type C<T>= T\nfn main() {}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		decl, ok := file.Decls[0].(*ast.TypeDecl)
		if !ok || len(decl.TypeParams) != 1 || decl.Assign.Kind != token.Assign {
			t.Fatalf("declaration = %#v, want type C<T> = T", file.Decls[0])
		}
		if name, ok := decl.Underlying.(*ast.TypeName); !ok || name.Name.Text != "T" {
			t.Fatalf("underlying = %#v, want T", decl.Underlying)
		}
	})

	t.Run("nested type parameter trait args closer", func(t *testing.T) {
		_, diags := parseSource("trait Tr<A> {}\ntype C<T: Tr::<i32>>= T\nfn main() {}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})

	t.Run("type args closer followed by assignment", func(t *testing.T) {
		cases := []struct {
			source    string
			targetArg string
		}{
			{"fn main() { let x: i32 = Vec::<i32>=1 }", "i32"},
			{"fn main() { let x: i32 = Outer::<Inner::<i32>>=1 }", "Inner"},
		}
		for _, tc := range cases {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("%q: unexpected diagnostics: %+v", tc.source, diags)
			}
			fn := file.Decls[0].(*ast.FnDecl)
			let := fn.Body.Stmts[0].(*ast.LetStmt)
			assign, ok := let.Value.(*ast.AssignExpr)
			if !ok {
				t.Fatalf("%q: value = %T, want assignment", tc.source, let.Value)
			}
			path, ok := assign.Target.(*ast.PathExpr)
			if !ok || len(path.TypeArgs) != 1 {
				t.Fatalf("%q: assignment target = %#v, want path with one type argument", tc.source, assign.Target)
			}
			switch arg := path.TypeArgs[0].(type) {
			case *ast.TypeName:
				if arg.Name.Text != tc.targetArg && !(tc.targetArg == "i32" && len(arg.Args) == 1) {
					t.Fatalf("%q: target type argument = %#v", tc.source, arg)
				}
			case *ast.TypePath:
				if tc.targetArg != "Inner" {
					t.Fatalf("%q: target type argument = %#v", tc.source, arg)
				}
			default:
				t.Fatalf("%q: target type argument = %#v", tc.source, path.TypeArgs[0])
			}
		}
	})

	t.Run("ge and shift operators remain comparisons and shifts", func(t *testing.T) {
		file, diags := parseSource("type Buffer<T> = T\ntype X = Buffer::<N >= 1>\ntype Y = Buffer::<1 >> 1>\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		x := file.Decls[1].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr).Value
		if cmp, ok := x.(*ast.BinaryExpr); !ok || cmp.Op.Kind != token.Ge {
			t.Fatalf("X argument = %#v, want `>=` comparison", x)
		}
		y := file.Decls[2].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr).Value
		if shift, ok := y.(*ast.BinaryExpr); !ok || shift.Op.Kind != token.Shr {
			t.Fatalf("Y argument = %#v, want `>>` shift", y)
		}
	})
}

func TestParseTypeArgExpressionStarts(t *testing.T) {
	parseArg := func(t *testing.T, source string) ast.TypeExpr {
		t.Helper()
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		typ, ok := file.Decls[1].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if !ok || typ.Name.Text != "Buffer" || len(typ.Args) != 1 {
			t.Fatalf("underlying = %#v, want Buffer with one argument", file.Decls[1].(*ast.TypeDecl).Underlying)
		}
		return typ.Args[0]
	}
	prefix := "type Buffer<T> = T\n"

	t.Run("type keyword comparison", func(t *testing.T) {
		arg := parseArg(t, prefix+"type X = Buffer::<type > 0>\n")
		cmp, ok := arg.(*ast.ConstArgExpr).Value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("argument = %#v, want `>` comparison", arg)
		}
		ident, ok := cmp.Left.(*ast.IdentExpr)
		if !ok || ident.Name.Kind != token.Type {
			t.Fatalf("comparison left = %#v, want `type` value identifier", cmp.Left)
		}
	})

	t.Run("type keyword equality", func(t *testing.T) {
		arg := parseArg(t, prefix+"type X = Buffer::<type == i32>\n")
		cmp, ok := arg.(*ast.ConstArgExpr).Value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Eq {
			t.Fatalf("argument = %#v, want `==` comparison", arg)
		}
		ident, ok := cmp.Left.(*ast.IdentExpr)
		if !ok || ident.Name.Kind != token.Type {
			t.Fatalf("comparison left = %#v, want `type` value identifier", cmp.Left)
		}
		right, ok := cmp.Right.(*ast.IdentExpr)
		if !ok || right.Name.Text != "i32" {
			t.Fatalf("comparison right = %#v, want i32", cmp.Right)
		}
	})

	t.Run("borrow comparison", func(t *testing.T) {
		arg := parseArg(t, prefix+"type X = Buffer::<&x > 0>\n")
		cmp, ok := arg.(*ast.ConstArgExpr).Value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("argument = %#v, want `>` comparison", arg)
		}
		borrow, ok := cmp.Left.(*ast.BorrowExpr)
		if !ok {
			t.Fatalf("comparison left = %T, want borrow expression", cmp.Left)
		}
		if ident, ok := borrow.Value.(*ast.IdentExpr); !ok || ident.Name.Text != "x" {
			t.Fatalf("borrow operand = %#v, want x", borrow.Value)
		}
	})

	t.Run("borrow tuple comparison", func(t *testing.T) {
		arg := parseArg(t, prefix+"type X = Buffer::<(&x,&y) > 0>\n")
		cmp, ok := arg.(*ast.ConstArgExpr).Value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("argument = %#v, want `>` comparison", arg)
		}
		tuple, ok := cmp.Left.(*ast.TupleLit)
		if !ok || len(tuple.Elems) != 2 {
			t.Fatalf("comparison left = %#v, want 2-element tuple literal", cmp.Left)
		}
		for i, elem := range tuple.Elems {
			if _, ok := elem.(*ast.BorrowExpr); !ok {
				t.Fatalf("tuple element %d = %T, want borrow expression", i, elem)
			}
		}
	})

	t.Run("array literal", func(t *testing.T) {
		arg := parseArg(t, prefix+"type X = Buffer::<[0]>\n")
		array, ok := arg.(*ast.ConstArgExpr).Value.(*ast.ArrayLit)
		if !ok || len(array.Elems) != 1 {
			t.Fatalf("argument = %#v, want one-element array literal", arg)
		}
		if lit, ok := array.Elems[0].(*ast.IntegerLit); !ok || lit.Value.Text != "0" {
			t.Fatalf("array element = %#v, want 0", array.Elems[0])
		}
	})

	t.Run("type forms still parse as types", func(t *testing.T) {
		if arg := parseArg(t, prefix+"type X = Buffer::<type>\n"); !isTypeName(arg, token.Type, "type") {
			t.Fatalf("argument = %#v, want type keyword type argument", arg)
		}
		if arg := parseArg(t, prefix+"type X = Buffer::<&x>\n"); !isRefType(arg, "x") {
			t.Fatalf("argument = %#v, want reference type", arg)
		}
		if arg := parseArg(t, prefix+"type X = Buffer::<(&x,&y)>\n"); !isTupleType(arg) {
			t.Fatalf("argument = %#v, want tuple type", arg)
		}
	})
}

func isTypeName(arg ast.TypeExpr, kind token.Kind, text string) bool {
	name, ok := arg.(*ast.TypeName)
	return ok && name.Name.Kind == kind && name.Name.Text == text
}

func isRefType(arg ast.TypeExpr, elem string) bool {
	ref, ok := arg.(*ast.RefType)
	if !ok {
		return false
	}
	name, ok := ref.Elem.(*ast.TypeName)
	return ok && name.Name.Text == elem
}

func isTupleType(arg ast.TypeExpr) bool {
	tuple, ok := arg.(*ast.TupleType)
	return ok && len(tuple.Elems) == 2
}

func TestParseBlankLineBreaksQuestionAndShiftContinuation(t *testing.T) {
	t.Run("question blank line starts separate statement", func(t *testing.T) {
		file, diags := parseSource("fn main() {\n    let a = 1?\n\n    + 2\n}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[0].(*ast.FnDecl)
		if len(fn.Body.Stmts) != 2 {
			t.Fatalf("statement count = %d, want 2 (let and following unary plus)", len(fn.Body.Stmts))
		}
		let := fn.Body.Stmts[0].(*ast.LetStmt)
		if _, ok := let.Value.(*ast.TryExpr); !ok {
			t.Fatalf("let value = %T, want try expression without comparison continuation", let.Value)
		}
		exprStmt := fn.Body.Stmts[1].(*ast.ExprStmt)
		unary, ok := exprStmt.Value.(*ast.UnaryExpr)
		if !ok || unary.Op.Kind != token.Plus {
			t.Fatalf("second statement value = %#v, want unary plus expression", exprStmt.Value)
		}
	})

	t.Run("question single newline still continues", func(t *testing.T) {
		file, diags := parseSource("fn main() {\n    let a = 1?\n    + 2\n}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[0].(*ast.FnDecl)
		if len(fn.Body.Stmts) != 1 {
			t.Fatalf("statement count = %d, want 1 continued statement", len(fn.Body.Stmts))
		}
		let := fn.Body.Stmts[0].(*ast.LetStmt)
		add, ok := let.Value.(*ast.BinaryExpr)
		if !ok || add.Op.Kind != token.Plus {
			t.Fatalf("let value = %#v, want continued addition", let.Value)
		}
		if _, ok := add.Left.(*ast.TryExpr); !ok {
			t.Fatalf("addition left = %T, want try expression", add.Left)
		}
	})

	t.Run("shift and greater blank lines reject missing operand", func(t *testing.T) {
		cases := []string{
			"fn main() {\n    let a = 8 >>\n\n    2\n}\n",
			"fn main() {\n    let a = 8 >\n\n    2\n}\n",
		}
		for _, source := range cases {
			_, diags := parseSource(source)
			if len(diags) == 0 {
				t.Fatalf("%q: expected diagnostic for blank line after operator", source)
			}
		}
	})

	t.Run("shift and greater single newline still continue", func(t *testing.T) {
		file, diags := parseSource("fn main() {\n    let a = 8 >>\n    2\n    let b = 8 >\n    2\n}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[0].(*ast.FnDecl)
		if len(fn.Body.Stmts) != 2 {
			t.Fatalf("statement count = %d, want 2", len(fn.Body.Stmts))
		}
	})
}
