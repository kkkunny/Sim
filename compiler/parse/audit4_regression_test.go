package parse_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func generateAlternatingTypeArgs(depth int) string {
	s := "i32"
	for i := 0; i < depth; i++ {
		if i%2 == 0 {
			s = "A::<" + s + " > 0 >"
		} else {
			s = "B::<" + s + " > (1)"
		}
	}
	return "type T = " + s + "\nfn main() {}"
}

func TestParseAlternatingNestedTypeArgsBoundedWork(t *testing.T) {
	cases := []struct {
		name     string
		depth    int
		wantDiag bool
	}{
		{name: "valid odd depth", depth: 61, wantDiag: false},
		{name: "malformed even depth", depth: 60, wantDiag: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := generateAlternatingTypeArgs(tc.depth)
			start := time.Now()
			_, diags := parseSource(source)
			elapsed := time.Since(start)
			if elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing alternating nested type arguments depth %d took %s, want <%s", tc.depth, elapsed, parsePerfDeadline())
			}
			if tc.wantDiag && len(diags) == 0 {
				t.Fatalf("expected a diagnostic for malformed nested type arguments")
			}
			if !tc.wantDiag && len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
		})
	}
}

func TestParseTypeArgNestingLimitDiagnostic(t *testing.T) {
	const depth = 1100
	var b strings.Builder
	b.WriteString("type X = ")
	for i := 0; i < depth; i++ {
		b.WriteString("Box::<")
	}
	b.WriteString("i32")
	for i := 0; i < depth; i++ {
		b.WriteString(">")
	}
	start := time.Now()
	_, diags := parseSource(b.String())
	if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing excessive type argument nesting took %s, want <%s", elapsed, parsePerfDeadline())
	}
	if len(diags) != 1 || diags[0].Code != report.InvalidTypeArguments {
		t.Fatalf("diagnostics = %+v, want one invalid-type-arguments", diags)
	}
}

func traitRefNames(bounds []*ast.TraitRef) []string {
	names := make([]string, 0, len(bounds))
	for _, bound := range bounds {
		if bound == nil || len(bound.Segments) == 0 {
			names = append(names, "")
			continue
		}
		names = append(names, bound.Segments[0].Text)
	}
	return names
}

func TestParseTraitBoundsWithGenericCloserBeforeAmpersand(t *testing.T) {
	typeParamCases := []struct {
		name   string
		source string
		kind   string
	}{
		{
			name:   "type alias",
			source: "type X<T: Foo::<i32> & Bar> = i32\n",
			kind:   "alias",
		},
		{
			name:   "struct",
			source: "type X<T: Foo::<i32> & Bar> struct { pub value: T }\n",
			kind:   "struct",
		},
		{
			name:   "enum",
			source: "type X<T: Foo::<i32> & Bar> enum { A }\n",
			kind:   "enum",
		},
	}
	for _, tc := range typeParamCases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			decl, ok := file.Decls[0].(*ast.TypeDecl)
			if !ok || len(decl.TypeParams) != 1 || len(decl.TypeParams[0].Bounds) != 2 {
				t.Fatalf("declaration = %#v, want one type parameter with two bounds", file.Decls[0])
			}
			names := traitRefNames(decl.TypeParams[0].Bounds)
			if names[0] != "Foo" || names[1] != "Bar" {
				t.Fatalf("bounds = %v, want [Foo Bar]", names)
			}
		})
	}

	t.Run("where clause", func(t *testing.T) {
		file, diags := parseSource("fn f<T>() where T: Foo::<i32> & Bar {}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[0].(*ast.FnDecl)
		if len(fn.Where) != 1 || len(fn.Where[0].Bounds) != 2 {
			t.Fatalf("where constraints = %#v, want one constraint with two bounds", fn.Where)
		}
		names := traitRefNames(fn.Where[0].Bounds)
		if names[0] != "Foo" || names[1] != "Bar" {
			t.Fatalf("bounds = %v, want [Foo Bar]", names)
		}
	})

	t.Run("supertrait bounds", func(t *testing.T) {
		file, diags := parseSource("trait Baz: Foo::<i32> & Bar {}\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		trait := file.Decls[0].(*ast.TraitDecl)
		if len(trait.Supertraits) != 2 {
			t.Fatalf("supertraits = %#v, want two", trait.Supertraits)
		}
		names := traitRefNames(trait.Supertraits)
		if names[0] != "Foo" || names[1] != "Bar" {
			t.Fatalf("supertraits = %v, want [Foo Bar]", names)
		}
	})
}

func TestParseMixedComparisonConstArgAndCloserBoundaries(t *testing.T) {
	t.Run("call arguments after mixed type argument list", func(t *testing.T) {
		source := "fn f<A, B>() {}\nfn main() { let x = f::<1 > 0, i32>(1) }"
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[1].(*ast.FnDecl)
		call, ok := fn.Body.Stmts[0].(*ast.LetStmt).Value.(*ast.CallExpr)
		if !ok {
			t.Fatalf("value = %T, want call expression", fn.Body.Stmts[0].(*ast.LetStmt).Value)
		}
		if len(call.TypeArgs) != 2 || len(call.Args) != 1 {
			t.Fatalf("call = %#v, want two type arguments and one call argument", call)
		}
		first, ok := call.TypeArgs[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("first type argument = %T, want const argument", call.TypeArgs[0])
		}
		if cmp, ok := first.Value.(*ast.BinaryExpr); !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("first type argument value = %#v, want `>` comparison", first.Value)
		}
		if typ, ok := call.TypeArgs[1].(*ast.TypeName); !ok || typ.Name.Text != "i32" {
			t.Fatalf("second type argument = %#v, want i32", call.TypeArgs[1])
		}
	})

	t.Run("zero-argument call after comparison type argument", func(t *testing.T) {
		source := "fn flag<const B: bool>() {}\nfn main() { let x = flag::<2 > 0>() }"
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[1].(*ast.FnDecl)
		call, ok := fn.Body.Stmts[0].(*ast.LetStmt).Value.(*ast.CallExpr)
		if !ok {
			t.Fatalf("value = %T, want call expression", fn.Body.Stmts[0].(*ast.LetStmt).Value)
		}
		if len(call.TypeArgs) != 1 || len(call.Args) != 0 {
			t.Fatalf("call = %#v, want one type argument and no call arguments", call)
		}
		arg, ok := call.TypeArgs[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("type argument = %T, want const argument", call.TypeArgs[0])
		}
		if cmp, ok := arg.Value.(*ast.BinaryExpr); !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("type argument value = %#v, want `>` comparison", arg.Value)
		}
	})

	t.Run("index postfix after comparison type argument", func(t *testing.T) {
		source := "type F<T> = T\nfn main() { let x = F::<2 > 0>[0] }"
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		fn := file.Decls[1].(*ast.FnDecl)
		index, ok := fn.Body.Stmts[0].(*ast.LetStmt).Value.(*ast.IndexExpr)
		if !ok {
			t.Fatalf("value = %T, want index expression", fn.Body.Stmts[0].(*ast.LetStmt).Value)
		}
		path, ok := index.Base.(*ast.PathExpr)
		if !ok || len(path.TypeArgs) != 1 {
			t.Fatalf("index base = %#v, want path with one type argument", index.Base)
		}
		arg, ok := path.TypeArgs[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("type argument = %T, want const argument", path.TypeArgs[0])
		}
		if cmp, ok := arg.Value.(*ast.BinaryExpr); !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("type argument value = %#v, want `>` comparison", arg.Value)
		}
		if lit, ok := index.Index.(*ast.IntegerLit); !ok || lit.Value.Text != "0" {
			t.Fatalf("index = %#v, want integer 0", index.Index)
		}
	})
}

func TestParseMixedArrayBorrowAndTupleConstArgsFallback(t *testing.T) {
	parseArg := func(t *testing.T, source string) ast.TypeExpr {
		t.Helper()
		file, diags := parseSource(source)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		decl, ok := file.Decls[1].(*ast.TypeDecl)
		if !ok {
			t.Fatalf("second declaration = %T, want type declaration", file.Decls[1])
		}
		typ, ok := decl.Underlying.(*ast.TypeName)
		if !ok || typ.Name.Text != "Buffer" || len(typ.Args) != 1 {
			t.Fatalf("underlying = %#v, want Buffer with one argument", decl.Underlying)
		}
		return typ.Args[0]
	}

	t.Run("tuple with array literal", func(t *testing.T) {
		arg := parseArg(t, "type Buffer<T> = T\ntype X = Buffer::<(1, [0])>\n")
		constArg, ok := arg.(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", arg)
		}
		tuple, ok := constArg.Value.(*ast.TupleLit)
		if !ok || len(tuple.Elems) != 2 {
			t.Fatalf("argument value = %#v, want 2-element tuple literal", constArg.Value)
		}
		if _, ok := tuple.Elems[0].(*ast.IntegerLit); !ok {
			t.Fatalf("first tuple element = %T, want integer", tuple.Elems[0])
		}
		if array, ok := tuple.Elems[1].(*ast.ArrayLit); !ok || len(array.Elems) != 1 {
			t.Fatalf("second tuple element = %#v, want one-element array literal", tuple.Elems[1])
		}
	})

	t.Run("tuple with borrow of generic call", func(t *testing.T) {
		arg := parseArg(t, "type Buffer<T> = T\ntype X = Buffer::<(1, &T::<i32>(2))>\n")
		constArg, ok := arg.(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", arg)
		}
		tuple, ok := constArg.Value.(*ast.TupleLit)
		if !ok || len(tuple.Elems) != 2 {
			t.Fatalf("argument value = %#v, want 2-element tuple literal", constArg.Value)
		}
		borrow, ok := tuple.Elems[1].(*ast.BorrowExpr)
		if !ok {
			t.Fatalf("second tuple element = %T, want borrow expression", tuple.Elems[1])
		}
		call, ok := borrow.Value.(*ast.CallExpr)
		if !ok || len(call.TypeArgs) != 1 || len(call.Args) != 1 {
			t.Fatalf("borrow operand = %#v, want generic call with one type argument and one argument", borrow.Value)
		}
	})

	t.Run("borrow generic call then array in tuple", func(t *testing.T) {
		arg := parseArg(t, "type Buffer<T> = T\ntype X = Buffer::<(&T::<i32>(2), [0])>\n")
		constArg, ok := arg.(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", arg)
		}
		tuple, ok := constArg.Value.(*ast.TupleLit)
		if !ok || len(tuple.Elems) != 2 {
			t.Fatalf("argument value = %#v, want 2-element tuple literal", constArg.Value)
		}
		if _, ok := tuple.Elems[0].(*ast.BorrowExpr); !ok {
			t.Fatalf("first tuple element = %T, want borrow expression", tuple.Elems[0])
		}
		if _, ok := tuple.Elems[1].(*ast.ArrayLit); !ok {
			t.Fatalf("second tuple element = %T, want array literal", tuple.Elems[1])
		}
	})

	t.Run("array literal argument", func(t *testing.T) {
		arg := parseArg(t, "type Buffer<T> = T\ntype X = Buffer::<[0]>\n")
		constArg, ok := arg.(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("argument = %T, want const argument", arg)
		}
		array, ok := constArg.Value.(*ast.ArrayLit)
		if !ok || len(array.Elems) != 1 {
			t.Fatalf("argument value = %#v, want one-element array literal", constArg.Value)
		}
	})

	t.Run("both type and expression fallback fail surface original type error", func(t *testing.T) {
		_, diags := parseSource("type Buffer<T> = T\ntype X = Buffer::<[0, 1>\n")
		if len(diags) != 1 || diags[0].Code != report.ExpectedToken {
			t.Fatalf("diagnostics = %+v, want one expected-token", diags)
		}
	})
}

func TestParseQuestionContinuationBeforeComparisonShiftAndClosers(t *testing.T) {
	t.Run("greater than", func(t *testing.T) {
		file, diags := parseSource("fn main() { let y: bool = o?\n > 0 }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		value := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value
		cmp, ok := value.(*ast.BinaryExpr)
		if !ok || cmp.Op.Kind != token.Gt {
			t.Fatalf("value = %#v, want `>` comparison", value)
		}
		if _, ok := cmp.Left.(*ast.TryExpr); !ok {
			t.Fatalf("comparison left = %T, want try expression", cmp.Left)
		}
	})

	t.Run("shift", func(t *testing.T) {
		file, diags := parseSource("fn main() { let z: i32 = o?\n >> 1 }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		value := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value
		shift, ok := value.(*ast.BinaryExpr)
		if !ok || shift.Op.Kind != token.Shr {
			t.Fatalf("value = %#v, want `>>` shift", value)
		}
		if _, ok := shift.Left.(*ast.TryExpr); !ok {
			t.Fatalf("shift left = %T, want try expression", shift.Left)
		}
	})

	t.Run("generic closer after question mark", func(t *testing.T) {
		file, diags := parseSource("fn main() { let x = f::<a?\n>() }")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		call, ok := file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value.(*ast.CallExpr)
		if !ok || len(call.TypeArgs) != 1 || len(call.Args) != 0 {
			t.Fatalf("value = %#v, want zero-argument generic call with one type argument", file.Decls[0].(*ast.FnDecl).Body.Stmts[0].(*ast.LetStmt).Value)
		}
		constArg, ok := call.TypeArgs[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("type argument = %T, want const argument", call.TypeArgs[0])
		}
		if _, ok := constArg.Value.(*ast.TryExpr); !ok {
			t.Fatalf("type argument value = %T, want try expression", constArg.Value)
		}
	})

	t.Run("nested generic closers after question mark", func(t *testing.T) {
		file, diags := parseSource("type X = Outer::<Inner::<a?\n>>\n")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
		outer, ok := file.Decls[0].(*ast.TypeDecl).Underlying.(*ast.TypeName)
		if !ok || outer.Name.Text != "Outer" || len(outer.Args) != 1 {
			t.Fatalf("underlying = %#v, want Outer with one argument", file.Decls[0].(*ast.TypeDecl).Underlying)
		}
		inner, ok := outer.Args[0].(*ast.TypeName)
		if !ok || inner.Name.Text != "Inner" || len(inner.Args) != 1 {
			t.Fatalf("outer argument = %#v, want Inner with one argument", outer.Args[0])
		}
		constArg, ok := inner.Args[0].(*ast.ConstArgExpr)
		if !ok {
			t.Fatalf("inner argument = %T, want const argument", inner.Args[0])
		}
		if _, ok := constArg.Value.(*ast.TryExpr); !ok {
			t.Fatalf("inner argument value = %T, want try expression", constArg.Value)
		}
	})
}
