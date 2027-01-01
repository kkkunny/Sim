package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestSubstituteTraitTypePreservesRecursiveFunctionCycle(t *testing.T) {
	ctx := types.NewContext()
	a := &Analyzer{typeCtx: ctx}
	impl := &hir.TraitImpl{AssocTypes: map[string]types.Type{"Item": types.I32}}

	fn := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(fn, []types.Type{types.SelfType}, fn)
	result, ok := a.substituteTraitType(fn, types.BoolType, impl).(*types.Function)
	if !ok {
		t.Fatal("substituted recursive function did not return *types.Function")
	}
	if result == fn {
		t.Fatal("recursive function containing Self should be rebuilt")
	}
	if len(result.Params) != 1 || !types.Equal(result.Params[0], types.BoolType) {
		t.Fatalf("substituted params = %v, want [bool]", result.Params)
	}
	if !types.Equal(result.Result, result) {
		t.Fatalf("recursive result %v should point to substituted function %v", result.Result, result)
	}
	if len(fn.Params) != 1 || !types.Equal(fn.Params[0], types.SelfType) {
		t.Fatalf("original recursive function mutated: params=%v", fn.Params)
	}

	projection := ctx.Projection("T", "Item")
	other := ctx.Projection("T", "Other")
	tuple := ctx.Tuple([]types.Type{types.SelfType, projection, other, ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.SelfType})})
	got, ok := a.substituteTraitType(tuple, types.BoolType, impl).(*types.Tuple)
	if !ok {
		t.Fatal("substituted tuple did not return *types.Tuple")
	}
	if len(got.Elems) != 4 || !types.Equal(got.Elems[0], types.BoolType) || !types.Equal(got.Elems[1], types.I32) || !types.Equal(got.Elems[2], other) {
		t.Fatalf("substituted tuple = %v", got)
	}
	box, ok := got.Elems[3].(*types.Nominal)
	if !ok || len(box.TypeArgs) != 1 || !types.Equal(box.TypeArgs[0], types.BoolType) {
		t.Fatalf("substituted nominal arg = %v, want Box<bool>", got.Elems[3])
	}
}
