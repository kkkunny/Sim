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
