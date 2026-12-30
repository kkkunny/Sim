package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestAnalyzeInfiniteLoopBreakRetainsMovedState(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut s: str = "a"
    let t: str = s
    let mut c: bool = true
    for {
        if c {
            break
        }
        s = "b"
    }
    let u: str = s
    let _ = t
    let _ = u
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.UseAfterMove {
		t.Fatalf("diagnostics = %+v, want one use-after-move", diags)
	}
}

func TestAnalyzeIndexedBorrowThroughRefDetectsChildConflict(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut arr: [2]i32 = [1, 2]
    let r: &mut [2]i32 = &mut arr
    let e: &mut i32 = &mut r[0]
    r[0] = 5
    *e = 6
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.BorrowConflict {
		t.Fatalf("diagnostics = %+v, want one borrow-conflict", diags)
	}
}

func TestAnalyzeIndexedBorrowThroughRefAfterChildDead(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut arr: [2]i32 = [1, 2]
    let r: &mut [2]i32 = &mut arr
    let e: &mut i32 = &mut r[0]
    *e = 6
    r[0] = 5
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeLoopReborrowReassignmentConverges(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let mut r: &mut i32 = &mut x
    let mut i: i32 = 0
    for i < 3 {
        let s: &mut i32 = &mut *r
        *s = *s + 1
        r = s
        i = i + 1
    }
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeLoopReborrowRejectsParentUseWhileChildActive(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let mut r: &mut i32 = &mut x
    let mut i: i32 = 0
    for i < 2 {
        let s: &mut i32 = &mut *r
        *r = 1
        *s = 2
        i = i + 1
    }
    {}
}`)
	if len(diags) == 0 || diags[0].Code != report.BorrowConflict {
		t.Fatalf("diagnostics = %+v, want borrow-conflict", diags)
	}
}

func TestAnalyzeLoopParentUseBeforeReborrowAllowed(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let mut r: &mut i32 = &mut x
    let mut i: i32 = 0
    for i < 3 {
        *r = *r + 1
        let s: &mut i32 = &mut *r
        *s = *s + 1
        r = s
        i = i + 1
    }
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeConstCallsUserTraitOperators(t *testing.T) {
	pkg, diags := analyzeSource(`type Num struct { value: i32 }
impl Add for Num {
    fn add(self: Self, rhs: Self) -> Self {
        return Num { value: self.value + rhs.value }
    }
}
const N: Num = {
    let a = Num { value: 2 }
    let mut b = Num { value: 3 }
    b += a
    b + a
}
fn main() {
    let n: Num = N
    let _ = n
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(pkg.Consts) != 1 {
		t.Fatalf("const count = %d, want 1", len(pkg.Consts))
	}
	value := pkg.Consts[0].Value
	if value.Kind != hir.ConstStruct || len(value.Elems) != 1 || value.Elems[0].Kind != hir.ConstInt || value.Elems[0].Int != 7 {
		t.Fatalf("const value = %+v, want Num { value: 7 }", value)
	}
}
