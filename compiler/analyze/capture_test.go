package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
)

func closureWithCapture(t *testing.T, source string) (*hir.Function, *hir.Capture) {
	t.Helper()
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	for _, fn := range pkg.HiddenFunctions {
		if len(fn.Captures) > 0 {
			return fn, fn.Captures[0]
		}
	}
	t.Fatal("closure with capture not found")
	return nil, nil
}

func TestAnalyzeCaptureModes(t *testing.T) {
	t.Run("copy", func(t *testing.T) {
		_, cap := closureWithCapture(t, `fn main() {
    let k: i32 = 1
    let f = fn() -> i32 { return k }
    let _ = f
    {}
}`)
		if cap.Mode != hir.CaptureCopy || cap.Restricted {
			t.Fatalf("capture mode = %v restricted=%v, want copy/unrestricted", cap.Mode, cap.Restricted)
		}
	})
	t.Run("shared", func(t *testing.T) {
		fn, cap := closureWithCapture(t, `type Pair struct { n: i32 }
fn main() {
    let p = Pair { n: 1 }
    let f = fn() -> i32 { return p.n }
    let _ = f
    {}
}`)
		if cap.Mode != hir.CaptureShared || !cap.Restricted || !fn.Restricted {
			t.Fatalf("capture mode = %v restricted=%v closure=%v, want shared/restricted", cap.Mode, cap.Restricted, fn.Restricted)
		}
	})
	t.Run("mut", func(t *testing.T) {
		fn, cap := closureWithCapture(t, `fn main() {
    let mut x: i32 = 1
    let f = fn() { x = x + 1 }
    f()
    {}
}`)
		if cap.Mode != hir.CaptureMut || !cap.Restricted || !fn.Restricted {
			t.Fatalf("capture mode = %v restricted=%v closure=%v, want mut/restricted", cap.Mode, cap.Restricted, fn.Restricted)
		}
	})
	t.Run("move", func(t *testing.T) {
		fn, cap := closureWithCapture(t, `type Pair struct { text: str, n: i32 }
fn make() -> () -> i32 {
    let p = Pair { text: "x", n: 1 }
    return fn() -> i32 { return p.n }
}
fn main() {}`)
		if cap.Mode != hir.CaptureMove || cap.Restricted || fn.Restricted || !fn.Escapes {
			t.Fatalf("capture mode = %v restricted=%v closure=%v escapes=%v, want move/unrestricted/escapes", cap.Mode, cap.Restricted, fn.Restricted, fn.Escapes)
		}
	})
	t.Run("consuming once", func(t *testing.T) {
		fn, cap := closureWithCapture(t, `fn main() {
    let s: str = "x"
    let f = fn() -> str { return s }
    let v: str = f()
    let _ = v
    {}
}`)
		if cap.Mode != hir.CaptureMove || !fn.Once {
			t.Fatalf("capture mode = %v once=%v, want move/once", cap.Mode, fn.Once)
		}
	})
}
