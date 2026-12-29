package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/report"
)

func TestAnalyzeBorrowConflictReportsConflictingBorrowSpan(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 1
    let r: &i32 = &x
    let m: &mut i32 = &mut x
    let _ = r
    let _ = m
    {}
}`)
	if len(diags) != 1 || diags[0].Code != report.BorrowConflict {
		t.Fatalf("diagnostics = %+v, want one borrow-conflict", diags)
	}
	if len(diags[0].Labels) == 0 {
		t.Fatal("borrow conflict diagnostic should point to the conflicting borrow")
	}
}

func TestAnalyzeBorrowEndsAtLastUse(t *testing.T) {
	_, diags := analyzeSource(`fn main() {
    let mut x: i32 = 1
    let r: &i32 = &x
    let v: i32 = *r
    x = 2
    let _ = v
    {}
}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}
