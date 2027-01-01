package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func replaceSelfWithI32(current types.Type) types.Type {
	if _, ok := current.(types.Self); ok {
		return types.I32
	}
	return nil
}

func TestSubstitutePreservesNestedRewrittenNominalUnderlying(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Nested"})
	underlying := ctx.Tuple([]types.Type{types.SelfType, types.BoolType})
	ctx.SetNominalUnderlying(node, underlying)
	ctx.SetNominalInfo(node, types.NominalInfo{MustUse: true})
	wantUnderlying := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	opts := types.SubstituteOptions{}

	assertNode := func(got types.Type) *types.Nominal {
		t.Helper()
		nominal, ok := got.(*types.Nominal)
		if !ok || nominal == nil {
			t.Fatalf("substituted nominal = %T, want *Nominal", got)
		}
		if nominal == node {
			t.Fatal("substituted nominal reused original pointer, losing rewritten underlying")
		}
		if nominal.Underlying != wantUnderlying {
			t.Fatalf("substituted nominal underlying = %v, want %v", nominal.Underlying, wantUnderlying)
		}
		if info := ctx.NominalInfo(nominal); !info.MustUse {
			t.Fatalf("substituted nominal lost metadata: %+v", info)
		}
		return nominal
	}

	tupleResult, ok := types.Substitute(ctx, ctx.Tuple([]types.Type{node}), replaceSelfWithI32, opts).(*types.Tuple)
	if !ok || len(tupleResult.Elems) != 1 {
		t.Fatalf("tuple substitution = %#v, want one-element tuple", tupleResult)
	}
	assertNode(tupleResult.Elems[0])

	refResult, ok := types.Substitute(ctx, ctx.Ref(node, false), replaceSelfWithI32, opts).(*types.Ref)
	if !ok {
		t.Fatalf("ref substitution = %T, want *Ref", refResult)
	}
	assertNode(refResult.Elem)

	boxKey := types.NominalKey{PackagePath: "pkg", Name: "Box"}
	box := ctx.GenericNominal(boxKey, []types.Type{node})
	boxResult, ok := types.Substitute(ctx, box, replaceSelfWithI32, opts).(*types.Nominal)
	if !ok || len(boxResult.TypeArgs) != 1 {
		t.Fatalf("generic nominal substitution = %#v, want one type argument", boxResult)
	}
	assertNode(boxResult.TypeArgs[0])

	if node.Underlying != underlying {
		t.Fatalf("original nominal underlying mutated: %v", node.Underlying)
	}
	if underlying.Elems[0] != types.SelfType || underlying.Elems[1] != types.BoolType {
		t.Fatalf("original underlying tuple mutated: %v", underlying.Elems)
	}
	if box.TypeArgs[0] != node {
		t.Fatalf("original generic nominal args mutated: %v", box.TypeArgs)
	}
}

func TestSubstitutePreservesRecursiveNominalSelfLink(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Recursive"})
	underlying := ctx.Tuple([]types.Type{node, types.SelfType})
	ctx.SetNominalUnderlying(node, underlying)
	opts := types.SubstituteOptions{}

	got, ok := types.Substitute(ctx, node, replaceSelfWithI32, opts).(*types.Nominal)
	if !ok {
		t.Fatalf("recursive nominal substitution = %T, want *Nominal", got)
	}
	if got == node {
		t.Fatal("recursive nominal substitution returned original pointer")
	}
	gotUnderlying, ok := got.Underlying.(*types.Tuple)
	if !ok || len(gotUnderlying.Elems) != 2 {
		t.Fatalf("recursive nominal underlying = %#v, want two-element tuple", got.Underlying)
	}
	if gotUnderlying.Elems[0] != got {
		t.Fatalf("recursive self-link = %#v, want rewritten nominal %#v", gotUnderlying.Elems[0], got)
	}
	if gotUnderlying.Elems[1] != types.I32 {
		t.Fatalf("rewritten recursive payload = %#v, want i32", gotUnderlying.Elems[1])
	}
	if node.Underlying != underlying || underlying.Elems[0] != node || underlying.Elems[1] != types.SelfType {
		t.Fatal("recursive nominal substitution mutated original input graph")
	}

	wrapper, ok := types.Substitute(ctx, ctx.Tuple([]types.Type{node}), replaceSelfWithI32, opts).(*types.Tuple)
	if !ok || len(wrapper.Elems) != 1 {
		t.Fatalf("wrapped recursive substitution = %#v, want one-element tuple", wrapper)
	}
	wrappedNode, ok := wrapper.Elems[0].(*types.Nominal)
	if !ok || wrappedNode == node {
		t.Fatalf("wrapped recursive nominal = %#v, want rewritten copy", wrapper.Elems[0])
	}
	wrappedUnderlying, ok := wrappedNode.Underlying.(*types.Tuple)
	if !ok || len(wrappedUnderlying.Elems) != 2 || wrappedUnderlying.Elems[0] != wrappedNode {
		t.Fatalf("wrapped recursive self-link = %#v, want rewritten child", wrappedNode.Underlying)
	}
}
