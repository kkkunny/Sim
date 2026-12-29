package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
)

func TestAnalyzeInsertsLocalDropsInReverseDeclarationOrder(t *testing.T) {
	pkg, diags := analyzeSource(`type Guard struct {
    mut trap: bool,
}

impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: bool = self.trap
        let _ = seen
    }
}

fn f(a: Guard, b: Guard) {
    let c = Guard { trap: false }
    let d = Guard { trap: false }
    let seen: bool = c.trap || d.trap || a.trap || b.trap
    let _ = seen
}

fn main() {}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	var fn *hir.Function
	for _, candidate := range pkg.Functions {
		if candidate.Name == "f" {
			fn = candidate
			break
		}
	}
	if fn == nil {
		t.Fatal("function f not found")
	}
	var drops []string
	for _, stmt := range fn.Body.Stmts {
		if drop, ok := stmt.(*hir.DropStmt); ok {
			drops = append(drops, drop.Local.Name)
		}
	}
	want := []string{"d", "c", "b", "a"}
	if len(drops) != len(want) {
		t.Fatalf("drop order = %v, want %v", drops, want)
	}
	for i := range want {
		if drops[i] != want[i] {
			t.Fatalf("drop order = %v, want %v", drops, want)
		}
	}
}

func TestAnalyzeInsertsNestedBlockDropsBeforeOuterDrops(t *testing.T) {
	pkg, diags := analyzeSource(`type Guard struct {
    mut trap: bool,
}

impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: bool = self.trap
        let _ = seen
    }
}

fn main() {
    let outer = Guard { trap: false }
    {
        let inner = Guard { trap: false }
        let seen: bool = inner.trap
        let _ = seen
    }
    let seen: bool = outer.trap
    let _ = seen
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body
	var outerDrops []string
	for _, stmt := range body.Stmts {
		if drop, ok := stmt.(*hir.DropStmt); ok {
			outerDrops = append(outerDrops, drop.Local.Name)
		}
	}
	if len(outerDrops) != 1 || outerDrops[0] != "outer" {
		t.Fatalf("outer drops = %v, want [outer]", outerDrops)
	}
	nested := body.Stmts[1].(*hir.BlockStmt).Block
	var innerDrops []string
	for _, stmt := range nested.Stmts {
		if drop, ok := stmt.(*hir.DropStmt); ok {
			innerDrops = append(innerDrops, drop.Local.Name)
		}
	}
	if len(innerDrops) != 1 || innerDrops[0] != "inner" {
		t.Fatalf("inner drops = %v, want [inner]", innerDrops)
	}
}

func TestAnalyzeAttachesReturnCleanupInScopeOrder(t *testing.T) {
	pkg, diags := analyzeSource(`type Guard struct {
    mut trap: bool,
}

impl Drop for Guard {
    fn drop(self: &mut Self) {
        let seen: bool = self.trap
        let _ = seen
    }
}

fn f(flag: bool) -> i32 {
    let outer = Guard { trap: false }
    if flag {
        let inner = Guard { trap: false }
        let seen: bool = inner.trap
        let _ = seen
        return 1
    }
    let seen: bool = outer.trap
    let _ = seen
    return 2
}

fn main() {}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	var fn *hir.Function
	for _, candidate := range pkg.Functions {
		if candidate.Name == "f" {
			fn = candidate
			break
		}
	}
	if fn == nil {
		t.Fatal("function f not found")
	}
	ifStmt := fn.Body.Stmts[1].(*hir.ExprStmt).Value.(*hir.IfExpr)
	var ret *hir.ReturnStmt
	for _, stmt := range ifStmt.Then.Stmts {
		if r, ok := stmt.(*hir.ReturnStmt); ok {
			ret = r
			break
		}
	}
	if ret == nil {
		t.Fatal("return statement not found in then block")
	}
	var names []string
	for _, drop := range ret.Cleanup {
		names = append(names, drop.Local.Name)
	}
	want := []string{"inner", "outer"}
	if len(names) != len(want) {
		t.Fatalf("return cleanup = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("return cleanup = %v, want %v", names, want)
		}
	}
}
