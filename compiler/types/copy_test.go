package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestIsCopyBuiltinTypes(t *testing.T) {
	for _, typ := range []types.Type{
		types.BoolType, types.I8, types.I16, types.I32, types.I64,
		types.U8, types.U16, types.U32, types.U64, types.Usize, types.Isize,
		types.F32, types.F64, types.UnitType, types.NewTuple(nil),
		types.NewArray(2, types.I32), types.NewArray(0, types.I32),
		&types.Ref{Elem: types.I32},
	} {
		if !types.IsCopy(typ) {
			t.Errorf("%s should be Copy", typ)
		}
	}
	for _, typ := range []types.Type{
		types.StrType, types.NeverType,
		&types.Ref{Elem: types.I32, Mutable: true},
		&types.Function{Params: []types.Type{types.I32}, Result: types.I32},
		types.NewTuple([]types.Type{types.I32, types.StrType}),
		types.NewArray(2, types.StrType),
		types.NewArray(0, types.StrType),
	} {
		if types.IsCopy(typ) {
			t.Errorf("%s should not be Copy", typ)
		}
	}
}

func TestIsCopyNominalRequiresValidatedImpl(t *testing.T) {
	nominal := &types.Nominal{Name: "Pair", Underlying: &types.Struct{Fields: []types.StructField{{Name: "x", Type: types.I32}}}}
	if types.IsCopy(nominal) {
		t.Fatal("nominal type must not be Copy before an explicit impl is validated")
	}
	nominal.Copy = true
	if !types.IsCopy(nominal) {
		t.Fatal("nominal type with Copy flag should be Copy")
	}
	if types.IsCopy(&types.Struct{Fields: []types.StructField{{Name: "x", Type: types.I32}}}) {
		t.Fatal("raw struct type is not a language value type and must not be Copy")
	}
}

func TestIsCopyPreludeAggregates(t *testing.T) {
	optI32, _ := types.InstantiatePreludeGeneric("Option", []types.Type{types.I32})
	optStr, _ := types.InstantiatePreludeGeneric("Option", []types.Type{types.StrType})
	resCopy, _ := types.InstantiatePreludeGeneric("Result", []types.Type{types.I32, types.BoolType})
	resMove, _ := types.InstantiatePreludeGeneric("Result", []types.Type{types.I32, types.StrType})
	if !types.IsCopy(optI32) || types.IsCopy(optStr) {
		t.Fatalf("Option Copy results = (%v, %v), want (true, false)", types.IsCopy(optI32), types.IsCopy(optStr))
	}
	if !types.IsCopy(resCopy) || types.IsCopy(resMove) {
		t.Fatalf("Result Copy results = (%v, %v), want (true, false)", types.IsCopy(resCopy), types.IsCopy(resMove))
	}
	if !types.IsCopy(types.PreludeOrdering()) {
		t.Fatal("Ordering should be Copy")
	}
}
