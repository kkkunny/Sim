package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func benchmarkWalkType() types.Type {
	ctx := types.NewContext()
	elem := ctx.Tuple([]types.Type{types.I32, types.BoolType, types.StrType})
	option := ctx.GenericNominal(types.NominalKey{PackagePath: "std", Name: "Option"}, []types.Type{elem})
	option.Underlying = ctx.NewStruct("std", []types.StructField{
		{Name: "some", Type: elem},
		{Name: "none", Type: types.UnitType},
	})
	return ctx.Function(
		[]types.Type{ctx.Array(4, ctx.Ref(elem, false)), option},
		ctx.Tuple([]types.Type{ctx.ArrayPattern("N", types.Usize, elem), option}),
	)
}

func BenchmarkWalkType(b *testing.B) {
	typ := benchmarkWalkType()
	visitor := types.WalkVisitor{
		Visit: func(types.WalkNode) types.WalkAction { return types.WalkContinue },
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		types.Walk(typ, visitor)
	}
}

func BenchmarkContainsType(b *testing.B) {
	typ := benchmarkWalkType()
	pred := func(current types.Type) bool { return false }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		types.ContainsType(typ, types.AllEdges, pred)
	}
}

func BenchmarkSubstituteNoMatch(b *testing.B) {
	ctx := types.NewContext()
	typ := benchmarkWalkType()
	replace := func(types.Type) types.Type { return nil }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		types.Substitute(ctx, typ, replace, types.SubstituteOptions{Edges: types.StructuralEdges})
	}
}
