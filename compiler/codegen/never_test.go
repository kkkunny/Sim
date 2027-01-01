package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestGenerateNeverCallResultsUseVoid(t *testing.T) {
	tctx := types.NewContext()
	ft := tctx.Function(nil, types.NeverType)
	rawType := &types.Ptr{}
	directSym := symbol.Key{Name: "direct_diverge"}
	direct := &lir.Function{
		Symbol: directSym,
		Result: types.NeverType,
		Blocks: []*lir.Block{{
			ID:   0,
			Name: "entry",
			Term: &lir.Return{},
		}},
	}
	mainSym := symbol.Key{Name: "main"}
	mainFn := &lir.Function{
		Symbol: mainSym,
		Result: types.UnitType,
		Locals: []lir.Local{
			{ID: 0, Name: "f", Type: ft},
			{ID: 1, Name: "raw", Type: rawType},
		},
		Blocks: []*lir.Block{{
			ID:   0,
			Name: "entry",
			Insts: []lir.Inst{
				&lir.Call{
					Pos:    reader.Position{},
					Callee: directSym,
					Result: types.NeverType,
				},
				&lir.CallIndirect{
					Pos:        reader.Position{},
					Callee:     lir.PlaceOperand(lir.LocalPlace(0), ft),
					CalleeType: ft,
					Result:     types.NeverType,
				},
				&lir.CallRaw{
					Pos:    reader.Position{},
					Callee: lir.PlaceOperand(lir.LocalPlace(1), rawType),
					Result: types.NeverType,
				},
			},
			Term: &lir.Return{},
		}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{direct, mainFn}}},
		Main:     mainFn,
	}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "never-calls")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	if !strings.Contains(text, "define internal void @_sim_fn_") {
		t.Fatalf("never-returning functions must be emitted as void:\n%s", text)
	}
	if got := strings.Count(text, "call void "); got < 3 {
		t.Fatalf("expected direct, indirect and raw never calls to use void call syntax, got %d in:\n%s", got, text)
	}
}
