package types

import "testing"

func TestScalarFastKeysMatchGraphKey(t *testing.T) {
	scalars := []Type{
		nil, BoolType, I8, I32, U64, Usize, Isize, F32, F64,
		StrType, UnitType, NeverType, MetaType{}, SelfType,
	}
	for _, typ := range scalars {
		key, ok := scalarTypeKey(typ)
		if !ok {
			t.Fatalf("scalarTypeKey(%T) missed scalar fast path", typ)
		}
		if want := computeKey(typ); key != want {
			t.Fatalf("scalar fast key for %T = %q, want %q", typ, key, want)
		}
		if got := Key(typ); got != key {
			t.Fatalf("Key(%T) = %q, want fast key %q", typ, got, key)
		}
	}

	var nilTuple *Tuple
	if _, ok := scalarTypeKey(nilTuple); ok {
		t.Fatal("typed nil pointer must not use scalar fast path")
	}
	if got, want := Key(nilTuple), computeKey(nilTuple); got != want {
		t.Fatalf("typed nil tuple key = %q, want %q", got, want)
	}
}

func TestContextInternedKeysAreCached(t *testing.T) {
	ctx := NewContext()
	interned := []Type{
		ctx.Tuple([]Type{I32}),
		ctx.Array(2, I32),
		ctx.ArrayPattern("N", Usize, I32),
		ctx.Ref(I32, false),
		ctx.Function([]Type{I32}, BoolType),
		ctx.Projection("pkg::Trait", "Item"),
		ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "Item"}),
		ctx.GenericNominal(NominalKey{PackagePath: "pkg", Name: "Box"}, []Type{I32}),
	}
	for _, typ := range interned {
		cached, ok := typ.(typeKeyCached)
		if !ok {
			t.Fatalf("interned type %T does not implement key cache", typ)
		}
		key := Key(typ)
		if want := computeKey(typ); key != want {
			t.Fatalf("cached key for %T = %q, want %q", typ, key, want)
		}
		if cached.cachedTypeKey() != key {
			t.Fatalf("interned %T cache = %q, want %q", typ, cached.cachedTypeKey(), key)
		}
	}
}

func TestPlaceholderFillInvalidatesCachedKeys(t *testing.T) {
	ctx := NewContext()
	fn := ctx.NewFunctionPlaceholder()
	tuple := ctx.Tuple([]Type{fn})
	oldKey := Key(tuple)
	if tuple.cachedTypeKey() != oldKey {
		t.Fatalf("tuple cache = %q, want %q", tuple.cachedTypeKey(), oldKey)
	}

	ctx.FillFunctionPlaceholder(fn, []Type{I32}, BoolType)
	newKey := Key(tuple)
	if newKey == oldKey {
		t.Fatal("filling a placeholder must change the cached composite key")
	}
	if tuple.cachedTypeKey() != newKey {
		t.Fatalf("tuple cache after fill = %q, want %q", tuple.cachedTypeKey(), newKey)
	}
	if want := computeKey(tuple); newKey != want {
		t.Fatalf("tuple key after fill = %q, want fresh %q", newKey, want)
	}

	fn2 := ctx.NewFunctionPlaceholder()
	arr := ctx.Array(2, fn2)
	oldArrayKey := Key(arr)
	fn2.Params = []Type{I32}
	fn2.Result = fn2
	// 任意一次驻留操作都会同步占位符键并重建缓存。
	_ = ctx.Ref(I32, false)
	newArrayKey := Key(arr)
	if newArrayKey == oldArrayKey {
		t.Fatal("direct placeholder mutation must invalidate cached array key")
	}
	if arr.cachedTypeKey() != newArrayKey {
		t.Fatalf("array cache after mutation = %q, want %q", arr.cachedTypeKey(), newArrayKey)
	}
	if want := computeKey(arr); newArrayKey != want {
		t.Fatalf("array key after mutation = %q, want fresh %q", newArrayKey, want)
	}
}

func TestRawCopyKeysAreNotCached(t *testing.T) {
	raw := &Tuple{Elems: []Type{I32}}
	first := Key(raw)
	if raw.cachedTypeKey() != "" {
		t.Fatalf("raw tuple must not store a cached key, got %q", raw.cachedTypeKey())
	}
	raw.Elems = []Type{BoolType}
	second := Key(raw)
	if first == second {
		t.Fatal("raw copy key must reflect mutation")
	}
	if want := computeKey(raw); second != want {
		t.Fatalf("raw copy key = %q, want fresh %q", second, want)
	}

	canonical := NewContext().Tuple([]Type{I32})
	rawCopy := &Tuple{Elems: []Type{I32}}
	if Key(rawCopy) != Key(canonical) || !Equal(rawCopy, canonical) {
		t.Fatal("raw copy must share key and equality with canonical interned type")
	}
}

func TestNominalInfoCanonicalPointerLookupAndRawFallback(t *testing.T) {
	ctx := NewContext()
	key := NominalKey{PackagePath: "pkg", Name: "Option"}
	canonical := ctx.GenericNominal(key, []Type{I32})
	ctx.SetNominalInfo(canonical, NominalInfo{MustUse: true})

	if got := ctx.NominalInfo(canonical); !got.MustUse {
		t.Fatal("canonical nominal info lookup missed")
	}
	raw := &Nominal{PackagePath: "pkg", Name: "Option", TypeArgs: []Type{I32}}
	if got := ctx.NominalInfo(raw); !got.MustUse {
		t.Fatal("raw nominal copy must fall back to canonical info")
	}
	other := &Nominal{PackagePath: "pkg", Name: "Option", TypeArgs: []Type{I64}}
	if got := ctx.NominalInfo(other); got.MustUse {
		t.Fatal("raw nominal with different args must not see unrelated info")
	}
	raw.TypeArgs = []Type{I64}
	if got := ctx.NominalInfo(raw); got.MustUse {
		t.Fatal("mutating raw copy must change its fallback lookup")
	}

	raw2 := &Nominal{PackagePath: "pkg", Name: "Option", TypeArgs: []Type{I32}}
	ctx.SetNominalInfo(raw2, NominalInfo{MustUse: true, ReprC: true})
	if got := ctx.NominalInfo(canonical); !got.ReprC {
		t.Fatal("SetNominalInfo through raw copy must update canonical nominal")
	}
	if got := ctx.NominalInfo(raw2); !got.ReprC {
		t.Fatal("SetNominalInfo must remain readable through the passed raw copy")
	}
}

func TestNominalInfoSurvivesPlaceholderReindex(t *testing.T) {
	ctx := NewContext()
	fn := ctx.NewFunctionPlaceholder()
	key := NominalKey{PackagePath: "pkg", Name: "Box"}
	nominal := ctx.GenericNominal(key, []Type{fn})
	ctx.SetNominalInfo(nominal, NominalInfo{MustUse: true})

	ctx.FillFunctionPlaceholder(fn, []Type{I32}, BoolType)
	if got := ctx.NominalInfo(nominal); !got.MustUse {
		t.Fatal("nominal info lost during placeholder cache rebuild")
	}
	if again := ctx.GenericNominal(key, []Type{ctx.Function([]Type{I32}, BoolType)}); again != nominal {
		t.Fatal("nominal identity changed after placeholder fill")
	}
	if got := ctx.NominalInfo(&Nominal{PackagePath: "pkg", Name: "Box", TypeArgs: []Type{I32}}); got.MustUse {
		t.Fatal("stale pre-fill nominal key must not resolve to canonical nominal")
	}
}

func TestNominalInfoReadOnlyAndSyncPlaceholdersOnlyWriteOnChange(t *testing.T) {
	ctx := NewContext()
	fn := ctx.NewFunctionPlaceholder()
	// 用一个哨兵值观察只读/未变化路径是否写入了 cachedKey。
	fn.setCachedTypeKey("sentinel")

	key := NominalKey{PackagePath: "pkg", Name: "Box"}
	canonical := ctx.GenericNominal(key, []Type{fn})
	info := NominalInfo{MustUse: true, ReprC: true}
	ctx.SetNominalInfo(canonical, info)
	if fn.cachedTypeKey() != "sentinel" {
		t.Fatalf("interning unchanged placeholder wrote cached key %q, want sentinel", fn.cachedTypeKey())
	}

	raw := &Nominal{PackagePath: key.PackagePath, Name: key.Name, TypeArgs: []Type{fn}}
	if got := ctx.NominalInfo(raw); got != info {
		t.Fatalf("raw nominal info = %+v, want %+v", got, info)
	}
	if fn.cachedTypeKey() != "sentinel" {
		t.Fatalf("NominalInfo read-only lookup wrote placeholder cached key %q, want sentinel", fn.cachedTypeKey())
	}

	// 占位符键未变化时，任何驻留操作触发的 syncPlaceholders 都不应写入。
	_ = ctx.Ref(I32, false)
	if fn.cachedTypeKey() != "sentinel" {
		t.Fatalf("syncPlaceholders without key change wrote cached key %q, want sentinel", fn.cachedTypeKey())
	}

	// 直接回填字段改变键后，下一次驻留操作必须同步缓存并清理旧键。
	fn.Params = []Type{I32}
	fn.Result = BoolType
	_ = ctx.Ref(I32, false)
	if fn.cachedTypeKey() != "" {
		t.Fatalf("syncPlaceholders after key change left placeholder cached key %q, want cleared", fn.cachedTypeKey())
	}
}
