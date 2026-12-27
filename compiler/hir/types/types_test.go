package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir/types"
)

func TestScalarTypesHaveZero(t *testing.T) {
	for _, typ := range []types.Type{
		types.BoolType, types.I8, types.I16, types.I32, types.I64,
		types.U8, types.U16, types.U32, types.U64,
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
	for _, name := range []string{"bool", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64"} {
		if _, ok := types.Builtin(name); !ok {
			t.Errorf("Builtin(%q) not found", name)
		}
	}
	if _, ok := types.Builtin("usize"); ok {
		t.Fatal("usize is not part of this feature set")
	}
}
