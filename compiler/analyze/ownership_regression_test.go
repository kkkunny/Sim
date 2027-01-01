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

func TestAnalyzeLoopReborrowWithSecondLiveRefConverges(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let mut y: i32 = 0
    let r: &mut i32 = &mut x
    let mut prev: &mut i32 = &mut y
    let mut i: i32 = 0
    for i < 3 {
        let s: &mut i32 = &mut *r
        *s = 1
        prev = s
        i = i + 1
    }
    *prev = 2
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeLoopReborrowSiteParentReuse(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let mut y: i32 = 0
    let mut r: &mut i32 = &mut x
    let mut prev: &mut i32 = &mut y
    let mut i: i32 = 0
    for i < 3 {
        let s: &mut i32 = &mut *r
        *s = 1
        if i == 1 {
            r = &mut *r
        }
        i = i + 1
    }
    let _ = r
    let _ = prev
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeNestedRuntimeIndexThroughRefBorrow(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut arr: [2][2]i32 = [[1, 2], [3, 4]]
    let r: &mut [2][2]i32 = &mut arr
    let i: usize = 0
    let j: usize = 1
    let e: &mut i32 = &mut r[i][j]
    r[0][0] = 5
    *e = 6
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.BorrowConflict {
		t.Fatalf("diagnostics = %+v, want one borrow-conflict", diags)
	}
}

func TestAnalyzeNestedIndexThroughRefAfterChildDead(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut arr: [2][2]i32 = [[1, 2], [3, 4]]
    let r: &mut [2][2]i32 = &mut arr
    let e: &mut i32 = &mut r[0][1]
    *e = 6
    r[0][0] = 5
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeConstPendingMethodAnalyzedOnce(t *testing.T) {
	pkg, diags := analyzeSource(`type Num struct { value: i32 }
impl Add for Num {
    fn add(self: Self, rhs: Self) -> Self {
        if self.value < 0 {
            let unused = fn() -> i32 { return 0 }
            let _ = unused
        }
        if self.value > 0 {
            let bad: i32 = true
            return Num { value: self.value + rhs.value }
        }
    }
}
const A: Num = Num { value: 2 }
const B: Num = Num { value: 3 }
fn main() {
    let n: Num = const (A + B)
    let _ = n
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.TypeMismatch {
		t.Fatalf("diagnostics = %+v, want exactly one type-mismatch", diags)
	}
	closures := 0
	for _, fn := range pkg.HiddenFunctions {
		if fn != nil && fn.DisplayName == "closure" {
			closures++
		}
	}
	if closures != 1 {
		t.Fatalf("hidden closure count = %d, want 1", closures)
	}
}

func TestAnalyzeConstGenericPatternRestoresRuntimeContext(t *testing.T) {
	_, diags := analyzeSource(`let GLOBAL: i32 = 10
type Num struct { value: i32 }
impl Add for Num {
    fn add(self: Self, rhs: Self) -> Self {
        if self.value < 0 {
            return Num { value: GLOBAL }
        }
        return Num { value: self.value + rhs.value }
    }
}
type Buffer<const N: usize> struct { pub data: [N]u8 }
type Pair<A, B> struct { pub a: A, pub b: B }
fn take<T>(p: Pair::<Buffer::<{ let a: Num = Num { value: 1 }; let b: Num = Num { value: 2 }; (a + b).value as usize }>, T>) -> i32 {
    let _ = p
    return 7
}
const RESULT: i32 = take(Pair { a: Buffer { data: [1, 2, 3] }, b: 0 })
fn main() {
    let n: i32 = RESULT
    let _ = n
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeConstDefaultTraitMethodNestedDeps(t *testing.T) {
	pkg, diags := analyzeSource(`type Num struct { value: i32 }
trait Twice {
    fn twice(self: Self) -> i32 {
        if BASE < 0 {
            let unused = fn() -> i32 { return 0 }
            let _ = unused
        }
        return helper(BASE + 2)
    }
}
impl Twice for Num {}
fn helper(v: i32) -> i32 { return double(v) }
fn double(v: i32) -> i32 { return v * 2 }
const BASE: i32 = 3
const N: i32 = {
    let n: Num = Num { value: 1 }
    n.twice()
}
fn main() {
    let n: i32 = N
    let _ = n
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(pkg.Consts) != 2 {
		t.Fatalf("const count = %d, want 2", len(pkg.Consts))
	}
	var got *hir.Const
	for _, c := range pkg.Consts {
		if c.Name == "N" {
			got = c
		}
	}
	if got == nil || got.Value.Kind != hir.ConstInt || got.Value.Int != 10 {
		t.Fatalf("const N value = %+v, want 10", got)
	}
	closures := 0
	for _, fn := range pkg.HiddenFunctions {
		if fn != nil && fn.DisplayName == "closure" {
			closures++
		}
	}
	if closures != 1 {
		t.Fatalf("hidden closure count = %d, want 1", closures)
	}
}

func TestAnalyzeLoopBreakValueRetainsBorrowAndEscapeChecks(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let r: &mut i32 = &mut x
    let rr: &mut i32 = for {
        break &mut *r
    }
    *r = 1
    *rr = 2
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.BorrowConflict {
		t.Fatalf("diagnostics = %+v, want one borrow-conflict", diags)
	}

	_, diags = analyzeSource(`fn main() {
    let rr: &mut i32 = for {
        let mut y: i32 = 5
        break &mut y
    }
    *rr = 7
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.ReferenceEscape {
		t.Fatalf("diagnostics = %+v, want one reference-escape", diags)
	}
}

func TestAnalyzeLoopBreakValueClosureCaptureNoEscape(t *testing.T) {
	_, diags := analyzeSource(`type Pair struct { n: i32 }
fn main() {
    let p = Pair { n: 7 }
    let g = for {
        break fn() -> i32 { return p.n + 2 }
    }
    let b: i32 = g()
    let c: i32 = p.n
    let ok: bool = b == 9 && c == 7
    if ok {} else { let bad: i32 = 1 / 0; let _ = bad }
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeNLLReleaseBeforeAssignmentAndLoopCondition(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 0
    let mut y: i32 = 0
    let mut r: &mut i32 = &mut x
    let mut s: &mut i32 = &mut y
    let mut i: i32 = 0
    for i < 3 {
        s = &mut *r
        *s = *s + 1
        i = i + 1
    }
    let _ = r
    let _ = s
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("assignment-first-statement loop diagnostics: %+v", diags)
	}

	_, diags = analyzeSource(`fn check(p: &mut i32) -> bool {
    *p = *p + 1
    return true
}
fn main() {
    let mut x: i32 = 0
    let mut y: i32 = 0
    let mut r: &mut i32 = &mut x
    let mut s: &mut i32 = &mut y
    let mut i: i32 = 0
    for ({ s = &mut *r; check(&mut y) }) {
        i = i + 1
        if i > 2 { break }
    }
    *s = 1
    *r = 2
    let _ = i
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("loop condition borrow diagnostics: %+v", diags)
	}
}

func TestAnalyzeInvalidAssignmentTargetInConstCalledFunction(t *testing.T) {
	_, diags := analyzeSource(`fn compute() -> i32 {
    let mut a: [2]i32 = [0, 0]
    a[true] = 5
    return 0
}
const C: i32 = compute()
fn main() {
    let c: i32 = C
    let _ = c
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.IndexTypeMismatch {
		t.Fatalf("diagnostics = %+v, want one index-type-mismatch", diags)
	}
}

func TestAnalyzeConstPendingHelperClearsGenericContext(t *testing.T) {
	_, diags := analyzeSource(`type T = str
fn caller<T>(x: T) -> i32 {
    let _ = x
    return const helper()
}
fn helper() -> i32 {
    let s: T = "hi"
    let _ = s
    return 1
}
const C: i32 = caller::<i32>(0)
fn main() {
    let c: i32 = C
    let _ = c
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}
