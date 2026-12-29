package hir_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestSymbolTableRegistersPackageDeclarations(t *testing.T) {
	fn := &hir.Function{Name: "run", PackagePath: "app", Body: &hir.Block{}}
	hidden := &hir.Function{Name: "$closure$0", PackagePath: "app", HiddenEnv: true, Body: &hir.Block{}}
	c := &hir.Const{Name: "LIMIT", PackagePath: "app", Type: types.I32}
	g := &hir.Global{Name: "counter", PackagePath: "app", Type: types.I32}
	td := &hir.TypeDecl{Name: "Item", PackagePath: "app", Type: types.I32}
	tr := &hir.Trait{Name: "Show", PackagePath: "app"}
	pkg := &hir.Package{
		Path:            "app",
		Functions:       []*hir.Function{fn},
		HiddenFunctions: []*hir.Function{hidden},
		Consts:          []*hir.Const{c},
		Globals:         []*hir.Global{g},
		Types:           []*hir.TypeDecl{td},
		Traits:          []*hir.Trait{tr},
	}
	table := hir.NewSymbolTable()
	table.RegisterPackage(pkg)

	if got, ok := table.Function(fn.Key()); !ok || got != fn {
		t.Fatalf("function lookup = (%v, %v), want run", got, ok)
	}
	if got, ok := table.Function(hidden.Key()); !ok || got != hidden {
		t.Fatalf("hidden function lookup = (%v, %v), want $closure$0", got, ok)
	}
	if got, ok := table.Const(c.Key()); !ok || got != c {
		t.Fatalf("const lookup = (%v, %v), want LIMIT", got, ok)
	}
	if got, ok := table.Global(g.Key()); !ok || got != g {
		t.Fatalf("global lookup = (%v, %v), want counter", got, ok)
	}
	if got, ok := table.Type(td.Key()); !ok || got != td {
		t.Fatalf("type lookup = (%v, %v), want Item", got, ok)
	}
	if got, ok := table.Trait(tr.Key()); !ok || got != tr {
		t.Fatalf("trait lookup = (%v, %v), want Show", got, ok)
	}
	if _, ok := table.Function(hir.SymbolKey{PackagePath: "other", Name: "run"}); ok {
		t.Fatal("same name in another package must not resolve")
	}
}

func TestSymbolKeySeparatesPackages(t *testing.T) {
	mainFn := &hir.Function{Name: "main"}
	libFn := &hir.Function{Name: "main", PackagePath: "lib"}
	if mainFn.Key() == libFn.Key() {
		t.Fatal("symbol keys in different packages must differ")
	}
	if mainFn.Key().String() != "main" {
		t.Fatal("main package symbol key must render without a package prefix")
	}
}
