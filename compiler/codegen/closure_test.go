package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestGenerateClosureEnvAllocateDropAndFree(t *testing.T) {
	program := frontendProgram(t, `fn make() -> () -> i32 {
    let k: i32 = 7
    return fn() -> i32 { return k }
}
fn main() {
    let f = make()
    let v: i32 = f()
    let _ = v
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "closure-env")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{"malloc", "_sim_drop_env_", "free", "drop.closure"} {
		if !strings.Contains(text, want) {
			t.Errorf("closure module does not contain %q:\n%s", want, text)
		}
	}
}

func TestGenerateZeroCaptureClosureDoesNotAllocateEnv(t *testing.T) {
	program := frontendProgram(t, `fn main() {
    let f = fn(x: i32) -> i32 { return x + 1 }
    let v: i32 = f(1)
    let _ = v
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "closure-no-env")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, forbidden := range []string{"malloc", "free", "_sim_drop_env_"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("zero-capture closure unexpectedly contains %q:\n%s", forbidden, text)
		}
	}
}
