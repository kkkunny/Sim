package lower

import (
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/types"
)

func TestNeedsDropMemoizesCyclicSharedDAG(t *testing.T) {
	rec := &types.Nominal{PackagePath: "pkg", Name: "Rec"}
	rec.Underlying = &types.Struct{Fields: []types.StructField{
		{Name: "s", Type: types.StrType},
		{Name: "next", Type: rec},
	}}
	shared := types.Type(rec)
	for i := 0; i < 96; i++ {
		shared = &types.Tuple{Elems: []types.Type{shared, shared}}
	}
	l := &lowerer{tctx: types.NewContext(), needsDropCache: make(map[types.Type]bool)}
	done := make(chan bool, 1)
	go func() {
		done <- l.needsDrop(shared)
	}()
	select {
	case got := <-done:
		if !got {
			t.Fatal("needsDrop missed str field reachable through cyclic shared DAG")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("needsDrop did not finish on cyclic shared DAG within deadline")
	}

	pureCycle := &types.Nominal{PackagePath: "pkg", Name: "Loop"}
	pureCycle.Underlying = &types.Tuple{Elems: []types.Type{pureCycle}}
	pureShared := types.Type(pureCycle)
	for i := 0; i < 96; i++ {
		pureShared = &types.Tuple{Elems: []types.Type{pureShared, pureShared}}
	}
	l2 := &lowerer{tctx: types.NewContext(), needsDropCache: make(map[types.Type]bool)}
	done2 := make(chan bool, 1)
	go func() {
		done2 <- l2.needsDrop(pureShared)
	}()
	select {
	case got := <-done2:
		if got {
			t.Fatal("pure recursive cycle without drop leaf must not need drop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("needsDrop did not finish on pure cyclic shared DAG within deadline")
	}
}
