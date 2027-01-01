package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func benchmarkNestedTuple(ctx *types.Context) types.Type {
	inner := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	return ctx.Tuple([]types.Type{
		inner,
		ctx.Ref(inner, false),
		ctx.Array(4, types.I32),
		ctx.Function([]types.Type{inner}, types.BoolType),
	})
}

func BenchmarkKeyInternedNestedTuple(b *testing.B) {
	ctx := types.NewContext()
	tuple := benchmarkNestedTuple(ctx)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if types.Key(tuple) == "" {
			b.Fatal("empty key")
		}
	}
}

func BenchmarkKeyRawNestedTuple(b *testing.B) {
	inner := &types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}
	raw := &types.Tuple{Elems: []types.Type{
		inner,
		&types.Ref{Elem: inner},
		&types.Array{Length: 4, Elem: types.I32},
		&types.Function{Params: []types.Type{inner}, Result: types.BoolType},
	}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if types.Key(raw) == "" {
			b.Fatal("empty key")
		}
	}
}

func BenchmarkEqualInternedNestedTuple(b *testing.B) {
	ctx := types.NewContext()
	left := benchmarkNestedTuple(ctx)
	right := benchmarkNestedTuple(ctx)
	if !types.Equal(left, right) {
		b.Fatal("fixture tuples must be equal")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !types.Equal(left, right) {
			b.Fatal("equal tuples compared unequal")
		}
	}
}

func BenchmarkNominalInfoCanonical(b *testing.B) {
	ctx := types.NewContext()
	nominal := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.I32})
	ctx.SetNominalInfo(nominal, types.NominalInfo{MustUse: true})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !ctx.NominalInfo(nominal).MustUse {
			b.Fatal("missing nominal info")
		}
	}
}

func BenchmarkNominalInfoRawCopy(b *testing.B) {
	ctx := types.NewContext()
	nominal := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.I32})
	ctx.SetNominalInfo(nominal, types.NominalInfo{MustUse: true})
	raw := &types.Nominal{PackagePath: "pkg", Name: "Box", TypeArgs: []types.Type{types.I32}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !ctx.NominalInfo(raw).MustUse {
			b.Fatal("missing raw nominal info")
		}
	}
}
