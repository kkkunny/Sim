package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestScalarTypesHaveZero(t *testing.T) {
	for _, typ := range []types.Type{
		types.BoolType, types.I8, types.I16, types.I32, types.I64,
		types.U8, types.U16, types.U32, types.U64, types.Usize, types.Isize, types.F32, types.F64,
	} {
		if !types.HasZero(typ) {
			t.Errorf("%s should have a zero value", typ)
		}
	}
	if types.HasZero(types.UnitType) {
		t.Fatal("unit must not have a zero value")
	}
}

func TestBuiltinNames(t *testing.T) {
	for _, name := range []string{"bool", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "usize", "isize", "f32", "f64"} {
		if _, ok := types.Builtin(name); !ok {
			t.Errorf("Builtin(%q) not found", name)
		}
	}
}

func TestEnumTagBitsByVariantCount(t *testing.T) {
	cases := []struct {
		count int
		want  uint32
	}{
		{0, 0},
		{1, 8},
		{256, 8},
		{257, 16},
		{65536, 16},
		{65537, 32},
	}
	for _, tc := range cases {
		if got := types.TagBitsForVariantCount(tc.count); got != tc.want {
			t.Errorf("TagBitsForVariantCount(%d) = %d, want %d", tc.count, got, tc.want)
		}
	}
}

func TestEnumZeroValueFollowsFirstVariant(t *testing.T) {
	empty := &types.Enum{TagBits: 0}
	if types.HasZero(empty) {
		t.Fatal("empty enum must not have a zero value")
	}
	unitFirst := &types.Enum{Variants: []types.EnumVariant{{Discriminant: 0}}}
	if !types.HasZero(unitFirst) {
		t.Fatal("enum with unit first variant must have a zero value")
	}
	payloadFirst := &types.Enum{Variants: []types.EnumVariant{{Type: types.I32, Discriminant: 0}}}
	if !types.HasZero(payloadFirst) {
		t.Fatal("enum with zeroable payload first variant must have a zero value")
	}
	noZeroPayload := &types.Enum{Variants: []types.EnumVariant{{Type: empty, Discriminant: 0}}}
	if types.HasZero(noZeroPayload) {
		t.Fatal("enum whose first payload has no zero value must not have a zero value")
	}
}

func TestReferenceTypeStringEqualityAndZero(t *testing.T) {
	shared := &types.Ref{Elem: types.I32}
	mutable := &types.Ref{Elem: types.I32, Mutable: true}
	if got := shared.String(); got != "&i32" {
		t.Fatalf("shared reference string = %q, want %q", got, "&i32")
	}
	if got := mutable.String(); got != "&mut i32" {
		t.Fatalf("mutable reference string = %q, want %q", got, "&mut i32")
	}
	if !types.Equal(shared, &types.Ref{Elem: types.I32}) {
		t.Fatal("references with equal element types must be equal")
	}
	if types.Equal(shared, mutable) {
		t.Fatal("shared and mutable references must not be equal")
	}
	if types.Equal(shared, types.I32) {
		t.Fatal("reference type must not equal its element type")
	}
	if types.HasZero(shared) || types.HasZero(mutable) {
		t.Fatal("reference types must not have a zero value")
	}
}

func TestNominalTypeEqualityAndZero(t *testing.T) {
	ctx := types.NewContext()
	a := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "A"})
	ctx.SetNominalUnderlying(a, types.I32)
	b := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "B"})
	ctx.SetNominalUnderlying(b, types.I32)
	aliasOfA := a
	if !types.Equal(a, a) || !types.Equal(a, aliasOfA) {
		t.Fatal("same nominal declaration must be equal")
	}
	if types.Equal(a, b) {
		t.Fatal("distinct nominal declarations must not be equal")
	}
	if types.Equal(a, types.I32) {
		t.Fatal("nominal type must not equal its underlying type")
	}
	if got := types.Underlying(a); !types.Equal(got, types.I32) {
		t.Fatalf("Underlying(A) = %s, want i32", got)
	}
	if !types.HasZero(a) {
		t.Fatal("nominal type zero follows underlying type")
	}
}
