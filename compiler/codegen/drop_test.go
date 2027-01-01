package codegen_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestGenerateDropsStructFieldsInDeclarationOrder(t *testing.T) {
	program := frontendProgram(t, `type A struct {
    mut x: i32,
}
impl Drop for A {
    fn drop(self: &mut Self) {
        let seen: bool = self.x == 0
        let _ = seen
    }
}
type B struct {
    mut y: i32,
}
impl Drop for B {
    fn drop(self: &mut Self) {
        let seen: bool = self.y == 0
        let _ = seen
    }
}
type Pair struct {
    a: A,
    b: B,
}
fn main() {
    let pair = Pair { a: A { x: 1 }, b: B { y: 2 } }
    let seen: bool = pair.a.x == 1 && pair.b.y == 2
    let _ = seen
    {}
}`)
	symA := dropMethodSymbol(t, program, "A")
	symB := dropMethodSymbol(t, program, "B")
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "drop-order")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	posA := strings.Index(text, "call void @"+symA+"(")
	posB := strings.Index(text, "call void @"+symB+"(")
	if posA < 0 || posB < 0 {
		t.Fatalf("missing drop calls for A (%d) or B (%d):\n%s", posA, posB, text)
	}
	if posA >= posB {
		t.Fatalf("field drop order should be a then b, got A at %d and B at %d:\n%s", posA, posB, text)
	}
}

func TestGenerateTrapPathHasNoDropCalls(t *testing.T) {
	program := frontendProgram(t, `type Guard struct {
    mut trap: bool,
}
impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: bool = self.trap
        let _ = seen
    }
}
fn helper() -> i32 {
    let bad: i32 = 1 / 0
    return bad
}
fn main() {
    let guard = Guard { trap: true }
    let seen: bool = guard.trap
    let _ = seen
    let h: i32 = helper()
    let _ = h
    let bad: i32 = 1 / 0
    let _ = bad
    {}
}`)
	sym := dropMethodSymbol(t, program, "Guard")
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "drop-trap")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if !strings.Contains(text, "call void @"+sym+"(") {
		t.Fatalf("expected drop call in normal cleanup path:\n%s", text)
	}
	mainFn := findFunctionIR(text, mangle.FunctionSymbolKey(program.Main.Symbol))
	if mainFn == "" {
		t.Fatalf("missing main function IR:\n%s", text)
	}
	trapBlock := findBlock(mainFn, "trap:")
	if trapBlock == "" {
		t.Fatalf("missing trap block in main:\n%s", mainFn)
	}
	if strings.Contains(trapBlock, "@"+sym) {
		t.Fatalf("trap block must not call Drop:\n%s", trapBlock)
	}
}

func dropMethodSymbol(t *testing.T, program *lir.Program, typeName string) string {
	t.Helper()
	for _, pkg := range program.Packages {
		for _, fn := range pkg.Functions {
			if fn.DisplayName == "Drop::drop for "+typeName {
				return mangle.FunctionSymbolKey(fn.Symbol)
			}
		}
	}
	t.Fatalf("drop method for %s not found", typeName)
	return ""
}

func findFunctionIR(moduleText, symbol string) string {
	lines := strings.Split(moduleText, "\n")
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "define ") && strings.Contains(trimmed, "@"+symbol+"(") {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var b strings.Builder
	for i := start; i < len(lines); i++ {
		line := lines[i]
		b.WriteString(line)
		b.WriteByte('\n')
		if strings.TrimSpace(line) == "}" {
			break
		}
	}
	return b.String()
}

func findBlock(moduleText, label string) string {
	lines := strings.Split(moduleText, "\n")
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == label || strings.HasPrefix(trimmed, label+" ") || strings.HasPrefix(trimmed, label+";") {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var b strings.Builder
	for i := start + 1; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "}" {
			break
		}
		if strings.HasSuffix(strings.TrimSpace(strings.SplitN(trimmed, ";", 2)[0]), ":") {
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

const largeBoolMaskThreshold = 2

var largeBoolArrayPattern = regexp.MustCompile(`\[(\d+) x i1\]`)

func largeBoolArrayTypes(text string) []string {
	var found []string
	for _, match := range largeBoolArrayPattern.FindAllStringSubmatch(text, -1) {
		n, err := strconv.ParseUint(match[1], 10, 64)
		if err != nil || n < largeBoolMaskThreshold {
			continue
		}
		found = append(found, match[0])
	}
	return found
}

func TestGenerateLargeCopyDropMasksStayCompact(t *testing.T) {
	var source strings.Builder
	source.WriteString(`let mut DROPS: i32 = 0
type Nested struct {
    arr: [256]i32,
    pair: (i32, i32),
}
impl Copy for Nested {}
type Holder struct {
    mut nested: Nested,
}
impl Drop for Holder {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}
type Big struct {
    mut arr: [1000]i32,
    mut holder: Holder,
}
impl Drop for Big {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 10
    }
}
fn make(v: i32) -> () -> i32 {
    let mut arr: [256]i32
    let h = Holder { nested: Nested { arr: arr, pair: (v, v + 1) } }
    return fn() -> i32 { return h.nested.arr[255] + h.nested.pair[0] + h.nested.pair[1] }
}
fn main() {
    let mut zeros: [1000]i32
    let mut big = Big { arr: zeros, holder: Holder { nested: Nested { arr: [`)
	for i := 1; i <= 256; i++ {
		if i > 1 {
			source.WriteString(", ")
		}
		fmt.Fprintf(&source, "%d", i)
	}
	source.WriteString(`], pair: (1, 2) } } }
    let w = big
    let f = make(9)
    let n: i32 = f()
    let seen: i32 = w.arr[999] + n
    let _ = seen
    big.arr = zeros
    big.holder = Holder { nested: Nested { arr: w.holder.nested.arr, pair: (1, 2) } }
    {}
}`)
	program := frontendProgram(t, source.String())
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "compact-masks")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if found := largeBoolArrayTypes(text); len(found) > 0 {
		t.Fatalf("module materialized per-element bool mask type(s) %v", found)
	}
}

func TestGenerateNestedMultidimCopyDropMasksStayCompact(t *testing.T) {
	program := frontendProgram(t, `let mut DROPS: i32 = 0
type Nested struct {
    grid: [8][256]i32,
    pair: (i32, i32),
}
impl Copy for Nested {}
type Holder struct {
    mut nested: Nested,
}
impl Drop for Holder {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}
type Big struct {
    mut grid: [8][256]i32,
    mut holder: Holder,
}
impl Drop for Big {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 10
    }
}
fn make(v: i32) -> () -> i32 {
    let mut grid: [8][256]i32
    let h = Holder { nested: Nested { grid: grid, pair: (v, v + 1) } }
    return fn() -> i32 { return h.nested.grid[7][255] + h.nested.pair[0] + h.nested.pair[1] }
}
fn main() {
    let mut grid: [8][256]i32
    let mut big = Big { grid: grid, holder: Holder { nested: Nested { grid: grid, pair: (1, 2) } } }
    let w = big
    let f = make(9)
    let n: i32 = f()
    let seen: i32 = w.grid[7][255] + w.holder.nested.grid[0][0] + n
    let _ = seen
    big.grid = grid
    big.holder = Holder { nested: Nested { grid: w.holder.nested.grid, pair: (1, 2) } }
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "nested-compact-masks")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if found := largeBoolArrayTypes(text); len(found) > 0 {
		t.Fatalf("module materialized nested per-element bool mask type(s) %v", found)
	}
}

func TestGenerateEnumAndConstGenericCopyDropMasksStayCompact(t *testing.T) {
	program := frontendProgram(t, `let mut DROPS: i32 = 0

type Nested<const N: usize> struct {
    arr: [N]i32,
    pair: (i32, i32),
}

impl Copy for Nested::<32> {}

type Choice enum {
    Empty,
    Some: Nested::<32>,
}

impl Copy for Choice {}

type Holder struct {
    mut choice: Choice,
}

impl Drop for Holder {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}

fn make(v: i32) -> () -> i32 {
    let mut arr: [32]i32
    let c = Choice::Some(Nested { arr: arr, pair: (v, v + 1) })
    return fn() -> i32 {
        return match c {
            Choice::Empty => 0,
            Choice::Some(n) => n.arr[31] + n.pair[0] + n.pair[1],
        }
    }
}

fn main() {
    let mut arr: [32]i32
    let mut h = Holder { choice: Choice::Some(Nested { arr: arr, pair: (1, 2) }) }
    let w = h
    let f = make(3)
    let a: i32 = f()
    let m = w.choice
    let b: i32 = match m {
        Choice::Empty => 0,
        Choice::Some(n) => n.arr[0] + n.pair[0] + n.pair[1],
    }
    let seen: i32 = a + b
    let _ = seen
    h.choice = Choice::Some(Nested { arr: arr, pair: (4, 5) })
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "enum-const-masks")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if found := largeBoolArrayTypes(module.String()); len(found) > 0 {
		t.Fatalf("module materialized per-element bool mask type(s) %v", found)
	}
}
