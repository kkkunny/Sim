package codegen_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func newBodyFixture() (*lir.Program, *lir.Package, *lir.Function) {
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	mainPkg := &lir.Package{Path: "", Functions: []*lir.Function{mainFn}}
	return &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{mainPkg},
		Main:     mainFn,
	}, mainPkg, mainFn
}

func newLLVMModule(ctx *llvm.Context, name string) *ir.Module {
	module := ir.NewModule(ctx, name)
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	return module
}

func TestGeneratePackageValidatedRejectsBodyMutationAfterPrepare(t *testing.T) {
	program, mainPkg, mainFn := newBodyFixture()
	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	mainFn.Blocks[0].Insts = append(mainFn.Blocks[0].Insts, &lir.Assign{
		Dest: lir.LocalPlace(0),
		Value: &lir.Use{Value: lir.ConstOperand(
			lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32,
		)},
	})
	if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("Validate error = %v, want changed after prepare rejection", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := newLLVMModule(ctx, "body-mutation")
	defer module.Close()
	if err := prepared.GeneratePackageValidated(ctx, module, mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("GeneratePackageValidated error = %v, want changed after prepare rejection", err)
	}
}

func TestPrepareProgramRejectsInvalidPublicLIR(t *testing.T) {
	cases := []struct {
		name  string
		build func() *lir.Program
		want  string
	}{
		{
			name: "unknown callee",
			build: func() *lir.Program {
				program, _, mainFn := newBodyFixture()
				mainFn.Blocks[0].Insts = []lir.Inst{&lir.Call{
					Callee: symbol.Key{Name: "missing"},
					Result: types.UnitType,
				}}
				return program
			},
			want: "unknown callee missing",
		},
		{
			name: "assignment type mismatch",
			build: func() *lir.Program {
				program, _, mainFn := newBodyFixture()
				mainFn.Blocks[0].Insts = []lir.Inst{&lir.Assign{
					Dest: lir.LocalPlace(0),
					Value: &lir.Use{Value: lir.ConstOperand(
						lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType,
					)},
				}}
				return program
			},
			want: "does not match destination type",
		},
		{
			name: "unknown local operand",
			build: func() *lir.Program {
				program, _, mainFn := newBodyFixture()
				mainFn.Blocks[0].Insts = []lir.Inst{&lir.Assign{
					Dest: lir.LocalPlace(1),
					Value: &lir.Use{Value: lir.ConstOperand(
						lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32,
					)},
				}}
				return program
			},
			want: "unknown local 1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			program := tc.build()
			if _, err := codegen.PrepareProgram(program); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PrepareProgram error = %v, want containing %q", err, tc.want)
			}
			if _, err := codegen.PrepareVerifiedProgram(program); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PrepareVerifiedProgram error = %v, want containing %q", err, tc.want)
			}
			ctx := llvm.NewContext()
			defer ctx.Close()
			module := newLLVMModule(ctx, tc.name)
			defer module.Close()
			err := codegen.GenerateWithOptions(ctx, module, program, codegen.DefaultOptions())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("GenerateWithOptions error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestPreparedProgramValidateRejectsPostPrepareInvalidBody(t *testing.T) {
	program, mainPkg, mainFn := newBodyFixture()
	prepared, err := codegen.PrepareProgram(program)
	if err != nil {
		t.Fatalf("PrepareProgram: %v", err)
	}
	mainFn.Blocks[0].Insts = []lir.Inst{&lir.Call{
		Callee: symbol.Key{Name: "missing"},
		Result: types.UnitType,
	}}
	if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("Validate error = %v, want rejection of mutated invalid body", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := newLLVMModule(ctx, "invalid-body")
	defer module.Close()
	if err := prepared.GeneratePackageValidated(ctx, module, mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("GeneratePackageValidated error = %v, want rejection of mutated invalid body", err)
	}
}

func nestedPairSource(depth int) string {
	var b strings.Builder
	b.WriteString(`type Pair<T> = (T, T)
type Node struct {
    value: i32,
    next: () -> Node,
}
`)
	for i := 1; i <= depth; i++ {
		if i == 1 {
			fmt.Fprintf(&b, "type P1 = Pair::<Node>\n")
		} else {
			fmt.Fprintf(&b, "type P%d = Pair::<P%d>\n", i, i-1)
		}
	}
	b.WriteString("fn leaf() -> Node {\n    return Node { value: 0, next: leaf }\n}\n")
	fmt.Fprintf(&b, "fn main() {\n    let a: Node = leaf()\n    let p: P%d\n    let _ = p\n    let _ = a\n    {}\n}\n", depth)
	return b.String()
}

func TestGenerateNestedSharedPairOverRecursiveNodeCompletes(t *testing.T) {
	source := nestedPairSource(12)
	type outcome struct {
		text string
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		program := frontendProgram(t, source)
		ctx := llvm.NewContext()
		defer ctx.Close()
		module := newLLVMModule(ctx, "nested-pair")
		defer module.Close()
		if err := codegen.Generate(ctx, module, program); err != nil {
			done <- outcome{err: err}
			return
		}
		done <- outcome{text: module.String()}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("Generate nested shared pair: %v", res.err)
		}
		if len(res.text) > 32<<20 {
			t.Fatalf("nested shared pair module text is %d bytes, want compact cached types", len(res.text))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("codegen for nested shared pair over recursive Node did not finish within deadline")
	}
}

func TestPrepareVerifiedProgramAfterVerifyDetectsPostPrepareMutation(t *testing.T) {
	program, mainPkg, mainFn := newBodyFixture()
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	prepared, err := codegen.PrepareVerifiedProgram(program)
	if err != nil {
		t.Fatalf("PrepareVerifiedProgram: %v", err)
	}
	if err := prepared.Validate(); err != nil {
		t.Fatalf("Validate before mutation: %v", err)
	}
	mainFn.Blocks[0].Insts = append(mainFn.Blocks[0].Insts, &lir.Assign{
		Dest: lir.LocalPlace(0),
		Value: &lir.Use{Value: lir.ConstOperand(
			lir.ConstValue{Kind: lir.ConstInt, Int: 9}, types.I32,
		)},
	})
	if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("Validate error = %v, want changed after prepare", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := newLLVMModule(ctx, "verified-mutation")
	defer module.Close()
	if err := prepared.GeneratePackageValidated(ctx, module, mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("GeneratePackageValidated error = %v, want changed after prepare", err)
	}
}

func TestPrepareVerifiedProgramRejectsMutationBetweenVerifyAndPrepare(t *testing.T) {
	program, mainPkg, mainFn := newBodyFixture()
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	mainFn.Blocks[0].Insts = append(mainFn.Blocks[0].Insts, &lir.Assign{
		Dest: lir.LocalPlace(0),
		Value: &lir.Use{Value: lir.ConstOperand(
			lir.ConstValue{Kind: lir.ConstInt, Int: 5}, types.I32,
		)},
	})
	prepared, err := codegen.PrepareVerifiedProgram(program)
	if err != nil {
		t.Fatalf("PrepareVerifiedProgram: %v", err)
	}
	if err := prepared.Validate(); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("Validate error = %v, want rejection of mutation after Verify", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := newLLVMModule(ctx, "verify-mutation")
	defer module.Close()
	if err := prepared.GeneratePackageValidated(ctx, module, mainPkg, codegen.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "changed after prepare") {
		t.Fatalf("GeneratePackageValidated error = %v, want rejection of mutation after Verify", err)
	}
}
