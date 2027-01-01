package types

import "testing"

func TestRound10NominalInfoIndexPrefersNonVariantAndFallsBackBothPaths(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "Record"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	ctx.SetNominalInfo(node, NominalInfo{MustUse: true})
	variant, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected variant nominal")
	}
	if got := ctx.NominalInfo(variant); got != (NominalInfo{MustUse: true}) {
		t.Fatalf("variant metadata = %+v, want declaration metadata", got)
	}
	// 变体携带不同元数据时，按声明键回退仍优先非变体声明元数据。
	ctx.SetNominalInfo(variant, NominalInfo{Copy: true})
	copyV := *variant
	copyV.Underlying = ctx.Tuple([]Type{I64, I32})
	canonical, ok := ctx.Canonical(&copyV).(*Nominal)
	if !ok {
		t.Fatalf("Canonical(copy) = %T, want *Nominal", ctx.Canonical(&copyV))
	}
	if got := ctx.NominalInfo(canonical); got != (NominalInfo{MustUse: true}) {
		t.Fatalf("structural copy metadata = %+v, want preferred non-variant metadata", got)
	}

	// 非变体路径同样应用声明元数据回退。
	plain := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "Plain"})
	ctx.SetNominalUnderlying(plain, ctx.Tuple([]Type{SelfType, I32}))
	plainVariant, ok := Substitute(ctx, plain, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected plain variant")
	}
	ctx.SetNominalInfo(plainVariant, NominalInfo{ReprC: true})
	rawCopy := &Nominal{PackagePath: "pkg", Name: "Plain"}
	canonicalPlain, ok := ctx.Canonical(rawCopy).(*Nominal)
	if !ok || canonicalPlain != plain {
		t.Fatalf("Canonical(rawCopy) = %#v, want canonical plain %p", ctx.Canonical(rawCopy), plain)
	}
	if got := ctx.NominalInfo(plain); got != (NominalInfo{ReprC: true}) {
		t.Fatalf("non-variant fallback metadata = %+v, want ReprC", got)
	}
}

func TestRound10SubstituteRebuildRewritesStructurallyEqualCarriedUnderlying(t *testing.T) {
	ctx := NewContext()
	node := ctx.GenericNominal(NominalKey{PackagePath: "pkg", Name: "Box"}, []Type{I32})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{I32, StrType}))
	ctx.SetNominalInfo(node, NominalInfo{MustUse: true})
	variant, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isI32 := current.(Int); isI32 {
			return BoolType
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected initial variant")
	}
	originalUnderlying := variant.Underlying
	underTuple, ok := originalUnderlying.(*Tuple)
	if !ok {
		t.Fatalf("variant underlying = %T, want tuple", originalUnderlying)
	}
	structuralCopy := &Tuple{Elems: append([]Type(nil), underTuple.Elems...)}
	got, ok := Substitute(ctx, variant, func(current Type) Type {
		if _, isStr := current.(Str); isStr {
			return I64
		}
		return nil
	}, SubstituteOptions{
		Edges: AllEdges,
		RebuildNominal: func(original *Nominal, args []Type) Type {
			return &Nominal{
				PackagePath: original.PackagePath,
				Name:        original.Name,
				TypeArgs:    args,
				Underlying:  structuralCopy,
			}
		},
	}).(*Nominal)
	if !ok {
		t.Fatalf("rebuilt result = %T, want *Nominal", got)
	}
	want := ctx.Tuple([]Type{BoolType, I64})
	if got.Underlying != want {
		t.Fatalf("rebuilt underlying = %v, want rewritten %v", got.Underlying, want)
	}
	if got.Underlying == structuralCopy {
		t.Fatal("structurally equal carried underlying copy was not rewritten")
	}
}
