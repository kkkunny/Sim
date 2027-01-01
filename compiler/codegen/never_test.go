package codegen_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/abi"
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

// TestGenerateNeverABICallbackWrapperAndThunkUseVoid 是内部防御性 codegen 测试：
// 它直接构造带 Never 返回的 ABI 回调签名，验证后端适配层不会因非 void 返回而生成
// 非法 IR。该签名本身违反 ABI 策略（abi.IsFunctionPointerType 拒绝 Never 返回），
// 正常经 analyzer 校验的源码不会产生它。
func TestGenerateNeverABICallbackWrapperAndThunkUseVoid(t *testing.T) {
	tctx := types.NewContext()
	cbSig := tctx.Function(nil, types.NeverType)
	if abi.IsFunctionPointerType(tctx, cbSig) || abi.IsParamType(tctx, cbSig) || abi.IsReturnType(tctx, types.NeverType) {
		t.Fatal("ABI policy must reject Never-returning signatures; this test covers internal defensive codegen only")
	}
	neverSym := symbol.Key{Name: "never_cb"}
	target := &lir.Function{
		Symbol: neverSym,
		Result: types.NeverType,
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	invokeSym := symbol.Key{Name: "c_invoke_never"}
	invoke := &lir.Function{
		Symbol:       invokeSym,
		Name:         "c_invoke_never",
		External:     true,
		ImportSymbol: "c_invoke_never",
		Result:       types.UnitType,
		Locals:       []lir.Local{{ID: 0, Name: "cb", Type: cbSig}},
		Params:       []lir.LocalID{0},
	}
	takeSym := symbol.Key{Name: "take_cb"}
	take := &lir.Function{
		Symbol:       takeSym,
		Name:         "take_cb",
		ExportSymbol: "sim_take_never_cb",
		Result:       types.UnitType,
		Locals:       []lir.Local{{ID: 0, Name: "cb", Type: cbSig}},
		Params:       []lir.LocalID{0},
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
		Blocks: []*lir.Block{{
			ID:   0,
			Name: "entry",
			Insts: []lir.Inst{
				&lir.Call{
					Pos:    reader.Position{},
					Callee: invokeSym,
					Args:   []lir.Operand{lir.FunctionOperand(neverSym, cbSig)},
					Result: types.UnitType,
				},
			},
			Term: &lir.Return{},
		}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{target, invoke, take, mainFn}}},
		Main:     mainFn,
	}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "never-abi")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, prefix := range []string{"_sim_abi_thunk_", "_sim_abi_cb_"} {
		found := false
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "define ") && strings.Contains(line, prefix) {
				found = true
				if !strings.Contains(line, " void ") {
					t.Fatalf("%s must return void:\n%s", prefix, text)
				}
			}
		}
		if !found {
			t.Fatalf("missing %s definition:\n%s", prefix, text)
		}
	}
}

// TestGenerateNeverABIFunctionResultsUseVoid 显式覆盖 @export/@import 返回 Never 的
// 防御性 codegen 路径：虽然 ABI 策略拒绝 Never，后端仍必须生成 void 签名与 void 调用。
func TestGenerateNeverABIFunctionResultsUseVoid(t *testing.T) {
	tctx := types.NewContext()
	if abi.IsReturnType(tctx, types.NeverType) {
		t.Fatal("ABI policy must reject Never return type")
	}
	exportSym := symbol.Key{Name: "never_export"}
	exported := &lir.Function{
		Symbol:       exportSym,
		Name:         "never_export",
		ExportSymbol: "sim_never_export",
		Result:       types.NeverType,
		Blocks:       []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	importSym := symbol.Key{Name: "never_import"}
	imported := &lir.Function{
		Symbol:       importSym,
		Name:         "never_import",
		External:     true,
		ImportSymbol: "c_never_import",
		Result:       types.NeverType,
	}
	mainSym := symbol.Key{Name: "main"}
	mainFn := &lir.Function{
		Symbol: mainSym,
		Result: types.UnitType,
		Blocks: []*lir.Block{{
			ID:   0,
			Name: "entry",
			Insts: []lir.Inst{
				&lir.Call{Pos: reader.Position{}, Callee: exportSym, Result: types.NeverType},
				&lir.Call{Pos: reader.Position{}, Callee: importSym, Result: types.NeverType},
			},
			Term: &lir.Return{},
		}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{exported, imported, mainFn}}},
		Main:     mainFn,
	}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "never-abi-results")
	defer module.Close()
	module.SetDataLayout("e-m:e-p:64:64-i64:64-n8:16:32:64-S128")
	if err := codegen.Generate(ctx, module, program); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	text := module.String()
	for _, want := range []string{
		"@sim_never_export",
		"declare void @c_never_import",
		"call void @sim_never_export",
		"call void @c_never_import",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("module missing %q:\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "define ") && strings.Contains(trimmed, "@sim_never_export") {
			if !strings.Contains(trimmed, " void ") {
				t.Fatalf("Never-returning @export must use void:\n%s", text)
			}
		}
	}
}
