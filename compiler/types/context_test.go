package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestContextNominalInterningAndKeyIdentity(t *testing.T) {
	ctx := types.NewContext()
	a := ctx.Nominal(types.NominalKey{PackagePath: "pkg/a", Name: "Item"})
	if got := ctx.Nominal(types.NominalKey{PackagePath: "pkg/a", Name: "Item"}); got != a {
		t.Fatal("same nominal key must resolve to the canonical type")
	}
	foreign := ctx.Nominal(types.NominalKey{PackagePath: "pkg/b", Name: "Item"})
	if a == foreign || types.Equal(a, foreign) {
		t.Fatal("nominal types with the same name in different packages must be distinct")
	}
	other := &types.Nominal{PackagePath: "pkg/a", Name: "Item"}
	if other == a {
		t.Fatal("newly allocated nominal must not reuse the canonical pointer")
	}
	if !types.Equal(a, other) {
		t.Fatal("nominal equality must be based on declaration key, not pointer identity")
	}
}

func TestContextGenericNominalNormalization(t *testing.T) {
	ctx := types.NewContext()
	key := types.NominalKey{PackagePath: "std", Name: "Option"}
	first := ctx.GenericNominal(key, []types.Type{types.I32})
	second := ctx.GenericNominal(key, []types.Type{types.I32})
	if first != second {
		t.Fatal("generic instances with the same arguments must be interned")
	}
	other := ctx.GenericNominal(key, []types.Type{types.I64})
	if first == other || types.Equal(first, other) {
		t.Fatal("generic instances with different arguments must be distinct")
	}
	tuple := ctx.Tuple([]types.Type{types.I32})
	withTuple := ctx.GenericNominal(key, []types.Type{tuple})
	sameTuple := ctx.GenericNominal(key, []types.Type{ctx.Tuple([]types.Type{types.I32})})
	if withTuple != sameTuple {
		t.Fatal("structurally equal type arguments must normalize to the same instance")
	}
}

func TestContextCompositeInterning(t *testing.T) {
	ctx := types.NewContext()
	if ctx.Tuple([]types.Type{types.I32, types.BoolType}) != ctx.Tuple([]types.Type{types.I32, types.BoolType}) {
		t.Fatal("tuple types must be interned")
	}
	if ctx.Array(4, types.I32) != ctx.Array(4, types.I32) {
		t.Fatal("array types must be interned")
	}
	if ctx.Ref(types.I32, false) != ctx.Ref(types.I32, false) {
		t.Fatal("reference types must be interned")
	}
	if ctx.Ref(types.I32, false) == ctx.Ref(types.I32, true) {
		t.Fatal("shared and mutable references must be distinct")
	}
	params := []types.Type{types.I32}
	if ctx.Function(params, types.BoolType) != ctx.Function([]types.Type{types.I32}, types.BoolType) {
		t.Fatal("function types must be interned")
	}
	if ctx.Projection("std::Index", "Output") != ctx.Projection("std::Index", "Output") {
		t.Fatal("projection types must be interned")
	}
}

func TestContextNominalProperties(t *testing.T) {
	ctx := types.NewContext()
	n := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Widget"})
	if ctx.IsMustUse(n) || ctx.IsReprC(n) || ctx.IsOpaque(n) || ctx.IsCopy(n) {
		t.Fatal("new nominal must start without derived properties")
	}
	ctx.SetNominalInfo(n, types.NominalInfo{MustUse: true, ReprC: true})
	if !ctx.IsMustUse(n) || !ctx.IsReprC(n) || ctx.IsOpaque(n) {
		t.Fatal("nominal properties must be read from the type context")
	}
}

func TestEqualTerminatesOnRecursiveFunctionTypes(t *testing.T) {
	ctx := types.NewContext()
	first := ctx.NewFunctionPlaceholder()
	first.Result = first
	second := ctx.NewFunctionPlaceholder()
	second.Result = second
	if !types.Equal(first, second) {
		t.Fatal("structurally identical recursive function types must compare equal")
	}
}
