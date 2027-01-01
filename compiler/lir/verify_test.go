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
				helper := newFn(types.I32, nil, &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{}})
				helper.Symbol = symbol.Key{Name: "helper"}
				prog := validMainProgram(newFn(types.UnitType, nil, nil))
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, helper)
				return prog, nil
			},
			want: "missing return value",
		},
		{
			name: "return wrong type",
			make: func() (*lir.Program, error) {
				val := lir.ConstOperand(lir.ConstValue{Kind: lir.ConstBool, Bool: true}, types.BoolType)
				helper := newFn(types.I32, nil, &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{Value: &val}})
				helper.Symbol = symbol.Key{Name: "helper"}
				prog := validMainProgram(newFn(types.UnitType, nil, nil))
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, helper)
				return prog, nil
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
		{
			name: "string len non-ref operand",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "s", Type: types.StrType},
						{ID: 1, Name: "n", Type: types.Usize},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.StringLen{
								Value: lir.PlaceOperand(lir.LocalPlace(0), types.StrType),
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "string length operand",
		},
		{
			name: "string equal non-str operand",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "x", Type: types.I32},
						{ID: 1, Name: "b", Type: types.BoolType},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.StringEqual{
								Left:  lir.PlaceOperand(lir.LocalPlace(0), types.I32),
								Right: lir.ConstOperand(lir.ConstValue{Kind: lir.ConstStr, Str: "x"}, types.StrType),
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "string equality left operand",
		},
		{
			name: "string byte non-usize index",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "r", Type: &types.Ref{Elem: types.StrType}},
						{ID: 1, Name: "i", Type: types.I32},
						{ID: 2, Name: "b", Type: types.U8},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(2),
							Value: &lir.StringByte{
								Value: lir.PlaceOperand(lir.LocalPlace(0), &types.Ref{Elem: types.StrType}),
								Index: lir.PlaceOperand(lir.LocalPlace(1), types.I32),
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "string byte index",
		},
		{
			name: "int to str signed mismatch",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "x", Type: types.I64},
						{ID: 1, Name: "s", Type: types.StrType},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.IntToStr{
								Value:  lir.PlaceOperand(lir.LocalPlace(0), types.I64),
								Signed: false,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "integer to string operand",
		},
		{
			name: "float to str f32 operand",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "x", Type: types.F32},
						{ID: 1, Name: "s", Type: types.StrType},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.FloatToStr{
								Value: lir.PlaceOperand(lir.LocalPlace(0), types.F32),
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "float to string operand",
		},
		{
			name: "unary not non-bool",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "x", Type: types.I32},
						{ID: 1, Name: "r", Type: types.I32},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.Unary{
								Op:      lir.Not,
								Operand: lir.PlaceOperand(lir.LocalPlace(0), types.I32),
								Type:    types.I32,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "not operand",
		},
		{
			name: "unary neg non-numeric",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "x", Type: types.BoolType},
						{ID: 1, Name: "r", Type: types.BoolType},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.Unary{
								Op:      lir.Neg,
								Operand: lir.PlaceOperand(lir.LocalPlace(0), types.BoolType),
								Type:    types.BoolType,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "not numeric",
		},
		{
			name: "cast str to i32",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "s", Type: types.StrType},
						{ID: 1, Name: "x", Type: types.I32},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.Cast{
								Value:      lir.PlaceOperand(lir.LocalPlace(0), types.StrType),
								SourceType: types.StrType,
								Type:       types.I32,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "cast from",
		},
		{
			name: "cast pointer to mutable reference",
			make: func() (*lir.Program, error) {
				ptr := &types.Ptr{Elem: types.I32}
				dst := tctx.Ref(types.U8, true)
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "p", Type: ptr},
						{ID: 1, Name: "r", Type: dst},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.Cast{
								Value:      lir.PlaceOperand(lir.LocalPlace(0), ptr),
								SourceType: ptr,
								Type:       dst,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "cast from",
		},
		{
			name: "cast shared reference to mutable reference",
			make: func() (*lir.Program, error) {
				src := tctx.Ref(types.I32, false)
				dst := tctx.Ref(types.I32, true)
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "r", Type: src},
						{ID: 1, Name: "m", Type: dst},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.Cast{
								Value:      lir.PlaceOperand(lir.LocalPlace(0), src),
								SourceType: src,
								Type:       dst,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "cast from",
		},
		{
			name: "cast pointer to different pointee",
			make: func() (*lir.Program, error) {
				src := &types.Ptr{Elem: types.I32}
				dst := &types.Ptr{Elem: types.U8}
				fn := newFn(types.UnitType,
					[]lir.Local{
						{ID: 0, Name: "p", Type: src},
						{ID: 1, Name: "q", Type: dst},
					},
					&lir.Block{ID: 0, Name: "entry",
						Insts: []lir.Inst{&lir.Assign{
							Pos:  reader.Position{},
							Dest: lir.LocalPlace(1),
							Value: &lir.Cast{
								Value:      lir.PlaceOperand(lir.LocalPlace(0), src),
								SourceType: src,
								Type:       dst,
							},
						}},
						Term: &lir.Return{},
					})
				return validMainProgram(fn), nil
			},
			want: "cast from",
		},
		{
			name: "meta type local",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, []lir.Local{{ID: 0, Name: "t", Type: types.MetaType{}}}, nil)
				return validMainProgram(fn), nil
			},
			want: "compile-time type",
		},
		{
			name: "nominal without underlying type",
			make: func() (*lir.Program, error) {
				nominal := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Broken"})
				fn := newFn(types.UnitType, []lir.Local{{ID: 0, Name: "x", Type: nominal}}, nil)
				return validMainProgram(fn), nil
			},
			want: "no underlying type",
		},
		{
			name: "unit local",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, []lir.Local{{ID: 0, Name: "u", Type: types.UnitType}}, nil)
				return validMainProgram(fn), nil
			},
			want: "non-storable type",
		},
		{
			name: "never local",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, []lir.Local{{ID: 0, Name: "n", Type: types.NeverType}}, nil)
				return validMainProgram(fn), nil
			},
			want: "non-storable type",
		},
		{
			name: "aggregate result contains unit",
			make: func() (*lir.Program, error) {
				tuple := tctx.Tuple([]types.Type{types.UnitType})
				helper := newFn(tuple, nil, &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{}})
				helper.Symbol = symbol.Key{Name: "helper"}
				prog := validMainProgram(newFn(types.UnitType, nil, nil))
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, helper)
				return prog, nil
			},
			want: "not storable",
		},
		{
			name: "global string constant",
			make: func() (*lir.Program, error) {
				prog := validMainProgram(newFn(types.UnitType, nil, nil))
				prog.Packages[0].Globals = []*lir.Global{{
					Symbol:  symbol.Key{Name: "G"},
					Type:    types.StrType,
					HasInit: true,
					Init:    lir.ConstValue{Kind: lir.ConstStr, Str: "x"},
				}}
				return prog, nil
			},
			want: "string constant",
		},
		{
			name: "function null constant",
			make: func() (*lir.Program, error) {
				prog := validMainProgram(newFn(types.UnitType, nil, nil))
				prog.Packages[0].Globals = []*lir.Global{{
					Symbol:  symbol.Key{Name: "G"},
					Type:    tctx.Function(nil, types.UnitType),
					HasInit: true,
					Init:    lir.ConstValue{Kind: lir.ConstNull},
				}}
				return prog, nil
			},
			want: "null constant",
		},
		{
			name: "external function with blocks",
			make: func() (*lir.Program, error) {
				prog := validMainProgram(newFn(types.UnitType, nil, nil))
				ext := &lir.Function{
					Symbol:   symbol.Key{Name: "ext"},
					External: true,
					Result:   types.UnitType,
					Blocks:   []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
				}
				prog.Packages[0].Functions = append(prog.Packages[0].Functions, ext)
				return prog, nil
			},
			want: "external function has blocks",
		},
		{
			name: "main with parameters",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, []lir.Local{{ID: 0, Name: "x", Type: types.I32}}, nil)
				fn.Params = []lir.LocalID{0}
				return validMainProgram(fn), nil
			},
			want: "must not have parameters",
		},
		{
			name: "main non-unit result",
			make: func() (*lir.Program, error) {
				val := lir.ConstOperand(lir.ConstValue{Kind: lir.ConstInt, Int: 0}, types.I32)
				fn := newFn(types.I32, nil, &lir.Block{ID: 0, Name: "entry", Term: &lir.Return{Value: &val}})
				return validMainProgram(fn), nil
			},
			want: "must return unit",
		},
		{
			name: "main external",
			make: func() (*lir.Program, error) {
				fn := newFn(types.UnitType, nil, nil)
				fn.External = true
				fn.Blocks = nil
				return validMainProgram(fn), nil
			},
			want: "must not be external",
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

func TestVerifyDropGlues(t *testing.T) {
	newProgram := func(result types.Type, params []types.Type) (*lir.Program, *lir.Function) {
		tctx := types.NewContext()
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		locals := make([]lir.Local, len(params))
		paramIDs := make([]lir.LocalID, len(params))
		for i, param := range params {
			locals[i] = lir.Local{ID: lir.LocalID(i), Name: "p", Type: param}
			paramIDs[i] = lir.LocalID(i)
		}
		glueFn := &lir.Function{
			Symbol: symbol.Key{Name: "$glue"},
			Result: result,
			Locals: locals,
			Params: paramIDs,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		program := &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn, glueFn}}},
			Main:     mainFn,
			DropGlues: map[string]symbol.Key{
				types.Key(types.I32): glueFn.Symbol,
			},
		}
		return program, glueFn
	}

	program, _ := newProgram(types.UnitType, []types.Type{&types.Ptr{Elem: types.I32}})
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify valid drop glue: %v", err)
	}

	tests := []struct {
		name   string
		result types.Type
		params []types.Type
		mutate func(*lir.Program)
		want   string
	}{
		{
			name:   "missing function",
			result: types.UnitType,
			params: []types.Type{&types.Ptr{Elem: types.I32}},
			mutate: func(p *lir.Program) { p.DropGlues[types.Key(types.I32)] = symbol.Key{Name: "missing"} },
			want:   "missing function",
		},
		{
			name:   "non-unit result",
			result: types.I32,
			params: []types.Type{&types.Ptr{Elem: types.I32}},
			want:   "must return unit",
		},
		{
			name:   "no parameter",
			result: types.UnitType,
			params: nil,
			want:   "exactly one parameter",
		},
		{
			name:   "two parameters",
			result: types.UnitType,
			params: []types.Type{&types.Ptr{Elem: types.I32}, &types.Ptr{Elem: types.I32}},
			want:   "exactly one parameter",
		},
		{
			name:   "non-pointer parameter",
			result: types.UnitType,
			params: []types.Type{types.I32},
			want:   "typed pointer",
		},
		{
			name:   "pointer element mismatch",
			result: types.UnitType,
			params: []types.Type{&types.Ptr{Elem: types.BoolType}},
			want:   "does not match",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			program, _ := newProgram(tc.result, tc.params)
			if tc.mutate != nil {
				tc.mutate(program)
			}
			err := lir.Verify(program)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestVerifyValidatesDropTypesAgainstDropGlues(t *testing.T) {
	newProgram := func(dropTypes map[string]bool, withGlue bool) *lir.Program {
		tctx := types.NewContext()
		mainFn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		funcs := []*lir.Function{mainFn}
		program := &lir.Program{
			Types:     tctx,
			Packages:  []*lir.Package{{Path: "", Functions: funcs}},
			Main:      mainFn,
			DropTypes: dropTypes,
		}
		if withGlue {
			glue := &lir.Function{
				Symbol: symbol.Key{Name: "$glue"},
				Result: types.UnitType,
				Locals: []lir.Local{{ID: 0, Name: "p", Type: &types.Ptr{Elem: types.I32}}},
				Params: []lir.LocalID{0},
				Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
			}
			program.Packages[0].Functions = append(program.Packages[0].Functions, glue)
			program.DropGlues = map[string]symbol.Key{types.Key(types.I32): glue.Symbol}
		}
		return program
	}

	valid := newProgram(map[string]bool{types.Key(types.I32): true}, true)
	if err := lir.Verify(valid); err != nil {
		t.Fatalf("Verify valid DropTypes: %v", err)
	}

	cases := []struct {
		name      string
		program   *lir.Program
		wantError string
	}{
		{
			name:      "empty key",
			program:   newProgram(map[string]bool{"": true}, true),
			wantError: "drop types entry has an empty type key",
		},
		{
			name:      "missing drop glue",
			program:   newProgram(map[string]bool{types.Key(types.I32): true}, false),
			wantError: "has no matching drop glue",
		},
		{
			name:      "false entry still validated",
			program:   newProgram(map[string]bool{types.Key(types.BoolType): false}, true),
			wantError: "has no matching drop glue",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := lir.Verify(tc.program)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("Verify error = %v, want containing %q", err, tc.wantError)
			}
		})
	}
}

func TestVerifyRejectsNilTypeChildren(t *testing.T) {
	buildProgram := func(typ types.Type) *lir.Program {
		fn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "x", Type: typ}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		return &lir.Program{
			Types:    types.NewContext(),
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
			Main:     fn,
		}
	}

	tests := []struct {
		name      string
		typ       func(*types.Context) types.Type
		wantError string
	}{
		{
			name: "tuple element",
			typ: func(*types.Context) types.Type {
				return &types.Tuple{Elems: []types.Type{types.I32, nil}}
			},
			wantError: "tuple element 1 has nil type",
		},
		{
			name: "struct field",
			typ: func(ctx *types.Context) types.Type {
				nominal := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "BadStruct"})
				ctx.SetNominalUnderlying(nominal, ctx.NewStruct("main", []types.StructField{
					{Name: "ok", Type: types.I32},
					{Name: "bad", Type: nil},
				}))
				return nominal
			},
			wantError: "struct field \"bad\" has nil type",
		},
		{
			name: "reference element",
			typ: func(*types.Context) types.Type {
				return &types.Ref{Elem: nil}
			},
			wantError: "reference element type is nil",
		},
		{
			name: "pointer typed nil element",
			typ: func(*types.Context) types.Type {
				return &types.Ptr{Elem: (*types.Struct)(nil)}
			},
			wantError: "pointer element type is nil",
		},
		{
			name: "pointer nested typed nil element",
			typ: func(*types.Context) types.Type {
				return &types.Ptr{Elem: &types.Ptr{Elem: (*types.Struct)(nil)}}
			},
			wantError: "pointer element type is nil",
		},
		{
			name: "pointer nested typed nil pointer",
			typ: func(*types.Context) types.Type {
				return &types.Ptr{Elem: (*types.Ptr)(nil)}
			},
			wantError: "pointer element type is nil",
		},
		{
			name: "function parameter",
			typ: func(*types.Context) types.Type {
				return &types.Function{Params: []types.Type{types.I32, nil}, Result: types.UnitType}
			},
			wantError: "function parameter 1 has nil type",
		},
		{
			name: "function result",
			typ: func(*types.Context) types.Type {
				return &types.Function{Result: nil}
			},
			wantError: "function result type is nil",
		},
		{
			name: "nominal type argument",
			typ: func(*types.Context) types.Type {
				return &types.Nominal{
					PackagePath: "main",
					Name:        "BadArg",
					TypeArgs:    []types.Type{types.I32, nil},
					Underlying:  types.I32,
				}
			},
			wantError: "nominal type argument 1 is nil",
		},
		{
			name: "nominal typed nil underlying",
			typ: func(*types.Context) types.Type {
				return &types.Nominal{
					PackagePath: "main",
					Name:        "BadUnderlying",
					Underlying:  (*types.Struct)(nil),
				}
			},
			wantError: "nil underlying type",
		},
		{
			name: "nominal typed nil underlying in context",
			typ: func(ctx *types.Context) types.Type {
				nominal := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "ContextBadUnderlying"})
				ctx.SetNominalUnderlying(nominal, (*types.Struct)(nil))
				return nominal
			},
			wantError: "nil underlying type",
		},
		{
			name: "enum typed nil variant",
			typ: func(*types.Context) types.Type {
				return &types.Enum{
					TagBits: 8,
					Variants: []types.EnumVariant{
						{Name: "Ok", Discriminant: 0, Type: types.I32},
						{Name: "Bad", Discriminant: 1, Type: (*types.Struct)(nil)},
					},
				}
			},
			wantError: `enum variant "Bad" has nil type`,
		},
		{
			name: "enum typed nil variant in nominal",
			typ: func(ctx *types.Context) types.Type {
				nominal := ctx.Nominal(types.NominalKey{PackagePath: "main", Name: "BadEnum"})
				ctx.SetNominalUnderlying(nominal, &types.Enum{
					TagBits:  8,
					Variants: []types.EnumVariant{{Name: "Bad", Discriminant: 0, Type: (*types.Enum)(nil)}},
				})
				return nominal
			},
			wantError: `enum variant "Bad" has nil type`,
		},
		{
			name: "array element",
			typ: func(*types.Context) types.Type {
				return &types.Array{Length: 2, Elem: nil}
			},
			wantError: "array element has nil type",
		},
		{
			name: "array pattern length type",
			typ: func(*types.Context) types.Type {
				return &types.ArrayPattern{LengthParam: "N", LengthType: nil, Elem: types.I32}
			},
			wantError: "array pattern length type is nil",
		},
		{
			name: "array pattern elem",
			typ: func(*types.Context) types.Type {
				return &types.ArrayPattern{LengthParam: "N", LengthType: types.Usize, Elem: nil}
			},
			wantError: "array pattern element has nil type",
		},
		{
			name: "array pattern typed nil children",
			typ: func(*types.Context) types.Type {
				return &types.ArrayPattern{LengthParam: "N", LengthType: (*types.Struct)(nil), Elem: (*types.Enum)(nil)}
			},
			wantError: "array pattern length type is nil",
		},
		{
			name: "const argument value type",
			typ: func(*types.Context) types.Type {
				return &types.ConstArg{Value: types.ConstValue{Kind: types.ConstInt, Int: 1}, ValueType: nil}
			},
			wantError: "const argument value type is nil",
		},
		{
			name: "const argument typed nil value type",
			typ: func(*types.Context) types.Type {
				return &types.ConstArg{Value: types.ConstValue{Kind: types.ConstInt, Int: 1}, ValueType: (*types.Struct)(nil)}
			},
			wantError: "const argument value type is nil",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := types.NewContext()
			program := buildProgram(tc.typ(ctx))
			program.Types = ctx
			err := lir.Verify(program)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("Verify error = %v, want containing %q", err, tc.wantError)
			}
		})
	}
}

func TestVerifyAllowsNilPtrElemAndUnitEnumVariant(t *testing.T) {
	tctx := types.NewContext()
	enumType := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "E"})
	tctx.SetNominalUnderlying(enumType, &types.Enum{
		TagBits: 8,
		Variants: []types.EnumVariant{
			{Name: "Unit", Discriminant: 0},
			{Name: "Payload", Discriminant: 1, Type: types.I32},
		},
	})
	fn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{
			{ID: 0, Name: "raw", Type: &types.Ptr{}},
			{ID: 1, Name: "e", Type: enumType},
			{ID: 2, Name: "rawptr", Type: &types.Ptr{Elem: &types.Ptr{}}},
		},
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
		Main:     fn,
	}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify allowed nil children: %v", err)
	}
}

func TestVerifyRejectsEmptyDropGlueKey(t *testing.T) {
	mainFn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
	}
	program := &lir.Program{
		Types:    types.NewContext(),
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{mainFn}}},
		Main:     mainFn,
		DropGlues: map[string]symbol.Key{
			"": symbol.Key{Name: "$glue"},
		},
	}
	err := lir.Verify(program)
	if err == nil || !strings.Contains(err.Error(), "empty type key") {
		t.Fatalf("Verify error = %v, want empty type key error", err)
	}
}

func TestVerifyAcceptsSupportedPointerCasts(t *testing.T) {
	tctx := types.NewContext()
	nominal := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Wrap"})
	tctx.SetNominalUnderlying(nominal, types.I32)
	opaque := tctx.Nominal(types.NominalKey{PackagePath: "main", Name: "Handle"})
	tctx.SetNominalInfo(opaque, types.NominalInfo{Opaque: true})
	raw := &types.Ptr{}
	typed := &types.Ptr{Elem: types.I32}
	nominalPtr := &types.Ptr{Elem: nominal}
	underlyingPtr := &types.Ptr{Elem: types.I32}
	fn := &lir.Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []lir.Local{
			{ID: 0, Name: "raw", Type: raw},
			{ID: 1, Name: "typed", Type: typed},
			{ID: 2, Name: "np", Type: nominalPtr},
			{ID: 3, Name: "up", Type: underlyingPtr},
			{ID: 4, Name: "h", Type: opaque},
		},
		Blocks: []*lir.Block{{
			ID:   0,
			Name: "entry",
			Insts: []lir.Inst{
				&lir.Assign{Pos: reader.Position{}, Dest: lir.LocalPlace(1), Value: &lir.Cast{
					Value: lir.PlaceOperand(lir.LocalPlace(0), raw), SourceType: raw, Type: typed,
				}},
				&lir.Assign{Pos: reader.Position{}, Dest: lir.LocalPlace(3), Value: &lir.Cast{
					Value: lir.PlaceOperand(lir.LocalPlace(2), nominalPtr), SourceType: nominalPtr, Type: underlyingPtr,
				}},
			},
			Term: &lir.Return{},
		}},
	}
	program := &lir.Program{
		Types:    tctx,
		Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
		Main:     fn,
	}
	if err := lir.Verify(program); err != nil {
		t.Fatalf("Verify supported casts: %v", err)
	}
}

func TestVerifyRejectsNilProgramEntries(t *testing.T) {
	tctx := types.NewContext()
	newProgram := func() (*lir.Program, *lir.Function) {
		fn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		return &lir.Program{
			Types:    tctx,
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
			Main:     fn,
		}, fn
	}
	tests := []struct {
		name      string
		make      func() *lir.Program
		wantError string
	}{
		{
			name: "nil package",
			make: func() *lir.Program {
				program, _ := newProgram()
				program.Packages = append(program.Packages, nil)
				return program
			},
			wantError: "package 1 is nil",
		},
		{
			name: "nil function entry",
			make: func() *lir.Program {
				program, _ := newProgram()
				program.Packages[0].Functions = append(program.Packages[0].Functions, nil)
				return program
			},
			wantError: "function 1 is nil",
		},
		{
			name: "nil global entry",
			make: func() *lir.Program {
				program, _ := newProgram()
				program.Packages[0].Globals = append(program.Packages[0].Globals, nil)
				return program
			},
			wantError: "global 0 is nil",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := lir.Verify(tc.make())
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("Verify error = %v, want containing %q", err, tc.wantError)
			}
		})
	}
}

func TestVerifyRejectsTypedNilLIRInterfaces(t *testing.T) {
	newProgram := func() (*lir.Program, *lir.Function) {
		fn := &lir.Function{
			Symbol: symbol.Key{Name: "main"},
			Result: types.UnitType,
			Locals: []lir.Local{{ID: 0, Name: "x", Type: types.I32}},
			Blocks: []*lir.Block{{ID: 0, Name: "entry", Term: &lir.Return{}}},
		}
		return &lir.Program{
			Types:    types.NewContext(),
			Packages: []*lir.Package{{Path: "", Functions: []*lir.Function{fn}}},
			Main:     fn,
		}, fn
	}
	cases := []struct {
		name   string
		mutate func(*lir.Function)
		want   string
	}{
		{
			name: "typed nil instruction",
			mutate: func(fn *lir.Function) {
				var inst lir.Inst = (*lir.Call)(nil)
				fn.Blocks[0].Insts = append(fn.Blocks[0].Insts, inst)
			},
			want: "nil instruction",
		},
		{
			name: "typed nil assign instruction",
			mutate: func(fn *lir.Function) {
				var inst lir.Inst = (*lir.Assign)(nil)
				fn.Blocks[0].Insts = append(fn.Blocks[0].Insts, inst)
			},
			want: "nil instruction",
		},
		{
			name: "typed nil rvalue",
			mutate: func(fn *lir.Function) {
				var rv lir.Rvalue = (*lir.Use)(nil)
				fn.Blocks[0].Insts = append(fn.Blocks[0].Insts, &lir.Assign{
					Dest:  lir.LocalPlace(0),
					Value: rv,
				})
			},
			want: "nil rvalue",
		},
		{
			name: "typed nil binary rvalue",
			mutate: func(fn *lir.Function) {
				var rv lir.Rvalue = (*lir.Binary)(nil)
				fn.Blocks[0].Insts = append(fn.Blocks[0].Insts, &lir.Assign{
					Dest:  lir.LocalPlace(0),
					Value: rv,
				})
			},
			want: "nil rvalue",
		},
		{
			name: "typed nil terminator",
			mutate: func(fn *lir.Function) {
				var term lir.Terminator = (*lir.Goto)(nil)
				fn.Blocks[0].Term = term
			},
			want: "terminator",
		},
		{
			name: "typed nil branch terminator",
			mutate: func(fn *lir.Function) {
				var term lir.Terminator = (*lir.Branch)(nil)
				fn.Blocks[0].Term = term
			},
			want: "terminator",
		},
		{
			name: "typed nil operand type",
			mutate: func(fn *lir.Function) {
				var typ types.Type = (*types.Array)(nil)
				fn.Blocks[0].Insts = append(fn.Blocks[0].Insts, &lir.Assign{
					Dest: lir.LocalPlace(0),
					Value: &lir.Use{Value: lir.Operand{
						Kind:  lir.OperandConst,
						Type:  typ,
						Const: lir.ConstValue{Kind: lir.ConstInt, Int: 1},
					}},
				})
			},
			want: "operand has nil type",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			program, fn := newProgram()
			tc.mutate(fn)
			err := lir.Verify(program)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify error = %v, want containing %q", err, tc.want)
			}
		})
	}
}
