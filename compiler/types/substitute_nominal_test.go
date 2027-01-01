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

func TestSubstituteRebuildNominalStructuralEdgesPreservesVariant(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.SelfType})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]types.Type{types.SelfType, types.I32}))
	ctx.SetNominalInfo(node, types.NominalInfo{MustUse: true, ReprC: true})

	variant, ok := types.Substitute(ctx, node, replaceSelfWithI32, types.SubstituteOptions{}).(*types.Nominal)
	if !ok || !variant.Underlying.(*types.Tuple).Elems[0].(types.Int).Signed {
		t.Fatalf("initial variant = %#v, want rewritten variant with i32 underlying", variant)
	}
	originalUnderlying := variant.Underlying
	originalKey := types.Key(variant)
	if originalKey == types.Key(node) {
		t.Fatal("variant key must differ from non-variant declaration")
	}

	got, ok := types.Substitute(ctx, variant, func(current types.Type) types.Type {
		if types.Equal(current, types.I32) {
			return types.BoolType
		}
		return nil
	}, types.SubstituteOptions{
		Edges: types.StructuralEdges,
		RebuildNominal: func(original *types.Nominal, args []types.Type) types.Type {
			return ctx.GenericNominal(types.NominalKey{PackagePath: original.PackagePath, Name: original.Name}, args)
		},
	}).(*types.Nominal)
	if !ok {
		t.Fatalf("structural rebuild result = %T, want *Nominal", types.Substitute(ctx, variant, func(current types.Type) types.Type { return nil }, types.SubstituteOptions{}))
	}
	if got == nil || got == variant {
		t.Fatal("structural rebuild must produce a distinct variant for changed args")
	}
	if len(got.TypeArgs) != 1 || got.TypeArgs[0] != types.BoolType {
		t.Fatalf("rebuilt args = %v, want [bool]", got.TypeArgs)
	}
	if got.Underlying != originalUnderlying {
		t.Fatalf("rebuilt variant underlying = %v, want preserved %v", got.Underlying, originalUnderlying)
	}
	plain := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.BoolType})
	if got == plain || types.Equal(got, plain) {
		t.Fatal("rebuilt variant collapsed into plain canonical nominal")
	}
	if types.Key(got) == types.Key(plain) || types.Key(got) == originalKey {
		t.Fatalf("rebuilt variant key = %q, want distinct from old %q and plain %q", types.Key(got), originalKey, types.Key(plain))
	}
	if ctx.Canonical(got) != got {
		t.Fatal("Context.Canonical must preserve rebuilt variant identity")
	}
	if info := ctx.NominalInfo(got); info != (types.NominalInfo{MustUse: true, ReprC: true}) {
		t.Fatalf("rebuilt variant metadata = %+v, want original metadata", info)
	}
	// 原变体保持不变。
	if variant.Underlying != originalUnderlying || types.Key(variant) != originalKey {
		t.Fatal("structural rebuild mutated original variant")
	}
}

func TestSetNominalUnderlyingOnVariantIsCollisionSafe(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Variant"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]types.Type{types.SelfType, types.I32}))
	ctx.SetNominalInfo(node, types.NominalInfo{MustUse: true})

	v1, ok := types.Substitute(ctx, node, replaceSelfWithI32, types.SubstituteOptions{}).(*types.Nominal)
	if !ok {
		t.Fatal("expected variant v1")
	}
	v2, ok := types.Substitute(ctx, node, func(current types.Type) types.Type {
		if _, isSelf := current.(types.Self); isSelf {
			return types.BoolType
		}
		return nil
	}, types.SubstituteOptions{}).(*types.Nominal)
	if !ok {
		t.Fatal("expected variant v2")
	}
	if v1 == v2 || types.Key(v1) == types.Key(v2) {
		t.Fatal("variants with different underlying must be distinct")
	}
	v2Underlying := v2.Underlying

	// 碰撞：把 v2 的底层改为与 v1 相同会改变其身份键，必须保持原状。
	ctx.SetNominalUnderlying(v2, v1.Underlying)
	if v2.Underlying != v2Underlying {
		t.Fatalf("colliding variant underlying mutated: got %v, want %v", v2.Underlying, v2Underlying)
	}
	if ctx.Canonical(v2) != v2 || ctx.Canonical(v1) != v1 {
		t.Fatal("colliding SetNominalUnderlying corrupted canonical variant mapping")
	}
	if types.Key(v2) == types.Key(v1) {
		t.Fatal("colliding variants ended up sharing key")
	}

	// 无碰撞变更底层类型：变体身份与元数据随新底层类型保持规范一致。
	oldKey := types.Key(v2)
	newUnderlying := ctx.Tuple([]types.Type{types.I64, types.I32})
	ctx.SetNominalUnderlying(v2, newUnderlying)
	if v2.Underlying != newUnderlying {
		t.Fatalf("variant underlying = %v, want %v", v2.Underlying, newUnderlying)
	}
	if types.Key(v2) == oldKey {
		t.Fatal("variant key did not change after underlying mutation")
	}
	if ctx.Canonical(v2) != v2 {
		t.Fatal("Context.Canonical lost rekeyed variant")
	}
	if info := ctx.NominalInfo(v2); !info.MustUse {
		t.Fatalf("variant metadata lost: %+v", info)
	}
	if ctx.Canonical(v1) != v1 || ctx.Canonical(node) != node {
		t.Fatal("setting variant underlying disturbed other canonical nominals")
	}
	if types.Key(node) == types.Key(v1) || types.Key(node) == types.Key(v2) {
		t.Fatal("variant keys must remain distinct from declaration nominal key")
	}
}

func TestSubstituteRebuildNominalVariantAdoptsPlainCallbackUnderlying(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.SelfType})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]types.Type{types.SelfType, types.I32}))
	ctx.SetNominalInfo(node, types.NominalInfo{MustUse: true})

	variant, ok := types.Substitute(ctx, node, replaceSelfWithI32, types.SubstituteOptions{}).(*types.Nominal)
	if !ok {
		t.Fatal("expected initial variant")
	}
	if len(variant.TypeArgs) != 1 || variant.TypeArgs[0] != types.I32 {
		t.Fatalf("initial variant args = %v, want [i32]", variant.TypeArgs)
	}
	oldUnderlying := variant.Underlying
	newUnderlying := ctx.Tuple([]types.Type{types.I64, types.BoolType})
	got, ok := types.Substitute(ctx, variant, func(current types.Type) types.Type {
		if types.Equal(current, types.I32) {
			return types.BoolType
		}
		return nil
	}, types.SubstituteOptions{
		Edges: types.StructuralEdges,
		RebuildNominal: func(original *types.Nominal, args []types.Type) types.Type {
			// 回调返回普通（非 variant）名义类型，但显式提供新的底层类型。
			return &types.Nominal{
				PackagePath: original.PackagePath,
				Name:        original.Name,
				TypeArgs:    args,
				Underlying:  newUnderlying,
			}
		},
	}).(*types.Nominal)
	if !ok {
		t.Fatalf("rebuilt variant = %T, want *types.Nominal", types.Substitute(ctx, variant, func(current types.Type) types.Type { return nil }, types.SubstituteOptions{}))
	}
	if got == variant {
		t.Fatal("rebuilt variant must be distinct from original")
	}
	if len(got.TypeArgs) != 1 || got.TypeArgs[0] != types.BoolType {
		t.Fatalf("rebuilt variant args = %v, want [bool]", got.TypeArgs)
	}
	if got.Underlying != newUnderlying {
		t.Fatalf("rebuilt variant underlying = %v, want callback-provided %v", got.Underlying, newUnderlying)
	}
	if got.Underlying == oldUnderlying {
		t.Fatal("rebuilt variant kept stale original underlying")
	}
	if ctx.Canonical(got) != got {
		t.Fatal("Context.Canonical must preserve rebuilt variant with callback underlying")
	}
	if info := ctx.NominalInfo(got); !info.MustUse {
		t.Fatalf("rebuilt variant metadata = %+v, want original metadata", info)
	}
	if variant.Underlying != oldUnderlying || variant.TypeArgs[0] != types.I32 {
		t.Fatal("rebuilding mutated original variant")
	}
}

func TestSubstituteRebuildNominalRewritesCarriedOriginalUnderlying(t *testing.T) {
	ctx := types.NewContext()
	node := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.I32})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]types.Type{types.I32, types.StrType}))
	ctx.SetNominalInfo(node, types.NominalInfo{MustUse: true, ReprC: true})

	variant, ok := types.Substitute(ctx, node, func(current types.Type) types.Type {
		if _, isI32 := current.(types.Int); isI32 {
			return types.BoolType
		}
		return nil
	}, types.SubstituteOptions{}).(*types.Nominal)
	if !ok {
		t.Fatal("expected initial variant")
	}
	wantFirst := ctx.Tuple([]types.Type{types.BoolType, types.StrType})
	if variant.Underlying != wantFirst {
		t.Fatalf("initial variant underlying = %v, want %v", variant.Underlying, wantFirst)
	}
	originalUnderlying := variant.Underlying
	originalKey := types.Key(variant)

	got, ok := types.Substitute(ctx, variant, func(current types.Type) types.Type {
		if _, isStr := current.(types.Str); isStr {
			return types.I64
		}
		return nil
	}, types.SubstituteOptions{
		Edges: types.AllEdges,
		RebuildNominal: func(original *types.Nominal, args []types.Type) types.Type {
			// 回调返回普通名义类型并原样携带原底层类型；其内部仍含可替换的 str。
			return &types.Nominal{
				PackagePath: original.PackagePath,
				Name:        original.Name,
				TypeArgs:    args,
				Underlying:  original.Underlying,
			}
		},
	}).(*types.Nominal)
	if !ok {
		t.Fatalf("rebuild result = %T, want *Nominal", got)
	}
	if got == variant {
		t.Fatal("rebuilt variant reused original pointer")
	}
	wantUnderlying := ctx.Tuple([]types.Type{types.BoolType, types.I64})
	if got.Underlying != wantUnderlying {
		t.Fatalf("rebuilt underlying = %v, want rewritten %v", got.Underlying, wantUnderlying)
	}
	if types.Key(got) == originalKey {
		t.Fatal("rebuilt variant key must differ after underlying rewrite")
	}
	if info := ctx.NominalInfo(got); info != (types.NominalInfo{MustUse: true, ReprC: true}) {
		t.Fatalf("rebuilt variant metadata = %+v, want original metadata", info)
	}
	if ctx.Canonical(got) != got {
		t.Fatal("Context.Canonical must preserve rebuilt variant")
	}
	if variant.Underlying != originalUnderlying || types.Key(variant) != originalKey {
		t.Fatal("rebuilding mutated original variant")
	}
}
