package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func audit5ExpectCodes(t *testing.T, diags []report.Diagnostic, want ...report.Code) {
	t.Helper()
	if len(diags) != len(want) {
		t.Fatalf("diagnostics = %+v, want %v", diags, want)
	}
	for i := range want {
		if diags[i].Code != want[i] {
			t.Fatalf("diagnostic %d code = %s, want %s (%s)", i, diags[i].Code, want[i], diags[i].Message)
		}
	}
}

func TestAudit5ClosureCaptureCopyChecksOwnerBorrow(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 1
    let r: &mut i32 = &mut x
    let f = fn() -> i32 { return x }
    let v: i32 = f()
    let _ = r
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	_, diags = analyzeSource(`fn main() {
    let x: i32 = 1
    let r: &i32 = &x
    let f = fn() -> i32 { return x }
    let v: i32 = f() + *r
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags)
}

func TestAudit5ClosureCaptureMoveChecksOwnerBorrow(t *testing.T) {
	_, diags := analyzeSource(`type P struct { n: i32 }
fn main() {
    let x = P { n: 1 }
    let r = &x
    let f = fn() -> P { return x }
    let v: i32 = r.n
    let _ = f
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)
}

func TestAudit5ClosureBodyCaptureMoveChecksCapturePlace(t *testing.T) {
	_, diags := analyzeSource(`type P struct { n: i32 }
fn main() {
    let x = P { n: 1 }
    let f = fn() -> i32 {
        let r = &x
        let y = x
        return r.n + y.n
    }
    let _ = f
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	// 字段访问作为 CaptureRef 上的 place 也必须检查捕获值上的活动借用。
	_, diags = analyzeSource(`type P struct { text: str, n: i32 }
fn main() {
    let x = P { text: "x", n: 1 }
    let f = fn() -> str {
        let r = &x
        let y = x.text
        let n: i32 = r.n
        let _ = n
        return y
    }
    let _ = f
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)
}

func TestAudit5ClosureCalleeCaptureLoanSpansArgs(t *testing.T) {
	_, diags := analyzeSource(`type P struct { mut n: i32 }
fn main() {
    let mut x = P { n: 1 }
    let g = fn(r: &mut i32) -> i32 {
        *r = *r + 1
        return x.n
    }
    let v: i32 = g(&mut x.n)
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	_, diags = analyzeSource(`type P struct { mut n: i32 }
fn main() {
    let mut x = P { n: 1 }
    let mut y = P { n: 2 }
    let g = fn(r: &mut i32) -> i32 {
        *r = *r + 1
        return x.n
    }
    let v: i32 = g(&mut y.n)
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags)
}

func TestAudit5MatchMovingScrutineeChecksOwnerBorrow(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let x: str = "hello"
    let r: &str = &x
    let y: str = match x {
        value => value,
    }
    let _ = r
    let _ = y
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	// 部分移动 tuple 元素时只检查被移动元素对应的借用。
	_, diags = analyzeSource(`fn main() {
    let pair: (str, i32) = ("left", 3)
    let r: &str = &pair[0]
    let a: str = match pair {
        (value, _) => value,
    }
    let _ = r
    let _ = a
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	_, diags = analyzeSource(`fn main() {
    let pair: (str, i32) = ("left", 3)
    let r: &i32 = &pair[1]
    let a: str = match pair {
        (value, n) => {
            let _ = n
            value
        },
    }
    let _ = r
    let _ = a
    {}
}`)
	audit5ExpectCodes(t, diags)

	// enum 模式移动负载时按整个 enum place 检查借用。
	_, diags = analyzeSource(`type Pair enum { Left: str, Right }
fn main() {
    let p: Pair = Pair::Left("x")
    let r: &Pair = &p
    let n: i32 = match p {
        Pair::Left(s) => {
            let _ = s
            1
        },
        Pair::Right => 2,
    }
    let _ = r
    let _ = n
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)
}

func TestAudit5LoopTempScopesPerConditionAndIteration(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 3
    for *(&x) > 0 {
        x = x - 1
    }
    {}
}`)
	audit5ExpectCodes(t, diags)

	_, diags = analyzeSource(`fn main() {
    let mut x: i32 = 3
    for {
        if *(&x) > 0 {
            continue
        }
        x = x - 1
    }
    {}
}`)
	audit5ExpectCodes(t, diags)

	_, diags = analyzeSource(`fn main() {
    let mut x: i32 = 3
    let mut y: i32 = 0
    let mut total: i32 = 0
    for *(&x) > 0 {
        for *(&y) < 2 {
            {
                let r: &mut i32 = &mut y
                *r = *r + 1
            }
            if *(&x) > 1 {
                continue
            }
            y = y + 1
        }
        total = total + 1
        x = x - 1
    }
    let v: i32 = for {
        if *(&x) == 0 {
            break 7
        }
        x = x - 1
    }
    x = 5
    let _ = total
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags)
}

func TestAudit5FunctionLocalReadCallAssignChecksOwnerBorrow(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut f = fn() -> i32 { return 1 }
    let r = &mut f
    let v: i32 = f()
    let _ = r
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	_, diags = analyzeSource(`fn main() {
    let mut f = fn() -> i32 { return 1 }
    let r = &mut f
    f = fn() -> i32 { return 2 }
    let _ = r
    {}
}`)
	audit5ExpectCodes(t, diags, report.BorrowConflict)

	_, diags = analyzeSource(`fn main() {
    let mut x: i32 = 1
    let mut y: i32 = 2
    let mut f = fn() -> i32 { return x }
    f = fn() -> i32 { return y }
    let v: i32 = f()
    let _ = v
    {}
}`)
	audit5ExpectCodes(t, diags)
}
