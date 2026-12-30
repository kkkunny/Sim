package ast_test

import (
	"reflect"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

const exhaustiveASTSource = `@must_use
pub type Wrapper<T: Convert::<i32> & Copy, const N: usize> struct {
    pub mut value: T,
}

type Pair<A, B> struct {
    pub a: A,
    pub b: B,
}

type Choice enum {
    None,
    Some: i32,
    Marked = 3,
}

type Alias = Pair::<i32, i64>
type Nominal i32

@export(c_main)
pub fn generic<T: Convert::<i32>>(mut x: &T) -> Option::<i32> where T: Copy & Show {
    return Option::None
}

@import(c_value)
pub let mut GLOBAL: i32

pub const LIMIT: usize = 4

use pkg::thing as alias
use pkg::other as .

trait Parent: Convert::<i32> & Copy {
    type Item: Show
    const LIMIT: i32 = 4
    fn method<U: Copy>(self: &Self, x: U) -> i32 where U: Show
    fn defaulted(self: &Self) -> i32 {
        return 0
    }
}

trait Child<T>: Parent where T: Show {
    fn consume(x: T) -> i32
}

impl<T: Copy> Convert::<T> for Wrapper::<T, 1> where T: Show {
    type Item = T
    const LIMIT: i32 = 5
    fn convert(self: &Self) -> T {
        return self.value
    }
}

fn all_exprs() -> i32 {
    let mut n: i32 = 1
    let p: Pair::<i32, i64> = Pair::<i32, i64> { a: 1, b: 2 }
    let t: (i32, bool) = (1, true)
    let arr: [2]i32 = [1, 2]
    let f: (i32) -> i32 = fn(mut x: i32) -> i32 { return x }
    let c: i32 = const (1 + 2) as i32
    let mut v = &mut n
    let d = *v
    let b = {
        let inner: i32 = 1
        inner
    }
    if d > 0 {
        n = 2
    } else if d < 0 {
        n = 3
    } else {
        n = 4
    }
    for cond {
        break
    }
    for mut x in [1, 2] {
        continue
    }
    {
        let q = 1
        q;
    }
    let matched = match n {
        _ => 0,
        x => x,
        1 => 1,
        2.5 => 2,
        'c' => 3,
        "s" => 4,
        true => 5,
        -2 => 6,
        (a, b) => a,
        Shape::Unit => 0,
        Shape::Payload(v) => v,
        Shape::Pair((v, w)) => v,
    }
    let _ = matched
    let paren = (n)
    let idx = arr[0]
    let field = p.a
    let path = pkg::T::<i32>
    let call = f::<i32>(1)
    let tryv = Option::None?
    let b2 = true && !false || -n + +1 * 2 / 1 % 1 << 1 >> 1 & 1 | 2 ^ 3
    let cmp = n == 1
    let pt: pkg::T::<i32>
    let _ = (pt, b2, cmp, tryv)
    if false {
        return
    }
    return n
}

fn type_value() -> type {
    return i32
}

fn main() {}
`

var (
	declType     = reflect.TypeOf((*ast.Decl)(nil)).Elem()
	stmtType     = reflect.TypeOf((*ast.Stmt)(nil)).Elem()
	exprType     = reflect.TypeOf((*ast.Expr)(nil)).Elem()
	typeExprType = reflect.TypeOf((*ast.TypeExpr)(nil)).Elem()
	patternType  = reflect.TypeOf((*ast.Pattern)(nil)).Elem()
	traitRefType = reflect.TypeOf(&ast.TraitRef{})
	attrType     = reflect.TypeOf(&ast.Attr{})
)

func TestWalkVisitsEveryASTChildField(t *testing.T) {
	src := reader.New("exhaustive.sim", []byte(exhaustiveASTSource))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}

	// TypeDecl.Where 目前语法不写入，但 Walk 必须覆盖该字段；手动填充以验证。
	for _, decl := range file.Decls {
		td, ok := decl.(*ast.TypeDecl)
		if !ok || td.Name.Text != "Pair" {
			continue
		}
		td.Where = []*ast.Constraint{{
			Type:   &ast.TypeName{Name: token.Token{Kind: token.Ident, Text: "A"}},
			Colon:  token.Token{Kind: token.Colon, Text: ":"},
			Bounds: []*ast.TraitRef{{Segments: []token.Token{{Kind: token.Ident, Text: "Show"}}}},
		}}
	}

	visited := make(map[any]bool)
	ast.Walk(file, ast.Visitor{
		Decl:     func(node ast.Decl) { visited[node] = true },
		Stmt:     func(node ast.Stmt) { visited[node] = true },
		Expr:     func(node ast.Expr) { visited[node] = true },
		TypeExpr: func(node ast.TypeExpr) { visited[node] = true },
		Pattern:  func(node ast.Pattern) { visited[node] = true },
		TraitRef: func(node *ast.TraitRef) { visited[node] = true },
		Attr:     func(node *ast.Attr) { visited[node] = true },
	})

	expected := make(map[any]bool)
	collectASTNodes(reflect.ValueOf(file), expected)
	for node := range expected {
		if !visited[node] {
			t.Errorf("Walk did not visit %T", node)
		}
	}
	for node := range visited {
		if !expected[node] {
			t.Errorf("Walk visited node not reachable from File: %T", node)
		}
	}
	if len(expected) == 0 {
		t.Fatal("reflection collected no AST nodes")
	}
}

func collectASTNodes(v reflect.Value, out map[any]bool) {
	if !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		collectASTNodes(v.Elem(), out)
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		if v.Type().Elem().PkgPath() != "github.com/kkkunny/Sim/compiler/ast" {
			return
		}
		if isASTNodeType(v.Type()) {
			out[v.Interface()] = true
		}
		collectASTNodes(v.Elem(), out)
	case reflect.Struct:
		if v.Type().PkgPath() != "github.com/kkkunny/Sim/compiler/ast" {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			collectASTNodes(v.Field(i), out)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			collectASTNodes(v.Index(i), out)
		}
	}
}

func isASTNodeType(typ reflect.Type) bool {
	if typ == traitRefType || typ == attrType {
		return true
	}
	for _, iface := range []reflect.Type{declType, stmtType, exprType, typeExprType, patternType} {
		if typ.Implements(iface) {
			return true
		}
	}
	return false
}
