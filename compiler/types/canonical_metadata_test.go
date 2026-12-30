package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestCanonicalPreservesNominalUnderlyingMetadata(t *testing.T) {
	ctx := types.NewContext()
	raw := &types.Nominal{
		PackagePath: "pkg",
		Name:        "Record",
		Underlying: &types.Struct{
			PackagePath: "pkg",
			Fields: []types.StructField{{
				Name: "pair",
				Type: &types.Tuple{Elems: []types.Type{types.I32, &types.Tuple{Elems: []types.Type{types.BoolType}}}},
			}},
		},
	}
	canonical, ok := ctx.Canonical(raw).(*types.Nominal)
	if !ok || canonical == nil {
		t.Fatalf("Canonical(raw) = %T, want *Nominal", ctx.Canonical(raw))
	}
	if canonical.Underlying == nil {
		t.Fatal("Canonical must preserve Nominal.Underlying metadata")
	}
	if raw.Underlying == canonical.Underlying {
		t.Fatal("Canonical must internalize raw Nominal.Underlying instead of aliasing it")
	}
	structType, ok := canonical.Underlying.(*types.Struct)
	if !ok || len(structType.Fields) != 1 {
		t.Fatalf("canonical underlying = %#v, want struct with one field", canonical.Underlying)
	}
	tuple, ok := structType.Fields[0].Type.(*types.Tuple)
	if !ok || len(tuple.Elems) != 2 {
		t.Fatalf("field type = %#v, want tuple", structType.Fields[0].Type)
	}
	wantInner := ctx.Tuple([]types.Type{types.BoolType})
	if tuple.Elems[1] != wantInner {
		t.Fatalf("Canonical must canonicalize nested Underlying types: inner = %#v, want %#v", tuple.Elems[1], wantInner)
	}
	again := ctx.Canonical(&types.Nominal{PackagePath: "pkg", Name: "Record"}).(*types.Nominal)
	if again != canonical {
		t.Fatal("Canonical must return the same canonical nominal on repeat")
	}
	if again.Underlying == nil {
		t.Fatal("repeat Canonical lost Underlying metadata")
	}
}

func TestCanonicalMergesUnderlyingIntoExistingNominal(t *testing.T) {
	ctx := types.NewContext()
	existing := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Merged"})
	if existing.Underlying != nil {
		t.Fatal("fresh canonical nominal unexpectedly has an underlying type")
	}
	raw := &types.Nominal{
		PackagePath: "pkg",
		Name:        "Merged",
		Underlying:  &types.Tuple{Elems: []types.Type{types.I32}},
	}
	got, ok := ctx.Canonical(raw).(*types.Nominal)
	if !ok || got != existing {
		t.Fatal("Canonical must map raw copy to existing canonical nominal")
	}
	if got.Underlying == nil {
		t.Fatal("Canonical must merge definition Underlying into existing canonical nominal")
	}
	want := ctx.Tuple([]types.Type{types.I32})
	if got.Underlying != want {
		t.Fatalf("merged Underlying = %#v, want canonical tuple %#v", got.Underlying, want)
	}
	// 已有定义不应被冲突的手工副本覆盖。
	ctx.Canonical(&types.Nominal{PackagePath: "pkg", Name: "Merged", Underlying: types.BoolType})
	if got.Underlying != want {
		t.Fatal("Canonical must not overwrite an existing canonical Underlying")
	}
}

func TestCanonicalPreservesRecursiveNominalUnderlyingCycle(t *testing.T) {
	ctx := types.NewContext()
	raw := &types.Nominal{PackagePath: "pkg", Name: "Selfy"}
	raw.Underlying = raw
	canonical, ok := ctx.Canonical(raw).(*types.Nominal)
	if !ok || canonical == nil || canonical == raw {
		t.Fatal("Canonical must create a canonical copy for a raw cyclic nominal")
	}
	if canonical.Underlying != canonical {
		t.Fatalf("canonical cyclic Underlying = %#v, want canonical self", canonical.Underlying)
	}
}

func TestCanonicalRecursivelyCanonicalizesConstArgValueType(t *testing.T) {
	ctx := types.NewContext()
	rawTuple := &types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}
	arg := &types.ConstArg{
		Value:     types.ConstValue{Kind: types.ConstInt, Int: 7},
		ValueType: rawTuple,
	}
	got, ok := ctx.Canonical(arg).(*types.ConstArg)
	if !ok || got == nil {
		t.Fatalf("Canonical(ConstArg) = %T, want *ConstArg", ctx.Canonical(arg))
	}
	if got.Value.Kind != types.ConstInt || got.Value.Int != 7 {
		t.Fatalf("Canonical changed ConstArg value: %#v", got.Value)
	}
	wantType := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	if got.ValueType != wantType {
		t.Fatalf("ConstArg.ValueType = %#v, want canonical tuple %#v", got.ValueType, wantType)
	}
	if types.Key(got) != types.Key(arg) || !types.Equal(got, arg) {
		t.Fatal("canonical ConstArg must keep key/equality with raw input")
	}
	nested := &types.ConstArg{
		Value:     types.ConstValue{Kind: types.ConstBool, Bool: true},
		ValueType: &types.Nominal{PackagePath: "pkg", Name: "Flag", Underlying: types.BoolType},
	}
	gotNested := ctx.Canonical(nested).(*types.ConstArg)
	canonicalFlag, _ := ctx.Canonical(&types.Nominal{PackagePath: "pkg", Name: "Flag"}).(*types.Nominal)
	if gotNested.ValueType != canonicalFlag {
		t.Fatal("Canonical must canonicalize Nominal inside ConstArg.ValueType")
	}
}
