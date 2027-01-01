package codegen_test

import (
	"fmt"
	"strconv"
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

func TestGenerateLargeNamedAggregateConstants(t *testing.T) {
	const n = 17
	var structFields, structInit []string
	var tupleElems, tupleValues []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("f%d", i)
		value := strconv.Itoa(i)
		structFields = append(structFields, fmt.Sprintf("    pub %s: i32,", name))
		structInit = append(structInit, fmt.Sprintf("    %s: %s,", name, value))
		tupleElems = append(tupleElems, "i32")
		tupleValues = append(tupleValues, value)
	}
	tupleType := "(" + strings.Join(tupleElems, ", ") + ")"
	tupleValue := "(" + strings.Join(tupleValues, ", ") + ")"
	source := fmt.Sprintf(`type BigStruct struct {
%s
}
impl Copy for BigStruct {}
type Only enum {
    Only: %s,
}
impl Copy for Only {}
let BIG_TUPLE: %s = %s
let BIG_STRUCT: BigStruct = BigStruct {
%s
}
let BIG_ENUM: Only = Only::Only(%s)
fn main() {
    let a: i32 = BIG_TUPLE[3] + BIG_TUPLE[16]
    let b: i32 = BIG_STRUCT.f3 + BIG_STRUCT.f16
    let c: i32 = match BIG_ENUM {
        Only::Only(v) => v[3] + v[16],
    }
    let sum: i32 = a + b + c
    let _ = sum
    {}
}`, strings.Join(structFields, "\n"), tupleType, tupleType, tupleValue, strings.Join(structInit, "\n"), tupleValue)
	program := frontendProgram(t, source)
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "large-named-aggregates")
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	defer module.Close()
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if text := module.String(); !strings.Contains(text, "%_sim_ty_") {
		t.Fatalf("module does not use named LLVM structs for large aggregates:\n%s", text)
	}
}
