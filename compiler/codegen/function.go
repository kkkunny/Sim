package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) constValue(c *hir.ConstRef) (value, bool, error) {
	name := c.Target.Name
	switch c.Value.Kind {
	case hir.ConstInt:
		t, ok := types.Underlying(c.Type).(types.Int)
		if !ok {
			return value{}, false, fmt.Errorf("integer constant %s has non-integer type %s", name, c.Type)
		}
		return g.ctx.ConstInt(g.ctx.Int(t.Bits), c.Value.Int).Dyn(), true, nil
	case hir.ConstBool:
		var n uint64
		if c.Value.Bool {
			n = 1
		}
		return g.ctx.ConstInt(g.ctx.Int(1), n).Dyn(), true, nil
	case hir.ConstFloat:
		t, ok := types.Underlying(c.Type).(types.Float)
		if !ok {
			return value{}, false, fmt.Errorf("float constant %s has non-float type %s", name, c.Type)
		}
		return g.ctx.ConstFloat(floatLLVMType(g.ctx, t), c.Value.Float).Dyn(), true, nil
	case hir.ConstStr:
		return g.strLiteral(c.Value.Str)
	default:
		return value{}, false, fmt.Errorf("constant %s has unsupported value", name)
	}
}

func (g *functionGenerator) strLiteral(s string) (value, bool, error) {
	ptrType := g.ctx.Ptr(0)
	i64 := g.ctx.Int(64)
	var ptr llvm.Value[llvm.PtrT]
	if len(s) == 0 {
		ptr = g.ctx.ConstNull(ptrType)
	} else {
		arr := g.ctx.ConstString(s, false)
		id := *g.stringCounter
		*g.stringCounter++
		glob := g.module.NewGlobalConst(fmt.Sprintf("_sim_str_%d", id), arr)
		glob.SetLinkage(llvm.LinkageInternal)
		ptr = glob.Value
	}
	lenVal := g.ctx.ConstInt(i64, uint64(len(s)))
	st := g.ctx.ConstStruct(false, ptr.Dyn(), lenVal.Dyn())
	return st.Dyn(), true, nil
}

func (g *functionGenerator) asInt(v value) (llvm.Value[llvm.IntT], error) {
	return v.As[llvm.IntT]()
}

func (g *functionGenerator) asFloat(v value) (llvm.Value[llvm.FloatT], error) {
	return v.As[llvm.FloatT]()
}

func (g *functionGenerator) functionBody(block *hir.Block) error {
	if err := g.checkOnceEntry(); err != nil {
		return err
	}
	if err := g.block(block); err != nil {
		return err
	}
	if g.term {
		return nil
	}
	if g.fnHir != nil && g.fnHir.ExplicitResult {
		g.builder.Unreachable()
		g.term = true
		return nil
	}
	g.builder.RetVoid()
	g.term = true
	return nil
}

func (g *functionGenerator) blockValue(block *hir.Block) (value, bool, error) {
	stmts := block.Stmts
	for i, stmt := range stmts {
		if g.term {
			return value{}, false, nil
		}
		if isBlockValueStmt(stmt) && onlyDropStmts(stmts[i+1:]) {
			var v value
			var has bool
			var err error
			switch s := stmt.(type) {
			case *hir.ExprStmt:
				v, has, err = g.expr(s.Value)
			case *hir.BlockStmt:
				v, has, err = g.blockValue(s.Block)
			}
			if err != nil {
				return value{}, false, err
			}
			if g.term {
				return value{}, false, nil
			}
			for _, cleanup := range stmts[i+1:] {
				if err := g.stmt(cleanup); err != nil {
					return value{}, false, err
				}
			}
			return v, has, nil
		}
		if err := g.stmt(stmt); err != nil {
			return value{}, false, err
		}
	}
	return value{}, false, nil
}

func isBlockValueStmt(stmt hir.Stmt) bool {
	switch stmt.(type) {
	case *hir.ExprStmt, *hir.BlockStmt:
		return true
	default:
		return false
	}
}

func onlyDropStmts(stmts []hir.Stmt) bool {
	for _, stmt := range stmts {
		if _, ok := stmt.(*hir.DropStmt); !ok {
			return false
		}
	}
	return true
}

func (g *functionGenerator) block(block *hir.Block) error {
	for _, stmt := range block.Stmts {
		if g.term {
			break
		}
		if err := g.stmt(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) runCleanup(cleanup []*hir.DropStmt) error {
	for _, drop := range cleanup {
		if g.term {
			return nil
		}
		if err := g.dropLocal(drop.Local); err != nil {
			return err
		}
	}
	return nil
}

func (g *functionGenerator) discardValue(v value, typ types.Type) error {
	if typ == nil || !g.shared.needsDrop(typ) {
		return nil
	}
	llvmType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, typ)
	if err != nil {
		return err
	}
	slot := g.builder.Alloca(llvmType, "discard.tmp")
	g.builder.Store(v, slot)
	return g.dropValueAt(slot.Value, typ)
}

func (g *functionGenerator) stmt(stmt hir.Stmt) error {
	if g.term {
		return nil
	}
	switch s := stmt.(type) {
	case *hir.BlockStmt:
		return g.block(s.Block)
	case *hir.ContinueStmt:
		if len(g.loops) == 0 {
			return fmt.Errorf("continue outside loop reached codegen")
		}
		if err := g.runCleanup(s.Cleanup); err != nil {
			return err
		}
		if g.term {
			return nil
		}
		loop := g.loops[len(g.loops)-1]
		g.builder.Br(loop.continueBlock)
		g.term = true
		return nil
	case *hir.BreakStmt:
		if len(g.loops) == 0 {
			return fmt.Errorf("break outside loop reached codegen")
		}
		loop := g.loops[len(g.loops)-1]
		hasResult := loop.resultType != nil && !types.Equal(loop.resultType, types.UnitType) && !types.IsNever(loop.resultType)
		if s.Value != nil {
			v, hasValue, err := g.expr(s.Value)
			if err != nil {
				return err
			}
			if g.term {
				return nil
			}
			if hasResult {
				if !hasValue {
					return fmt.Errorf("break value has no value")
				}
				g.builder.Store(v, loop.resultSlot)
			}
		} else if hasResult {
			return fmt.Errorf("infinite loop result requires break value")
		}
		if err := g.runCleanup(s.Cleanup); err != nil {
			return err
		}
		if g.term {
			return nil
		}
		g.builder.Br(loop.breakBlock)
		g.term = true
		return nil
	case *hir.ReturnStmt:
		if s.Value == nil {
			if err := g.runCleanup(s.Cleanup); err != nil {
				return err
			}
			if g.term {
				return nil
			}
			g.builder.RetVoid()
			g.term = true
			return nil
		}
		v, hasValue, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		if g.term {
			return nil
		}
		if err := g.runCleanup(s.Cleanup); err != nil {
			return err
		}
		if g.term {
			return nil
		}
		if g.abiPlan != nil && g.abiPlan.sret {
			if hasValue {
				g.builder.Store(v, g.sretPtr)
			}
			g.builder.RetVoid()
			g.term = true
			return nil
		}
		if g.abiPlan != nil && g.abiPlan.result.kind == abiValueStructReg && hasValue {
			packed, err := g.packABIStructResult(v, g.abiPlan)
			if err != nil {
				return err
			}
			g.builder.Ret(packed)
			g.term = true
			return nil
		}
		if !hasValue {
			g.builder.RetVoid()
		} else {
			g.builder.Ret(v)
		}
		g.term = true
		return nil
	case *hir.LetStmt:
		llvmType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, s.Local.Type)
		if err != nil {
			return err
		}
		v, hasValue, err := g.expr(s.Init)
		if err != nil {
			return err
		}
		if g.term {
			return nil
		}
		if !hasValue {
			return fmt.Errorf("local %s initializer has no value", s.Local.Name)
		}
		slot := g.builder.Alloca(llvmType, s.Local.Name)
		g.slots[s.Local] = slot
		g.builder.Store(v, slot)
		if err := g.ensureLocalDrop(s.Local, slot); err != nil {
			return err
		}
		g.initLocalDrop(s.Local)
		return nil
	case *hir.ExprStmt:
		v, hasValue, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		if g.term || !hasValue {
			return nil
		}
		return g.discardValue(v, s.Type)
	case *hir.DiscardStmt:
		v, hasValue, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		if g.term || !hasValue {
			return nil
		}
		return g.discardValue(v, s.Type)
	case *hir.DropStmt:
		return g.dropLocal(s.Local)
	default:
		return fmt.Errorf("unsupported statement %T", stmt)
	}
}
