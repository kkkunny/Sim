package lower_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/lower"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestLowerNeverCallsKeepNeverResultType(t *testing.T) {
	tctx := types.NewContext()
	neverFnType := tctx.Function(nil, types.NeverType)
	pos := reader.Position{}

	diverge := &hir.Function{
		Name:           "diverge",
		Result:         types.NeverType,
		ExplicitResult: true,
		Pos:            pos,
		Body:           &hir.Block{Pos: pos, Type: types.NeverType},
	}
	callee := &hir.Local{Name: "f", Type: neverFnType, Used: true}
	mainFn := &hir.Function{
		Name:   "main",
		Result: types.UnitType,
		Pos:    pos,
		Body: &hir.Block{
			Pos:  pos,
			Type: types.UnitType,
			Stmts: []hir.Stmt{
				&hir.LetStmt{
					Local: callee,
					Init:  &hir.FunctionValueExpr{Pos: pos, Target: diverge.Key(), Type: neverFnType},
					Pos:   pos,
				},
				&hir.ExprStmt{
					Value: &hir.CallExpr{
						Pos:        pos,
						Callee:     diverge.Key(),
						CalleeType: neverFnType,
						Type:       types.NeverType,
					},
					Type: types.NeverType,
					Pos:  pos,
				},
				&hir.ExprStmt{
					Value: &hir.CallExpr{
						Pos:         pos,
						CalleeValue: &hir.LocalRef{Pos: pos, Local: callee},
						CalleeType:  neverFnType,
						Type:        types.NeverType,
					},
					Type: types.NeverType,
					Pos:  pos,
				},
			},
		},
	}
	program := &hir.Program{
		Types: tctx,
		Packages: []*hir.Package{{
			Path:      "",
			Functions: []*hir.Function{diverge, mainFn},
		}},
		Main: mainFn,
	}
	out, err := lower.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	mainLIR := findFunction(t, out, "main")
	var sawDirect, sawIndirect bool
	for _, block := range mainLIR.Blocks {
		for _, inst := range block.Insts {
			switch i := inst.(type) {
			case *lir.Call:
				if i.Callee == diverge.Key() {
					sawDirect = true
					if !types.IsNever(i.Result) {
						t.Fatalf("direct never call result = %s, want never", i.Result)
					}
					if i.Dest != nil {
						t.Fatalf("direct never call has destination %#v", i.Dest)
					}
				}
			case *lir.CallIndirect:
				sawIndirect = true
				if !types.IsNever(i.Result) {
					t.Fatalf("indirect never call result = %s, want never", i.Result)
				}
				if i.Dest != nil {
					t.Fatalf("indirect never call has destination %#v", i.Dest)
				}
			}
		}
	}
	if !sawDirect || !sawIndirect {
		t.Fatalf("missing never call instructions: direct=%v indirect=%v", sawDirect, sawIndirect)
	}
}

func TestLowerCompoundTraitAssignNeverResultKeepsNeverCall(t *testing.T) {
	tctx := types.NewContext()
	binType := tctx.Function([]types.Type{types.I32, types.I32}, types.NeverType)
	pos := reader.Position{}

	neverOp := &hir.Function{
		Name:           "never_op",
		Result:         types.NeverType,
		ExplicitResult: true,
		Pos:            pos,
		Params: []*hir.Param{
			{Local: &hir.Local{Name: "self", Type: types.I32, Pos: pos, Used: true}, Pos: pos},
			{Local: &hir.Local{Name: "rhs", Type: types.I32, Pos: pos, Used: true}, Pos: pos},
		},
		Body: &hir.Block{Pos: pos, Type: types.NeverType},
	}
	target := &hir.Local{Name: "x", Type: types.I32, Pos: pos, Mutable: true, Used: true}
	mainFn := &hir.Function{
		Name:   "main",
		Result: types.UnitType,
		Pos:    pos,
		Body: &hir.Block{
			Pos:  pos,
			Type: types.UnitType,
			Stmts: []hir.Stmt{
				&hir.LetStmt{
					Local: target,
					Init:  &hir.IntLit{Pos: pos, Type: types.I32, Value: 1},
					Pos:   pos,
				},
				&hir.ExprStmt{
					Pos:  pos,
					Type: types.UnitType,
					Value: &hir.AssignExpr{
						Pos:        pos,
						Target:     &hir.LocalRef{Pos: pos, Local: target},
						Value:      &hir.IntLit{Pos: pos, Type: types.I32, Value: 2},
						TargetType: types.I32,
						Compound: &hir.CompoundAssign{
							Kind:       hir.CompoundAssignTrait,
							Callee:     neverOp.Key(),
							CalleeType: binType,
							Receiver:   hir.ReceiverValue,
						},
					},
				},
			},
		},
	}
	program := &hir.Program{
		Types: tctx,
		Packages: []*hir.Package{{
			Path:      "",
			Functions: []*hir.Function{neverOp, mainFn},
		}},
		Main: mainFn,
	}
	out, err := lower.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	mainLIR := findFunction(t, out, "main")
	var saw bool
	for _, block := range mainLIR.Blocks {
		for _, inst := range block.Insts {
			call, ok := inst.(*lir.Call)
			if !ok || call.Callee != neverOp.Key() {
				continue
			}
			saw = true
			if !types.IsNever(call.Result) {
				t.Fatalf("compound never call result = %s, want never", call.Result)
			}
			if call.Dest != nil {
				t.Fatalf("compound never call has destination %#v", call.Dest)
			}
		}
	}
	if !saw {
		t.Fatal("missing compound trait assignment never call")
	}
}
