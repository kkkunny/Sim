package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func frontendPackage(t *testing.T, source string) *hir.Package {
	t.Helper()
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	pkg := analyze.New(reporter).Analyze(file)
	if reporter.HasErrors() {
		t.Fatalf("analyze diagnostics: %+v", reporter.Diagnostics())
	}
	return pkg
}

func TestGenerateScalarBindings(t *testing.T) {
	pkg := frontendPackage(t, `fn main() {
    let a: i8 = 7
    let b: u64
    let c: bool = true
    let mut d: i16 = 1
    d = 2
    {
        let a = false
        a;
    }
    a; b; c; d;

{}}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "bindings")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"alloca i8",
		"store i8 7",
		"alloca i64",
		"store i64 0",
		"alloca i1",
		"store i1 true",
		"alloca i16",
		"store i16 1",
		"store i16 2",
		"load i8",
		"load i64",
		"load i1",
		"load i16",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}

func TestGenerateArithmeticInstructions(t *testing.T) {
	pkg := frontendPackage(t, `fn main() {
    let a: i32 = 5
    let b: i32 = 2
    let s: i32 = a + b * 3 - a / b % 2
    let u: u8 = 7
    let w: u8 = u / 2 % 3
    let m: u16 = 3 * 4
    s; w; m;

{}}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "arithmetic")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"add i32",
		"sub i32",
		"llvm.smul.with.overflow.i32",
		"llvm.umul.with.overflow.i16",
		"sdiv i32",
		"srem i32",
		"udiv i8",
		"urem i8",
		"llvm.trap",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}

func TestGenerateUnaryInstructions(t *testing.T) {
	pkg := frontendPackage(t, `fn main() {
    let flag: bool = true
    let x: i32 = 5
    let a: i32 = -x
    let b: i32 = +a
    let c: bool = !flag
    let d: i32 = x + 1 * 2
    flag; a; b; c; d;

{}}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "unary")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"sub i32 0,",
		"xor i1",
		"add i32",
		"llvm.smul.with.overflow.i32",
		"llvm.trap",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}

func TestGenerateGroupingPrecedence(t *testing.T) {
	pkg := frontendPackage(t, `fn main() {
    let x: i32 = 5
    let d: i32 = (x + 1) * 2
    x; d;

{}}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "grouping")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"add i32",
		"llvm.smul.with.overflow.i32",
		"llvm.trap",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}

func TestGenerateModule(t *testing.T) {
	pkg := &hir.Package{Functions: []*hir.Function{
		{Name: "main", Body: &hir.Block{}},
		{Name: "helper", Body: &hir.Block{Stmts: []hir.Stmt{&hir.BlockStmt{Block: &hir.Block{}}}}},
	}}

	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "test")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()

	for _, want := range []string{
		"define internal void @_sim_fn_6d61696e()",
		"define internal void @_sim_fn_68656c706572()",
		"define i32 @main(i32",
		"call void @_sim_fn_6d61696e()",
		"ret i32 0",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}
