package lower_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
)

const largeBoolMaskThreshold uint64 = 2

func containsLargeBoolArray(typ types.Type) bool {
	visited := make(map[types.Type]bool)
	var walk func(types.Type) bool
	walk = func(t types.Type) bool {
		if t == nil || visited[t] {
			return false
		}
		visited[t] = true
		switch typ := t.(type) {
		case *types.Array:
			if typ.Length >= largeBoolMaskThreshold {
				if _, ok := types.Underlying(typ.Elem).(types.Bool); ok {
					return true
				}
			}
			return walk(typ.Elem)
		case *types.Nominal:
			if typ.Underlying != nil && walk(typ.Underlying) {
				return true
			}
			for _, arg := range typ.TypeArgs {
				if walk(arg) {
					return true
				}
			}
		case *types.Struct:
			for _, field := range typ.Fields {
				if walk(field.Type) {
					return true
				}
			}
		case *types.Tuple:
			for _, elem := range typ.Elems {
				if walk(elem) {
					return true
				}
			}
		case *types.Ref:
			return walk(typ.Elem)
		case *types.Ptr:
			return walk(typ.Elem)
		case *types.Function:
			for _, param := range typ.Params {
				if walk(param) {
					return true
				}
			}
			return walk(typ.Result)
		case *types.ArrayPattern:
			return walk(typ.Elem)
		case *types.Enum:
			for _, variant := range typ.Variants {
				if variant.Type != nil && walk(variant.Type) {
					return true
				}
			}
		case *types.ConstArg:
			return walk(typ.ValueType)
		}
		return false
	}
	return walk(typ)
}

func boolArrayLocals(fn *lir.Function) []lir.Local {
	var found []lir.Local
	for _, local := range fn.Locals {
		if containsLargeBoolArray(local.Type) {
			found = append(found, local)
		}
	}
	return found
}

func TestBoolArrayLocalsDetectNestedLargeBoolMasks(t *testing.T) {
	tctx := types.NewContext()
	nestedBool := tctx.Array(1000, tctx.Array(1000, types.BoolType))
	structType := tctx.NewStruct("main", []types.StructField{
		{Name: "ok", Type: types.I32},
		{Name: "nested", Type: nestedBool},
	})
	nominal := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "NestedMask"})
	tctx.SetNominalUnderlying(nominal, structType)
	tuple := tctx.Tuple([]types.Type{types.I32, nestedBool})
	fn := &lir.Function{Locals: []lir.Local{
		{ID: 0, Name: "direct", Type: nestedBool},
		{ID: 1, Name: "struct", Type: structType},
		{ID: 2, Name: "nominal", Type: nominal},
		{ID: 3, Name: "tuple", Type: tuple},
		{ID: 4, Name: "single", Type: tctx.Array(1, types.BoolType)},
		{ID: 5, Name: "ints", Type: tctx.Array(1000, types.I32)},
	}}
	found := boolArrayLocals(fn)
	if len(found) != 4 {
		t.Fatalf("boolArrayLocals found %d local(s): %v, want 4 nested large bool mask locals", len(found), found)
	}
	for i, local := range found {
		if local.ID != lir.LocalID(i) {
			t.Fatalf("boolArrayLocals[%d].ID = %d, want %d", i, local.ID, i)
		}
	}
}

func TestBoolArrayLocalsDetectContainerWrappers(t *testing.T) {
	tctx := types.NewContext()
	nestedBool := tctx.Array(1000, tctx.Array(1000, types.BoolType))
	tests := []struct {
		name string
		typ  types.Type
		want bool
	}{
		{name: "ref", typ: tctx.Ref(nestedBool, false), want: true},
		{name: "ptr", typ: &types.Ptr{Elem: nestedBool}, want: true},
		{name: "function parameter", typ: tctx.Function([]types.Type{nestedBool}, types.UnitType), want: true},
		{name: "function result", typ: tctx.Function(nil, nestedBool), want: true},
		{name: "array pattern", typ: tctx.ArrayPattern("N", types.Usize, nestedBool), want: true},
		{
			name: "enum variant payload",
			typ: &types.Enum{TagBits: 8, Variants: []types.EnumVariant{
				{Name: "Unit", Discriminant: 0},
				{Name: "Nested", Discriminant: 1, Type: nestedBool},
			}},
			want: true,
		},
		{
			name: "const arg value type",
			typ: &types.ConstArg{
				Value:     types.ConstValue{Kind: types.ConstInt, Int: 2},
				ValueType: nestedBool,
			},
			want: true,
		},
		{
			name: "enum unit variants",
			typ: &types.Enum{TagBits: 8, Variants: []types.EnumVariant{
				{Name: "Unit", Discriminant: 0},
			}},
			want: false,
		},
		{
			name: "const arg scalar value type",
			typ: &types.ConstArg{
				Value:     types.ConstValue{Kind: types.ConstInt, Int: 2},
				ValueType: types.I32,
			},
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := containsLargeBoolArray(tc.typ); got != tc.want {
				t.Fatalf("containsLargeBoolArray(%s) = %v, want %v", tc.typ, got, tc.want)
			}
		})
	}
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
		if containsLargeBoolArray(field.Type) {
			t.Fatalf("closure env field %s materialized per-element bool mask %s", field.Name, field.Type)
		}
	}
	if flagFields == 0 {
		t.Fatal("closure env has no drop flags to verify")
	}
}

func TestLowerNestedLargeCopyArrayUsesWholeFieldMask(t *testing.T) {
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
    mut grid: [8][256]i32,
    mut g: Guard,
}
impl Drop for Big {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 10
    }
}
fn make(v: i32) -> () -> i32 {
    let mut grid: [8][256]i32
    let b = Big { grid: grid, g: Guard { id: v } }
    return fn() -> i32 { return b.grid[7][255] }
}
fn main() {
    let mut grid: [8][256]i32
    let mut o = Big { grid: grid, g: Guard { id: 1 } }
    let w = o
    let f = make(2)
    let seen: i32 = w.grid[7][255] + f()
    let _ = seen
    o.grid = grid
    o.g = Guard { id: 3 }
    {}
}`)
	for _, fn := range program.Functions() {
		if bad := boolArrayLocals(fn); len(bad) > 0 {
			t.Fatalf("function %s retained %d nested per-element bool mask local(s): %v", fn.Symbol, len(bad), bad)
		}
	}
}

func TestLowerGeneratedEnumAndConstGenericCopyMasksAreCompact(t *testing.T) {
	program := lowerSource(t, `let mut DROPS: i32 = 0

type Nested<const N: usize> struct {
    arr: [N]i32,
    pair: (i32, i32),
}

impl Copy for Nested::<64> {}

type Choice enum {
    Empty,
    Some: Nested::<64>,
}

impl Copy for Choice {}

type Holder struct {
    mut choice: Choice,
}

impl Drop for Holder {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}

fn make(v: i32) -> () -> i32 {
    let mut arr: [64]i32
    let c = Choice::Some(Nested { arr: arr, pair: (v, v + 1) })
    return fn() -> i32 {
        return match c {
            Choice::Empty => 0,
            Choice::Some(n) => n.arr[63] + n.pair[0] + n.pair[1],
        }
    }
}

fn main() {
    let mut arr: [64]i32
    let mut h = Holder { choice: Choice::Some(Nested { arr: arr, pair: (1, 2) }) }
    let w = h
    let f = make(3)
    let a: i32 = f()
    let m = w.choice
    let b: i32 = match m {
        Choice::Empty => 0,
        Choice::Some(n) => n.arr[0] + n.pair[0] + n.pair[1],
    }
    let seen: i32 = a + b
    let _ = seen
    h.choice = Choice::Some(Nested { arr: arr, pair: (4, 5) })
    {}
}`)
	for _, fn := range program.Functions() {
		if bad := boolArrayLocals(fn); len(bad) > 0 {
			t.Fatalf("function %s retained %d per-element bool mask local(s): %v", fn.Symbol, len(bad), bad)
		}
	}
}
