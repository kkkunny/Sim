package types_test

import (
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestKeyCyclicSharedDAGLinear(t *testing.T) {
	rec := &types.Nominal{PackagePath: "pkg", Name: "Rec"}
	rec.Underlying = &types.Tuple{Elems: []types.Type{rec, types.I32}}
	shared := types.Type(rec)
	for i := 0; i < 128; i++ {
		shared = &types.Tuple{Elems: []types.Type{shared, shared}}
	}
	done := make(chan string, 1)
	go func() {
		done <- types.Key(shared)
	}()
	select {
	case key := <-done:
		if key == "" {
			t.Fatal("empty key for cyclic shared DAG")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("types.Key did not finish on cyclic shared DAG within deadline")
	}
}

func TestKeyNilAndEmptySlicesEquivalent(t *testing.T) {
	cases := []struct {
		name string
		a, b types.Type
	}{
		{"tuple", &types.Tuple{}, &types.Tuple{Elems: []types.Type{}}},
		{"nominal type args", &types.Nominal{PackagePath: "p", Name: "N"}, &types.Nominal{PackagePath: "p", Name: "N", TypeArgs: []types.Type{}}},
		{"struct fields", &types.Struct{PackagePath: "p"}, &types.Struct{PackagePath: "p", Fields: []types.StructField{}}},
		{"enum variants", &types.Enum{PackagePath: "p", TagBits: 8}, &types.Enum{PackagePath: "p", TagBits: 8, Variants: []types.EnumVariant{}}},
		{"function params", &types.Function{Result: types.UnitType}, &types.Function{Params: []types.Type{}, Result: types.UnitType}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !types.Equal(tc.a, tc.b) {
				t.Fatalf("Equal(%#v, %#v) = false, want true", tc.a, tc.b)
			}
			if types.Key(tc.a) != types.Key(tc.b) {
				t.Fatalf("Key mismatch for nil vs empty slices:\n nil=%q\nempt=%q", types.Key(tc.a), types.Key(tc.b))
			}
		})
	}
	ctx := types.NewContext()
	if ctx.Tuple(nil) != ctx.Tuple([]types.Type{}) {
		t.Fatal("Context.Tuple(nil) and Context.Tuple(empty) must intern to the same tuple")
	}
}

func TestWalkContainsTypeAndIsCopyMemoizeSharedDAG(t *testing.T) {
	var shared types.Type = types.I32
	for i := 0; i < 96; i++ {
		shared = &types.Tuple{Elems: []types.Type{shared, shared}}
	}
	done := make(chan struct{}, 1)
	go func() {
		if types.ContainsType(shared, types.AllEdges, func(current types.Type) bool {
			return current == types.StrType
		}) {
			t.Errorf("unexpected str in shared int DAG")
		}
		visited := 0
		types.Walk(shared, types.WalkVisitor{Visit: func(types.WalkNode) types.WalkAction {
			visited++
			return types.WalkContinue
		}})
		if visited != 97 {
			t.Errorf("Walk visited %d node(s), want 97 distinct nodes", visited)
		}
		ctx := types.NewContext()
		if !ctx.IsCopy(shared) {
			t.Errorf("shared tuple DAG of i32 must be Copy")
		}
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("memoized type traversal did not finish on shared DAG within deadline")
	}
}

func TestWalkContainsTypeCyclicSharedDAGLinear(t *testing.T) {
	rec := &types.Nominal{PackagePath: "pkg", Name: "Rec"}
	rec.Underlying = &types.Tuple{Elems: []types.Type{rec, types.I32}}
	shared := types.Type(rec)
	for i := 0; i < 96; i++ {
		shared = &types.Tuple{Elems: []types.Type{shared, shared}}
	}
	done := make(chan struct{}, 1)
	go func() {
		if types.ContainsType(shared, types.AllEdges, func(current types.Type) bool {
			return current == types.StrType
		}) {
			t.Errorf("unexpected str in cyclic shared DAG")
		}
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ContainsType did not finish on cyclic shared DAG within deadline")
	}
}

func TestNominalInfoReadsDirectPlaceholderMutationWithoutSync(t *testing.T) {
	ctx := types.NewContext()
	fn := ctx.NewFunctionPlaceholder()
	box := ctx.GenericNominal(types.NominalKey{PackagePath: "pkg", Name: "Box"}, []types.Type{fn})
	info := types.NominalInfo{MustUse: true, ReprC: true}
	ctx.SetNominalInfo(box, info)

	// 直接修改占位符字段而不触发任何驻留同步；只读 NominalInfo 仍应读取到
	// 当前结构对应的规范实例属性。
	fn.Params = []types.Type{types.I32}
	fn.Result = types.BoolType
	raw := &types.Nominal{
		PackagePath: "pkg",
		Name:        "Box",
		TypeArgs:    []types.Type{fn},
	}
	if got := ctx.NominalInfo(raw); got != info {
		t.Fatalf("NominalInfo(raw after direct placeholder mutation) = %+v, want %+v", got, info)
	}
	// 之后的驻留操作仍必须同步并重建缓存键。
	_ = ctx.Ref(types.I32, false)
	if got := ctx.NominalInfo(raw); got != info {
		t.Fatalf("NominalInfo after sync = %+v, want %+v", got, info)
	}
	if got := ctx.NominalInfo(box); got != info {
		t.Fatalf("NominalInfo(canonical after sync) = %+v, want %+v", got, info)
	}
}
