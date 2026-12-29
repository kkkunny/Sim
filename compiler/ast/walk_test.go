package ast_test

import (
	"fmt"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestWalkVisitsAllNodeKinds(t *testing.T) {
	source := `use a::b as c
type Arr = [2]i32
type Path p::q
type S struct { pub a: i32, b: [2]i32 }
const N: (i32, u8) = (1, 2)
let G: [2]i32 = [1, 2]
fn f(x: i32) -> [2]i32 {
    let y: p::q = x
    let mut z = foo::bar
    let w = g(1, 2.5, 'a', "s", true, -x, !true, x + 1, y[0], [1, 2], (x, 1), (x), 1 as i32)
    let s = S { a: 1, b: [1, 2] }
    let v = s.a
    z = w
    {
        break 1
    }
    for x < 1 {
        continue
    }
    if true {
        return [1, 2]
    } else {
        return [1, 2]
    }
    for {
        break
    }
}
`
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}

	visited := make(map[string]bool)
	ast.Walk(file, ast.Visitor{
		Decl:     func(node ast.Decl) { visited[fmt.Sprintf("%T", node)] = true },
		Stmt:     func(node ast.Stmt) { visited[fmt.Sprintf("%T", node)] = true },
		Expr:     func(node ast.Expr) { visited[fmt.Sprintf("%T", node)] = true },
		TypeExpr: func(node ast.TypeExpr) { visited[fmt.Sprintf("%T", node)] = true },
	})

	want := []string{
		"*ast.FnDecl", "*ast.ConstDecl", "*ast.LetDecl", "*ast.UseDecl", "*ast.TypeDecl",
		"*ast.BlockStmt", "*ast.LetStmt", "*ast.BreakStmt", "*ast.ContinueStmt", "*ast.ReturnStmt", "*ast.ExprStmt",
		"*ast.TypeName", "*ast.ArrayType", "*ast.TypePath", "*ast.TupleType",
		"*ast.IdentExpr", "*ast.PathExpr", "*ast.CallExpr", "*ast.IntegerLit", "*ast.FloatLit",
		"*ast.CharLit", "*ast.StringLit", "*ast.BoolLit", "*ast.AssignExpr", "*ast.BinaryExpr",
		"*ast.UnaryExpr", "*ast.BlockExpr", "*ast.IfExpr", "*ast.ForExpr", "*ast.CastExpr",
		"*ast.IndexExpr", "*ast.ArrayLit", "*ast.TupleLit", "*ast.StructLit", "*ast.FieldExpr", "*ast.GroupExpr",
	}
	for _, name := range want {
		if !visited[name] {
			t.Errorf("Walk did not visit %s", name)
		}
	}
}
