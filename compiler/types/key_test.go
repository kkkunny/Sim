package types_test

import (
	"math"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/types"
)

func mustNoPointerAddress(t *testing.T, label, key string) {
	t.Helper()
	if strings.Contains(key, "0x") || strings.Contains(key, "@0x") {
		t.Fatalf("%s: key contains pointer-like address: %q", label, key)
	}
}

func TestKeyStableForRecursiveTypesAcrossAllocationOrder(t *testing.T) {
	cases := []struct {
		name string
		make func() types.Type
	}{
		{
			name: "self function",
			make: func() types.Type {
				ctx := types.NewContext()
				fn := ctx.NewFunctionPlaceholder()
				fn.Params = []types.Type{types.I32}
				fn.Result = fn
				return fn
			},
		},
		{
			name: "mutual functions",
			make: func() types.Type {
				ctx := types.NewContext()
				a := ctx.NewFunctionPlaceholder()
				b := ctx.NewFunctionPlaceholder()
				a.Result = b
				b.Params = []types.Type{types.BoolType}
				b.Result = a
				return a
			},
		},
		{
			name: "self tuple",
			make: func() types.Type {
				tup := &types.Tuple{}
				tup.Elems = []types.Type{tup}
				return tup
			},
		},
		{
			name: "mutual tuple",
			make: func() types.Type {
				a := &types.Tuple{}
				b := &types.Tuple{}
				a.Elems = []types.Type{b}
				b.Elems = []types.Type{types.I32, a}
				return a
			},
		},
		{
			name: "self array",
			make: func() types.Type {
				arr := &types.Array{Length: 2}
				arr.Elem = arr
				return arr
			},
		},
		{
			name: "self array pattern",
			make: func() types.Type {
				ap := &types.ArrayPattern{LengthParam: "N", LengthType: types.Usize}
				ap.Elem = ap
				return ap
			},
		},
		{
			name: "self ref",
			make: func() types.Type {
				ref := &types.Ref{}
				ref.Elem = ref
				return ref
			},
		},
		{
			name: "self ptr",
			make: func() types.Type {
				ptr := &types.Ptr{}
				ptr.Elem = ptr
				return ptr
			},
		},
		{
			name: "self struct",
			make: func() types.Type {
				st := &types.Struct{PackagePath: "p"}
				st.Fields = []types.StructField{{Name: "next", Type: st, Pub: true, Mutable: true}}
				return st
			},
		},
		{
			name: "self enum",
			make: func() types.Type {
				en := &types.Enum{PackagePath: "p", TagBits: 8}
				en.Variants = []types.EnumVariant{{Name: "More", Type: en, Discriminant: 1}}
				return en
			},
		},
		{
			name: "self nominal type arg",
			make: func() types.Type {
				n := &types.Nominal{PackagePath: "p", Name: "Rec"}
				n.TypeArgs = []types.Type{n}
				return n
			},
		},
		{
			name: "self const arg value type",
			make: func() types.Type {
				c := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstBool, Bool: true}}
				c.ValueType = c
				return c
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first := tc.make()
			// 在两次构造之间穿插其他分配，验证键不依赖地址或全局编号。
			_ = &types.Tuple{Elems: []types.Type{types.I32, types.I64}}
			second := tc.make()
			keyFirst := types.Key(first)
			keySecond := types.Key(second)
			if keyFirst != keySecond {
				t.Fatalf("recursive key not deterministic:\n first=%q\nsecond=%q", keyFirst, keySecond)
			}
			if again := types.Key(first); again != keyFirst {
				t.Fatalf("repeated key changed: %q vs %q", keyFirst, again)
			}
			if !types.Equal(first, second) {
				t.Fatal("structurally identical recursive types must compare equal")
			}
			mustNoPointerAddress(t, tc.name, keyFirst)
		})
	}
}

func TestKeyIndependentOfGraphSharing(t *testing.T) {
	makeRoot := func(shared bool) types.Type {
		root := &types.Tuple{}
		child1 := &types.Tuple{}
		child1.Elems = []types.Type{child1}
		child2 := child1
		if !shared {
			child2 = &types.Tuple{}
			child2.Elems = []types.Type{child2}
		}
		root.Elems = []types.Type{types.I32, child1, child2}
		return root
	}
	shared := makeRoot(true)
	duplicated := makeRoot(false)
	if types.Key(shared) != types.Key(duplicated) {
		t.Fatalf("key must ignore pointer sharing:\n shared=%q\n  split=%q", types.Key(shared), types.Key(duplicated))
	}
	if !types.Equal(shared, duplicated) {
		t.Fatal("graph-sharing variants must compare equal")
	}
	mustNoPointerAddress(t, "sharing", types.Key(shared))
}

func TestKeyMinimizesBisimilarRecursiveCycles(t *testing.T) {
	self := &types.Tuple{}
	self.Elems = []types.Type{self}

	first := &types.Tuple{}
	second := &types.Tuple{}
	first.Elems = []types.Type{second}
	second.Elems = []types.Type{first}

	if types.Key(self) != types.Key(first) {
		t.Fatalf("bisimilar recursive cycles must share key:\n one=%q\n two=%q", types.Key(self), types.Key(first))
	}
	if !types.Equal(self, first) {
		t.Fatal("bisimilar recursive cycles must compare equal")
	}

	// 结构标签不同（函数与元组交替）的循环不是同一双模拟等价类。
	fnCycle := types.NewContext().NewFunctionPlaceholder()
	fnCycle.Result = fnCycle
	tupleFnCycle := &types.Tuple{}
	fn := types.NewContext().NewFunctionPlaceholder()
	fn.Result = tupleFnCycle
	tupleFnCycle.Elems = []types.Type{fn}
	if types.Key(fnCycle) == types.Key(fn.Result) || types.Equal(fnCycle, fn.Result) {
		t.Fatal("cycles with distinct unfolding labels must not collapse")
	}
}

func TestNominalKeyIgnoresUnderlyingAndRecursionOrder(t *testing.T) {
	key := types.NominalKey{PackagePath: "pkg/node", Name: "Node"}
	ctxA := types.NewContext()
	nodeA := ctxA.Nominal(key)
	keyBefore := types.Key(nodeA)
	ctxA.SetNominalUnderlying(nodeA, ctxA.NewStruct("pkg/node", []types.StructField{{
		Name: "next",
		Type: ctxA.Function(nil, nodeA),
	}}))
	keyAfter := types.Key(nodeA)
	if keyBefore != keyAfter {
		t.Fatalf("underlying must not participate in nominal identity: %q vs %q", keyBefore, keyAfter)
	}

	// 不同上下文中以相反顺序创建相关类型，规范键必须一致。
	ctxB := types.NewContext()
	wrapperB := ctxB.GenericNominal(types.NominalKey{PackagePath: "pkg/node", Name: "Wrapper"}, []types.Type{ctxB.Tuple([]types.Type{types.I32})})
	nodeB := ctxB.Nominal(key)
	ctxB.SetNominalUnderlying(nodeB, ctxB.NewStruct("pkg/node", []types.StructField{{
		Name: "next",
		Type: ctxB.Function(nil, nodeB),
	}}))
	wrapperA := ctxA.GenericNominal(types.NominalKey{PackagePath: "pkg/node", Name: "Wrapper"}, []types.Type{ctxA.Tuple([]types.Type{types.I32})})
	if types.Key(nodeA) != types.Key(nodeB) {
		t.Fatalf("nominal keys depend on interning order: %q vs %q", types.Key(nodeA), types.Key(nodeB))
	}
	if types.Key(wrapperA) != types.Key(wrapperB) || !types.Equal(wrapperA, wrapperB) {
		t.Fatal("generic nominal keys depend on interning order")
	}

	// 同身份的手工副本与规范实例键、相等判定一致。
	raw := &types.Nominal{PackagePath: key.PackagePath, Name: key.Name}
	if types.Key(raw) != types.Key(nodeA) || !types.Equal(raw, nodeA) {
		t.Fatal("raw nominal copy must match canonical nominal identity")
	}
	mustNoPointerAddress(t, "nominal", types.Key(nodeA))
}

func TestKeyEqualAgreementTable(t *testing.T) {
	ctx := types.NewContext()
	nominal := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Item"})
	generic := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.I32})
	between := math.Nextafter(1, 2)
	posZero := 0.0
	negZero := math.Copysign(0, -1)
	nanA := math.Float64frombits(0x7ff8000000000001)
	nanB := math.Float64frombits(0x7ff800000000002a)

	constArg := func(kind types.ConstKind, valueType types.Type, mutate func(*types.ConstValue)) *types.ConstArg {
		arg := &types.ConstArg{Value: types.ConstValue{Kind: kind}, ValueType: valueType}
		if mutate != nil {
			mutate(&arg.Value)
		}
		return arg
	}

	cases := []struct {
		name string
		a, b types.Type
		want bool
	}{
		{"nil equal", types.Type(nil), types.Type(nil), true},
		{"nil vs bool", types.Type(nil), types.BoolType, false},
		{"bool equal", types.BoolType, types.Bool{}, true},
		{"bool vs str", types.BoolType, types.StrType, false},
		{"int fields equal", types.I16, types.Int{Bits: 16, Signed: true}, true},
		{"int width", types.I16, types.I32, false},
		{"int signedness", types.I32, types.U32, false},
		{"int word", types.Usize, types.U64, false},
		{"float fields equal", types.F32, types.Float{Bits: 32}, true},
		{"float width", types.F32, types.F64, false},
		{"scalar unit never", types.UnitType, types.NeverType, false},
		{"meta self", types.MetaType{}, types.SelfType, false},
		{"tuple equal", ctx.Tuple([]types.Type{types.I32, types.BoolType}), &types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}, true},
		{"tuple order", ctx.Tuple([]types.Type{types.I32, types.BoolType}), ctx.Tuple([]types.Type{types.BoolType, types.I32}), false},
		{"tuple arity", ctx.Tuple([]types.Type{types.I32}), ctx.Tuple([]types.Type{types.I32, types.I32}), false},
		{"array equal", ctx.Array(3, types.I32), &types.Array{Length: 3, Elem: types.I32}, true},
		{"array length", ctx.Array(3, types.I32), ctx.Array(4, types.I32), false},
		{"array elem", ctx.Array(3, types.I32), ctx.Array(3, types.I64), false},
		{"array pattern equal", ctx.ArrayPattern("N", types.Usize, types.I32), &types.ArrayPattern{LengthParam: "N", LengthType: types.Usize, Elem: types.I32}, true},
		{"array pattern param", ctx.ArrayPattern("N", types.Usize, types.I32), ctx.ArrayPattern("M", types.Usize, types.I32), false},
		{"array pattern length type", ctx.ArrayPattern("N", types.Usize, types.I32), ctx.ArrayPattern("N", types.U32, types.I32), false},
		{"array pattern elem", ctx.ArrayPattern("N", types.Usize, types.I32), ctx.ArrayPattern("N", types.Usize, types.I64), false},
		{"ref equal", ctx.Ref(types.I32, false), &types.Ref{Elem: types.I32}, true},
		{"ref mutable", ctx.Ref(types.I32, false), ctx.Ref(types.I32, true), false},
		{"ref elem", ctx.Ref(types.I32, false), ctx.Ref(types.I64, false), false},
		{"ptr empty equal", &types.Ptr{}, &types.Ptr{Elem: nil}, true},
		{"ptr typed equal", &types.Ptr{Elem: types.I32}, &types.Ptr{Elem: types.I32}, true},
		{"ptr elem", &types.Ptr{Elem: types.I32}, &types.Ptr{Elem: types.I64}, false},
		{"ptr empty vs typed", &types.Ptr{}, &types.Ptr{Elem: types.I32}, false},
		{"function equal", ctx.Function([]types.Type{types.I32}, types.BoolType), &types.Function{Params: []types.Type{types.I32}, Result: types.BoolType}, true},
		{"function param", ctx.Function([]types.Type{types.I32}, types.BoolType), ctx.Function([]types.Type{types.I64}, types.BoolType), false},
		{"function result", ctx.Function([]types.Type{types.I32}, types.BoolType), ctx.Function([]types.Type{types.I32}, types.I32), false},
		{"function arity", ctx.Function([]types.Type{types.I32}, types.BoolType), ctx.Function(nil, types.BoolType), false},
		{"function nil result vs unit", ctx.Function(nil, nil), ctx.Function(nil, types.UnitType), false},
		{"projection equal", ctx.Projection("a::b", "c"), &types.Projection{Trait: "a::b", Name: "c"}, true},
		{"projection separator collision a", ctx.Projection("a::b", "c"), ctx.Projection("a", "b::c"), false},
		{"projection separator collision b", ctx.Projection("a", "b"), ctx.Projection("a::b", ""), false},
		{"nominal raw equal", nominal, &types.Nominal{PackagePath: "pkg", Name: "Item"}, true},
		{"nominal package", nominal, ctx.Nominal(types.NominalKey{PackagePath: "other", Name: "Item"}), false},
		{"nominal name", nominal, ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Other"}), false},
		{"nominal generic equal", generic, &types.Nominal{PackagePath: "pkg", Name: "Box", TypeArgs: []types.Type{types.I32}}, true},
		{"nominal generic arg", generic, ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{types.I64}), false},
		{"nominal generic arity", generic, ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}), false},
		{
			"struct equal",
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32, Pub: true, Mutable: true}}),
			&types.Struct{PackagePath: "pkg", Fields: []types.StructField{{Name: "x", Type: types.I32, Pub: true, Mutable: true}}},
			true,
		},
		{
			"struct pub",
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32, Pub: true}}),
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32}}),
			false,
		},
		{
			"struct mutable",
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32, Mutable: true}}),
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32}}),
			false,
		},
		{
			"struct order",
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32}, {Name: "y", Type: types.BoolType}}),
			ctx.NewStruct("pkg", []types.StructField{{Name: "y", Type: types.BoolType}, {Name: "x", Type: types.I32}}),
			false,
		},
		{
			"struct package",
			ctx.NewStruct("pkg", []types.StructField{{Name: "x", Type: types.I32}}),
			ctx.NewStruct("other", []types.StructField{{Name: "x", Type: types.I32}}),
			false,
		},
		{
			"enum equal",
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Discriminant: 0}, {Name: "B", Type: types.I32, Discriminant: 1}}, 8),
			&types.Enum{PackagePath: "pkg", Variants: []types.EnumVariant{{Name: "A", Discriminant: 0}, {Name: "B", Type: types.I32, Discriminant: 1}}, TagBits: 8},
			true,
		},
		{
			"enum tag bits",
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A"}}, 8),
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A"}}, 16),
			false,
		},
		{
			"enum discriminant",
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Discriminant: 0}}, 8),
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Discriminant: 1}}, 8),
			false,
		},
		{
			"enum unit vs unit payload",
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A"}}, 8),
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Type: types.UnitType}}, 8),
			false,
		},
		{
			"enum payload",
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Type: types.I32}}, 8),
			ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Type: types.I64}}, 8),
			false,
		},
		{
			"const int equal",
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 7 }),
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 7 }),
			true,
		},
		{
			"const int value",
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 7 }),
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 8 }),
			false,
		},
		{
			"const int width",
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 7 }),
			constArg(types.ConstInt, types.I64, func(v *types.ConstValue) { v.Int = 7 }),
			false,
		},
		{
			"const int signedness",
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 7 }),
			constArg(types.ConstInt, types.U32, func(v *types.ConstValue) { v.Int = 7 }),
			false,
		},
		{
			"const bool equal",
			constArg(types.ConstBool, types.BoolType, func(v *types.ConstValue) { v.Bool = true }),
			constArg(types.ConstBool, types.BoolType, func(v *types.ConstValue) { v.Bool = true }),
			true,
		},
		{
			"const bool value",
			constArg(types.ConstBool, types.BoolType, func(v *types.ConstValue) { v.Bool = true }),
			constArg(types.ConstBool, types.BoolType, func(v *types.ConstValue) { v.Bool = false }),
			false,
		},
		{
			"const kind",
			constArg(types.ConstBool, types.BoolType, func(v *types.ConstValue) { v.Bool = true }),
			constArg(types.ConstInt, types.BoolType, func(v *types.ConstValue) { v.Int = 1 }),
			false,
		},
		{
			"const float equal",
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = 1.5 }),
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = 1.5 }),
			true,
		},
		{
			"const float distinct close values",
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = 1.0 }),
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = between }),
			false,
		},
		{
			"const float signed zero normalized",
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = posZero }),
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = negZero }),
			true,
		},
		{
			"const float nan normalized",
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = nanA }),
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = nanB }),
			true,
		},
		{
			"const float width",
			constArg(types.ConstFloat, types.F32, func(v *types.ConstValue) { v.Float = 1.5 }),
			constArg(types.ConstFloat, types.F64, func(v *types.ConstValue) { v.Float = 1.5 }),
			false,
		},
		{
			"const str equal",
			constArg(types.ConstStr, types.StrType, func(v *types.ConstValue) { v.Str = "a::b" }),
			constArg(types.ConstStr, types.StrType, func(v *types.ConstValue) { v.Str = "a::b" }),
			true,
		},
		{
			"const str value",
			constArg(types.ConstStr, types.StrType, func(v *types.ConstValue) { v.Str = "a::b" }),
			constArg(types.ConstStr, types.StrType, func(v *types.ConstValue) { v.Str = "a:b" }),
			false,
		},
		{
			"const value type nil",
			constArg(types.ConstInt, nil, func(v *types.ConstValue) { v.Int = 1 }),
			constArg(types.ConstInt, types.I32, func(v *types.ConstValue) { v.Int = 1 }),
			false,
		},
		{
			"const unknown kind equal",
			&types.ConstArg{Value: types.ConstValue{Kind: 99, Int: 1, Bool: true, Float: 2.5, Str: "x"}, ValueType: types.I32},
			&types.ConstArg{Value: types.ConstValue{Kind: 99, Int: 1, Bool: true, Float: 2.5, Str: "x"}, ValueType: types.I32},
			true,
		},
		{
			"const unknown kind payload",
			&types.ConstArg{Value: types.ConstValue{Kind: 99, Str: "x"}, ValueType: types.I32},
			&types.ConstArg{Value: types.ConstValue{Kind: 99, Str: "y"}, ValueType: types.I32},
			false,
		},
		{
			"typed nil tuple vs tuple",
			(*types.Tuple)(nil),
			&types.Tuple{},
			false,
		},
		{
			"typed nil tuple equal",
			(*types.Tuple)(nil),
			(*types.Tuple)(nil),
			true,
		},
		{
			"typed nil tuple vs array",
			(*types.Tuple)(nil),
			(*types.Array)(nil),
			false,
		},
		{
			"typed nil ptr vs empty ptr",
			(*types.Ptr)(nil),
			&types.Ptr{},
			false,
		},
		{
			"typed nil projection vs projection",
			(*types.Projection)(nil),
			&types.Projection{},
			false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := types.Equal(tc.a, tc.b)
			if got != tc.want {
				t.Fatalf("Equal(%s, %s) = %v, want %v", types.Key(tc.a), types.Key(tc.b), got, tc.want)
			}
			keyA := types.Key(tc.a)
			keyB := types.Key(tc.b)
			if (keyA == keyB) != tc.want {
				t.Fatalf("key equality = %v, want %v\n a=%q\n b=%q", keyA == keyB, tc.want, keyA, keyB)
			}
			if types.Key(tc.a) != keyA || types.Key(tc.b) != keyB {
				t.Fatal("keys must be deterministic across repeated calls")
			}
			if types.Equal(tc.b, tc.a) != got {
				t.Fatal("Equal must be symmetric")
			}
			mustNoPointerAddress(t, tc.name, keyA)
			mustNoPointerAddress(t, tc.name, keyB)
		})
	}
}

func TestConstArgCanonicalizesUnusedFieldsAndFloatBits(t *testing.T) {
	ctx := types.NewContext()
	nominal := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "MyInt"})
	ctx.SetNominalUnderlying(nominal, types.I32)

	canonical := &types.ConstArg{
		Value:     types.ConstValue{Kind: types.ConstInt, Int: 42},
		ValueType: types.I32,
	}
	withUnused := &types.ConstArg{
		Value: types.ConstValue{
			Kind:  types.ConstInt,
			Int:   42,
			Bool:  true,
			Float: math.NaN(),
			Str:   "ignored-payload",
		},
		ValueType: types.I32,
	}
	if !types.Equal(canonical, withUnused) || types.Key(canonical) != types.Key(withUnused) {
		t.Fatal("fields irrelevant to ConstKind must not affect equality or key")
	}

	nan1 := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Float64frombits(0x7ff0000000000001)}, ValueType: types.F64}
	nan2 := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Float64frombits(0x7ff8000000000000)}, ValueType: types.F64}
	if !types.Equal(nan1, nan2) || types.Key(nan1) != types.Key(nan2) {
		t.Fatal("all NaN const arguments must normalize to one identity")
	}
	negZero := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Copysign(0, -1)}, ValueType: types.F64}
	posZero := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: 0}, ValueType: types.F64}
	if !types.Equal(negZero, posZero) || types.Key(negZero) != types.Key(posZero) {
		t.Fatal("-0.0 and +0.0 const arguments must share identity")
	}
	closeA := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: 1.0}, ValueType: types.F64}
	closeB := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Nextafter(1, 2)}, ValueType: types.F64}
	if types.Equal(closeA, closeB) || types.Key(closeA) == types.Key(closeB) {
		t.Fatal("distinct close floats must not collide in keys")
	}
	if types.Equal(canonical, &types.ConstArg{Value: canonical.Value, ValueType: nominal}) {
		t.Fatal("const argument value type identity must participate in equality")
	}

	inf := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Inf(1)}, ValueType: types.F64}
	negInf := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Inf(-1)}, ValueType: types.F64}
	if types.Equal(inf, negInf) || types.Key(inf) == types.Key(negInf) {
		t.Fatal("infinities must have distinct identities")
	}
	if types.Equal(inf, nan1) || types.Key(inf) == types.Key(nan1) {
		t.Fatal("infinity and NaN must have distinct identities")
	}
}

func TestProjectionInterningDisambiguatesSpecialCharacters(t *testing.T) {
	ctx := types.NewContext()
	specs := []struct {
		trait string
		name  string
	}{
		{"std::Index", "Output"},
		{"std::Index", "Output::Output"},
		{"a::b", "c"},
		{"a", "b::c"},
		{"a", "b"},
		{"a::b", ""},
		{"", "::"},
		{"::", ""},
		{"a\x00b", "c"},
		{"a", "\x00b::c"},
		{"长度", "名字::x"},
		{"1:a", "b"},
		{"1", "a:b"},
	}

	projections := make([]*types.Projection, len(specs))
	keys := make([]string, len(specs))
	for i, spec := range specs {
		proj := ctx.Projection(spec.trait, spec.name)
		if again := ctx.Projection(spec.trait, spec.name); again != proj {
			t.Fatalf("projection %d not interned", i)
		}
		raw := &types.Projection{Trait: spec.trait, Name: spec.name}
		if types.Key(proj) != types.Key(raw) || !types.Equal(proj, raw) {
			t.Fatalf("interned projection key differs from Key(+Projection): %q vs %q", types.Key(proj), types.Key(raw))
		}
		projections[i] = proj
		keys[i] = types.Key(proj)
	}
	for i := range specs {
		for j := i + 1; j < len(specs); j++ {
			if projections[i] == projections[j] {
				t.Fatalf("distinct projections %v and %v interned to same pointer", specs[i], specs[j])
			}
			if keys[i] == keys[j] {
				t.Fatalf("distinct projections %v and %v share key %q", specs[i], specs[j], keys[i])
			}
			if types.Equal(projections[i], projections[j]) {
				t.Fatalf("distinct projections %v and %v compare equal", specs[i], specs[j])
			}
		}
	}
}

func TestContextInterningUsesCanonicalKey(t *testing.T) {
	ctx := types.NewContext()

	tupleRaw := &types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}
	tuple := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	if tuple != ctx.Tuple([]types.Type{types.I32, types.BoolType}) {
		t.Fatal("tuple not interned")
	}
	if types.Key(tuple) != types.Key(tupleRaw) || !types.Equal(tuple, tupleRaw) {
		t.Fatal("interned tuple key mismatch")
	}
	elems := []types.Type{types.I32}
	clonedTuple := ctx.Tuple(elems)
	snapshot := ctx.Tuple([]types.Type{types.I32})
	elems[0] = types.BoolType
	if clonedTuple != snapshot || !types.Equal(clonedTuple, snapshot) {
		t.Fatal("Tuple must copy its element slice")
	}

	arrRaw := &types.Array{Length: 4, Elem: types.I32}
	arr := ctx.Array(4, types.I32)
	if arr != ctx.Array(4, types.I32) || types.Key(arr) != types.Key(arrRaw) {
		t.Fatal("array interning/key mismatch")
	}
	apRaw := &types.ArrayPattern{LengthParam: "N", LengthType: types.Usize, Elem: types.I32}
	ap := ctx.ArrayPattern("N", types.Usize, types.I32)
	if ap != ctx.ArrayPattern("N", types.Usize, types.I32) || types.Key(ap) != types.Key(apRaw) || !types.Equal(ap, apRaw) {
		t.Fatal("array pattern interning/key mismatch")
	}
	if ap == ctx.ArrayPattern("N", types.Usize, types.I64) {
		t.Fatal("array pattern with different elem must not be interned together")
	}
	refRaw := &types.Ref{Elem: types.I32}
	ref := ctx.Ref(types.I32, false)
	if ref != ctx.Ref(types.I32, false) || types.Key(ref) != types.Key(refRaw) {
		t.Fatal("reference interning/key mismatch")
	}
	fnRaw := &types.Function{Params: []types.Type{types.I32}, Result: types.BoolType}
	fn := ctx.Function([]types.Type{types.I32}, types.BoolType)
	if fn != ctx.Function([]types.Type{types.I32}, types.BoolType) || types.Key(fn) != types.Key(fnRaw) {
		t.Fatal("function interning/key mismatch")
	}
	params := []types.Type{types.I32}
	clonedFn := ctx.Function(params, types.BoolType)
	params[0] = types.BoolType
	if !types.Equal(clonedFn, fnRaw) {
		t.Fatal("Function must copy its parameter slice")
	}

	key := types.NominalKey{PackagePath: "pkg", Name: "Item"}
	nominal := ctx.Nominal(key)
	if nominal != ctx.Nominal(key) {
		t.Fatal("nominal not interned")
	}
	if types.Key(nominal) != types.Key(&types.Nominal{PackagePath: "pkg", Name: "Item"}) {
		t.Fatal("nominal key mismatch")
	}
	ctx.SetNominalUnderlying(nominal, types.I32)
	if got := ctx.Nominal(key); got != nominal || got.Underlying != types.I32 {
		t.Fatal("canonical nominal lost its underlying")
	}

	// SetNominalUnderlying 接收手工副本时也要更新规范实例并保持缓存一致。
	rawCopy := &types.Nominal{PackagePath: "pkg", Name: "Item"}
	ctx.SetNominalUnderlying(rawCopy, types.BoolType)
	if nominal.Underlying != types.BoolType || rawCopy.Underlying != types.BoolType {
		t.Fatal("SetNominalUnderlying must update canonical nominal and passed copy")
	}
	if got := ctx.Nominal(key); got != nominal || got.Underlying != types.BoolType {
		t.Fatal("canonical nominal returned stale underlying")
	}

	// 未驻留的手工名义类型经 SetNominalUnderlying 登记后，规范实例带有相同身份与底层。
	rawNew := &types.Nominal{PackagePath: "pkg", Name: "Raw"}
	ctx.SetNominalUnderlying(rawNew, types.BoolType)
	registered := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Raw"})
	if registered == rawNew || registered.Underlying != types.BoolType || rawNew.Underlying != types.BoolType {
		t.Fatal("raw nominal registered through SetNominalUnderlying must produce a canonical instance with underlying")
	}
	if !types.Equal(registered, rawNew) || types.Key(registered) != types.Key(rawNew) {
		t.Fatal("registered canonical nominal must keep the same identity as the raw nominal")
	}
	if again := ctx.Nominal(types.NominalKey{PackagePath: "pkg", Name: "Raw"}); again != registered {
		t.Fatal("registered nominal must be returned by later lookups")
	}

	// 泛型名义实参克隆，且结构化相等的实参（包括手工副本）驻留到同一实例。
	boxKey := types.NominalKey{PackagePath: "pkg", Name: "Box"}
	args := []types.Type{types.I32}
	generic := ctx.GenericNominal(boxKey, args)
	args[0] = types.BoolType
	if again := ctx.GenericNominal(boxKey, []types.Type{types.I32}); again != generic {
		t.Fatal("GenericNominal must copy args and intern by canonical argument key")
	}
	rawTupleArg := &types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}
	boxTupleRaw := ctx.GenericNominal(boxKey, []types.Type{rawTupleArg})
	canonTuple := ctx.Tuple([]types.Type{types.I32, types.BoolType})
	boxTupleCanon := ctx.GenericNominal(boxKey, []types.Type{canonTuple})
	if boxTupleRaw != boxTupleCanon {
		t.Fatal("GenericNominal must canonicalize structurally equal raw arguments")
	}

	// 通过手工副本设置属性也必须作用到规范实例。
	rawBoxCopy := &types.Nominal{
		PackagePath: "pkg",
		Name:        "Box",
		TypeArgs:    []types.Type{&types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}},
	}
	ctx.SetNominalInfo(rawBoxCopy, types.NominalInfo{MustUse: true})
	if got := ctx.GenericNominal(boxKey, []types.Type{canonTuple}); got != boxTupleCanon {
		t.Fatal("generic nominal identity changed")
	}
	if !ctx.IsMustUse(boxTupleCanon) {
		t.Fatal("NominalInfo set through raw copy must be visible on canonical nominal")
	}
}

func TestEqualKeyPairMatrixAgreement(t *testing.T) {
	// 生成一批结构相近但指针独立、创建顺序不同的类型，验证所有两两组合的
	// Equal 与 Key 相等关系一致且键可重复。
	makeTypes := func(reverse bool) []types.Type {
		ctx := types.NewContext()
		tuple := ctx.Tuple([]types.Type{types.I32, types.I32})
		array := ctx.Array(2, types.I32)
		ref := ctx.Ref(tuple, false)
		ptr := &types.Ptr{Elem: array}
		fn := ctx.Function([]types.Type{ref}, tuple)
		nominal := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Pair"}, []types.Type{tuple, array})
		other := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Pair"}, []types.Type{array, tuple})
		projA := ctx.Projection("pkg::Trait", "Item")
		projB := ctx.Projection("pkg", "Trait::Item")
		st := ctx.NewStruct("pkg", []types.StructField{{Name: "f", Type: fn}})
		en := ctx.NewEnum("pkg", []types.EnumVariant{{Name: "A", Type: nominal}, {Name: "B"}}, 8)
		constInt := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstInt, Int: 2}, ValueType: types.Usize}
		constBool := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstBool, Bool: true}, ValueType: types.BoolType}
		constFloat := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: 0.0}, ValueType: types.F64}
		constFloatNegZero := &types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: math.Copysign(0, -1)}, ValueType: types.F64}
		all := []types.Type{
			types.BoolType, types.I32, types.I64, types.Usize, types.F32, types.F64, types.StrType,
			tuple, array, ref, ptr, fn, nominal, other, projA, projB, st, en,
			constInt, constBool, constFloat, constFloatNegZero,
			ctx.ArrayPattern("N", types.Usize, types.I32),
			ctx.ArrayPattern("N", types.Usize, types.I64),
		}
		if reverse {
			for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
				all[i], all[j] = all[j], all[i]
			}
		}
		return all
	}

	left := makeTypes(false)
	right := makeTypes(true)
	if len(left) != len(right) {
		t.Fatal("unexpected length mismatch")
	}
	for i := range left {
		mate := right[len(right)-1-i]
		if !types.Equal(left[i], mate) || types.Key(left[i]) != types.Key(mate) {
			t.Fatalf("fresh equivalent type %d differs: %q vs %q", i, types.Key(left[i]), types.Key(mate))
		}
		mustNoPointerAddress(t, "matrix", types.Key(left[i]))
	}
	all := append(append([]types.Type(nil), left...), right...)
	for i := range all {
		for j := range all {
			if types.Equal(all[i], all[j]) != (types.Key(all[i]) == types.Key(all[j])) {
				t.Fatalf("Equal and Key disagree at (%d,%d)", i, j)
			}
		}
	}
	projA := left[14]
	projB := left[15]
	if projA == projB {
		t.Fatal("expected distinct projection pointers")
	}
	if types.Equal(projA, projB) || types.Key(projA) == types.Key(projB) {
		t.Fatal("projections with separator-shifted trait/name must differ")
	}
	// 生成的浮点 +0.0 与 -0.0 必须相等且键相同。
	var posZeroArg, negZeroArg types.Type
	for _, typ := range left {
		if c, ok := typ.(*types.ConstArg); ok && c.Value.Kind == types.ConstFloat {
			if c.Value.Float == 0 && math.Signbit(c.Value.Float) {
				negZeroArg = c
			} else if c.Value.Float == 0 {
				posZeroArg = c
			}
		}
	}
	if posZeroArg == nil || negZeroArg == nil || !types.Equal(posZeroArg, negZeroArg) || types.Key(posZeroArg) != types.Key(negZeroArg) {
		t.Fatal("+0.0 and -0.0 const args must share identity")
	}
}
