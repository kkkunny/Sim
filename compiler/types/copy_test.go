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

func TestIsCopySpecialCasesRemainStable(t *testing.T) {
	ctx := types.NewContext()

	// 共享引用只由可变性决定 Copy，不递归要求被引用类型 Copy。
	sharedStrRef := ctx.Ref(types.StrType, false)
	if !ctx.IsCopy(sharedStrRef) {
		t.Fatal("shared reference is Copy regardless of pointee")
	}
	if ctx.IsCopy(ctx.Ref(types.I32, true)) {
		t.Fatal("mutable reference must not be Copy")
	}

	// Opaque 名义类型始终具有句柄式 Copy 语义，即使底层是不可 Copy 的聚合。
	opaque := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "OpaqueHandle"})
	ctx.SetNominalUnderlying(opaque, ctx.NewStruct("main", []types.StructField{{Name: "s", Type: types.StrType}}))
	ctx.SetNominalInfo(opaque, types.NominalInfo{Opaque: true})
	if !ctx.IsCopy(opaque) {
		t.Fatal("opaque nominal must be Copy even with non-Copy underlying")
	}

	// CopyIfArgs 递归检查所有实参，且通过结构相等的手工副本查询属性时与规范实例一致。
	optionKey := types.NominalKey{PackagePath: "std", Name: "Option"}
	info := types.NominalInfo{CopyIfArgs: true}
	optionI32 := ctx.GenericNominal(optionKey, []types.Type{types.I32})
	ctx.SetNominalInfo(optionI32, info)
	rawOptionI32 := &types.Nominal{PackagePath: "std", Name: "Option", TypeArgs: []types.Type{types.I32}}
	if !ctx.IsCopy(rawOptionI32) {
		t.Fatal("CopyIfArgs lookup through structurally equal nominal copy must match canonical info")
	}

	nestedCopy := ctx.GenericNominal(optionKey, []types.Type{ctx.Tuple([]types.Type{types.I32, types.BoolType})})
	ctx.SetNominalInfo(nestedCopy, info)
	if !ctx.IsCopy(nestedCopy) {
		t.Fatal("CopyIfArgs with Copy tuple argument must be Copy")
	}
	innerMove := ctx.GenericNominal(optionKey, []types.Type{types.StrType})
	ctx.SetNominalInfo(innerMove, info)
	outerMove := ctx.GenericNominal(optionKey, []types.Type{innerMove})
	ctx.SetNominalInfo(outerMove, info)
	if ctx.IsCopy(outerMove) {
		t.Fatal("CopyIfArgs with non-Copy nested argument must not be Copy")
	}
}

func TestIsCopyCycleAndMissingArgsSafe(t *testing.T) {
	ctx := types.NewContext()
	cyclic := &types.Tuple{}
	cyclic.Elems = []types.Type{cyclic}
	if ctx.IsCopy(cyclic) {
		t.Fatal("cyclic raw structural type must not be Copy")
	}
	generic := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Box"})
	ctx.SetNominalInfo(generic, types.NominalInfo{CopyIfArgs: true})
	if ctx.IsCopy(generic) {
		t.Fatal("CopyIfArgs nominal without type arguments must not be Copy")
	}
}
