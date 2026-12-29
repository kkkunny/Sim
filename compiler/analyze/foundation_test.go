package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
)

func TestAnalyzeProgramCarriesTypeContextAndSymbolTable(t *testing.T) {
	program, diags := analyzeProgram(`const LIMIT: i32 = 6
let mut counter: i32 = 1

fn helper() -> i32 {
    return LIMIT + counter
}

fn main() {
    let x = helper()
    x;
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if program.Types == nil || program.Symbols == nil {
		t.Fatal("program must carry type context and symbol table")
	}
	if _, ok := program.Symbols.Function(hir.SymbolKey{Name: "helper"}); !ok {
		t.Fatal("helper function must be registered in the symbol table")
	}
	if _, ok := program.Symbols.Const(hir.SymbolKey{Name: "LIMIT"}); !ok {
		t.Fatal("LIMIT const must be registered in the symbol table")
	}
	if _, ok := program.Symbols.Global(hir.SymbolKey{Name: "counter"}); !ok {
		t.Fatal("counter global must be registered in the symbol table")
	}

	mainFn, ok := program.Symbols.Function(hir.SymbolKey{Name: "main"})
	if !ok {
		t.Fatal("main must be registered in the symbol table")
	}
	let := mainFn.Body.Stmts[0].(*hir.LetStmt)
	call, ok := let.Init.(*hir.CallExpr)
	if !ok {
		t.Fatalf("initializer = %T, want *hir.CallExpr", let.Init)
	}
	if call.Callee != (hir.SymbolKey{Name: "helper"}) {
		t.Fatalf("call target = %+v, want stable symbol key for helper", call.Callee)
	}
	fn, ok := program.Symbols.Function(call.Callee)
	if !ok || fn.Name != "helper" {
		t.Fatalf("symbol table resolved %+v, want helper", fn)
	}
}
