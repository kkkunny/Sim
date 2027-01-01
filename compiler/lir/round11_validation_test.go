package lir_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func buildFingerprintProgram(t *testing.T, reverseMaps bool, position *reader.Position) (*lir.Program, *types.Context, *types.Nominal, *types.Struct) {
	t.Helper()
	tctx := types.NewContext()
	nominal := tctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Box"})
	structType := tctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32}})
	tctx.SetNominalUnderlying(nominal, structType)
	tctx.SetNominalInfo(nominal, types.NominalInfo{MustUse: true, ReprC: true})

	pos := reader.Position{}
	if position != nil {
		pos = *position
	}
	mainFn := &lir.Function{
		Symbol:      symbol.Key{Name: "main"},
		Name:        "main",
		DisplayName: "main",
		Pos:         pos,
		Result:      types.UnitType,
		Locals:      []lir.Local{{ID: 0, Name: "box", Type: nominal}},
		Blocks:      []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{Pos: pos}}},
	}
	helper := &lir.Function{
		Symbol: symbol.Key{Name: "helper"},
		Name:   "helper",
		Pos:    pos,
		Result: types.I32,
		Locals: []lir.Local{{ID: 0, Name: "v", Type: types.I32}},
		Blocks: []*lir.Block{{
			ID:   0,
			Name: "entry",
			Insts: []lir.Inst{&lir.Assign{
				Pos:   pos,
				Dest:  lir.LocalPlace(0),
				Value: &lir.Use{Pos: pos, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 7}, types.I32)},
			}},
			Term: &lir.Return{Pos: pos, Value: func() *lir.Operand {
				op := lir.PlaceOperand(lir.LocalPlace(0), types.I32)
				return &op
			}()},
		}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn, helper}}},
		Main:     mainFn,
		DropGlues: map[string]symbol.Key{
			"pkg::Box": {PackagePath: "pkg", Name: "$drop_Box"},
			"i32":      {Name: "$drop_i32"},
		},
		DropTypes: map[string]bool{
			"pkg::Box": true,
			"i32":      true,
		},
	}
	if reverseMaps {
		program.DropGlues = map[string]symbol.Key{
			"i32":      {Name: "$drop_i32"},
			"pkg::Box": {PackagePath: "pkg", Name: "$drop_Box"},
		}
		program.DropTypes = map[string]bool{
			"i32":      true,
			"pkg::Box": true,
		}
	}
	return program, tctx, nominal, structType
}

func TestProgramFingerprintDeterministicAcrossFreshGraphsAndPositions(t *testing.T) {
	posA := reader.Position{Source: reader.New("a.sim", []byte("fn main() {}")), Begin: 0, End: 4}
	posB := reader.Position{Source: reader.New("b.sim", []byte("other file contents")), Begin: 3, End: 9}
	pA, _, _, _ := buildFingerprintProgram(t, false, &posA)
	pB, _, _, _ := buildFingerprintProgram(t, true, &posB)
	fpA := lir.Fingerprint(pA)
	fpB := lir.Fingerprint(pB)
	if fpA != fpB {
		t.Fatalf("Fingerprint differs for semantically equal programs with fresh pointers/positions/map order: %d != %d", fpA, fpB)
	}
	if lir.Fingerprint(nil) != 0 {
		t.Fatal("Fingerprint(nil) must be 0")
	}
}

func TestProgramFingerprintDetectsNominalInfoAndNestedTypeMutations(t *testing.T) {
	program, tctx, nominal, structType := buildFingerprintProgram(t, false, nil)
	base := lir.Fingerprint(program)

	tctx.SetNominalInfo(nominal, types.NominalInfo{MustUse: true, ReprC: true, Opaque: true})
	afterOpaque := lir.Fingerprint(program)
	if afterOpaque == base {
		t.Fatal("Fingerprint did not detect SetNominalInfo Opaque change")
	}

	structType.Fields[0].Type = types.BoolType
	afterNested := lir.Fingerprint(program)
	if afterNested == afterOpaque {
		t.Fatal("Fingerprint did not detect in-place nested struct field type mutation")
	}
}

func TestValidateNodeInterfacesRevalidatesNominalInfoAfterValidation(t *testing.T) {
	tctx := types.NewContext()
	nominal := tctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Handle"})
	tctx.SetNominalUnderlying(nominal, types.UnitType)
	tctx.SetNominalInfo(nominal, types.NominalInfo{Opaque: true})
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{{ID: 0, Name: "h", Type: nominal}},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
		Main:     mainFn,
	}
	base := lir.Fingerprint(program)
	if err := lir.ValidateNodeInterfaces(program); err != nil {
		t.Fatalf("opaque nominal validation: %v", err)
	}

	// 去掉 Opaque 后，底层 unit 变为非法可存储类型；验证不得复用旧结果。
	tctx.SetNominalInfo(nominal, types.NominalInfo{})
	if lir.Fingerprint(program) == base {
		t.Fatal("Fingerprint did not detect NominalInfo removal")
	}
	if err := lir.ValidateNodeInterfaces(program); err == nil || !strings.Contains(err.Error(), "not storable") {
		t.Fatalf("ValidateNodeInterfaces after SetNominalInfo error = %v, want non-storable rejection", err)
	}
	if err := lir.Verify(program); err == nil || !strings.Contains(err.Error(), "not storable") {
		t.Fatalf("Verify after SetNominalInfo error = %v, want non-storable rejection", err)
	}
}

func TestVerifyAndValidationConcurrentOnReadOnlyProgram(t *testing.T) {
	program, _, _, _ := buildFingerprintProgram(t, false, nil)
	program.DropGlues = nil
	program.DropTypes = nil
	global := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
	program.Packages[0].Globals = []*lir.Global{global}
	// 增加引用全局的指令以覆盖 PlaceType/Global 读取路径。
	mainFn := program.Main
	mainFn.Locals = append(mainFn.Locals, lir.Local{ID: 1, Name: "g", Type: types.I32})
	mainFn.Blocks[0].Insts = []lir.Inst{&lir.Assign{
		Dest:  lir.GlobalPlace(global.Symbol),
		Value: &lir.Use{Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32)},
	}}

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				if err := lir.ValidateNodeInterfaces(program); err != nil {
					errs <- err
					return
				}
				if err := lir.Verify(program); err != nil {
					errs <- err
					return
				}
				_ = lir.Fingerprint(program)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent validation error: %v", err)
	}
}

func TestProgramFingerprintIncludesNominalVariantFlag(t *testing.T) {
	tctx := types.NewContext()
	node := tctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Box"})
	tctx.SetNominalUnderlying(node, tctx.Tuple([]types.Type{types.SelfType, types.BoolType}))
	tctx.SetNominalInfo(node, types.NominalInfo{MustUse: true})
	variant, ok := types.Substitute(tctx, node, func(current types.Type) types.Type {
		if _, isSelf := current.(types.Self); isSelf {
			return types.I32
		}
		return nil
	}, types.SubstituteOptions{}).(*types.Nominal)
	if !ok || variant == node {
		t.Fatalf("Substitute result = %T, want distinct nominal variant", variant)
	}
	raw := &types.Nominal{
		PackagePath: variant.PackagePath,
		Name:        variant.Name,
		TypeArgs:    variant.TypeArgs,
		Underlying:  variant.Underlying,
	}
	if tctx.NominalInfo(raw) != tctx.NominalInfo(variant) {
		t.Fatalf("raw/variant info mismatch: %+v vs %+v", tctx.NominalInfo(raw), tctx.NominalInfo(variant))
	}
	makeProgram := func(localType types.Type) *lir.Program {
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "v", Type: localType}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		return &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
			Main:     mainFn,
		}
	}
	if lir.Fingerprint(makeProgram(raw)) == lir.Fingerprint(makeProgram(variant)) {
		t.Fatal("Fingerprint did not distinguish unexported nominal variant flag")
	}
}

func TestProgramFingerprintSharedTypeDAGIsLinear(t *testing.T) {
	var shared types.Type = types.I32
	for i := 0; i < 48; i++ {
		shared = &types.Tuple{Elems: []types.Type{shared, shared}}
	}
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{{ID: 0, Name: "x", Type: shared}},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
		Main:     mainFn,
	}
	fp := lir.Fingerprint(program)
	if fp == 0 {
		t.Fatal("Fingerprint returned zero for valid program")
	}
	if got := lir.Fingerprint(program); got != fp {
		t.Fatalf("Fingerprint changed on unchanged shared DAG: %d != %d", got, fp)
	}
}
