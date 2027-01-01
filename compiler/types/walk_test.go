package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestSubstituteRecursiveFunctionPreservesCycle(t *testing.T) {
	ctx := types.NewContext()
	fn := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(fn, []types.Type{types.SelfType}, fn)

	result, ok := types.Substitute(ctx, fn, func(current types.Type) types.Type {
		if _, isSelf := current.(types.Self); isSelf {
			return types.I32
		}
		return nil
	}, types.SubstituteOptions{Edges: types.StructuralEdges}).(*types.Function)
	if !ok {
		t.Fatal("substituted recursive function did not return *types.Function")
	}
	if result == fn {
		t.Fatal("function with replaced Self should produce a new function type")
	}
	if len(result.Params) != 1 || result.Params[0] != types.I32 {
		t.Fatalf("substituted params = %v, want [i32]", result.Params)
	}
	if !types.Equal(result.Result, result) {
		t.Fatalf("recursive result %v should point back to substituted function", result.Result)
	}
	if len(fn.Params) != 1 || fn.Params[0] != types.SelfType {
		t.Fatalf("original recursive function was mutated: params=%v", fn.Params)
	}
}

func TestSubstituteNoMatchReturnsOriginalWithoutRewrite(t *testing.T) {
	ctx := types.NewContext()
	callback := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(callback, []types.Type{types.I32}, callback)
	calls := 0
	got := types.Substitute(ctx, callback, func(types.Type) types.Type {
		calls++
		return nil
	}, types.SubstituteOptions{Edges: types.StructuralEdges})
	if got != callback {
		t.Fatalf("no-match Substitute returned %p, want original %p", got, callback)
	}
	if calls == 0 {
		t.Fatal("Substitute did not consult replacement callback")
	}
}

func TestSubstituteInternsRebuiltTypesAndPreservesConstMetadata(t *testing.T) {
	ctx := types.NewContext()
	tuple := ctx.Tuple([]types.Type{types.SelfType})
	got := types.Substitute(ctx, tuple, func(current types.Type) types.Type {
		if _, isSelf := current.(types.Self); isSelf {
			return types.I32
		}
		return nil
	}, types.SubstituteOptions{Edges: types.StructuralEdges})
	want := ctx.Tuple([]types.Type{types.I32})
	if got != want {
		t.Fatalf("rebuilt tuple = %p, want interned %p", got, want)
	}

	lengthType := types.SelfType
	pattern := ctx.ArrayPattern("N", lengthType, types.SelfType)
	patternResult := types.Substitute(ctx, pattern, func(current types.Type) types.Type {
		if _, isSelf := current.(types.Self); isSelf {
			return types.I32
		}
		return nil
	}, types.SubstituteOptions{Edges: types.AllEdges}).(*types.ArrayPattern)
	if patternResult.LengthParam != "N" || patternResult.LengthType != types.I32 || patternResult.Elem != types.I32 {
		t.Fatalf("array pattern result = %+v", patternResult)
	}

	constArg := &types.ConstArg{
		Value:     types.ConstValue{Kind: types.ConstInt, Int: 9},
		ValueType: types.SelfType,
	}
	constResult := types.Substitute(ctx, constArg, func(current types.Type) types.Type {
		if _, isSelf := current.(types.Self); isSelf {
			return types.I32
		}
		return nil
	}, types.SubstituteOptions{}).(*types.ConstArg)
	if constResult.Value != (types.ConstValue{Kind: types.ConstInt, Int: 9}) || constResult.ValueType != types.I32 {
		t.Fatalf("const arg result = %+v", constResult)
	}
}

func TestHasZeroAndIsCopyRepeatedInternedTuple(t *testing.T) {
	ctx := types.NewContext()
	pair := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	nested := ctx.Tuple([]types.Type{pair, pair})
	if !types.HasZero(nested) {
		t.Fatal("nested zeroable tuple must have zero value")
	}
	if !ctx.IsCopy(nested) {
		t.Fatal("repeated interned tuple must not be mistaken for a cycle during Copy check")
	}
}

func TestWalkScalarZeroAllocation(t *testing.T) {
	var visited int
	walk := types.WalkVisitor{
		Visit: func(types.WalkNode) types.WalkAction {
			visited++
			return types.WalkContinue
		},
	}
	scalar := types.Type(types.Int{Bits: 32, Signed: true})
	allocs := testing.AllocsPerRun(100, func() {
		types.Walk(scalar, walk)
	})
	if visited < 100 {
		t.Fatalf("visited = %d, want at least 100", visited)
	}
	if allocs != 0 {
		t.Fatalf("Walk on scalar allocated %v times, want 0", allocs)
	}
}

func TestFormatTypeHooks(t *testing.T) {
	ctx := types.NewContext()
	patternVar := ctx.GenericNominal(types.NominalKey{PackagePath: "$implvar", Name: "T"}, nil)
	typ := ctx.ArrayPattern("N", types.I32, ctx.Tuple([]types.Type{patternVar, types.BoolType}))
	got := types.FormatType(typ, types.FormatOptions{
		NominalName: func(nominal *types.Nominal) (string, bool) {
			if nominal.PackagePath == "$implvar" {
				return "Elem", true
			}
			return "", false
		},
		ArrayLengthParam: func(param string) string {
			if param == "N" {
				return "Count"
			}
			return param
		},
	})
	if want := "[Count](Elem, bool)"; got != want {
		t.Fatalf("FormatType = %q, want %q", got, want)
	}
}
