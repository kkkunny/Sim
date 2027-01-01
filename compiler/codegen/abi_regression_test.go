package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestGenerateRejectsRuntimeSymbolSignatureConflict(t *testing.T) {
	cases := []struct {
		name   string
		source string
		symbol string
	}{
		{
			name: "malloc",
			source: `@import(malloc)
fn c_malloc(x: i32) -> i32
fn main() {
    let s: str = "a" + "b"
    let _ = s
    {}
}`,
			symbol: "malloc",
		},
		{
			name: "free",
			source: `@import(free)
fn c_free(x: i64) -> i64
fn main() {
    let s: str = "a" + "b"
    let _ = s
    {}
}`,
			symbol: "free",
		},
		{
			name: "memcmp",
			source: `@import(memcmp)
fn c_memcmp(x: i32) -> i32
fn main() {
    let b: bool = "a" < "b"
    let _ = b
    {}
}`,
			symbol: "memcmp",
		},
		{
			name: "snprintf",
			source: `@import(snprintf)
fn c_snprintf(x: i32) -> i32
fn main() {
    let s: str = (5).show()
    let _ = s
    {}
}`,
			symbol: "snprintf",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			program := frontendProgram(t, tc.source)
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := ir.NewModule(ctx, "runtime-conflict")
			defer module.Close()
			err := codegen.Generate(ctx, module, program)
			if err == nil {
				t.Fatalf("Generate succeeded, want conflict error for %s", tc.symbol)
			}
			if !strings.Contains(err.Error(), tc.symbol) || !strings.Contains(err.Error(), "conflict") {
				t.Fatalf("Generate error = %v, want deterministic conflict for %s", err, tc.symbol)
			}
		})
	}
}

func TestGenerateRejectsMissingABIDropGlue(t *testing.T) {
	program := frontendProgram(t, `@repr(c)
type Payload struct {
    pub x: i64,
}
impl Drop for Payload {
    fn drop(self: &mut Self) {
        let seen: i64 = self.x
        let _ = seen
    }
}
@export(sim_apply)
fn apply(cb: (Payload) -> i64, p: Payload) -> i64 {
    return cb(p)
}
fn cb(p: Payload) -> i64 {
    return p.x
}
fn main() {
    let r: i64 = apply(cb, Payload { x: 1 })
    let _ = r
    {}
}`)
	if len(program.DropGlues) == 0 {
		t.Fatal("expected ABI drop glue metadata")
	}
	program.DropGlues = nil
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "missing-glue")
	defer module.Close()
	err := codegen.Generate(ctx, module, program)
	if err == nil {
		t.Fatal("Generate succeeded, want missing drop glue error")
	}
	if !strings.Contains(err.Error(), "missing drop glue") {
		t.Fatalf("Generate error = %v, want missing drop glue error", err)
	}
}
