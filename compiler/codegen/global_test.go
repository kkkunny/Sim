package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/codegen"
)

func TestGenerateGlobals(t *testing.T) {
	program := frontendProgram(t, `let BASE: i32 = 7
let mut COUNTER: i32 = 1
let mut ARR: [2]i32
@import(optind)
let OPTIND: i32

fn main() {
    COUNTER = COUNTER + BASE
    ARR[1] = COUNTER
    let x: i32 = OPTIND
    x;
    {}
}`)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "globals")
	defer module.Close()

	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"internal constant i32 7",
		"internal global i32 1",
		"zeroinitializer",
		"@optind = external global i32",
		"load i32, ptr @optind",
		"store i32",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module does not contain %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "@optind = external constant") {
		t.Errorf("external C global must not be marked constant:\n%s", text)
	}
}
