package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func (g *functionGenerator) ifExpr(expr *hir.IfExpr) (value, bool, error) {
	condDyn, hasCond, err := g.expr(expr.Cond)
	if err != nil {
		return value{}, false, err
	}
	if g.term {
		return value{}, false, nil
	}
	if !hasCond {
		return value{}, false, fmt.Errorf("if condition has no value")
	}
	cond, err := g.asInt(condDyn)
	if err != nil {
		return value{}, false, err
	}

	thenBlock := g.fn.NewBlock("if.then")
	var elseBlock ir.Block
	if expr.Else != nil {
		elseBlock = g.fn.NewBlock("if.else")
	}
	mergeBlock := g.fn.NewBlock("if.merge")
	if expr.Else == nil {
		elseBlock = mergeBlock
	}

	needValue := !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type)
	var resultSlot ir.Alloca
	var resultLLVMType llvm.AnyType
	if needValue {
		resultLLVMType, err = llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, expr.Type)
		if err != nil {
			return value{}, false, err
		}
		resultSlot = g.builder.Alloca(resultLLVMType, "if.result")
	}

	g.builder.CondBr(cond, thenBlock, elseBlock)

	g.builder.MoveToEnd(thenBlock)
	g.term = false
	var thenTerm bool
	if needValue {
		thenValue, thenHas, err := g.blockValue(expr.Then)
		if err != nil {
			return value{}, false, err
		}
		thenTerm = g.term
		if !thenTerm {
			if !thenHas {
				return value{}, false, fmt.Errorf("if then branch has no value")
			}
			g.builder.Store(thenValue, resultSlot)
			g.builder.Br(mergeBlock)
		}
	} else {
		if err := g.block(expr.Then); err != nil {
			return value{}, false, err
		}
		thenTerm = g.term
		if !thenTerm {
			g.builder.Br(mergeBlock)
		}
	}

	elseTerm := false
	if expr.Else != nil {
		g.builder.MoveToEnd(elseBlock)
		g.term = false
		if needValue {
			elseValue, elseHas, err := g.expr(expr.Else)
			if err != nil {
				return value{}, false, err
			}
			elseTerm = g.term
			if !elseTerm {
				if !elseHas {
					return value{}, false, fmt.Errorf("if else branch has no value")
				}
				g.builder.Store(elseValue, resultSlot)
				g.builder.Br(mergeBlock)
			}
		} else {
			_, _, err := g.expr(expr.Else)
			if err != nil {
				return value{}, false, err
			}
			elseTerm = g.term
			if !elseTerm {
				g.builder.Br(mergeBlock)
			}
		}
	}

	g.builder.MoveToEnd(mergeBlock)
	if thenTerm && elseTerm {
		g.builder.Unreachable()
		g.term = true
		return value{}, false, nil
	}
	g.term = false
	if needValue {
		loaded := g.builder.Load[llvm.DynT](resultSlot, resultLLVMType.DynType(), "if.value")
		return loaded.Value, true, nil
	}
	return value{}, false, nil
}

func (g *functionGenerator) forExpr(expr *hir.ForExpr) (value, bool, error) {
	if !expr.Infinite {
		endBlock := g.fn.NewBlock("for.end")
		condBlock := g.fn.NewBlock("for.cond")
		bodyBlock := g.fn.NewBlock("for.body")
		g.builder.Br(condBlock)

		g.builder.MoveToEnd(condBlock)
		g.term = false
		condDyn, hasCond, err := g.expr(expr.Cond)
		if err != nil {
			return value{}, false, err
		}
		if !hasCond {
			return value{}, false, fmt.Errorf("for condition has no value")
		}
		cond, err := g.asInt(condDyn)
		if err != nil {
			return value{}, false, err
		}
		g.builder.CondBr(cond, bodyBlock, endBlock)

		g.builder.MoveToEnd(bodyBlock)
		g.term = false
		g.loops = append(g.loops, loopContext{
			breakBlock:    endBlock,
			continueBlock: condBlock,
			resultType:    types.UnitType,
		})
		err = g.block(expr.Body)
		g.loops = g.loops[:len(g.loops)-1]
		if err != nil {
			return value{}, false, err
		}
		if !g.term {
			g.builder.Br(condBlock)
		}

		g.builder.MoveToEnd(endBlock)
		g.term = false
		return value{}, false, nil
	}

	endBlock := g.fn.NewBlock("for.end")
	bodyBlock := g.fn.NewBlock("for.body")
	var resultSlot ir.Alloca
	var resultLLVMType llvm.AnyType
	var err error
	if !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type) {
		resultLLVMType, err = llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, expr.Type)
		if err != nil {
			return value{}, false, err
		}
		resultSlot = g.builder.Alloca(resultLLVMType, "for.result")
	}
	g.builder.Br(bodyBlock)

	g.builder.MoveToEnd(bodyBlock)
	g.term = false
	g.loops = append(g.loops, loopContext{
		breakBlock:    endBlock,
		continueBlock: bodyBlock,
		resultSlot:    resultSlot,
		resultType:    expr.Type,
	})
	err = g.block(expr.Body)
	g.loops = g.loops[:len(g.loops)-1]
	if err != nil {
		return value{}, false, err
	}
	if !g.term {
		g.builder.Br(bodyBlock)
	}

	g.builder.MoveToEnd(endBlock)
	g.term = false
	if !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type) {
		loaded := g.builder.Load[llvm.DynT](resultSlot, resultLLVMType.DynType(), "for.value")
		return loaded.Value, true, nil
	}
	return value{}, false, nil
}

func (g *functionGenerator) logical(expr *hir.LogicalExpr) (value, bool, error) {
	leftDyn, hasLeft, err := g.expr(expr.Left)
	if err != nil {
		return value{}, false, err
	}
	if !hasLeft {
		return value{}, false, fmt.Errorf("logical left operand has no value")
	}
	left, err := g.asInt(leftDyn)
	if err != nil {
		return value{}, false, err
	}
	i1 := g.ctx.Int(1)
	slot := g.builder.Alloca(i1, "logical")
	g.builder.Store(left, slot)

	rhsBlock := g.fn.NewBlock("logical.rhs")
	mergeBlock := g.fn.NewBlock("logical.merge")
	if expr.Op == hir.LogicalAnd {
		g.builder.CondBr(left, rhsBlock, mergeBlock)
	} else {
		g.builder.CondBr(left, mergeBlock, rhsBlock)
	}

	g.builder.MoveToEnd(rhsBlock)
	rightDyn, hasRight, err := g.expr(expr.Right)
	if err != nil {
		return value{}, false, err
	}
	if !hasRight {
		return value{}, false, fmt.Errorf("logical right operand has no value")
	}
	right, err := g.asInt(rightDyn)
	if err != nil {
		return value{}, false, err
	}
	g.builder.Store(right, slot)
	g.builder.Br(mergeBlock)

	g.builder.MoveToEnd(mergeBlock)
	result := g.builder.Load[llvm.DynT](slot, i1.DynType(), "logical.result")
	return result.Value, true, nil
}
