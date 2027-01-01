package lower_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
)

func boolArrayLocals(fn *lir.Function) []lir.Local {
	var found []lir.Local
	for _, local := range fn.Locals {
		arr, ok := local.Type.(*types.Array)
		if !ok {
			continue
		}
		if _, ok := arr.Elem.(types.Bool); ok && arr.Length > 1 {
			found = append(found, local)
		}
	}
	return found
}

func TestLowerLargeCopyArrayCustomDropUsesWholeFieldMask(t *testing.T) {
	program := lowerSource(t, `let mut DROPS: i32 = 0
type Guard struct {
    mut id: i32,
}
impl Drop for Guard {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}
type Big struct {
    mut arr: [1000]i32,
    mut g: Guard,
}
impl Drop for Big {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 10
    }
}
fn main() {
    let mut zeros: [1000]i32
    let mut o = Big { arr: zeros, g: Guard { id: 1 } }
    let w = o
    let seen: i32 = w.arr[999]
    let _ = seen
    o.arr = zeros
    o.g = Guard { id: 2 }
    {}
}`)
	for _, fn := range program.Functions() {
		if bad := boolArrayLocals(fn); len(bad) > 0 {
			t.Fatalf("function %s retained %d per-element bool mask local(s): %v", fn.Symbol, len(bad), bad)
		}
	}
}

func TestLowerClosureNestedCopyMasksAreWholeField(t *testing.T) {
	program := lowerSource(t, `let mut DROPS: i32 = 0
type Nested struct {
    arr: [256]i32,
    pair: (i32, i32),
}
impl Copy for Nested {}
type Holder struct {
    mut nested: Nested,
}
impl Drop for Holder {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}
fn make(v: i32) -> () -> i32 {
    let mut arr: [256]i32
    let h = Holder { nested: Nested { arr: arr, pair: (v, v + 1) } }
    return fn() -> i32 { return h.nested.arr[255] + h.nested.pair[0] + h.nested.pair[1] }
}
fn main() {
    let f = make(3)
    let n: i32 = f()
    let _ = n
    {}
}`)
	var closureFn *lir.Function
	for _, fn := range program.Functions() {
		if bad := boolArrayLocals(fn); len(bad) > 0 {
			t.Fatalf("function %s retained %d per-element bool mask local(s): %v", fn.Symbol, len(bad), bad)
		}
		if strings.HasPrefix(fn.Symbol.Name, "$closure$") && fn.HasEnv {
			closureFn = fn
		}
	}
	if closureFn == nil {
		t.Fatal("closure function not found")
	}
	ptr, ok := closureFn.LocalType(closureFn.Params[0]).(*types.Ptr)
	if !ok || ptr.Elem == nil {
		t.Fatalf("closure env parameter type = %s, want typed pointer", closureFn.LocalType(closureFn.Params[0]))
	}
	st, ok := types.Underlying(ptr.Elem).(*types.Struct)
	if !ok {
		t.Fatalf("closure env element type = %s, want struct", ptr.Elem)
	}
	flagFields := 0
	for _, field := range st.Fields {
		if strings.HasPrefix(field.Name, "$dropflag.") {
			flagFields++
		}
		if arr, ok := field.Type.(*types.Array); ok {
			if _, ok := arr.Elem.(types.Bool); ok && arr.Length > 1 {
				t.Fatalf("closure env field %s materialized per-element bool mask %s", field.Name, field.Type)
			}
		}
	}
	if flagFields == 0 {
		t.Fatal("closure env has no drop flags to verify")
	}
}
