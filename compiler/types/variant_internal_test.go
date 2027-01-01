package types

import "testing"

func TestVariantSetNominalUnderlyingKeepsUniqueCanonicalKeys(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "Nested"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	variant, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected variant nominal")
	}
	if ctx.nominals[Key(variant)] != variant {
		t.Fatal("variant is not indexed under its current key")
	}
	oldKey := Key(variant)
	newUnderlying := ctx.Tuple([]Type{I64, I32})
	ctx.SetNominalUnderlying(variant, newUnderlying)
	newKey := Key(variant)
	if newKey == oldKey {
		t.Fatal("variant key did not change after underlying mutation")
	}
	if old, ok := ctx.nominals[oldKey]; ok && old == variant {
		t.Fatal("variant remained indexed under stale old key")
	}
	if ctx.nominals[newKey] != variant {
		t.Fatal("variant missing from canonical index under new key")
	}
	for key, n := range ctx.nominals {
		if n == variant && key != newKey {
			t.Fatalf("variant indexed under unexpected key %q (want %q)", key, newKey)
		}
	}
	if _, ok := ctx.canonicalNominals[variant]; !ok {
		t.Fatal("mutated variant lost canonical marker")
	}

	other, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return BoolType
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected second variant")
	}
	otherUnderlying := other.Underlying
	otherKey := Key(other)
	ctx.SetNominalUnderlying(other, variant.Underlying)
	if other.Underlying != otherUnderlying || Key(other) != otherKey {
		t.Fatal("colliding variant mutation must be refused without mutating key/underlying")
	}
	if ctx.nominals[otherKey] != other || ctx.nominals[newKey] != variant {
		t.Fatal("colliding SetNominalUnderlying corrupted canonical index")
	}
	if ctx.nominals[Key(other)] != other || ctx.nominals[Key(variant)] != variant {
		t.Fatal("variant canonical pointers diverged after refused collision")
	}
}

func TestVariantSetNominalUnderlyingSyncsNoncanonicalCopy(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "CopiedVariant"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	v1, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected variant v1")
	}
	oldKey := Key(v1)
	copyV := *v1
	newUnderlying := ctx.Tuple([]Type{I64, I32})
	ctx.SetNominalUnderlying(&copyV, newUnderlying)
	newKey := Key(v1)
	if newKey == oldKey {
		t.Fatal("variant key did not change after underlying mutation")
	}
	if Key(&copyV) != newKey {
		t.Fatalf("copied variant key = %q, want synced canonical key %q", Key(&copyV), newKey)
	}
	if copyV.Underlying != newUnderlying {
		t.Fatalf("copied variant underlying = %v, want %v", copyV.Underlying, newUnderlying)
	}
	if copyV.variant != v1.variant || !copyV.variant {
		t.Fatal("copied variant lost variant identity")
	}

	// 旧键可被同底层的新变体重新占用，且旧副本仍必须解析到已变更的规范变体。
	reused, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected reused old-key variant")
	}
	if reused == v1 {
		t.Fatal("old-key reuse returned mutated variant v1")
	}
	if Key(reused) != oldKey {
		t.Fatalf("reused variant key = %q, want old key %q", Key(reused), oldKey)
	}
	if ctx.nominals[oldKey] != reused || ctx.nominals[newKey] != v1 {
		t.Fatal("old-key reuse corrupted canonical nominal index")
	}
	if got := ctx.Canonical(&copyV); got != v1 {
		t.Fatalf("Canonical(copied variant) = %p, want mutated canonical v1 %p (old-key reuse wrong variant)", got, v1)
	}
	if got := ctx.Canonical(reused); got != reused {
		t.Fatal("Canonical(reused old-key variant) did not preserve canonical instance")
	}
}

func TestVariantCanonicalIgnoresStaleCopyKeyAfterFieldMutation(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "StaleCopyKey"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	v1, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected variant v1")
	}
	copyV := *v1
	newUnderlying := ctx.Tuple([]Type{I64, I32})
	copyV.Underlying = newUnderlying
	canonical, ok := ctx.Canonical(&copyV).(*Nominal)
	if !ok {
		t.Fatalf("Canonical(copy) = %T, want *Nominal", ctx.Canonical(&copyV))
	}
	if canonical == v1 {
		t.Fatal("Canonical(copy) collapsed mutated copy into stale variant v1")
	}
	if canonical.Underlying != newUnderlying {
		t.Fatalf("Canonical(copy) underlying = %v, want %v", canonical.Underlying, newUnderlying)
	}
	if ctx.Canonical(&copyV) != canonical {
		t.Fatal("Canonical(copy) did not return stable canonical variant")
	}
	if Key(&copyV) != Key(canonical) {
		t.Fatalf("copy key = %q, want canonical key %q", Key(&copyV), Key(canonical))
	}
}

func TestVariantStructuralCopyCanonicalPreservesMetadata(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "MetaVariant"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	ctx.SetNominalInfo(node, NominalInfo{MustUse: true, ReprC: true, Copy: true})
	variant, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected canonical variant")
	}
	wantInfo := ctx.NominalInfo(variant)
	if wantInfo != (NominalInfo{MustUse: true, ReprC: true, Copy: true}) {
		t.Fatalf("variant info = %+v, want mustuse/reprc/copy", wantInfo)
	}

	// 结构副本（带陈旧 cachedKey）修改底层后重新规范化到新变体，仍应保留声明元数据。
	copyV := *variant
	copyV.Underlying = ctx.Tuple([]Type{I64, I32})
	canonical, ok := ctx.Canonical(&copyV).(*Nominal)
	if !ok {
		t.Fatalf("Canonical(copy) = %T, want *Nominal", ctx.Canonical(&copyV))
	}
	if canonical == variant {
		t.Fatal("mutated structural copy collapsed into old variant")
	}
	if canonical.Underlying != copyV.Underlying {
		t.Fatalf("canonical underlying = %v, want %v", canonical.Underlying, copyV.Underlying)
	}
	if info := ctx.NominalInfo(canonical); info != wantInfo {
		t.Fatalf("canonical copy metadata = %+v, want %+v", info, wantInfo)
	}
	if Key(canonical) == Key(variant) {
		t.Fatal("mutated canonical copy must have distinct key")
	}
	if ctx.Canonical(canonical) != canonical {
		t.Fatal("Canonical must preserve canonicalized copy")
	}
}

func TestVariantNominalInfoIgnoresStaleNoncanonicalCachedKey(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "StaleInfo"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	ctx.SetNominalInfo(node, NominalInfo{MustUse: true, Copy: true})
	variant, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected variant")
	}
	copyV := *variant
	copyV.Underlying = ctx.Tuple([]Type{I64, I32})
	if info := ctx.NominalInfo(&copyV); info != (NominalInfo{}) {
		t.Fatalf("NominalInfo(mutated copy) = %+v, want zero instead of stale canonical metadata", info)
	}
	// 未修改字段的副本仍可通过当前身份命中规范元数据。
	unchanged := *variant
	if info := ctx.NominalInfo(&unchanged); info != (NominalInfo{MustUse: true, Copy: true}) {
		t.Fatalf("NominalInfo(unchanged copy) = %+v, want canonical metadata", info)
	}
}

func TestVariantSetNominalUnderlyingSyncsCopyKeyAfterReindex(t *testing.T) {
	ctx := NewContext()
	node := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "SyncCopy"})
	ctx.SetNominalUnderlying(node, ctx.Tuple([]Type{SelfType, I32}))
	ctx.SetNominalInfo(node, NominalInfo{MustUse: true})
	v1, ok := Substitute(ctx, node, func(current Type) Type {
		if _, isSelf := current.(Self); isSelf {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("expected variant v1")
	}
	copyV := *v1
	copyV.cachedKey = "stale-key"
	newUnderlying := ctx.Tuple([]Type{I64, I32})
	ctx.SetNominalUnderlying(&copyV, newUnderlying)
	newKey := Key(v1)
	if Key(&copyV) != newKey {
		t.Fatalf("copied variant key = %q, canonical key = %q", Key(&copyV), newKey)
	}
	if copyV.cachedKey != newKey || v1.cachedKey != newKey {
		t.Fatalf("cached keys canonical=%q copy=%q, want %q", v1.cachedKey, copyV.cachedKey, newKey)
	}
	if copyV.Underlying != v1.Underlying || copyV.Underlying != newUnderlying {
		t.Fatalf("copy underlying = %v, want synced %v", copyV.Underlying, newUnderlying)
	}
	if info := ctx.NominalInfo(&copyV); info != (NominalInfo{MustUse: true}) {
		t.Fatalf("copy metadata = %+v, want mustuse", info)
	}
	if ctx.nominals[newKey] != v1 || ctx.Canonical(&copyV) != v1 {
		t.Fatal("SetNominalUnderlying did not keep canonical/copy mapping stable after reindex")
	}
}
