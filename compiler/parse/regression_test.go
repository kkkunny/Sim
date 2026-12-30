package parse_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseGenericTypeArgRegressionExamples(t *testing.T) {
	t.Run("tuple type argument with references", func(t *testing.T) {
		file, diags := parseSource("type X = Pair::<(&i32, &i32), i32>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		decl := file.Decls[0].(*ast.TypeDecl)
		underlying := decl.Underlying.(*ast.TypeName)
		if underlying.Name.Text != "Pair" || len(underlying.Args) != 2 {
			t.Fatalf("underlying = %#v", underlying)
		}
		tuple, ok := underlying.Args[0].(*ast.TupleType)
		if !ok || len(tuple.Elems) != 2 {
			t.Fatalf("first argument = %#v, want tuple type", underlying.Args[0])
		}
		for i, elem := range tuple.Elems {
			if _, ok := elem.(*ast.RefType); !ok {
				t.Fatalf("tuple element %d = %T, want reference type", i, elem)
			}
		}
		if typ, ok := underlying.Args[1].(*ast.TypeName); !ok || typ.Name.Text != "i32" {
			t.Fatalf("second argument = %#v, want i32", underlying.Args[1])
		}
	})

	t.Run("comparison in const generic argument", func(t *testing.T) {
		file, diags := parseSource("type B = Buffer::<2 > 0>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if len(underlying.Args) != 1 {
			t.Fatalf("args = %#v", underlying.Args)
		}
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		comparison, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || comparison.Op.Kind != token.Gt {
			t.Fatalf("const argument = %#v, want `>` comparison", constArg.Value)
		}
	})

	t.Run("comparison inside if const generic argument", func(t *testing.T) {
		file, diags := parseSource("type B = Buffer::<if 2 > 0 {1} else {2}>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		cond, ok := constArg.Value.(*ast.IfExpr)
		if !ok {
			t.Fatalf("const argument = %#v, want if expression", constArg.Value)
		}
		comparison, ok := cond.Cond.(*ast.BinaryExpr)
		if !ok || comparison.Op.Kind != token.Gt {
			t.Fatalf("if condition = %#v, want `>` comparison", cond.Cond)
		}
	})

	t.Run("nested generic closers across newline", func(t *testing.T) {
		for _, source := range []string{
			"type A = Wrapper::<Wrapper::<i32>\n>",
			"type B = Wrapper::<Wrapper::<i32>>",
			"type C = Wrapper::<Wrapper::<i32> >",
		} {
			file, diags := parseSource(source)
			if len(diags) != 0 {
				t.Fatalf("%q: unexpected diagnostics: %+v", source, diags)
			}
			outer := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
			if outer.Name.Text != "Wrapper" || len(outer.Args) != 1 {
				t.Fatalf("%q: outer = %#v", source, outer)
			}
			inner, ok := outer.Args[0].(*ast.TypeName)
			if !ok || inner.Name.Text != "Wrapper" || len(inner.Args) != 1 {
				t.Fatalf("%q: inner = %#v", source, outer.Args[0])
			}
		}
	})

	t.Run("block comment newline does not separate generic closer", func(t *testing.T) {
		file, diags := parseSource("type B = Buffer::<2 /*\n*/ >")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if _, ok := underlying.Args[0].(*ast.ConstArgExpr); !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		_, diags = parseSource("type B = Buffer::<2> /*\n*/ fn main() {}")
		if len(diags) == 0 || diags[0].Code != report.ExpectedSeparator {
			t.Fatalf("diagnostics = %+v, want expected-separator", diags)
		}
	})

	t.Run("deeply nested generic arguments exceed old scan limits", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("type X = ")
		for i := 0; i < 300; i++ {
			b.WriteString("Box::<")
		}
		b.WriteString("i32")
		for i := 0; i < 300; i++ {
			b.WriteString(">")
		}
		if _, diags := parseSource(b.String()); len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})

	t.Run("long const expression exceeds old scan limits", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("type X = Buffer::<(")
		b.WriteString("1")
		for i := 0; i < 300; i++ {
			b.WriteString(" + 1")
		}
		b.WriteString(")>")
		file, diags := parseSource(b.String())
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		if _, ok := constArg.Value.(*ast.GroupExpr); !ok {
			t.Fatalf("const argument = %T, want group expression", constArg.Value)
		}
	})

	t.Run("shift const argument and nested closers", func(t *testing.T) {
		for _, source := range []string{
			"type S = Buffer::<N >> 1>",
			"type S = Outer::<Buffer::<N >> 1>>",
		} {
			if _, diags := parseSource(source); len(diags) != 0 {
				t.Fatalf("%q: unexpected diagnostics: %+v", source, diags)
			}
		}
	})

	t.Run("nested generic call closers", func(t *testing.T) {
		_, diags := parseSource("fn main() { let x: i32 = f::<Wrapper::<i32>>() }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})

	t.Run("parenthesized comparison spans line", func(t *testing.T) {
		file, diags := parseSource("type B = Buffer::<(a >\n b)>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		underlying := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		constArg, ok := underlying.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", underlying.Args[0])
		}
		if _, ok := constArg.Value.(*ast.GroupExpr); !ok {
			t.Fatalf("const argument = %T, want group expression", constArg.Value)
		}
	})
}

func TestParseMultilineBlocksInGroupingContexts(t *testing.T) {
	source := `type Pair struct { pub a: i32, pub b: i32 }
type Holder struct { pub value: i32 }
fn apply(f: () -> i32) -> i32 {
    return f()
}
fn main() {
    let closure_arg: i32 = apply(fn() -> i32 {
        let a: i32 = 1
        let b: i32 = 2
        return a + b
    })
    let pair: Pair = Pair {
        a: {
            let x: i32 = 1
            x
        },
        b: 2,
    }
    let blocks: [2]i32 = [
        {
            let x: i32 = 3
            x
        },
        {
            let y: i32 = 4
            y
        },
    ]
    let grouped: i32 = (
        if true {
            let z: i32 = 5
            z
        } else {
            6
        }
    )
    let holder: Holder = Holder {
        value: {
            let w: i32 = 7
            w
        },
    }
    closure_arg; pair; blocks; grouped; holder;
    {}
}
`
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	var mainFn *ast.FnDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FnDecl); ok && fn.Name.Text == "main" {
			mainFn = fn
		}
	}
	if mainFn == nil || len(mainFn.Body.Stmts) != 11 {
		t.Fatalf("main statement count = %d, want 11", len(mainFn.Body.Stmts))
	}
}

func TestParseRecoveryKeepsTopLevelLet(t *testing.T) {
	source := "fn broken(x: i32 {\n}\nlet G: i32 = 1\nfn main() {}\n"
	file, diags := parseSource(source)
	if len(diags) == 0 {
		t.Fatal("expected a diagnostic for the broken function signature")
	}
	var names []string
	for _, decl := range file.Decls {
		names = append(names, decl.DeclName().Text)
	}
	foundLet := false
	for _, name := range names {
		if name == "G" {
			foundLet = true
		}
	}
	if !foundLet {
		t.Fatalf("recovered declarations = %v, want top-level let G", names)
	}
}

func TestParseRecoveryIgnoresPreexistingReporterErrors(t *testing.T) {
	src := reader.New("test.sim", []byte("}\nfn main() {}\n"))
	reporter := report.NewReporter()
	other := reader.New("other.sim", []byte("x"))
	reporter.Report(report.NewError(
		other.Position(0, 1), report.UnexpectedToken, "earlier error",
	))
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if len(file.Decls) != 1 {
		t.Fatalf("declarations = %#v, want main", file.Decls)
	}
	found := false
	for _, diag := range reporter.Diagnostics() {
		if diag.Position.Source == src && diag.Code == report.UnexpectedToken {
			found = true
		}
	}
	if !found {
		t.Fatalf("stray `}` was not diagnosed: %+v", reporter.Diagnostics())
	}
}

func TestParseLineContinuationPathsAndAssignments(t *testing.T) {
	assignOps := []string{"+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>="}
	var b strings.Builder
	b.WriteString("use pkg::\nsub\n")
	b.WriteString("fn main() {\n")
	b.WriteString("    let v: i32 = pkg::\nsub::value()\n")
	for i, op := range assignOps {
		b.WriteString("    let mut x")
		b.WriteString(itoa(i))
		b.WriteString(": i32 = 1\n")
		b.WriteString("    x")
		b.WriteString(itoa(i))
		b.WriteString(" ")
		b.WriteString(op)
		b.WriteString("\n        2\n")
	}
	b.WriteString("    let f = fn() -> i32 { return 1 }\n")
	b.WriteString("    let field = Holder::\nmake().\nfield\n")
	b.WriteString("    let y: bool = 2 >\n        1\n")
	b.WriteString("    let z: i32 = 8 >>\n        2\n")
	b.WriteString("    let t: i32 = f()?\n        .value\n")
	b.WriteString("    v; field; y; z; t;\n")
	b.WriteString("}\n")
	file, diags := parseSource(b.String())
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(file.Decls) != 2 {
		t.Fatalf("declarations = %d, want 2", len(file.Decls))
	}
	fn := file.Decls[1].(*ast.FnDecl)
	assigns := 0
	for _, stmt := range fn.Body.Stmts {
		exprStmt, ok := stmt.(*ast.ExprStmt)
		if !ok {
			continue
		}
		if _, ok := exprStmt.Value.(*ast.AssignExpr); ok {
			assigns++
		}
	}
	if assigns != len(assignOps) {
		t.Fatalf("compound assignments = %d, want %d", assigns, len(assignOps))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestParseTurbofishCallWhitespaceCommentsAndCasts(t *testing.T) {
	t.Run("whitespace and comment before call arguments", func(t *testing.T) {
		cases := []struct {
			name   string
			source string
		}{
			{"space", "fn main() { let x: i32 = f::<i32> (1) }"},
			{"block comment", "fn main() { let x: i32 = f::<i32>/*c*/(1) }"},
			{"nested generic with space", "fn main() { let x: i32 = f::<Wrapper::<i32>> (1) }"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				file, diags := parseSource(tc.source)
				if len(diags) != 0 {
					t.Fatalf("unexpected diagnostics: %+v", diags)
				}
				fn := file.Decls[0].(*ast.FnDecl)
				let := fn.Body.Stmts[0].(*ast.LetStmt)
				call, ok := let.Value.(*ast.CallExpr)
				if !ok {
					t.Fatalf("value = %T, want call expression", let.Value)
				}
				callee, ok := call.Callee.(*ast.IdentExpr)
				if !ok || callee.Name.Text != "f" {
					t.Fatalf("callee = %#v, want f", call.Callee)
				}
				if len(call.TypeArgs) != 1 {
					t.Fatalf("type arguments = %#v, want 1", call.TypeArgs)
				}
				switch arg := call.TypeArgs[0].(type) {
				case *ast.TypeName:
					if tc.name == "nested generic with space" {
						if arg.Name.Text != "Wrapper" || len(arg.Args) != 1 {
							t.Fatalf("type argument = %#v, want Wrapper<i32>", arg)
						}
						inner, ok := arg.Args[0].(*ast.TypeName)
						if !ok || inner.Name.Text != "i32" {
							t.Fatalf("inner argument = %#v, want i32", arg.Args[0])
						}
					} else if arg.Name.Text != "i32" {
						t.Fatalf("type argument = %#v, want i32", arg)
					}
				default:
					t.Fatalf("type argument = %T, want type name", call.TypeArgs[0])
				}
				if len(call.Args) != 1 {
					t.Fatalf("call arguments = %#v, want 1", call.Args)
				}
				if lit, ok := call.Args[0].(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
					t.Fatalf("call argument = %#v, want integer 1", call.Args[0])
				}
			})
		}
	})

	t.Run("cast type arguments end before addition", func(t *testing.T) {
		file, diags := parseSource("fn main() { let z: i32 = x as Wrapper::<i32> + 1 }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[0].(*ast.FnDecl)
		add, ok := fn.Body.Stmts[0].(*ast.LetStmt).Value.(*ast.BinaryExpr)
		if !ok || add.Op.Kind != token.Plus {
			t.Fatalf("value = %#v, want addition", fn.Body.Stmts[0].(*ast.LetStmt).Value)
		}
		cast, ok := add.Left.(*ast.CastExpr)
		if !ok {
			t.Fatalf("add left = %T, want cast", add.Left)
		}
		typ, ok := cast.Type.(*ast.TypeName)
		if !ok || typ.Name.Text != "Wrapper" || len(typ.Args) != 1 {
			t.Fatalf("cast type = %#v, want Wrapper<i32>", cast.Type)
		}
		inner, ok := typ.Args[0].(*ast.TypeName)
		if !ok || inner.Name.Text != "i32" {
			t.Fatalf("cast type argument = %#v, want i32", typ.Args[0])
		}
		if lit, ok := add.Right.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
			t.Fatalf("add right = %#v, want integer 1", add.Right)
		}
	})
}

func TestParseShiftConstArgAST(t *testing.T) {
	file, diags := parseSource("type S = Outer::<Buffer::<N >> (1)>>")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	outer, ok := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
	if !ok || outer.Name.Text != "Outer" || len(outer.Args) != 1 {
		t.Fatalf("underlying = %#v, want Outer with one argument", file.Decls[0].(*ast.TypeDecl).Underlying)
	}
	buffer, ok := outer.Args[0].(*ast.TypeName)
	if !ok || buffer.Name.Text != "Buffer" || len(buffer.Args) != 1 {
		t.Fatalf("outer argument = %#v, want Buffer with one argument", outer.Args[0])
	}
	constArg, ok := buffer.Args[0].(*ast.ConstArgExpr)
	if !ok {
		t.Fatalf("buffer argument = %T, want const argument", buffer.Args[0])
	}
	shift, ok := constArg.Value.(*ast.BinaryExpr)
	if !ok || shift.Op.Kind != token.Shr {
		t.Fatalf("buffer argument = %#v, want shift expression", constArg.Value)
	}
	if ident, ok := shift.Left.(*ast.IdentExpr); !ok || ident.Name.Text != "N" {
		t.Fatalf("shift left = %#v, want N", shift.Left)
	}
	group, ok := shift.Right.(*ast.GroupExpr)
	if !ok {
		t.Fatalf("shift right = %T, want parenthesized operand", shift.Right)
	}
	if lit, ok := group.Value.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
		t.Fatalf("shift operand = %#v, want integer 1", group.Value)
	}
}

func TestParseMultilineUnparenthesizedConstArgsAST(t *testing.T) {
	cases := []struct {
		name   string
		source string
		op     token.Kind
		right  string
	}{
		{"gt", "type B = Buffer::<N >\n 0>", token.Gt, "0"},
		{"gt literal", "type B = Buffer::<2 >\n 0>", token.Gt, "0"},
		{"shr", "type B = Buffer::<N >>\n 1>", token.Shr, "1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			typ := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
			if len(typ.Args) != 1 {
				t.Fatalf("arguments = %#v, want 1", typ.Args)
			}
			constArg, ok := typ.Args[0].(*ast.ConstArgExpr)
			if !ok {
				t.Fatalf("argument = %T, want const argument", typ.Args[0])
			}
			bin, ok := constArg.Value.(*ast.BinaryExpr)
			if !ok || bin.Op.Kind != tc.op {
				t.Fatalf("argument value = %#v, want operator %s", constArg.Value, tc.op)
			}
			if lit, ok := bin.Right.(*ast.IntegerLit); !ok || lit.Value.Text != tc.right {
				t.Fatalf("right operand = %#v, want integer %s", bin.Right, tc.right)
			}
		})
	}
}

func TestParseParenthesizedConstArgExpressionsAST(t *testing.T) {
	t.Run("identifier paren continues with addition", func(t *testing.T) {
		file, diags := parseSource("type P = Buffer::<(N) + 1>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		constArg := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr)
		add, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || add.Op.Kind != token.Plus {
			t.Fatalf("const argument = %#v, want addition", constArg.Value)
		}
		group, ok := add.Left.(*ast.GroupExpr)
		if !ok {
			t.Fatalf("add left = %T, want group", add.Left)
		}
		if ident, ok := group.Value.(*ast.IdentExpr); !ok || ident.Name.Text != "N" {
			t.Fatalf("group value = %#v, want N", group.Value)
		}
		if lit, ok := add.Right.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
			t.Fatalf("add right = %#v, want integer 1", add.Right)
		}
	})

	t.Run("nested paren continues with addition", func(t *testing.T) {
		file, diags := parseSource("type P = Buffer::<((N)) + 1>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		constArg := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr)
		add, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || add.Op.Kind != token.Plus {
			t.Fatalf("const argument = %#v, want addition", constArg.Value)
		}
		outerGroup, ok := add.Left.(*ast.GroupExpr)
		if !ok {
			t.Fatalf("add left = %T, want outer group", add.Left)
		}
		innerGroup, ok := outerGroup.Value.(*ast.GroupExpr)
		if !ok {
			t.Fatalf("outer group value = %T, want inner group", outerGroup.Value)
		}
		if ident, ok := innerGroup.Value.(*ast.IdentExpr); !ok || ident.Name.Text != "N" {
			t.Fatalf("inner group value = %#v, want N", innerGroup.Value)
		}
	})

	t.Run("paren continues with field access", func(t *testing.T) {
		file, diags := parseSource("type P = Buffer::<(N).field>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		constArg := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr)
		field, ok := constArg.Value.(*ast.FieldExpr)
		if !ok || field.Field.Text != "field" {
			t.Fatalf("const argument = %#v, want field access", constArg.Value)
		}
		group, ok := field.Base.(*ast.GroupExpr)
		if !ok {
			t.Fatalf("field base = %T, want group", field.Base)
		}
		if ident, ok := group.Value.(*ast.IdentExpr); !ok || ident.Name.Text != "N" {
			t.Fatalf("group value = %#v, want N", group.Value)
		}
	})

	t.Run("paren continues with comparison operator", func(t *testing.T) {
		file, diags := parseSource("type P = Buffer::<(N) > 1>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		constArg := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr)
		cmp, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("const argument = %#v, want comparison", constArg.Value)
		}
		if _, ok := cmp.Left.(*ast.GroupExpr); !ok {
			t.Fatalf("comparison left = %T, want group", cmp.Left)
		}
	})

	t.Run("tuple identifier expressions continue with equality", func(t *testing.T) {
		file, diags := parseSource("type P = Buffer::<(a, b) == (c, d)>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		constArg := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName).Args[0].(*ast.ConstArgExpr)
		eq, ok := constArg.Value.(*ast.BinaryExpr)
		if !ok || eq.Op.Kind != token.Eq {
			t.Fatalf("const argument = %#v, want equality", constArg.Value)
		}
		for _, side := range []ast.Expr{eq.Left, eq.Right} {
			tuple, ok := side.(*ast.TupleLit)
			if !ok || len(tuple.Elems) != 2 {
				t.Fatalf("tuple operand = %#v, want 2-element tuple literal", side)
			}
			for _, elem := range tuple.Elems {
				if _, ok := elem.(*ast.IdentExpr); !ok {
					t.Fatalf("tuple element = %T, want identifier expression", elem)
				}
			}
		}
	})

	t.Run("tuple identifiers without continuation remain tuple type", func(t *testing.T) {
		file, diags := parseSource("type P = Pair::<(a, b), i32>")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		typ := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if len(typ.Args) != 2 {
			t.Fatalf("arguments = %#v, want 2", typ.Args)
		}
		if _, ok := typ.Args[0].(*ast.TupleType); !ok {
			t.Fatalf("first argument = %T, want tuple type", typ.Args[0])
		}
	})
}

func TestParseBodylessFunctionAtEOF(t *testing.T) {
	source := "@import(c_value)\nfn external()"
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(file.Decls) != 1 {
		t.Fatalf("declarations = %#v, want 1", file.Decls)
	}
	fn, ok := file.Decls[0].(*ast.FnDecl)
	if !ok || fn.Name.Text != "external" {
		t.Fatalf("declaration = %#v, want external function", file.Decls[0])
	}
	if fn.Body != nil {
		t.Fatalf("function body = %#v, want nil", fn.Body)
	}
	if len(fn.Attrs) != 1 || fn.Attrs[0].Name.Text != "import" || fn.Attrs[0].Arg.Text != "c_value" {
		t.Fatalf("attributes = %#v, want @import(c_value)", fn.Attrs)
	}
}

func TestParseQuestionLookaheadDeliversUnterminatedBlockComment(t *testing.T) {
	_, diags := parseSource("fn main() {\n    x?\n/* open")
	if len(diags) != 1 || diags[0].Code != report.UnterminatedBlockComment {
		t.Fatalf("diagnostics = %+v, want one unterminated-block-comment", diags)
	}
}
