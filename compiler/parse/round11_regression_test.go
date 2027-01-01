package parse_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/token"
)

func typeDeclUnderlying(t *testing.T, file *ast.File, index int) *ast.TypeName {
	t.Helper()
	if index >= len(file.Decls) {
		t.Fatalf("declarations = %#v, want index %d", file.Decls, index)
	}
	decl, ok := file.Decls[index].(*ast.TypeDecl)
	if !ok {
		t.Fatalf("declaration %d = %T, want type declaration", index, file.Decls[index])
	}
	typ, ok := decl.Underlying.(*ast.TypeName)
	if !ok {
		t.Fatalf("type %s underlying = %T, want TypeName", decl.Name.Text, decl.Underlying)
	}
	return typ
}

func constArgBinary(t *testing.T, arg ast.TypeExpr) *ast.BinaryExpr {
	t.Helper()
	constArg, ok := arg.(*ast.ConstArgExpr)
	if !ok {
		t.Fatalf("argument = %T, want const argument", arg)
	}
	bin, ok := constArg.Value.(*ast.BinaryExpr)
	if !ok {
		t.Fatalf("const argument value = %T, want binary expression", constArg.Value)
	}
	return bin
}

func TestParseExpressionOperatorsBeforeBlankLineTypeArgs(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		op       token.Kind
		rightLit string
		nested   bool
	}{
		{
			name:     "comparison direct argument",
			source:   "type X = Outer::<1 > 0, Inner::<i32>,\n\nconst 2>",
			op:       token.Gt,
			rightLit: "0",
		},
		{
			name:     "shift direct argument",
			source:   "type X = Outer::<1 >> 2, Inner::<i32>,\n\nfn() {}>",
			op:       token.Shr,
			rightLit: "2",
		},
		{
			name:     "ge direct argument",
			source:   "type X = Outer::<1 >= 2, Inner::<i32>,\n\ntype>",
			op:       token.Ge,
			rightLit: "2",
		},
		{
			name:     "comparison in nested argument",
			source:   "type X = Outer::<Inner::<1 > 0>, Inner2::<i32>,\n\nconst 2>",
			op:       token.Gt,
			rightLit: "0",
			nested:   true,
		},
		{
			name:     "shift in nested argument",
			source:   "type X = Outer::<Inner::<1 >> 2>, Inner2::<i32>,\n\nfn() {}>",
			op:       token.Shr,
			rightLit: "2",
			nested:   true,
		},
		{
			name:     "ge in nested argument",
			source:   "type X = Outer::<Inner::<1 >= 2>, Inner2::<i32>,\n\ntype>",
			op:       token.Ge,
			rightLit: "2",
			nested:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			outer := typeDeclUnderlying(t, file, 0)
			if outer.Name.Text != "Outer" || len(outer.Args) != 3 {
				t.Fatalf("underlying = %#v, want Outer with three arguments", outer)
			}
			first := outer.Args[0]
			if tc.nested {
				inner, ok := first.(*ast.TypeName)
				if !ok || inner.Name.Text != "Inner" || len(inner.Args) != 1 {
					t.Fatalf("first argument = %#v, want Inner with one argument", first)
				}
				first = inner.Args[0]
			}
			bin := constArgBinary(t, first)
			if bin.Op.Kind != tc.op {
				t.Fatalf("first argument operator = %s, want %s", bin.Op.Kind, tc.op)
			}
			lit, ok := bin.Right.(*ast.IntegerLit)
			if !ok || lit.Value.Text != tc.rightLit {
				t.Fatalf("right operand = %#v, want integer %s", bin.Right, tc.rightLit)
			}

			wantSecond := "Inner"
			if tc.nested {
				wantSecond = "Inner2"
			}
			second, ok := outer.Args[1].(*ast.TypeName)
			if !ok || second.Name.Text != wantSecond || len(second.Args) != 1 {
				t.Fatalf("second argument = %#v, want %s<i32>", outer.Args[1], wantSecond)
			}
			if tc.op == token.Ge {
				third, ok := outer.Args[2].(*ast.TypeName)
				if !ok || third.Name.Kind != token.Type {
					t.Fatalf("third argument = %#v, want type keyword name", outer.Args[2])
				}
				return
			}
			constArg, ok := outer.Args[2].(*ast.ConstArgExpr)
			if !ok {
				t.Fatalf("third argument = %T, want const argument", outer.Args[2])
			}
			if tc.op == token.Shr {
				if _, ok := constArg.Value.(*ast.FnExpr); !ok {
					t.Fatalf("third argument value = %T, want function expression", constArg.Value)
				}
				return
			}
			value, ok := constArg.Value.(*ast.ConstExpr)
			if !ok {
				t.Fatalf("third argument value = %T, want const expression", constArg.Value)
			}
			if lit, ok := value.Value.(*ast.IntegerLit); !ok || lit.Value.Text != "2" {
				t.Fatalf("third const operand = %#v, want integer 2", value.Value)
			}
		})
	}
}

func TestParseComparisonNewlineOperandAfterCloser(t *testing.T) {
	cases := []struct {
		name   string
		source string
		check  func(*testing.T, ast.Expr)
	}{
		{
			name:   "const",
			source: "type X = Outer::<Mid::<Inner::<i32>, 1 >\nconst 2>>",
			check: func(t *testing.T, right ast.Expr) {
				t.Helper()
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
			name:   "fn",
			source: "type X = Outer::<Mid::<Inner::<i32>, 1 >\nfn() {}>>",
			check: func(t *testing.T, right ast.Expr) {
				t.Helper()
				if _, ok := right.(*ast.FnExpr); !ok {
					t.Fatalf("right operand = %T, want function expression", right)
				}
			},
		},
		{
			name:   "type",
			source: "type X = Outer::<Mid::<Inner::<i32>, 1 >\ntype>>",
			check: func(t *testing.T, right ast.Expr) {
				t.Helper()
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
			outer := typeDeclUnderlying(t, file, 0)
			if outer.Name.Text != "Outer" || len(outer.Args) != 1 {
				t.Fatalf("underlying = %#v, want Outer with one argument", outer)
			}
			mid, ok := outer.Args[0].(*ast.TypeName)
			if !ok || mid.Name.Text != "Mid" || len(mid.Args) != 2 {
				t.Fatalf("outer argument = %#v, want Mid with two arguments", outer.Args[0])
			}
			inner, ok := mid.Args[0].(*ast.TypeName)
			if !ok || inner.Name.Text != "Inner" || len(inner.Args) != 1 {
				t.Fatalf("Mid first argument = %#v, want Inner<i32>", mid.Args[0])
			}
			bin := constArgBinary(t, mid.Args[1])
			if bin.Op.Kind != token.Gt {
				t.Fatalf("Mid second argument operator = %s, want >", bin.Op.Kind)
			}
			if lit, ok := bin.Left.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
				t.Fatalf("comparison left = %#v, want integer 1", bin.Left)
			}
			tc.check(t, bin.Right)
		})
	}
}

func TestParseComparisonNewlineDeclarationPatternsAfterCloser(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   []string
	}{
		{
			name:   "gt followed const declaration",
			source: "type A = Outer::<1 >\nconst C: i32 = 2\n",
			want:   []string{"A", "C"},
		},
		{
			name:   "gt followed fn declaration",
			source: "type A = Outer::<1 >\nfn main() {}\n",
			want:   []string{"A", "main"},
		},
		{
			name:   "gt followed type declaration",
			source: "type A = Outer::<1 >\ntype B = i32\n",
			want:   []string{"A", "B"},
		},
		{
			name:   "shr followed const declaration",
			source: "type A = Outer::<Mid::<i32, 1 >>\nconst C: i32 = 2\n",
			want:   []string{"A", "C"},
		},
		{
			name:   "shr followed fn declaration",
			source: "type A = Outer::<Mid::<i32, 1 >>\nfn main() {}\n",
			want:   []string{"A", "main"},
		},
		{
			name:   "shr followed type declaration",
			source: "type A = Outer::<Mid::<i32, 1 >>\ntype B = i32\n",
			want:   []string{"A", "B"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if len(file.Decls) != len(tc.want) {
				t.Fatalf("declarations = %#v, want %v", file.Decls, tc.want)
			}
			for i, decl := range file.Decls {
				if name := decl.DeclName().Text; name != tc.want[i] {
					t.Fatalf("declaration %d name = %q, want %q", i, name, tc.want[i])
				}
			}
		})
	}
}

func TestParseShiftCloserNewlineAmbiguity(t *testing.T) {
	cases := []struct {
		name   string
		source string
		check  func(*testing.T, *ast.TypeName)
	}{
		{
			name:   "shift with const operand",
			source: "type X = Buffer::<1 >>\nconst 2>",
			check: func(t *testing.T, buffer *ast.TypeName) {
				t.Helper()
				if len(buffer.Args) != 1 {
					t.Fatalf("Buffer args = %#v, want one argument", buffer.Args)
				}
				bin := constArgBinary(t, buffer.Args[0])
				if bin.Op.Kind != token.Shr {
					t.Fatalf("argument operator = %s, want >>", bin.Op.Kind)
				}
				if _, ok := bin.Right.(*ast.ConstExpr); !ok {
					t.Fatalf("right operand = %T, want const expression", bin.Right)
				}
			},
		},
		{
			name:   "shift with fn operand",
			source: "type X = Buffer::<1 >>\nfn() {}>",
			check: func(t *testing.T, buffer *ast.TypeName) {
				t.Helper()
				bin := constArgBinary(t, buffer.Args[0])
				if bin.Op.Kind != token.Shr {
					t.Fatalf("argument operator = %s, want >>", bin.Op.Kind)
				}
				if _, ok := bin.Right.(*ast.FnExpr); !ok {
					t.Fatalf("right operand = %T, want function expression", bin.Right)
				}
			},
		},
		{
			name:   "shift with type operand",
			source: "type X = Buffer::<1 >>\ntype>",
			check: func(t *testing.T, buffer *ast.TypeName) {
				t.Helper()
				bin := constArgBinary(t, buffer.Args[0])
				if bin.Op.Kind != token.Shr {
					t.Fatalf("argument operator = %s, want >>", bin.Op.Kind)
				}
				ident, ok := bin.Right.(*ast.IdentExpr)
				if !ok || ident.Name.Kind != token.Type {
					t.Fatalf("right operand = %#v, want type value identifier", bin.Right)
				}
			},
		},
		{
			name:   "shift inside nested generic argument",
			source: "type X = Outer::<Buffer::<1 >>\nconst 2>>",
			check: func(t *testing.T, buffer *ast.TypeName) {
				t.Helper()
				bin := constArgBinary(t, buffer.Args[0])
				if bin.Op.Kind != token.Shr {
					t.Fatalf("argument operator = %s, want >>", bin.Op.Kind)
				}
				if _, ok := bin.Right.(*ast.ConstExpr); !ok {
					t.Fatalf("right operand = %T, want const expression", bin.Right)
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
			outer := typeDeclUnderlying(t, file, 0)
			buffer := outer
			if outer.Name.Text == "Outer" {
				if len(outer.Args) != 1 {
					t.Fatalf("Outer args = %#v, want one argument", outer.Args)
				}
				var ok bool
				buffer, ok = outer.Args[0].(*ast.TypeName)
				if !ok || buffer.Name.Text != "Buffer" {
					t.Fatalf("Outer argument = %#v, want Buffer", outer.Args[0])
				}
			}
			if buffer.Name.Text != "Buffer" {
				t.Fatalf("underlying = %#v, want Buffer", buffer)
			}
			tc.check(t, buffer)
		})
	}

	t.Run("shr closes nested lists before declaration", func(t *testing.T) {
		file, diags := parseSource("type X = Outer::<Buffer::<1 >>\nconst C: i32 = 2\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		if len(file.Decls) != 2 {
			t.Fatalf("declarations = %#v, want type X and const C", file.Decls)
		}
		if names := []string{file.Decls[0].DeclName().Text, file.Decls[1].DeclName().Text}; names[0] != "X" || names[1] != "C" {
			t.Fatalf("declaration names = %v, want [X C]", names)
		}
		outer := typeDeclUnderlying(t, file, 0)
		buffer, ok := outer.Args[0].(*ast.TypeName)
		if !ok || buffer.Name.Text != "Buffer" || len(buffer.Args) != 1 {
			t.Fatalf("Outer argument = %#v, want Buffer with one argument", outer.Args[0])
		}
		if _, ok := buffer.Args[0].(*ast.ConstArgExpr); !ok {
			t.Fatalf("Buffer argument = %T, want const argument", buffer.Args[0])
		}
	})

	t.Run("shr with extra closer after declaration pattern fails", func(t *testing.T) {
		_, diags := parseSource("type X = Buffer::<1 >>\nconst C: i32 = 2\n")
		if len(diags) == 0 {
			t.Fatal("expected a diagnostic for an extra generic closer before a declaration")
		}
	})
}
