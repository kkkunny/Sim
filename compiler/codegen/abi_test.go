package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/codegen"
)

func TestGenerateABIFunctionSignatures(t *testing.T) {
	program := frontendProgram(t, `@import(c_mixed)
fn c_mixed(a: i8, b: u16, c: i32, d: u64, e: bool, f: f32, g: f64) -> i64

@export(sim_mixed)
fn mixed(a: i8, b: u16, c: i32, d: u64, e: bool, f: f32, g: f64) -> i64 {
    return g as i64
}

@import(c_cb)
fn c_cb(cb: (i32, i32) -> i32, x: i32) -> i32

@export(sim_apply)
fn apply(cb: (i32, i32) -> i32, x: i32) -> i32 {
    return cb(x, x)
}

fn add(a: i32, b: i32) -> i32 {
    return a + b
}

fn main() {
    let r: i32 = c_cb(add, 1)
    let s: i32 = apply(add, 2)
    r; s;
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "abi")
	defer module.Close()

	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"declare i64 @c_mixed(i8, i16, i32, i64, i1, float, double)",
		"define i64 @sim_mixed(i8 %0, i16 %1, i32 %2, i64 %3, i1 %4, float %5, double %6)",
		"declare i32 @c_cb(ptr, i32)",
		"define i32 @sim_apply(ptr %0, i32 %1)",
		"call i32 @c_cb(ptr @_sim_abi_thunk_",
		"call i32 @sim_apply(ptr @_sim_abi_thunk_",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "c_cb({ ptr, ptr }") || strings.Contains(text, "sim_apply({ ptr, ptr }") {
		t.Errorf("ABI function pointer parameters must lower to raw pointer:\n%s", text)
	}
}

func TestGenerateABIStrOwnershipReleasesInAdapterAndWrapper(t *testing.T) {
	program := frontendProgram(t, `@export(sim_eat_str)
fn eat_str(s: str) -> usize {
    return s.len()
}
@export(sim_apply_owned_str)
fn apply_owned_str(cb: (str) -> usize) -> usize {
    let s: str = "x" + "y"
    return cb(s)
}
fn measure(s: str) -> usize {
    return s.len()
}
fn main() {
    let f: (str) -> usize = eat_str
    let n: usize = f("a" + "b")
    let m: usize = apply_owned_str(measure)
    n; m;
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "abi-str-ownership")
	defer module.Close()
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, prefix := range []string{"_sim_adapter_", "_sim_abi_cb_"} {
		fnText := llvmFunctionDefinition(t, text, prefix)
		if !strings.Contains(fnText, "@free(") {
			t.Errorf("%s function does not release owned str arguments:\n%s", prefix, fnText)
		}
	}
}

func TestGenerateABIStrParameterOwnedDeepCopy(t *testing.T) {
	program := frontendProgram(t, `@export(sim_take_str)
fn take_str(s: str) -> usize {
    return s.len()
}
@import(c_take_str)
fn c_take_str(s: str) -> usize
fn main() {
    let n: usize = c_take_str("abc")
    n;
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "abi-str-param")
	defer module.Close()
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	exported := llvmFunctionDefinition(t, text, "sim_take_str")
	for _, want := range []string{"@malloc", "%str.owned = insertvalue", "i8 1, 2"} {
		if !strings.Contains(exported, want) {
			t.Errorf("exported str parameter function missing %q (deep copy + owned flag):\n%s", want, exported)
		}
	}
	if !strings.Contains(text, "call void @free(ptr %str.ptr)") {
		t.Errorf("module does not release the owned str copy:\n%s", text)
	}
	mainFn := llvmFunctionDefinition(t, text, "_sim_fn_6d61696e")
	if strings.Contains(mainFn, "@malloc") {
		t.Errorf("@import str call must pass a view without allocating a deep copy:\n%s", mainFn)
	}
}

func llvmFunctionDefinition(t *testing.T, moduleText, prefix string) string {
	t.Helper()
	lines := strings.Split(moduleText, "\n")
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "define ") && strings.Contains(trimmed, "@"+prefix) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("function with prefix @%s not found", prefix)
	}
	var b strings.Builder
	for i := start; i < len(lines); i++ {
		b.WriteString(lines[i])
		b.WriteByte('\n')
		if i > start && strings.TrimSpace(lines[i]) == "}" {
			break
		}
	}
	return b.String()
}
