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
