package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir/types"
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

func TestNominalTypeEqualityAndZero(t *testing.T) {
	a := &types.Nominal{Name: "A", Underlying: types.I32}
	b := &types.Nominal{Name: "B", Underlying: types.I32}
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
