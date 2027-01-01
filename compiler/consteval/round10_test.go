package consteval_test

import (
	"errors"
	"testing"

	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound10AggregateCloneChargesStepBudget(t *testing.T) {
	elems := make([]hir.ConstValue, 1024)
	for i := range elems {
		elems[i] = hir.ConstValue{Kind: hir.ConstInt, Int: uint64(i)}
	}
	value := hir.ConstValue{Kind: hir.ConstArray, Elems: elems}
	expr := &hir.ConstRef{Type: &types.Array{Length: uint64(len(elems)), Elem: types.I32}, Value: value}

	ev := consteval.NewEvaluator(consteval.Limits{MaxSteps: 32, MaxDepth: 64})
	_, err := ev.Eval(expr)
	var evalErr *consteval.Error
	if !errors.As(err, &evalErr) || evalErr.Kind != consteval.ErrorStepLimit {
		t.Fatalf("Eval huge aggregate error = %v, want step limit from clone", err)
	}

	ev = consteval.NewEvaluator(consteval.Limits{MaxSteps: 5000, MaxDepth: 64})
	got, err := ev.Eval(expr)
	if err != nil {
		t.Fatalf("Eval huge aggregate with enough budget: %v", err)
	}
	if got.Kind != hir.ConstArray || len(got.Elems) != len(elems) || got.Elems[7].Int != 7 {
		t.Fatalf("cloned aggregate mismatch: kind=%v len=%d", got.Kind, len(got.Elems))
	}
}
