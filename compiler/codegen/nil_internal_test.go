package codegen

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestCollectABICallbackTargetsIgnoresTypedNilCall(t *testing.T) {
	var call lir.Inst = (*lir.Call)(nil)
	fn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Insts: []lir.Inst{call}, Term: &lir.Return{}}},
	}
	targets := collectABICallbackTargets([]*lir.Function{fn}, map[symbol.Key]*lir.Function{fn.Symbol: fn})
	if len(targets) != 0 {
		t.Fatalf("collectABICallbackTargets returned %v, want empty", targets)
	}
}
