package abi_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestSharedABITypePredicates(t *testing.T) {
	ctx := types.NewContext()
	if !abi.IsScalarType(types.I32) || !abi.IsScalarType(types.BoolType) || abi.IsScalarType(types.StrType) {
		t.Fatal("scalar predicate mismatch")
	}
	repr := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Point"})
	ctx.SetNominalInfo(repr, types.NominalInfo{ReprC: true})
	if !abi.IsReprCStructType(ctx, repr) || !abi.IsValueType(ctx, repr) || !abi.IsFieldType(ctx, repr) {
		t.Fatal("repr(c) nominal predicates mismatch")
	}
	opaque := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Handle"})
	ctx.SetNominalInfo(opaque, types.NominalInfo{Opaque: true})
	if !abi.IsOpaqueType(ctx, opaque) || !abi.IsValueType(ctx, opaque) {
		t.Fatal("opaque handle predicates mismatch")
	}
	ref := ctx.Ref(types.I32, false)
	if !abi.IsRefParamType(ref) || !abi.IsParamType(ctx, ref) || abi.IsReturnType(ctx, ref) {
		t.Fatal("reference ABI predicates mismatch")
	}
	if !abi.IsParamType(ctx, types.StrType) || abi.IsReturnType(ctx, types.StrType) {
		t.Fatal("str ABI predicates mismatch")
	}
	fn := &types.Function{Params: []types.Type{types.StrType, ref}, Result: types.UnitType}
	if !abi.IsFunctionPointerType(ctx, fn) || !abi.IsParamType(ctx, fn) || !abi.IsReturnType(ctx, types.UnitType) {
		t.Fatal("function pointer predicates mismatch")
	}
	badFn := &types.Function{Params: []types.Type{types.StrType}, Result: types.StrType}
	if abi.IsFunctionPointerType(ctx, badFn) {
		t.Fatal("str return must not be ABI-compatible")
	}
}

func TestABIRejectsNeverSignatures(t *testing.T) {
	ctx := types.NewContext()
	if abi.IsValueType(ctx, types.NeverType) {
		t.Fatal("Never must not be an ABI value type")
	}
	if abi.IsReturnType(ctx, types.NeverType) {
		t.Fatal("Never must not be an ABI return type")
	}
	neverResult := &types.Function{Params: []types.Type{types.I32}, Result: types.NeverType}
	if abi.IsFunctionPointerType(ctx, neverResult) || abi.IsParamType(ctx, neverResult) {
		t.Fatal("function pointer with Never result must not be ABI-compatible")
	}
	neverParam := &types.Function{Params: []types.Type{types.NeverType}, Result: types.I32}
	if abi.IsFunctionPointerType(ctx, neverParam) || abi.IsParamType(ctx, neverParam) {
		t.Fatal("function pointer with Never parameter must not be ABI-compatible")
	}
	neverUnitResult := &types.Function{Params: nil, Result: types.NeverType}
	if abi.IsFunctionPointerType(ctx, neverUnitResult) || abi.IsParamType(ctx, neverUnitResult) {
		t.Fatal("zero-parameter function pointer with Never result must not be ABI-compatible")
	}
}

func TestABIByValueParamOwnership(t *testing.T) {
	if !abi.IsStrParamType(types.StrType) || abi.IsStrParamType(types.I32) {
		t.Fatal("str param predicate mismatch")
	}
	if !abi.CallerRetainsByValueParam(false, types.I32) || !abi.CallerRetainsByValueParam(false, types.StrType) {
		t.Fatal("@import C target must leave all by-value args to the caller")
	}
	if abi.CallerRetainsByValueParam(true, types.I32) {
		t.Fatal("@export target must own non-str by-value params")
	}
	if !abi.CallerRetainsByValueParam(true, types.StrType) {
		t.Fatal("@export str param is cloned on entry; caller still owns the original")
	}
}
