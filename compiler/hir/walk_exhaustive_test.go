package hir_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"testing"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

const exhaustiveHIRSource = `type Point struct { x: i32, y: i32 }
type Color enum { Red, Green: i32 }

const LIMIT: i32 = 4
let mut COUNTER: i32 = 3

trait Named {
    fn name(self: &Self) -> i32
    fn label(self: &Self) -> i32 { return 1 }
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
    {
        let innerBlock: i32 = 2
        let _ = innerBlock
    }
    a;
    let _ = (p, tup, fv, called, bin, log, idx, tidx, field, deref, cast, unary, blk, cond, matched, matched2, matched3, matched4, loopv, captureUse)
    return a
}

fn main() {
    let n: i32 = all(1)
    let _ = n
    {}
}
`

var (
	hirExprType     = reflect.TypeOf((*hir.Expr)(nil)).Elem()
	hirStmtType     = reflect.TypeOf((*hir.Stmt)(nil)).Elem()
	hirPatternType  = reflect.TypeOf((*hir.Pattern)(nil)).Elem()
	hirFunctionType = reflect.TypeOf(&hir.Function{})
	hirBlockType    = reflect.TypeOf(&hir.Block{})
	hirCaptureType  = reflect.TypeOf(&hir.Capture{})
	hirLocalType    = reflect.TypeOf(&hir.Local{})
)

func analyzeHIRSource(t *testing.T, source string) *hir.Program {
	t.Helper()
	src := reader.New("exhaustive.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	program := analyze.AnalyzePackages([]analyze.PackageInput{{Path: "", File: file}}, reporter)
	if reporter.HasErrors() {
		t.Fatalf("analyze diagnostics: %+v", reporter.Diagnostics())
	}
	if program == nil {
		t.Fatal("analyze returned nil program")
	}
	return program
}

func TestWalkVisitsEveryHIRChildField(t *testing.T) {
	program := analyzeHIRSource(t, exhaustiveHIRSource)

	visited := make(map[any]int)
	order := make([]any, 0)
	orderIndex := make(map[any]int)
	visit := func(node any) {
		if node == nil {
			return
		}
		visited[node]++
		if _, ok := orderIndex[node]; !ok {
			orderIndex[node] = len(order)
		}
		order = append(order, node)
	}
	hir.WalkProgram(program, hir.Visitor{
		Function:        func(node *hir.Function) { visit(node) },
		Block:           func(node *hir.Block) { visit(node) },
		Stmt:            func(node hir.Stmt) { visit(node) },
		Expr:            func(node hir.Expr) { visit(node) },
		Pattern:         func(node hir.Pattern) { visit(node) },
		Capture:         func(node *hir.Capture) { visit(node) },
		Local:           func(node *hir.Local) { visit(node) },
		NestedFunctions: true,
	})

	expected := make(map[any]int)
	parents := make(map[any]any)
	collectHIRNodes(reflect.ValueOf(program), nil, expected, parents)
	for node, count := range expected {
		if visited[node] != count {
			t.Errorf("Walk visited %T %d time(s), want %d", node, visited[node], count)
		}
	}
	for node, count := range visited {
		if expected[node] != count {
			t.Errorf("Walk visited node not reachable from Program: %T", node)
		}
	}
	for node, parent := range parents {
		if parent == nil {
			continue
		}
		parentIdx, parentOK := orderIndex[parent]
		nodeIdx, nodeOK := orderIndex[node]
		if !parentOK || !nodeOK {
			t.Errorf("Walk missing order entry for parent %T or child %T", parent, node)
			continue
		}
		if parentIdx >= nodeIdx {
			t.Errorf("Walk visited child %T at %d before parent %T at %d", node, nodeIdx, parent, parentIdx)
		}
	}
	if len(expected) == 0 {
		t.Fatal("reflection collected no HIR nodes")
	}
	if len(order) == 0 {
		t.Fatal("Walk visited no HIR nodes")
	}

	seenTypes := make(map[string]bool)
	for node := range expected {
		typ := reflect.TypeOf(node)
		for typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		seenTypes[typ.Name()] = true
	}
	for _, name := range allHIRNodeTypeNames(t) {
		if !seenTypes[name] {
			t.Errorf("exhaustive HIR source does not produce node type %s", name)
		}
	}
}

func TestWalkFnExprNestedFunctionsOption(t *testing.T) {
	program := analyzeHIRSource(t, `fn main() {
    let k: i32 = 1
    let f = fn() -> i32 { return k }
    let _ = f
    {}
}`)
	var mainFn *hir.Function
	for _, fn := range program.Packages[0].Functions {
		if fn.Name == "main" {
			mainFn = fn
		}
	}
	if mainFn == nil {
		t.Fatal("main function not found")
	}

	count := func(nested bool) (functions, captures, captureRefs int) {
		hir.WalkFunction(mainFn, hir.Visitor{
			Function:        func(*hir.Function) { functions++ },
			Capture:         func(*hir.Capture) { captures++ },
			NestedFunctions: nested,
			Expr: func(expr hir.Expr) {
				if _, ok := expr.(*hir.CaptureRef); ok {
					captureRefs++
				}
			},
		})
		return functions, captures, captureRefs
	}

	functions, captures, captureRefs := count(false)
	if functions != 1 || captures != 0 || captureRefs != 0 {
		t.Fatalf("WalkFunction(default) visited functions=%d captures=%d captureRefs=%d, want 1/0/0", functions, captures, captureRefs)
	}
	functions, captures, captureRefs = count(true)
	if functions != 2 || captures != 2 || captureRefs != 1 {
		t.Fatalf("WalkFunction(NestedFunctions) visited functions=%d captures=%d captureRefs=%d, want 2/2/1", functions, captures, captureRefs)
	}
}

func TestWalkExprVisitsStructFieldsInLayoutOrder(t *testing.T) {
	// 遍历器保持 HIR 字段顺序（声明布局顺序）；求值顺序由分析/lowering 通过 EvalOrder 处理。
	expr := &hir.StructLit{
		Fields:    []hir.Expr{&hir.IntLit{Value: 1}, &hir.IntLit{Value: 2}},
		EvalOrder: []int{1, 0},
	}
	var got []uint64
	hir.WalkExpr(expr, hir.Visitor{
		Expr: func(node hir.Expr) {
			if lit, ok := node.(*hir.IntLit); ok {
				got = append(got, lit.Value)
			}
		},
	})
	want := []uint64{1, 2}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("struct field visit order = %v, want %v", got, want)
	}
}

func TestWalkPackageOrdersImplMethodsDeterministically(t *testing.T) {
	pkg := &hir.Package{
		Impls: []*hir.TraitImpl{{
			Methods: map[string]*hir.Method{
				"zeta":  {Fn: &hir.Function{Name: "zeta"}},
				"alpha": {Fn: &hir.Function{Name: "alpha"}},
				"mid":   {Fn: &hir.Function{Name: "mid"}},
			},
		}},
	}
	for iter := 0; iter < 8; iter++ {
		var names []string
		hir.WalkPackage(pkg, hir.Visitor{
			Function: func(fn *hir.Function) { names = append(names, fn.Name) },
		})
		want := []string{"alpha", "mid", "zeta"}
		if len(names) != len(want) {
			t.Fatalf("walk order = %v, want %v", names, want)
		}
		for i := range want {
			if names[i] != want[i] {
				t.Fatalf("walk order = %v, want %v", names, want)
			}
		}
	}
}

func collectHIRNodes(v reflect.Value, parent any, counts map[any]int, parents map[any]any) {
	if !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		collectHIRNodes(v.Elem(), parent, counts, parents)
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		if v.Type().Elem().PkgPath() != "github.com/kkkunny/Sim/compiler/hir" {
			return
		}
		if isHIRNodeType(v.Type()) {
			node := v.Interface()
			counts[node]++
			if _, ok := parents[node]; !ok {
				parents[node] = parent
			}
			parent = node
		}
		collectHIRNodes(v.Elem(), parent, counts, parents)
	case reflect.Struct:
		if v.Type().PkgPath() != "github.com/kkkunny/Sim/compiler/hir" {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath != "" {
				continue
			}
			collectHIRNodes(v.Field(i), parent, counts, parents)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			collectHIRNodes(v.Index(i), parent, counts, parents)
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			collectHIRNodes(iter.Value(), parent, counts, parents)
		}
	}
}

func isHIRNodeType(typ reflect.Type) bool {
	if typ == hirFunctionType || typ == hirBlockType || typ == hirCaptureType || typ == hirLocalType {
		return true
	}
	return typ.Implements(hirExprType) || typ.Implements(hirStmtType) || typ.Implements(hirPatternType)
}

func allHIRNodeTypeNames(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "hir.go", nil, 0)
	if err != nil {
		t.Fatalf("parse hir.go: %v", err)
	}
	methods := make(map[string]map[string]bool)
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
	var out []string
	for name, mset := range methods {
		if !mset["exprNode"] && !mset["stmtNode"] && !mset["patternNode"] {
			continue
		}
		out = append(out, name)
	}
	out = append(out, "Function", "Block", "Capture", "Local")
	sort.Strings(out)
	return out
}
