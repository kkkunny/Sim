package lower_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/lower"
	"github.com/kkkunny/Sim/compiler/types"
)

func lowerSource(t *testing.T, source string) *lir.Program {
	t.Helper()
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte(source))
	if program == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	out, err := lower.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	return out
}

func TestLowerZeroAggregateLiteralCollapsesToConstZero(t *testing.T) {
	var b strings.Builder
	b.WriteString("type Pair<T> = (T, T)\ntype Leaf struct { mut id: i32 }\n")
	for i := 1; i <= 12; i++ {
		if i == 1 {
			b.WriteString("type P1 = Pair::<Leaf>\n")
		} else {
			fmt.Fprintf(&b, "type P%d = Pair::<P%d>\n", i, i-1)
		}
	}
	b.WriteString("fn main() {\n    let p: P12\n    let _ = p\n}\n")

	program := lowerSource(t, b.String())
	fn := findFunction(t, program, "main")
	zeroAssigns := 0
	aggregates := 0
	for _, block := range fn.Blocks {
		for _, inst := range block.Insts {
			assign, ok := inst.(*lir.Assign)
			if !ok {
				continue
			}
			if use, ok := assign.Value.(*lir.Use); ok &&
				use.Value.Kind == lir.OperandConst && use.Value.Const.Kind == lir.ConstZero {
				zeroAssigns++
			}
			if _, ok := assign.Value.(*lir.Aggregate); ok {
				aggregates++
			}
		}
	}
	if zeroAssigns != 1 || aggregates != 0 {
		t.Fatalf("main zero aggregate lowering = %d ConstZero assigns, %d Aggregate assigns; want 1, 0", zeroAssigns, aggregates)
	}
	if len(fn.Locals) > 4 {
		t.Fatalf("main has %d locals after zero aggregate collapse, want compact lowering", len(fn.Locals))
	}
}

func findFunction(t *testing.T, program *lir.Program, name string) *lir.Function {
	t.Helper()
	for _, fn := range program.Functions() {
		if fn.Symbol.PackagePath == "" && fn.Symbol.Name == name {
			return fn
		}
	}
	t.Fatalf("function %s not found", name)
	return nil
}

func TestLowerControlFlowBecomesCFG(t *testing.T) {
	program := lowerSource(t, `fn pick(x: i32) -> i32 {
    if x > 0 {
        return x
    } else {
        return 0
    }
}
fn main() {
    let v = pick(1)
    v;
}`)
	fn := findFunction(t, program, "pick")
	if len(fn.Blocks) < 4 {
		t.Fatalf("pick has %d blocks, want CFG with branch blocks", len(fn.Blocks))
	}
	var sawBranch, sawReturn bool
	for _, block := range fn.Blocks {
		if block.Term == nil {
			t.Fatalf("block %s has no terminator", block.Name)
		}
		switch block.Term.(type) {
		case *lir.Branch:
			sawBranch = true
		case *lir.Return:
			sawReturn = true
		}
	}
	if !sawBranch || !sawReturn {
		t.Fatalf("pick CFG lacks branch/return terminators: branch=%v return=%v", sawBranch, sawReturn)
	}
}

func TestLowerMatchBecomesCFGWithTagTest(t *testing.T) {
	program := lowerSource(t, `type Choice enum { A, B: i32 }
fn pick(e: Choice) -> i32 {
    return match e {
        Choice::A => 1 as i32,
        Choice::B(x) => x,
    }
}
fn main() {
    let v = pick(Choice::B(3))
    v;
}`)
	fn := findFunction(t, program, "pick")
	if len(fn.Blocks) < 4 {
		t.Fatalf("pick has %d blocks, want lowered match CFG", len(fn.Blocks))
	}
	var sawTagCompare bool
	for _, block := range fn.Blocks {
		for _, inst := range block.Insts {
			assign, ok := inst.(*lir.Assign)
			if !ok {
				continue
			}
			bin, ok := assign.Value.(*lir.Binary)
			if !ok {
				continue
			}
			if bin.Op == lir.Eq {
				if _, ok := bin.OperandType.(types.Int); ok {
					sawTagCompare = true
				}
			}
		}
	}
	if !sawTagCompare {
		t.Fatal("lowered match has no discriminant comparison")
	}
}

func TestLowerDropUsesExplicitGlueAndScopeOrder(t *testing.T) {
	program := lowerSource(t, `type Guard struct {
    mut id: i32,
}
impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: i32 = self.id
        let _ = seen
    }
}
fn use_guard() {
    let first = Guard { id: 1 }
    let second = Guard { id: 2 }
    let seen: i32 = first.id + second.id
    let _ = seen
}
fn main() {
    use_guard()
}`)
	var methodSymbol string
	for _, fn := range program.Functions() {
		if fn.DisplayName == "Drop::drop for Guard" {
			methodSymbol = fn.Symbol.Name
		}
	}
	if methodSymbol == "" {
		t.Fatal("drop method function not found in LIR")
	}
	useFn := findFunction(t, program, "use_guard")
	var methodCalls []int
	for blockIdx, block := range useFn.Blocks {
		for _, inst := range block.Insts {
			if call, ok := inst.(*lir.Call); ok && call.Callee.Name == methodSymbol {
				methodCalls = append(methodCalls, blockIdx)
			}
		}
	}
	if len(methodCalls) != 2 {
		t.Fatalf("use_guard has %d drop method calls, want 2 (guarded scope cleanup)", len(methodCalls))
	}
	if methodCalls[0] == methodCalls[1] {
		t.Fatal("drop calls for distinct locals must be guarded in CFG blocks")
	}
}

func TestLowerClosureConvertsCaptureAndEnvironment(t *testing.T) {
	program := lowerSource(t, `fn make() -> () -> i32 {
    let k: i32 = 7
    return fn() -> i32 { return k }
}
fn main() {
    let f = make()
    let v: i32 = f()
    v;
}`)
	var closureFn, envDropFn *lir.Function
	for _, fn := range program.Functions() {
		switch {
		case strings.HasPrefix(fn.Symbol.Name, "$closure$"):
			closureFn = fn
		case strings.HasPrefix(fn.Symbol.Name, "$envdrop$"):
			envDropFn = fn
		}
	}
	if closureFn == nil || !closureFn.HasEnv || len(closureFn.Params) == 0 {
		t.Fatal("closure function must have an explicit environment parameter")
	}
	envType, ok := closureFn.LocalType(closureFn.Params[0]).(*types.Ptr)
	if !ok || envType.Elem == nil {
		t.Fatalf("closure env parameter type = %v, want typed pointer", closureFn.LocalType(closureFn.Params[0]))
	}
	if envDropFn == nil {
		t.Fatal("closure environment drop function not generated")
	}
	var sawHeapAlloc, sawHeapFree bool
	for _, fn := range program.Functions() {
		for _, block := range fn.Blocks {
			for _, inst := range block.Insts {
				switch i := inst.(type) {
				case *lir.Assign:
					if _, ok := i.Value.(*lir.HeapAlloc); ok {
						sawHeapAlloc = true
					}
				case *lir.HeapFree:
					sawHeapFree = true
				}
			}
		}
	}
	if !sawHeapAlloc || !sawHeapFree {
		t.Fatalf("closure lowering must make env allocation/free explicit: alloc=%v free=%v", sawHeapAlloc, sawHeapFree)
	}
}

func TestLowerHasNoBlockWithoutTerminator(t *testing.T) {
	program := lowerSource(t, `fn main() {
    let mut i: i32 = 0
    for i < 3 {
        if i == 1 {
            i = i + 1
            continue
        }
        i = i + 1
    }
    let mut f = false
    let g = true
    let h = f && g
    let k = f || h
    f = k
}`)
	for _, fn := range program.Functions() {
		if fn.External {
			continue
		}
		for _, block := range fn.Blocks {
			if block.Term == nil {
				t.Fatalf("function %s block %s has no terminator", fn.Symbol, block.Name)
			}
		}
	}
}

func TestLowerABIStrCallKeepsTemporaryOwnerDrop(t *testing.T) {
	program := lowerSource(t, `@export(sim_take_str)
fn take_str(s: str) -> usize {
    return s.len()
}
@import(c_take_str)
fn c_take_str(s: str) -> usize
fn main() {
    let s: str = "ab"
    let n: usize = take_str(s)
    let t: str = "cd"
    let m: usize = c_take_str(t)
    let u: str = "ef"
    let f: (str) -> usize = take_str
    let p: usize = f(u)
    n; m; p;
    {}
}`)
	mainFn := findFunction(t, program, "main")
	tempOwners := 0
	for _, local := range mainFn.Locals {
		if local.Name == "$temp.drop" && types.Equal(local.Type, types.BoolType) {
			tempOwners++
		}
	}
	// 直接 ABI 调用的两个临时所有者由调用方释放；函数值适配器在 codegen 侧释放。
	if tempOwners != 2 {
		t.Fatalf("main has %d temporary drop owner(s), want 2 for direct @export/@import ABI calls", tempOwners)
	}
}

func TestLowerTrapBlockScopedToMainHasNoDropCalls(t *testing.T) {
	program := lowerSource(t, `type Guard struct {
    mut x: bool,
}
impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: bool = self.x
        let _ = seen
    }
}
type Choice enum { A, B }
fn main() {
    let guard = Guard { x: true }
    let choice = Choice::A
    let v: i32 = match choice {
        Choice::A => 1,
        Choice::B => 2,
    }
    let seen: bool = guard.x
    let _ = seen
    let _ = v
    {}
}`)
	trapBlocks := 0
	for _, fn := range program.Functions() {
		if fn == nil || fn.External {
			continue
		}
		for _, block := range fn.Blocks {
			if block == nil {
				continue
			}
			if _, ok := block.Term.(*lir.Trap); !ok {
				continue
			}
			trapBlocks++
			for _, inst := range block.Insts {
				switch inst.(type) {
				case *lir.Call, *lir.CallRaw, *lir.CallIndirect,
					*lir.StringDrop, *lir.HeapFree:
					t.Fatalf("function %s trap block %s must not contain drop/call instructions: %#v", fn.Symbol, block.Name, block.Insts)
				}
			}
		}
	}
	if trapBlocks == 0 {
		t.Fatalf("program has no trap block")
	}
}
