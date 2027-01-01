package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestRecursiveTypePatternHelpersAreCycleSafe(t *testing.T) {
	ctx := types.NewContext()
	callback := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(callback, nil, callback)
	if callback.Result != callback {
		t.Fatal("test setup: callback should be self-recursive")
	}
	if got := formatGenericPatternType(callback, nil); got != "() -> ..." {
		t.Fatalf("format recursive function type = %q, want %q", got, "() -> ...")
	}
	if patternVarOccurs("$implvar:other", callback, nil) {
		t.Fatal("recursive function type should not contain unrelated pattern var")
	}
	if patternContainsVar(callback, map[string]types.Type{}) {
		t.Fatal("recursive function type should not contain pattern var")
	}
	if got := resolveBoundPattern(ctx, callback, map[string]types.Type{}); !types.Equal(got, callback) {
		t.Fatalf("resolveBoundPattern returned %s, want original recursive type", got)
	}
	if got := substituteCopyPatternProxies(ctx, callback, map[string]types.Type{"$implvar:x": types.I32}); !types.Equal(got, callback) {
		t.Fatalf("substituteCopyPatternProxies changed unrelated recursive type: %s", got)
	}

	patternVar := ctx.GenericNominal(types.NominalKey{PackagePath: "$implvar", Name: "$implvar:p:0"}, nil)
	bindings := make(map[string]types.Type)
	if !unifyTypePatterns(ctx, patternVar, callback, bindings) {
		t.Fatal("unify pattern var with recursive function type failed")
	}
	if !unifyTypePatterns(ctx, callback, callback, map[string]types.Type{}) {
		t.Fatal("unify recursive function type with itself failed")
	}
	if patternVarOccurs("$implvar:p:0", callback, bindings) {
		t.Fatal("unbound occurrence check should not claim pattern var inside acyclic recursive alias")
	}

	recursiveWithVar := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(recursiveWithVar, []types.Type{patternVar}, recursiveWithVar)
	if recursiveWithVar.Result != recursiveWithVar {
		t.Fatal("test setup: recursiveWithVar should be self-recursive")
	}
	if !patternContainsVar(recursiveWithVar, map[string]types.Type{}) {
		t.Fatal("recursive function type containing a pattern var should report it")
	}
	if !patternVarOccurs("$implvar:p:0", recursiveWithVar, map[string]types.Type{}) {
		t.Fatal("recursive function type containing named pattern var should report it")
	}
	proxies := map[string]types.Type{"$implvar:p:0": types.I32}
	if !types.ContainsType(recursiveWithVar, types.StructuralEdges, func(current types.Type) bool {
		n, ok := isPatternVar(current)
		if !ok {
			return false
		}
		_, exists := proxies[n.Name]
		return exists
	}) {
		t.Fatal("recursive function type should contain proxy pattern var")
	}
	substituted := substituteCopyPatternProxies(ctx, recursiveWithVar, proxies)
	fn, ok := substituted.(*types.Function)
	if !ok || len(fn.Params) != 1 || !types.Equal(fn.Params[0], types.I32) {
		t.Fatalf("substituted recursive function type = %#v, want one i32 param", substituted)
	}
	if !types.Equal(fn.Result, fn) {
		t.Fatalf("substituted recursive function type should preserve its cycle, got result %s", fn.Result)
	}
	resolved := resolveBoundPattern(ctx, recursiveWithVar, map[string]types.Type{"$implvar:p:0": types.I32})
	resolvedFn, ok := resolved.(*types.Function)
	if !ok || len(resolvedFn.Params) != 1 || !types.Equal(resolvedFn.Params[0], types.I32) {
		t.Fatalf("resolved recursive function type = %#v, want one i32 param", resolved)
	}
}
