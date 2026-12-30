package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/lower"
)

func frontendProgram(t *testing.T, source string) *lir.Program {
	t.Helper()
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte(source))
	if program == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	lowered, err := lower.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	return lowered
}

func TestGenerateScalarBindings(t *testing.T) {
	program := frontendProgram(t, `fn main() {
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

	if err := codegen.Generate(ctx, module, program); err != nil {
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
	program := frontendProgram(t, `fn main() {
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

	if err := codegen.Generate(ctx, module, program); err != nil {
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
	program := frontendProgram(t, `fn main() {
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

	if err := codegen.Generate(ctx, module, program); err != nil {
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
	program := frontendProgram(t, `fn main() {
    let x: i32 = 5
    let d: i32 = (x + 1) * 2
    x; d;

{}}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "grouping")
	defer module.Close()

	if err := codegen.Generate(ctx, module, program); err != nil {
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

func TestGenerateEnumLayout(t *testing.T) {
	program := frontendProgram(t, `type Single enum { Only: i64 }
type TaglessUnit enum { One }
type Multi enum { A, B: i64 }
fn main() {
    let a = Single::Only(7)
    let b = TaglessUnit::One
    let c = Multi::B(9)
    a; b; c;
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "enum")
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	defer module.Close()

	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"alloca i64, align 8",
		"store i64 7, ptr",
		"alloca {}, align 8",
		"alloca { i8, [1 x i64] }, align 8",
		"store i8 1,",
		"store i64 9,",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
}

func TestGenerateModule(t *testing.T) {
	program := frontendProgram(t, "fn main() {}\nfn helper() {}")

	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "test")
	defer module.Close()

	if err := codegen.Generate(ctx, module, program); err != nil {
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

func TestGenerateCopyStructUsesValueSemanticsWithoutRuntimeTraitCode(t *testing.T) {
	program := frontendProgram(t, `type Pair struct { mut x: i32, y: i32 }
impl Copy for Pair {}
fn main() {
    let a = Pair { x: 1, y: 2 }
    let mut b = a
    b.x = 9
    a; b;
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "copy")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")

	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if got := strings.Count(text, "define "); got != 2 {
		t.Fatalf("module has %d function definitions, want main wrapper and sim main only:\n%s", got, text)
	}
	if strings.Count(text, "define ") != 2 || !strings.Contains(text, "getelementptr { i32, i32 }") || !strings.Contains(text, "store i32 9,") {
		t.Fatalf("copy struct assignment was not lowered by value:\n%s", text)
	}
}

func TestGenerateScratchAllocasStayInEntryBlockAndStringsDedup(t *testing.T) {
	program := frontendProgram(t, `type E enum { A, B: i32 }
@repr(c)
type Big struct {
    pub a: i64,
    pub b: i64,
    pub c: i64,
}
impl Copy for Big {}
@export(cid)
fn id(p: Big) -> Big { return p }
fn main() {
    let mut i: usize = 0
    let mut ok: bool = true
    for i < 3 {
        let e = E::B(7)
        let same: bool = "aa" == "aa"
        let b = id(Big { a: 1, b: 2, c: 3 })
        let eok: bool = match e {
            E::A => false,
            E::B(n) => n == 7,
        }
        ok = ok && same && eok && b.a == 1
        i = i + 1
    }
    let _ = ok
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "scratch")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if !strings.Contains(text, "alloca") {
		t.Fatalf("expected stack allocas in generated module:\n%s", text)
	}
	inFunction := false
	seenEntry := false
	outsideEntry := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "define ") {
			inFunction = true
			seenEntry = false
			outsideEntry = false
			continue
		}
		if !inFunction {
			continue
		}
		if trimmed == "}" {
			inFunction = false
			continue
		}
		if strings.HasSuffix(trimmed, ":") {
			if trimmed == "entry:" && !seenEntry {
				seenEntry = true
			} else {
				outsideEntry = true
			}
		}
		if !outsideEntry && strings.Contains(trimmed, "alloca ") {
			continue
		}
		if outsideEntry && strings.Contains(trimmed, "alloca ") {
			t.Fatalf("scratch alloca emitted outside entry block: %s\n%s", trimmed, text)
		}
	}
	stringGlobals := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "internal constant [") && strings.Contains(line, "_sim_str_") {
			stringGlobals++
		}
	}
	if stringGlobals != 1 {
		t.Fatalf("identical string literal emitted %d globals, want 1:\n%s", stringGlobals, text)
	}
}

func TestGenerateMoveWithoutRuntimeOwnershipHelpers(t *testing.T) {
	program := frontendProgram(t, `type Pair struct { text: str, n: i32 }
fn make() -> Pair {
    return Pair { text: "x", n: 1 }
}
fn take(p: Pair) -> i32 {
    return p.n
}
fn main() {
    let mut p = make()
    let q = p
    p = make()
    let r = take(q)
    let ok: bool = r == 1
    if ok {
    } else {
        let bad: i32 = 1 / 0
        bad;
        {}
    }
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "move")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")

	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, forbidden := range []string{"malloc", "clone"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("move lowering emitted unexpected runtime helper %q:\n%s", forbidden, text)
		}
	}
	// str 是拥有所有权的值：生成的 drop glue 必须检查 owned 标志并对堆分配串调用 free。
	if !strings.Contains(text, "str.owned") || !strings.Contains(text, "@free") {
		t.Fatalf("str drop glue must release owned heap storage:\n%s", text)
	}
}
