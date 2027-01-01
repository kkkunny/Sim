package dump_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/hir"
)

const dumpAllHIRSource = `type Point struct { x: i32, y: i32 }
type Color enum { Red, Green: i32 }

const LIMIT: i32 = 4
let mut COUNTER: i32 = 3

trait Named {
    fn name(self: &Self) -> i32
    fn label(self: &Self) -> i32 { return 1 }
}
trait Defaulted {
    fn defaulted(self: &Self) -> i32 { return 9 }
}
trait WhereWrapper where Self: Copy {
    fn run(self: Self) -> Self {
        let a = self
        let b = self
        let _ = (a, b)
        return self
    }
}
trait MethodWhereWrapper {
    type Item
    fn keep(self: &Self, x: Self::Item) -> Self::Item where Self::Item: Copy {
        let a = x
        let b = x
        let _ = b
        return a
    }
}
impl Named for Point {
    fn name(self: &Self) -> i32 { return self.x }
}
impl Point {
    fn sum(self: &Self) -> i32 { return self.x + self.y }
}

fn helper(x: i32) -> i32 {
    return x + LIMIT + COUNTER
}

fn identity<T>(x: T) -> T {
    let marker: T = x
    return marker
}

fn all(x: i32) -> i32 {
    let a: i32 = 1
    let b: bool = true
    let c: f64 = 2.5
    let s: str = "hi"
    let p: Point = Point { y: 2, x: a }
    let col: Color = Color::Green(7)
    let arr: [2]i32 = [1, 2]
    let tup: (i32, bool) = (1, true)
    let fv: (i32) -> i32 = helper
    let called: i32 = helper(a)
    let mut m: i32 = 0
    m = a
    m += a
    let bin: i32 = a + x
    let log: bool = b && !b
    let idx: i32 = arr[0]
    let tidx: bool = tup[1]
    let field: i32 = p.x
    let mut r: &i32 = &a
    let deref: i32 = *r
    let cast: i64 = a as i64
    let unary: i32 = -a
    let blk: i32 = {
        let inner: i32 = 1
        inner
    }
    let cond: i32 = if b { 1 } else { 2 }
    let matched: i32 = match col {
        Color::Red => 0,
        Color::Green(v) => v,
    }
    let matched2: i32 = match (a, b, s, c) {
        (_, true, "hi", 2.5) => 1,
        (v, _, _, _) => v,
    }
    let matched3: i32 = match a {
        1 => 1,
        _ => 0,
    }
    let matched4: i32 = match b {
        true => 1,
        false => 0,
    }
    for b {
        if b {
            continue
        }
        break
    }
    let loopv: i32 = for {
        break 42
    }
    let mut k: i32 = 1
    let closure: () -> i32 = fn() -> i32 { return k }
    let captureUse: i32 = closure()
    let generic: i32 = identity::<i32>(a)
    {
        let innerBlock: i32 = 2
        let _ = innerBlock
    }
    a;
    let _ = (p, tup, fv, called, bin, log, idx, tidx, field, deref, cast, unary, blk, cond, matched, matched2, matched3, matched4, loopv, captureUse, generic)
    return a
}

fn main() {
    let n: i32 = all(1)
    let _ = n
    {}
}
`

func TestDumpHIRCoversEveryHIRNodeKind(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("main.sim", []byte(dumpAllHIRSource))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	program = userOnlyProgram(program)

	seen := make(map[string]bool)
	hir.WalkProgram(program, hir.Visitor{
		Function:        func(node *hir.Function) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		Block:           func(node *hir.Block) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		Stmt:            func(node hir.Stmt) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		Expr:            func(node hir.Expr) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		Pattern:         func(node hir.Pattern) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		Capture:         func(node *hir.Capture) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		Local:           func(node *hir.Local) { seen[reflect.TypeOf(node).Elem().Name()] = true },
		NestedFunctions: true,
	})
	for _, name := range dumpHIRNodeTypeNames(t) {
		if !seen[name] {
			t.Errorf("dump coverage source does not produce HIR node type %s", name)
		}
	}

	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	output := got.String()
	if output == "" {
		t.Fatal("dump.HIR produced no output for exhaustive HIR program")
	}
	for _, want := range []string{
		"fn helper(x: i32) -> i32 {", "fn all(x: i32) -> i32 {", "fn main() -> unit {",
		"Color::Green", "match (a, b, s, c)", "for b", "break 42",
		"continue", "return", "Point { x: a, y: 2 } @eval[1,0]", "&a", "*r", "as i64",
		"let _ =", "fn defaulted(self: &Self) -> i32 {", "return 9",
		"trait WhereWrapper where Self: std::Copy { fn run(self: Self) -> Self {",
		"trait MethodWhereWrapper { fn keep(self: &Self, x: Self::Item) -> Self::Item where Self::Item: std::Copy",
		"fn name(self: &Point) -> i32 {", "return self.x",
		"impl Point { fn sum(self: &Point) -> i32 {", "return (self.x + self.y)",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("HIR dump output missing %q", want)
		}
	}
	for _, hidden := range []struct {
		name   string
		result string
		body   string
	}{
		{name: "fn $closure$", result: ") -> i32 {", body: "return k"},
		{name: "fn $generic$identity$", result: ") -> i32 {", body: "return marker"},
	} {
		idx := strings.Index(output, hidden.name)
		if idx < 0 {
			t.Errorf("HIR dump output missing hidden function %q", hidden.name)
			continue
		}
		snippet := output[idx:]
		if next := strings.Index(snippet[len(hidden.name):], "\nfn "); next >= 0 {
			snippet = snippet[:len(hidden.name)+next]
		}
		if !strings.Contains(snippet, hidden.result) {
			t.Errorf("HIR dump hidden function %q missing non-unit return %q:\n%s", hidden.name, hidden.result, snippet)
		}
		if !strings.Contains(snippet, hidden.body) {
			t.Errorf("HIR dump hidden function %q missing body %q:\n%s", hidden.name, hidden.body, snippet)
		}
	}
}

func dumpHIRNodeTypeNames(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob("../hir/*.go")
	if err != nil {
		t.Fatalf("glob hir sources: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("found no hir sources")
	}
	fset := token.NewFileSet()
	methods := make(map[string]map[string]bool)
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			ident, ok := recv.(*ast.Ident)
			if !ok {
				continue
			}
			if methods[ident.Name] == nil {
				methods[ident.Name] = make(map[string]bool)
			}
			methods[ident.Name][fn.Name.Name] = true
		}
	}
	seen := make(map[string]bool)
	for _, name := range []string{"Function", "Block", "Capture", "Local"} {
		seen[name] = true
	}
	for name, mset := range methods {
		if mset["exprNode"] || mset["stmtNode"] || mset["patternNode"] {
			seen[name] = true
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
