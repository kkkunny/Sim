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
