package runtime_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/runtime"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func TestCacheDeclaresRuntimeSymbols(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "runtime")
	defer module.Close()
	cache := runtime.NewCache(runtime.Support{}, ctx, module)
	cache.Alloc()
	cache.Free()
	text := module.String()
	for _, want := range []string{"declare ptr @malloc(i64)", "declare void @free(ptr)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("module missing runtime declaration %q:\n%s", want, text)
		}
	}
}

func TestCacheReusesCompatibleExistingDeclaration(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "runtime-existing")
	defer module.Close()
	existing := module.NewFunction("malloc", ctx.Fn(ctx.Ptr(0), []llvm.AnyType{ctx.Int(64)}, false))
	existing.SetLinkage(llvm.LinkageExternal)
	cache := runtime.NewCache(runtime.Support{}, ctx, module)
	fn, err := cache.AllocChecked()
	if err != nil {
		t.Fatalf("AllocChecked: %v", err)
	}
	if !fn.Signature().Equal(existing.Signature()) {
		t.Fatalf("AllocChecked signature = %s, want %s", fn.Signature(), existing.Signature())
	}
	if strings.Contains(module.String(), "@malloc.") {
		t.Fatalf("compatible declaration was duplicated:\n%s", module.String())
	}
}

func TestCacheRejectsConflictingDeclaration(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "runtime-conflict")
	defer module.Close()
	module.NewFunction("malloc", ctx.Fn(ctx.Int(32), []llvm.AnyType{ctx.Int(32)}, false))
	cache := runtime.NewCache(runtime.Support{}, ctx, module)
	if _, err := cache.AllocChecked(); err == nil || !strings.Contains(err.Error(), "malloc") || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("AllocChecked error = %v, want malloc conflict", err)
	}
	if strings.Contains(module.String(), "@malloc.") {
		t.Fatalf("conflicting declaration created a duplicate:\n%s", module.String())
	}
	if cache.Alloc().IsNil() == false {
		t.Fatal("legacy Alloc should return zero function on conflict")
	}
	if cache.Err() == nil {
		t.Fatal("legacy Alloc conflict should be recorded in Err")
	}
}

func TestCacheUsesCustomSupportSymbols(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "runtime-custom")
	defer module.Close()
	cache := runtime.NewCache(runtime.Support{AllocSymbol: "rt_alloc", FreeSymbol: "rt_free"}, ctx, module)
	cache.Alloc()
	cache.Free()
	text := module.String()
	for _, want := range []string{"declare ptr @rt_alloc(i64)", "declare void @rt_free(ptr)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("module missing custom runtime declaration %q:\n%s", want, text)
		}
	}
}
