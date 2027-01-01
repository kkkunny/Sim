package lir_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestValidateNodeInterfacesMemoizesSharedTypeDAG(t *testing.T) {
	// 40 层共享 DAG 若不记忆化会有 2^40 次访问；这里验证验证器保持线性。
	var shared types.Type = types.I32
	for i := 0; i < 40; i++ {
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
	if err := lir.ValidateNodeInterfaces(program); err != nil {
		t.Fatalf("ValidateNodeInterfaces shared DAG: %v", err)
	}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify shared DAG: %v", err)
	}
}

func TestValidateNodeInterfacesChecksSemanticTypeSlots(t *testing.T) {
	tests := []struct {
		name string
		typ  func(*types.Context) types.Type
		want string
	}{
		{
			name: "nested unit in struct",
			typ: func(*types.Context) types.Type {
				return &types.Struct{Fields: []types.StructField{{Name: "u", Type: types.UnitType}}}
			},
			want: "not storable",
		},
		{
			name: "nested never in tuple",
			typ: func(*types.Context) types.Type {
				return &types.Tuple{Elems: []types.Type{types.I32, types.NeverType}}
			},
			want: "not storable",
		},
		{
			name: "nested unit in array",
			typ: func(ctx *types.Context) types.Type {
				return ctx.Array(2, types.UnitType)
			},
			want: "not storable",
		},
		{
			name: "nested projection",
			typ: func(*types.Context) types.Type {
				return &types.Array{Length: 1, Elem: &types.Projection{Trait: "T", Name: "Item"}}
			},
			want: "abstract type",
		},
		{
			name: "nested unresolved nominal",
			typ: func(ctx *types.Context) types.Type {
				nominal := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Missing"})
				return &types.Tuple{Elems: []types.Type{nominal}}
			},
			want: "no underlying type",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := types.NewContext()
			mainFn := &lir.Function{
				Symbol: symbol.Key{Name: "main"},
				Result: types.UnitType,
				Locals: []lir.Local{{ID: 0, Name: "x", Type: tc.typ(ctx)}},
				Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
			}
			program := &lir.Program{
				Types:    ctx,
				Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
				Main:     mainFn,
			}
			for _, validate := range []func(*lir.Program) error{lir.ValidateNodeInterfaces, lir.Verify} {
				err := validate(program)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("validation error = %v, want containing %q", err, tc.want)
				}
			}
		})
	}
}

func TestProgramFingerprintDetectsMutations(t *testing.T) {
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
		Main:     mainFn,
	}
	base := lir.Fingerprint(program)
	if got := lir.Fingerprint(program); got != base {
		t.Fatalf("Fingerprint changed on unchanged program: %d != %d", got, base)
	}
	mainFn.Blocks[0].Insts = append(mainFn.Blocks[0].Insts, &lir.Assign{
		Dest:  lir.LocalPlace(0),
		Value: &lir.Use{Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32)},
	})
	bodyMutated := lir.Fingerprint(program)
	if bodyMutated == base {
		t.Fatal("Fingerprint did not detect instruction mutation")
	}
	mainFn.ExportSymbol = "exported"
	if lir.Fingerprint(program) == bodyMutated {
		t.Fatal("Fingerprint did not detect function metadata mutation")
	}
}

func TestValidateNodeInterfacesInvalidatesCacheOnMutation(t *testing.T) {
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
		Main:     mainFn,
	}
	if err := lir.ValidateNodeInterfaces(program); err != nil {
		t.Fatalf("initial ValidateNodeInterfaces: %v", err)
	}
	var typedNil types.Type = (*types.Struct)(nil)
	mainFn.Locals[0].Type = typedNil
	if err := lir.ValidateNodeInterfaces(program); err == nil || !strings.Contains(err.Error(), "nil type") {
		t.Fatalf("mutated ValidateNodeInterfaces error = %v, want nil type rejection", err)
	}
}
