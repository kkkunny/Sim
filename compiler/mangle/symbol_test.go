package mangle_test

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/mangle"
	"github.com/kkkunny/Sim/compiler/symbol"
)

func TestFunctionSymbolKey(t *testing.T) {
	if got := mangle.FunctionSymbolKey(symbol.Key{Name: "main"}); got != "_sim_fn_"+hex.EncodeToString([]byte("main")) {
		t.Fatalf("FunctionSymbolKey(main) = %q", got)
	}
	if got := mangle.FunctionSymbolKey(symbol.Key{PackagePath: "std/io", Name: "print"}); got != "_sim_fn_"+hex.EncodeToString([]byte("std/io::print")) {
		t.Fatalf("FunctionSymbolKey(std/io::print) = %q", got)
	}
}

func TestGlobalSymbolKey(t *testing.T) {
	if got := mangle.GlobalSymbolKey(symbol.Key{Name: "COUNTER"}); got != "_sim_glb_"+hex.EncodeToString([]byte("COUNTER")) {
		t.Fatalf("GlobalSymbolKey(COUNTER) = %q", got)
	}
	if got := mangle.GlobalSymbolKey(symbol.Key{PackagePath: "app", Name: "COUNTER"}); got != "_sim_glb_"+hex.EncodeToString([]byte("app::COUNTER")) {
		t.Fatalf("GlobalSymbolKey(app::COUNTER) = %q", got)
	}
	if strings.HasPrefix(mangle.GlobalSymbolKey(symbol.Key{Name: "COUNTER"}), "_sim_fn_") {
		t.Fatal("global symbol must not use function prefix")
	}
}

func TestSymbolKeyEncodingDistinguishesPackageAndName(t *testing.T) {
	keys := []symbol.Key{
		{Name: "add"},
		{PackagePath: "app", Name: "add"},
		{PackagePath: "lib", Name: "add"},
		{PackagePath: "app", Name: "sub"},
	}
	seen := make(map[string]symbol.Key, len(keys))
	for _, key := range keys {
		got := mangle.FunctionSymbolKey(key)
		if prev, ok := seen[got]; ok {
			t.Fatalf("FunctionSymbolKey collision for %+v and %+v: %q", prev, key, got)
		}
		seen[got] = key
	}
}
