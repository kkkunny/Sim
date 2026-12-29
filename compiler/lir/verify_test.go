package lir_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestVerifyRejectsUnterminatedBlock(t *testing.T) {
	tctx := types.NewContext()
	fn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Blocks: []*lir.Block{{ID: 0, Name: "entry"}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
		Main:     fn,
	}
	if err := lir.Verify(program); err == nil || !strings.Contains(err.Error(), "terminator") {
		t.Fatalf("Verify error = %v, want unterminated block error", err)
	}
	fn.Blocks[0].Term = &lir.Return{}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify valid program: %v", err)
	}
}

func TestPlaceTypeFollowsProjections(t *testing.T) {
	tctx := types.NewContext()
	structType := tctx.NewStruct("main", []types.StructField{{Name: "x", Type: types.I32}})
	nominal := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Pair"})
	tctx.SetNominalUnderlying(nominal, structType)
	fn := &lir.Function{
		Symbol: symbol.Key{Name: "f"},
		Locals: []lir.Local{{ID: 0, Name: "p", Type: nominal}},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
		Main:     fn,
	}
	place := lir.LocalPlace(0).With(lir.Projection{Kind: lir.ProjField, Index: 0})
	typ, err := program.PlaceType(fn, place)
	if err != nil {
		t.Fatalf("PlaceType: %v", err)
	}
	if !types.Equal(typ, types.I32) {
		t.Fatalf("PlaceType = %s, want i32", typ)
	}
}
