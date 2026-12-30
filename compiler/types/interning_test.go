package types_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestContextInternsNestedCanonicalTypes(t *testing.T) {
	ctx := types.NewContext()
	inner := ctx.Tuple([]types.Type{types.I32})
	rawTuple := &types.Tuple{Elems: []types.Type{types.I32}}

	outer := ctx.Tuple([]types.Type{rawTuple, types.I32})
	expectedOuter := ctx.Tuple([]types.Type{inner, types.I32})
	if outer != expectedOuter || outer.Elems[0] != inner {
		t.Fatal("Tuple must canonicalize and intern nested raw elements")
	}

	arr := ctx.Array(2, rawTuple)
	if arr.Elem != inner || arr != ctx.Array(2, inner) {
		t.Fatal("Array must canonicalize and intern its element")
	}
	ref := ctx.Ref(rawTuple, false)
	if ref.Elem != inner || ref != ctx.Ref(inner, false) {
		t.Fatal("Ref must canonicalize and intern its element")
	}
	fn := ctx.Function([]types.Type{rawTuple}, &types.Array{Length: 2, Elem: rawTuple})
	if fn.Params[0] != inner || fn.Result != arr {
		t.Fatal("Function must canonicalize and intern parameters and result")
	}
	ap := ctx.ArrayPattern("N", types.Usize, rawTuple)
	if ap.Elem != inner || ap != ctx.ArrayPattern("N", types.Usize, inner) {
		t.Fatal("ArrayPattern must canonicalize and intern its element")
	}
	boxKey := types.NominalKey{PackagePath: "pkg", Name: "Box"}
	box := ctx.GenericNominal(boxKey, []types.Type{rawTuple})
	if len(box.TypeArgs) != 1 || box.TypeArgs[0] != inner {
		t.Fatal("GenericNominal must canonicalize type arguments")
	}
	if box != ctx.GenericNominal(boxKey, []types.Type{inner}) {
		t.Fatal("GenericNominal must intern equivalent canonical arguments together")
	}

	rawOuter := &types.Tuple{Elems: []types.Type{rawTuple, types.I32}}
	if got := ctx.Canonical(rawOuter); got != outer {
		t.Fatal("Canonical must map an equivalent raw graph to its canonical instance")
	}
	if ctx.Canonical(nil) != nil {
		t.Fatal("Canonical(nil) must be nil")
	}
	if ctx.Canonical(types.I32) != types.I32 {
		t.Fatal("Canonical must preserve scalar types")
	}
}

func TestContextPlaceholderMutationRebuildsCaches(t *testing.T) {
	ctx := types.NewContext()

	fnPlaceholder := ctx.NewFunctionPlaceholder()
	earlyFn := ctx.Function([]types.Type{types.I32}, fnPlaceholder)
	fnPlaceholder.Params = []types.Type{types.I32}
	fnPlaceholder.Result = fnPlaceholder
	laterFn := ctx.Function([]types.Type{types.I32}, fnPlaceholder)
	if laterFn != earlyFn {
		t.Fatal("mutating a function placeholder must re-key cached function types")
	}
	if types.Key(laterFn) != types.Key(fnPlaceholder) {
		t.Fatal("func type returning recursive placeholder must match placeholder key")
	}

	tuplePlaceholder := ctx.NewFunctionPlaceholder()
	earlyTuple := ctx.Tuple([]types.Type{tuplePlaceholder})
	tuplePlaceholder.Params = []types.Type{types.BoolType}
	tuplePlaceholder.Result = tuplePlaceholder
	laterTuple := ctx.Tuple([]types.Type{tuplePlaceholder})
	if laterTuple != earlyTuple {
		t.Fatal("mutating a placeholder must re-key cached composite types")
	}
	if types.Key(earlyTuple) != types.Key(laterTuple) {
		t.Fatal("re-keyed tuple cache entry must match the current structural key")
	}

	other := ctx.NewFunctionPlaceholder()
	other.Params = []types.Type{types.I32}
	other.Result = other
	if got := ctx.Function([]types.Type{types.I32}, other); got != earlyFn {
		t.Fatal("separately constructed equivalent recursive placeholders must map to one canonical function")
	}
}

func TestContextFillFunctionPlaceholderCanonicalizes(t *testing.T) {
	ctx := types.NewContext()
	fn := ctx.NewFunctionPlaceholder()
	inner := ctx.Tuple([]types.Type{types.I32})
	ctx.FillFunctionPlaceholder(fn, []types.Type{&types.Tuple{Elems: []types.Type{types.I32}}}, types.Usize)
	if len(fn.Params) != 1 || fn.Params[0] != inner || fn.Result != types.Usize {
		t.Fatal("FillFunctionPlaceholder must canonicalize its arguments")
	}

	rec := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(rec, []types.Type{types.BoolType}, rec)
	fnType := ctx.Function([]types.Type{types.BoolType}, rec)
	if !types.Equal(fnType, rec) || types.Key(fnType) != types.Key(rec) {
		t.Fatal("recursive function type and placeholder must share identity")
	}
}

func TestContextCanonicalRecursiveRawGraph(t *testing.T) {
	ctx := types.NewContext()
	raw := &types.Function{}
	raw.Result = raw

	canonical, ok := ctx.Canonical(raw).(*types.Function)
	if !ok || canonical == nil || canonical == raw {
		t.Fatal("Canonical must create a canonical copy of a raw recursive function type")
	}
	if canonical.Result != canonical {
		t.Fatal("Canonical must preserve cycles as cycles to the canonical node")
	}
	if again := ctx.Canonical(raw); again != canonical {
		t.Fatal("Canonical must return the same canonical recursive type on repeat")
	}
	if types.Key(raw) != types.Key(canonical) || !types.Equal(raw, canonical) {
		t.Fatal("raw and canonical recursive types must share key and equality")
	}
}

func TestContextZeroValueAndNilSafe(t *testing.T) {
	ctx := &types.Context{}
	tuple := ctx.Tuple([]types.Type{types.I32})
	if tuple != ctx.Tuple([]types.Type{types.I32}) {
		t.Fatal("zero-value Context must initialize interning maps safely")
	}
	if ctx.Ref(nil, false) != ctx.Ref(nil, false) {
		t.Fatal("nil element reference types must intern")
	}
	if ctx.Array(2, nil) != ctx.Array(2, nil) {
		t.Fatal("nil element array types must intern")
	}
	if types.Key(nil) == "" || !types.Equal(nil, nil) {
		t.Fatal("nil type must have a stable non-empty key and be equal to itself")
	}
	if types.Equal(nil, types.I32) {
		t.Fatal("nil type must not equal i32")
	}
}

func TestUnderlyingCyclesAndNilSafe(t *testing.T) {
	nominal := &types.Nominal{PackagePath: "pkg", Name: "A"}
	nominal.Underlying = nominal
	if got := types.Underlying(nominal); got != nominal {
		t.Fatalf("Underlying(self cycle) = %v, want self", got)
	}
	a := &types.Nominal{PackagePath: "pkg", Name: "B"}
	b := &types.Nominal{PackagePath: "pkg", Name: "C"}
	a.Underlying = b
	b.Underlying = a
	if got := types.Underlying(a); got != a {
		t.Fatalf("Underlying(mutual cycle) = %v, want starting nominal", got)
	}
	var nilNominal *types.Nominal
	_ = types.Underlying(nilNominal)
	if got := types.Underlying(types.I32); got != types.I32 {
		t.Fatalf("Underlying(i32) = %v, want i32", got)
	}
}
