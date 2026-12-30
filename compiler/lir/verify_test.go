package lir_test

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/reader"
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

func validMainProgram(fn *lir.Function) *lir.Program {
	return &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
		Main:     fn,
	}
}

func TestVerifyNegativeCases(t *testing.T) {
	tctx := types.NewContext()
	newFn := func(result types.Type, locals []lir.Local, block *lir.Block) *lir.Function {
		if result == nil {
			result = types.UnitType
		}
		if block == nil {
			block = &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{}}
		}
		return &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: result,
			Locals: locals,
			Blocks: []*lir.Block{block},
		}
	}
	tests := []struct {
		name string
		make func() (*lir.Program, error)
		want string
	}{
		{
			name: "duplicate globals",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, nil, nil)
				prog := validMainProgram(fn)
				g1 := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
				g2 := &lir.Global{Symbol: symbol.Key{Name: "G"}, Type: types.I32}
				prog.Packages[0].Globals = []*lir.Global{g1, g2}
				return prog, nil
			},
			want: "duplicate global",
		},
		{
			name: "call arg count",
			make: func() (*lir.Program, error) {
				callee := &lir.Function{
					Symbol:   symbol.Key{Name: "callee"},
					External: true,
					Result:   types.UnitType,
					Locals:   []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
					Params:   []lir.LocalID{0},
				}
				fn := newFn(types.UnitType, nil, &lir.Block{ID: 0, Name: "entry",
					Insts: []lir.Inst{&lir.Call{Pos: reader.Position{}, Callee: callee.Symbol, Args: nil, Result: types.UnitType}},
					Term:  &lir.Return{},
				})
				prog := validMainProgram(fn)
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, callee)
				return prog, nil
			},
			want: "arg(s)",
		},
		{
			name: "call arg type",
			make: func() (*lir.Program, error) {
				callee := &lir.Function{
					Symbol:   symbol.Key{Name: "callee"},
					External: true,
					Result:   types.UnitType,
					Locals:   []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
					Params:   []lir.LocalID{0},
				}
				fn := newFn(types.UnitType, nil, &lir.Block{ID: 0, Name: "entry",
					Insts: []lir.Inst{&lir.Call{
						Pos:    reader.Position{},
						Callee: callee.Symbol,
						Args:   []lir.Operand{lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType)},
						Result: types.UnitType,
					}},
					Term: &lir.Return{},
				})
				prog := validMainProgram(fn)
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, callee)
				return prog, nil
			},
			want: "does not match parameter type",
		},
		{
			name: "call result mismatch",
			make: func() (*lir.Program, error) {
				callee := &lir.Function{
					Symbol:   symbol.Key{Name: "callee"},
					External: true,
					Result:   types.I32,
				}
				dest := lir.LocalPlace(0)
				fn := newFn(types.UnitType,
					[]lir.Local{{ID: 0, Name: "r", Type: types.I32}},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Call{
							Pos:    reader.Position{},
							Callee: callee.Symbol,
							Args:   nil,
							Dest:   &dest,
							Result: types.BoolType,
						}},
						Term: &lir.Return{},
					})
				prog := validMainProgram(fn)
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, callee)
				return prog, nil
			},
			want: "call result",
		},
		{
			name: "call missing dest",
			make: func() (*lir.Program, error) {
				callee := &lir.Function{
					Symbol:   symbol.Key{Name: "callee"},
					External: true,
					Result:   types.I32,
				}
				fn := newFn(types.UnitType, nil, &lir.Block{ID: 0, Name: "entry",
					Insts: []lir.Inst{&lir.Call{
						Pos:    reader.Position{},
						Callee: callee.Symbol,
						Args:   nil,
						Result: types.I32,
					}},
					Term: &lir.Return{},
				})
				prog := validMainProgram(fn)
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, callee)
				return prog, nil
			},
			want: "no destination",
		},
		{
			name: "call indirect arg count",
			make: func() (*lir.Program, error) {
				ft := tctx.Function([]types.Type{types.I32}, types.I32)
				dest := lir.LocalPlace(1)
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "f", Type: ft},
						{ID: 1, Name: "r", Type: types.I32},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.CallIndirect{
							Pos:        reader.Position{},
							Callee:     lir.PlaceOperand(lir.LocalPlace(0), ft),
							CalleeType: ft,
							Args:       nil,
							Dest:       &dest,
							Result:     types.I32,
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "indirect call has",
		},
		{
			name: "call indirect result mismatch",
			make: func() (*lir.Program, error) {
				ft := tctx.Function([]types.Type{types.I32}, types.I32)
				dest := lir.LocalPlace(1)
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "f", Type: ft},
						{ID: 1, Name: "r", Type: types.I32},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.CallIndirect{
							Pos:        reader.Position{},
							Callee:     lir.PlaceOperand(lir.LocalPlace(0), ft),
							CalleeType: ft,
							Args:       []lir.Operand{lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32)},
							Dest:       &dest,
							Result:     types.BoolType,
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "indirect call result",
		},
		{
			name: "call raw nonpointer callee",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, nil, &lir.Block{ID: 0, Name: "entry",
					Insts: []lir.Inst{&lir.CallRaw{
						Pos:    reader.Position{},
						Callee: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I64),
						Result: types.UnitType,
					}},
					Term: &lir.Return{},
				})
				return validMainProgram(fn), nil
			},
			want: "raw callee type",
		},
		{
			name: "return missing value",
			make: func() (*lir.Program, error) {
				fn := newFn(types.I32, nil, &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{}})
				return validMainProgram(fn), nil
			},
			want: "missing return value",
		},
		{
			name: "return wrong type",
			make: func() (*lir.Program, error) {
				val := lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType)
				fn := newFn(types.I32, nil, &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{Value: &val}})
				return validMainProgram(fn), nil
			},
			want: "return type",
		},
		{
			name: "aggregate arity mismatch",
			make: func() (*lir.Program, error) {
				tuple := tctx.Tuple([]types.Type{types.I32, types.BoolType})
				fn := newFn(types.UnitType,
					[]lir.Local{{ID: 0, Name: "t", Type: tuple}},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(0),
							Value: &lir.Aggregate{
								Pos:   reader.Position{},
								Kind:  lir.AggregateTuple,
								Type:  tuple,
								Elems: []lir.Operand{lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32)},
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "tuple aggregate has",
		},
		{
			name: "aggregate element type mismatch",
			make: func() (*lir.Program, error) {
				tuple := tctx.Tuple([]types.Type{types.I32, types.BoolType})
				fn := newFn(types.UnitType,
					[]lir.Local{{ID: 0, Name: "t", Type: tuple}},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(0),
							Value: &lir.Aggregate{
								Pos:  reader.Position{},
								Kind: lir.AggregateTuple,
								Type: tuple,
								Elems: []lir.Operand{
									lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType),
									lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType),
								},
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "tuple element 0 type",
		},
		{
			name: "use operand type mismatch",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{{ID: 0, Name: "x", Type: types.I32}},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:   reader.Position{},
							Dest:  lir.LocalPlace(0),
							Value: &lir.Use{Pos: reader.Position{}, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType)},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "use operand type",
		},
		{
			name: "dynamic array index unknown local",
			make: func() (*lir.Program, error) {
				arr := tctx.Array(2, types.I32)
				place := lir.LocalPlace(0).With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: 9})
				fn := newFn(types.UnitType,
					[]lir.Local{{ID: 0, Name: "a", Type: arr}},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:   reader.Position{},
							Dest:  place,
							Value: &lir.Use{Pos: reader.Position{}, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32)},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "unknown array index local",
		},
		{
			name: "dynamic array index non-usize local",
			make: func() (*lir.Program, error) {
				arr := tctx.Array(2, types.I32)
				place := lir.LocalPlace(0).With(lir.Projection{Kind: lir.ProjArrayDynamic, IndexLocal: 1})
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "a", Type: arr},
						{ID: 1, Name: "i", Type: types.I32},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:   reader.Position{},
							Dest:  place,
							Value: &lir.Use{Pos: reader.Position{}, Value: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32)},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "want usize",
		},
		{
			name: "branch condition non-bool",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, nil, &lir.Block{ID: 0, Name: "entry",
					Term: &lir.Branch{
						Pos:  reader.Position{},
						Cond: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 1}, types.I32),
						Then: 0,
						Else: 0,
					},
				})
				return validMainProgram(fn), nil
			},
			want: "branch condition type",
		},
		{
			name: "enum construct missing payload",
			make: func() (*lir.Program, error) {
				en := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "E"})
				tctx.SetNominalUnderlying(en, &types.Enum{TagBits: 8, Variants: []types.EnumVariant{{Name: "A", Discriminant: 0}, {Name: "B", Discriminant: 1, Type: types.I32}}})
				fn := newFn(types.UnitType,
					[]lir.Local{{ID: 0, Name: "e", Type: en}},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(0),
							Value: &lir.EnumConstruct{
								Pos:          reader.Position{},
								Type:         en,
								VariantIndex: 1,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "requires payload",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prog, err := tc.make()
			if err != nil {
				t.Fatalf("make program: %v", err)
			}
			verr := lir.Verify(prog)
			if verr == nil || !strings.Contains(verr.Error(), tc.want) {
				t.Fatalf("Verify error = %v, want containing %q", verr, tc.want)
			}
		})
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
