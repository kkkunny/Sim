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

func TestSubstituteVariantIsCanonicalAndPreservedByConstructors(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Nested"})
	underlying := ctx.Tuple([]types.Type{types.SelfType, types.BoolType})
	ctx.SetNominalUnderlying(node, underlying)
	ctx.SetNominalInfo(node, types.NominalInfo{MustUse: true, ReprC: true})
	wantUnderlying := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	originalTuple := ctx.Tuple([]types.Type{node})
	opts := types.SubstituteOptions{}

	result, ok := types.Substitute(ctx, node, replaceSelfWithI32, opts).(*types.Nominal)
	if !ok {
		t.Fatalf("substituted nominal = %T, want *Nominal", types.Substitute(ctx, node, replaceSelfWithI32, opts))
	}
	if result == node {
		t.Fatal("rewritten nominal reused original pointer")
	}
	if result.Underlying != wantUnderlying {
		t.Fatalf("result underlying = %v, want interned %v", result.Underlying, wantUnderlying)
	}
	if got := ctx.Canonical(result); got != result {
		t.Fatalf("Context.Canonical(result) = %p, want identical canonical variant %p", got, result)
	}
	if types.Equal(node, result) {
		t.Fatal("rewritten nominal with different underlying must not compare equal to original")
	}
	if got := ctx.NominalInfo(result); got != (types.NominalInfo{MustUse: true, ReprC: true}) {
		t.Fatalf("variant metadata = %+v, want original metadata", got)
	}
	wrapped := ctx.Tuple([]types.Type{result})
	if wrapped == originalTuple {
		t.Fatal("wrapping rewritten nominal collapsed to original tuple")
	}
	if len(wrapped.Elems) != 1 || wrapped.Elems[0] != result {
		t.Fatalf("wrapped tuple = %#v, want variant child preserved", wrapped)
	}
	if got := ctx.Canonical(wrapped); got != wrapped {
		t.Fatalf("Context.Canonical(wrapped) = %p, want %p", got, wrapped)
	}
	if ref := ctx.Ref(result, false); ref.Elem != result {
		t.Fatalf("ref child = %v, want variant preserved", ref.Elem)
	}
	if arr := ctx.Array(2, result); arr.Elem != result {
		t.Fatalf("array child = %v, want variant preserved", arr.Elem)
	}
	if node.Underlying != underlying || underlying.Elems[0] != types.SelfType {
		t.Fatal("original nominal/underlying mutated")
	}
}

func TestSubstituteRecursiveVariantCanonicalAndSharedAcrossCalls(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Recursive"})
	underlying := ctx.Tuple([]types.Type{node, types.SelfType})
	ctx.SetNominalUnderlying(node, underlying)
	opts := types.SubstituteOptions{}

	got, ok := types.Substitute(ctx, node, replaceSelfWithI32, opts).(*types.Nominal)
	if !ok {
		t.Fatalf("recursive substitution = %T, want *Nominal", types.Substitute(ctx, node, replaceSelfWithI32, opts))
	}
	if got == node {
		t.Fatal("recursive substitution returned original pointer")
	}
	gotUnderlying, ok := got.Underlying.(*types.Tuple)
	if !ok || len(gotUnderlying.Elems) != 2 || gotUnderlying.Elems[0] != got || gotUnderlying.Elems[1] != types.I32 {
		t.Fatalf("recursive variant underlying = %#v, want self-link and i32", got.Underlying)
	}
	if ctx.Canonical(got) != got {
		t.Fatal("Context.Canonical did not preserve recursive variant identity")
	}
	if wantUnderlying := ctx.Tuple([]types.Type{got, types.I32}); got.Underlying != wantUnderlying {
		t.Fatalf("recursive variant underlying = %p, want canonical tuple %p", got.Underlying, wantUnderlying)
	}
	again, ok := types.Substitute(ctx, node, replaceSelfWithI32, opts).(*types.Nominal)
	if !ok || again != got {
		t.Fatalf("repeated recursive substitution = %p, want canonical variant %p", again, got)
	}
	wrappedRef := ctx.Ref(got, false)
	if wrappedRef.Elem != got {
		t.Fatal("wrapping recursive variant collapsed to original")
	}
	if ctx.Canonical(wrappedRef) != wrappedRef {
		t.Fatal("Context.Canonical did not preserve composite containing recursive variant")
	}
	if node.Underlying != underlying || underlying.Elems[0] != node || underlying.Elems[1] != types.SelfType {
		t.Fatal("original recursive nominal mutated")
	}
}

func TestSubstituteTwoPassPreservesNestedVariantChild(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "NestedPass"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]types.Type{types.SelfType, types.UnitType}))
	opts := types.SubstituteOptions{}
	tuple := ctx.Tuple([]types.Type{node, types.StrType})

	first, ok := types.Substitute(ctx, tuple, replaceSelfWithI32, opts).(*types.Tuple)
	if !ok || len(first.Elems) != 2 {
		t.Fatalf("first pass = %#v, want two-element tuple", first)
	}
	variant, ok := first.Elems[0].(*types.Nominal)
	if !ok || variant == node {
		t.Fatalf("first pass variant = %#v, want rewritten nominal", first.Elems[0])
	}
	if first.Elems[1] != types.StrType {
		t.Fatalf("first pass sibling = %v, want str", first.Elems[1])
	}
	firstWrapped := ctx.Tuple([]types.Type{variant, types.StrType})
	if firstWrapped.Elems[0] != variant {
		t.Fatal("wrapping first-pass variant collapsed child")
	}

	second, ok := types.Substitute(ctx, first, func(current types.Type) types.Type {
		if _, isStr := current.(types.Str); isStr {
			return types.BoolType
		}
		return nil
	}, opts).(*types.Tuple)
	if !ok || len(second.Elems) != 2 {
		t.Fatalf("second pass = %#v, want two-element tuple", second)
	}
	if second.Elems[0] != variant {
		t.Fatalf("second pass collapsed nested variant child: got %#v, want %#v", second.Elems[0], variant)
	}
	if second.Elems[1] != types.BoolType {
		t.Fatalf("second pass sibling = %v, want bool", second.Elems[1])
	}
	if ctx.Canonical(second) != second {
		t.Fatal("Context.Canonical did not preserve second-pass tuple")
	}
}

func TestSubstituteTwoPassRewritesRecursiveVariantUnderlying(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "RecursivePass"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]types.Type{node, types.SelfType}))
	opts := types.SubstituteOptions{}
	first, ok := types.Substitute(ctx, node, replaceSelfWithI32, opts).(*types.Nominal)
	if !ok {
		t.Fatalf("first pass = %T, want *Nominal", types.Substitute(ctx, node, replaceSelfWithI32, opts))
	}
	second, ok := types.Substitute(ctx, first, func(current types.Type) types.Type {
		if _, ok := current.(types.Int); ok {
			return types.BoolType
		}
		return nil
	}, opts).(*types.Nominal)
	if !ok {
		t.Fatal("second pass did not return *Nominal")
	}
	if second == first {
		t.Fatal("second pass reused first variant despite rewritten underlying")
	}
	under, ok := second.Underlying.(*types.Tuple)
	if !ok || len(under.Elems) != 2 || under.Elems[0] != second || under.Elems[1] != types.BoolType {
		t.Fatalf("second variant underlying = %#v, want self-link and bool", second.Underlying)
	}
	if want := ctx.Tuple([]types.Type{second, types.BoolType}); second.Underlying != want {
		t.Fatalf("second variant underlying = %p, want canonical tuple %p", second.Underlying, want)
	}
	if ctx.Canonical(second) != second {
		t.Fatal("Context.Canonical did not preserve second-pass recursive variant")
	}
	firstUnder, ok := first.Underlying.(*types.Tuple)
	if !ok || len(firstUnder.Elems) != 2 || firstUnder.Elems[0] != first || firstUnder.Elems[1] != types.I32 {
		t.Fatal("second pass mutated first variant underlying")
	}
}
