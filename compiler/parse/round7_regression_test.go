package parse_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseNestedTypeArgBlockStartingWithLet(t *testing.T) {
	cases := []struct {
		name   string
		source string
		op     token.Kind
	}{
		{
			name:   "block addition after inner generic",
			source: "type Buffer<T>=T; type X = Buffer::<Buffer::<i32> + {\n let a=1\n a\n}>",
			op:     token.Plus,
		},
		{
			name:   "block equality after generic call",
			source: "type Buffer<T>=T\ntype X = Buffer::<size::<i32>() == {\n let a=true\n a\n}>",
			op:     token.Eq,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			var decl *ast.TypeDecl
			for _, d := range file.Decls {
				if td, ok := d.(*ast.TypeDecl); ok && td.Name.Text == "X" {
					decl = td
				}
			}
			if decl == nil {
				t.Fatalf("declarations = %#v, want type X", file.Decls)
			}
			outer, ok := decl.Underlying.(*ast.TypeName)
			if !ok || outer.Name.Text != "Buffer" || len(outer.Args) != 1 {
				t.Fatalf("underlying = %#v, want Buffer with one argument", decl.Underlying)
			}
			constArg, ok := outer.Args[0].(*ast.ConstArgExpr)
			if !ok {
				t.Fatalf("argument = %T, want const expression", outer.Args[0])
			}
			bin, ok := constArg.Value.(*ast.BinaryExpr)
			if !ok || bin.Op.Kind != tc.op {
				t.Fatalf("const argument = %#v, want binary operator %s", constArg.Value, tc.op)
			}
			block, ok := bin.Right.(*ast.BlockExpr)
			if !ok || block.Block == nil || len(block.Block.Stmts) != 2 {
				t.Fatalf("right operand = %#v, want block starting with let and tail expression", bin.Right)
			}
			if _, ok := block.Block.Stmts[0].(*ast.LetStmt); !ok {
				t.Fatalf("first block statement = %T, want let", block.Block.Stmts[0])
			}
		})
	}

	t.Run("inner generic followed by let inside block", func(t *testing.T) {
		source := "type Buffer<T>=T\ntype X = Buffer::<{\n let a = 1\n Buffer::<i32>\n let b = 2\n b\n}>"
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		decl, ok := file.Decls[1].(*ast.TypeDecl)
		if !ok || decl.Name.Text != "X" {
			t.Fatalf("second declaration = %#v, want type X", file.Decls[1])
		}
		outer, ok := decl.Underlying.(*ast.TypeName)
		if !ok || len(outer.Args) != 1 {
			t.Fatalf("underlying = %#v, want Buffer with one argument", decl.Underlying)
		}
		constArg, ok := outer.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const expression", outer.Args[0])
		}
		if _, ok := constArg.Value.(*ast.BlockExpr); !ok {
			t.Fatalf("const argument = %T, want block expression", constArg.Value)
		}
	})
}

func TestParseTypeArgDepthLimitBoundaryASTAndDiagnostics(t *testing.T) {
	cases := []struct {
		name       string
		form       string
		validDepth int
		errorDepth int
		checkArg   func(ast.TypeExpr) bool
	}{
		{
			name:       "parenthesized type",
			form:       "i32",
			validDepth: 1023,
			errorDepth: 1024,
			checkArg: func(arg ast.TypeExpr) bool {
				name, ok := arg.(*ast.TypeName)
				return ok && name.Name.Text == "i32"
			},
		},
		{
			name:       "reference type",
			form:       "&i32",
			validDepth: 1022,
			errorDepth: 1023,
			checkArg:   func(arg ast.TypeExpr) bool { return isRefType(arg, "i32") },
		},
		{
			name:       "tuple type",
			form:       "(i32, i32)",
			validDepth: 1022,
			errorDepth: 1023,
			checkArg:   isTupleType,
		},
		{
			name:       "array type",
			form:       "[2]i32",
			validDepth: 1022,
			errorDepth: 1023,
			checkArg: func(arg ast.TypeExpr) bool {
				_, ok := arg.(*ast.ArrayType)
				return ok
			},
		},
	}
	source := func(form string, depth int) string {
		return "type B<T> = T\ntype X = B::<" + strings.Repeat("(", depth) + form + strings.Repeat(")", depth) + ">\n"
	}
	for _, tc := range cases {
		t.Run(tc.name+" valid boundary", func(t *testing.T) {
			file, diags := parseSource(source(tc.form, tc.validDepth))
			if len(diags) != 0 {
				t.Fatalf("depth %d: unexpected diagnostics: %+v", tc.validDepth, diags)
			}
			if len(file.Decls) != 2 {
				t.Fatalf("declarations = %#v, want type B and type X", file.Decls)
			}
			decl, ok := file.Decls[1].(*ast.TypeDecl)
			if !ok || decl.Name.Text != "X" {
				t.Fatalf("second declaration = %#v, want type X", file.Decls[1])
			}
			outer, ok := decl.Underlying.(*ast.TypeName)
			if !ok || outer.Name.Text != "B" || len(outer.Args) != 1 {
				t.Fatalf("underlying = %#v, want B with one argument", decl.Underlying)
			}
			if !tc.checkArg(outer.Args[0]) {
				t.Fatalf("argument = %T (%#v), want expected type at depth %d", outer.Args[0], outer.Args[0], tc.validDepth)
			}
		})
		t.Run(tc.name+" error boundary", func(t *testing.T) {
			file, diags := parseSource(source(tc.form, tc.errorDepth))
			if len(diags) != 1 || diags[0].Code != report.InvalidTypeArguments {
				t.Fatalf("depth %d: diagnostics = %+v, want one invalid-type-arguments", tc.errorDepth, diags)
			}
			if !strings.Contains(diags[0].Message, "limit") {
				t.Fatalf("depth %d: diagnostic = %+v, want limit message", tc.errorDepth, diags[0])
			}
			if len(file.Decls) != 1 {
				t.Fatalf("depth %d: declarations = %#v, want only the valid type B declaration", tc.errorDepth, file.Decls)
			}
			if _, ok := file.Decls[0].(*ast.TypeDecl); !ok || file.Decls[0].(*ast.TypeDecl).Name.Text != "B" {
				t.Fatalf("depth %d: remaining declaration = %#v, want type B", tc.errorDepth, file.Decls[0])
			}
		})
	}
}

func TestParsePostfixDotBlankLineBreaksContinuation(t *testing.T) {
	t.Run("single newline continues", func(t *testing.T) {
		file, diags := parseSource("fn main() {\n    let a = p.\n        a\n}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		let := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt)
		field, ok := let.Value.(*ast.FieldExpr)
		if !ok || field.Field.Text != "a" {
			t.Fatalf("let value = %#v, want field access a", let.Value)
		}
	})

	t.Run("blank line breaks continuation", func(t *testing.T) {
		for _, source := range []string{
			"fn main() {\n    let a = p.\n\n        a\n}\n",
			"fn main() {\n    let a = p.\n    // comment\n        a\n}\n",
		} {
			_, diags := parseSource(source)
			if len(diags) == 0 {
				t.Fatalf("%q: expected diagnostic for blank line after `.`", source)
			}
			found := false
			for _, diag := range diags {
				if diag.Code == report.ExpectedToken {
					found = true
				}
			}
			if !found {
				t.Fatalf("%q: diagnostics = %+v, want expected-token", source, diags)
			}
		}
	})
}

func TestParseTypeArgLookaheadDoesNotLexTrailingErrors(t *testing.T) {
	for _, source := range []string{
		"type X = A::<i32>\n#\n#\n",
		"type X = A::<B::<i32>>\n#\n#\n",
		"type X = A::<B::<i32>\n>\n#\n#\n",
		"type X = A::<B::<i32>\n\n>\n#\n#\n",
	} {
		_, diags := parseSource(source)
		invalid := 0
		for _, diag := range diags {
			if diag.Code == report.InvalidCharacter {
				invalid++
			}
		}
		if invalid != 1 {
			t.Fatalf("%q: diagnostics = %+v, want exactly one invalid-character (no eager trailing scan)", source, diags)
		}
	}
}

func TestParseTypeArgDepthLimitDiagnosticsAreDeterministic(t *testing.T) {
	source := "type B<T> = T\ntype X = B::<" + strings.Repeat("(", 1024) + "i32" + strings.Repeat(")", 1024) + ">\n"
	var want string
	for i := 0; i < 3; i++ {
		_, diags := parseSource(source)
		var b strings.Builder
		for _, diag := range diags {
			b.WriteString(string(diag.Code))
			b.WriteByte('@')
			b.WriteString(diag.Message)
			b.WriteByte('\n')
		}
		got := b.String()
		if i == 0 {
			if !strings.Contains(got, string(report.InvalidTypeArguments)) {
				t.Fatalf("diagnostics = %+v, want invalid-type-arguments", diags)
			}
			want = got
			continue
		}
		if got != want {
			t.Fatalf("parse %d diagnostics = %q, want deterministic %q", i, got, want)
		}
	}
}
