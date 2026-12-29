package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestIsCopyBuiltinTypes(t *testing.T) {
	ctx := types.NewContext()
	for _, typ := range []types.Type{
		types.BoolType, types.I8, types.I16, types.I32, types.I64,
		types.U8, types.U16, types.U32, types.U64, types.Usize, types.Isize,
		types.F32, types.F64, types.UnitType, ctx.Tuple(nil),
		ctx.Array(2, types.I32), ctx.Array(0, types.I32),
		ctx.Ref(types.I32, false),
	} {
		if !ctx.IsCopy(typ) {
			t.Errorf("%s should be Copy", typ)
		}
	}
	for _, typ := range []types.Type{
		types.StrType, types.NeverType,
		ctx.Ref(types.I32, true),
		ctx.Function([]types.Type{types.I32}, types.I32),
		ctx.Tuple([]types.Type{types.I32, types.StrType}),
		ctx.Array(2, types.StrType),
		ctx.Array(0, types.StrType),
	} {
		if ctx.IsCopy(typ) {
			t.Errorf("%s should not be Copy", typ)
		}
	}
}

func TestIsCopyNominalRequiresValidatedImpl(t *testing.T) {
	ctx := types.NewContext()
	nominal := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Pair"})
	ctx.SetNominalUnderlying(nominal, ctx.NewStruct("main", []types.StructField{{Name: "x", Type: types.I32}}))
	if ctx.IsCopy(nominal) {
		t.Fatal("nominal type must not be Copy before an explicit impl is validated")
	}
	info := ctx.NominalInfo(nominal)
	info.Copy = true
	ctx.SetNominalInfo(nominal, info)
	if !ctx.IsCopy(nominal) {
		t.Fatal("nominal type with Copy flag should be Copy")
	}
	if ctx.IsCopy(ctx.NewStruct("main", []types.StructField{{Name: "x", Type: types.I32}})) {
		t.Fatal("raw struct type is not a language value type and must not be Copy")
	}
}

func TestIsCopyGenericNominalWithCopyArgs(t *testing.T) {
	ctx := types.NewContext()
	generic := ctx.GenericNominal(types.NominalKey{PackagePath: "std", Name: "Option"}, []types.Type{types.I32})
	ctx.SetNominalInfo(generic, types.NominalInfo{CopyIfArgs: true})
	if !ctx.IsCopy(generic) {
		t.Fatal("Option::<i32> should be Copy")
	}
	moveArg := ctx.GenericNominal(types.NominalKey{PackagePath: "std", Name: "Option"}, []types.Type{types.StrType})
	ctx.SetNominalInfo(moveArg, types.NominalInfo{CopyIfArgs: true})
	if ctx.IsCopy(moveArg) {
		t.Fatal("Option::<str> must not be Copy")
	}
}

func TestOpaqueNominalIsCopy(t *testing.T) {
	ctx := types.NewContext()
	n := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Handle"})
	ctx.SetNominalInfo(n, types.NominalInfo{Opaque: true})
	if !ctx.IsCopy(n) || !ctx.IsOpaque(n) {
		t.Fatal("opaque nominal should be Copy and Opaque")
	}
}
