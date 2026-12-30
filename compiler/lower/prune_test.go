package lower

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func testGlobalOperand(name string) lir.Operand {
	return lir.PlaceOperand(lir.GlobalPlace(symbol.Key{Name: name}), types.I32)
}

func TestLIRFunctionReferencesCoversAllInstructionsAndRvalues(t *testing.T) {
	pos := reader.Position{}
	globalNames := []string{
		"dest", "use",
		"binL", "binR",
		"unary",
		"cast",
		"agg0", "agg1",
		"enumPayload",
		"borrow",
		"eqL", "eqR",
		"len",
		"clone",
		"catL", "catR",
		"cmpL", "cmpR",
		"byte", "byteIndex",
		"fromByte",
		"intToStr",
		"floatToStr",
		"addrOf",
		"closureEnv",
		"heapAlloc",
		"callArg", "callDest",
		"indCallee", "indArg", "indDest",
		"rawCallee", "rawArg", "rawDest",
		"freePtr",
		"stringDrop",
		"branchCond",
		"retVal",
	}
	funcNames := []string{"fnAddr", "closureTarget", "callTarget"}
	assign := func(rv lir.Rvalue) lir.Inst {
		return &lir.Assign{Pos: pos, Dest: lir.GlobalPlace(symbol.Key{Name: "dest"}), Value: rv}
	}
	callDest := lir.GlobalPlace(symbol.Key{Name: "callDest"})
	indDest := lir.GlobalPlace(symbol.Key{Name: "indDest"})
	rawDest := lir.GlobalPlace(symbol.Key{Name: "rawDest"})
	fn := &lir.Function{
		Symbol: symbol.Key{Name: "f"},
		Result: types.UnitType,
		Blocks: []*lir.Block{
			{
				ID:   0,
				Name: "entry",
				Insts: []lir.Inst{
					assign(&lir.Use{Pos: pos, Value: testGlobalOperand("use")}),
					assign(&lir.Binary{Pos: pos, Left: testGlobalOperand("binL"), Right: testGlobalOperand("binR")}),
					assign(&lir.Unary{Pos: pos, Operand: testGlobalOperand("unary")}),
					assign(&lir.Cast{Pos: pos, Value: testGlobalOperand("cast")}),
					assign(&lir.Aggregate{Pos: pos, Elems: []lir.Operand{testGlobalOperand("agg0"), testGlobalOperand("agg1")}}),
					assign(&lir.EnumConstruct{Pos: pos, Payload: func() *lir.Operand {
						op := testGlobalOperand("enumPayload")
						return &op
					}()}),
					assign(&lir.Borrow{Pos: pos, Place: lir.GlobalPlace(symbol.Key{Name: "borrow"})}),
					assign(&lir.StringEqual{Pos: pos, Left: testGlobalOperand("eqL"), Right: testGlobalOperand("eqR")}),
					assign(&lir.StringLen{Pos: pos, Value: testGlobalOperand("len")}),
					assign(&lir.StringClone{Pos: pos, Value: testGlobalOperand("clone")}),
					assign(&lir.StringConcat{Pos: pos, Left: testGlobalOperand("catL"), Right: testGlobalOperand("catR")}),
					assign(&lir.StringCompare{Pos: pos, Left: testGlobalOperand("cmpL"), Right: testGlobalOperand("cmpR")}),
					assign(&lir.StringByte{Pos: pos, Value: testGlobalOperand("byte"), Index: testGlobalOperand("byteIndex")}),
					assign(&lir.StringFromByte{Pos: pos, Value: testGlobalOperand("fromByte")}),
					assign(&lir.IntToStr{Pos: pos, Value: testGlobalOperand("intToStr")}),
					assign(&lir.FloatToStr{Pos: pos, Value: testGlobalOperand("floatToStr")}),
					assign(&lir.AddrOf{Pos: pos, Place: lir.GlobalPlace(symbol.Key{Name: "addrOf"})}),
					assign(&lir.FnAddr{Pos: pos, Target: symbol.Key{Name: "fnAddr"}}),
					assign(&lir.ClosureValue{Pos: pos, Target: symbol.Key{Name: "closureTarget"}, Env: testGlobalOperand("closureEnv")}),
					assign(&lir.HeapAlloc{Pos: pos, Value: testGlobalOperand("heapAlloc")}),
					&lir.Call{
						Pos:    pos,
						Callee: symbol.Key{Name: "callTarget"},
						Args:   []lir.Operand{testGlobalOperand("callArg")},
						Dest:   &callDest,
					},
					&lir.CallIndirect{
						Pos:    pos,
						Callee: testGlobalOperand("indCallee"),
						Args:   []lir.Operand{testGlobalOperand("indArg")},
						Dest:   &indDest,
					},
					&lir.CallRaw{
						Pos:    pos,
						Callee: testGlobalOperand("rawCallee"),
						Args:   []lir.Operand{testGlobalOperand("rawArg")},
						Dest:   &rawDest,
					},
					&lir.HeapFree{Pos: pos, Pointer: testGlobalOperand("freePtr")},
					&lir.StringDrop{Pos: pos, Place: lir.GlobalPlace(symbol.Key{Name: "stringDrop"})},
				},
				Term: &lir.Branch{
					Pos:  pos,
					Cond: testGlobalOperand("branchCond"),
					Then: 1,
					Else: 1,
				},
			},
			{
				ID:   1,
				Name: "ret",
				Term: &lir.Return{Pos: pos, Value: func() *lir.Operand {
					op := testGlobalOperand("retVal")
					return &op
				}()},
			},
		},
	}
	refs, globals := lirFunctionReferences(fn)
	gotFuncs := make(map[symbol.Key]bool, len(refs))
	for _, ref := range refs {
		gotFuncs[ref] = true
	}
	for _, name := range funcNames {
		key := symbol.Key{Name: name}
		if !gotFuncs[key] {
			t.Errorf("function reference %s was not collected", name)
		}
	}
	for _, name := range globalNames {
		key := symbol.Key{Name: name}
		if !globals[key] {
			t.Errorf("global reference %s was not collected", name)
		}
	}
}
