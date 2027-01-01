package codegen_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestGenerateABIOwnershipPredicateCachesAndAvoidsUnrelatedThunks(t *testing.T) {
	var source strings.Builder
	source.WriteString(`let mut DROPS: i32 = 0

@repr(c)
type Payload struct {
    pub x: i64,
}

impl Drop for Payload {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}

@export(sim_apply_cached)
fn apply_cached(cb: (Payload) -> i64, p: Payload) -> i64 {
    return cb(p)
}

fn callback_target(p: Payload) -> i64 {
    return p.x + 1
}
`)
	for i := 0; i < 32; i++ {
		fmt.Fprintf(&source, "fn unrelated_%d(p: Payload) -> i64 { return p.x + %d }\n", i, i+2)
	}
	source.WriteString(`fn check(ok: bool) {
    if ok {
    } else {
        let bad: i32 = 1 / 0
        let _ = bad
    }
}

fn main() {
    let r: i64 = apply_cached(callback_target, Payload { x: 41 })
    check(r == 42 && DROPS == 1)
    {}
}
`)

	program := frontendProgram(t, source.String())
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "abi-cache")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	thunkDefs := 0
	predicateDefs := 0
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "define ") {
			if strings.Contains(trimmed, "@_sim_abi_thunk_") {
				thunkDefs++
			}
			if strings.Contains(trimmed, "@_sim_abi_owns_") {
				predicateDefs++
			}
		}
	}
	if thunkDefs != 1 {
		t.Fatalf("expected only the actual callback target thunk, got %d thunk definition(s):\n%s", thunkDefs, text)
	}
	if predicateDefs != 1 {
		t.Fatalf("expected one cached ABI ownership predicate, got %d:\n%s", predicateDefs, text)
	}
	if !strings.Contains(text, "call i1 @_sim_abi_owns_0(") {
		t.Fatalf("ABI wrapper does not call cached ownership predicate:\n%s", text)
	}
}
