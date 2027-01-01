package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestIsCopyRepeatedInternedNestedTypes(t *testing.T) {
	ctx := types.NewContext()
	pair := ctx.Tuple([]types.Type{types.I32, types.I32})
	nestedTuple := ctx.Tuple([]types.Type{pair, pair})
	if !ctx.IsCopy(nestedTuple) {
		t.Fatal("tuple containing the same interned Copy tuple twice must be Copy")
	}
	innerArray := ctx.Array(2, pair)
	nestedArray := ctx.Array(2, innerArray)
	if !ctx.IsCopy(nestedArray) {
		t.Fatal("array containing repeated interned Copy element type must be Copy")
	}
	if !ctx.IsCopy(ctx.Tuple([]types.Type{nestedArray, nestedArray, pair})) {
		t.Fatal("repeated nested tuple/array Copy types must be Copy")
	}
	optionLike := ctx.GenericNominal(types.NominalKey{PackagePath: "test", Name: "Maybe"}, []types.Type{pair, pair})
	ctx.SetNominalInfo(optionLike, types.NominalInfo{CopyIfArgs: true})
	outer := ctx.Tuple([]types.Type{optionLike, optionLike})
	if !ctx.IsCopy(outer) {
		t.Fatal("repeated CopyIfArgs nominal with repeated Copy arguments must be Copy")
	}
	nonCopy := ctx.Array(1, types.StrType)
	if ctx.IsCopy(ctx.Tuple([]types.Type{nonCopy, nonCopy})) {
		t.Fatal("tuple containing repeated non-Copy array must not be Copy")
	}
}
