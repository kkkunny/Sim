package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func (g *functionGenerator) signedAddOverflow(t types.Int, a, b, result llvm.Value[llvm.IntT]) llvm.Value[llvm.IntT] {
	zero := g.intConst(t, 0)
	aNeg := g.builder.ICmp(llvm.IntSLT, a, zero, "")
	bNeg := g.builder.ICmp(llvm.IntSLT, b, zero, "")
	resultNeg := g.builder.ICmp(llvm.IntSLT, result, zero, "")
	sameSign := g.builder.Not(g.builder.Xor(aNeg, bNeg, ""), "")
	signDiff := g.builder.Xor(aNeg, resultNeg, "")
	return g.builder.And(sameSign, signDiff, "")
}

func (g *functionGenerator) signedSubOverflow(t types.Int, a, b, result llvm.Value[llvm.IntT]) llvm.Value[llvm.IntT] {
	zero := g.intConst(t, 0)
	aNeg := g.builder.ICmp(llvm.IntSLT, a, zero, "")
	bNeg := g.builder.ICmp(llvm.IntSLT, b, zero, "")
	resultNeg := g.builder.ICmp(llvm.IntSLT, result, zero, "")
	operandSignDiff := g.builder.Xor(aNeg, bNeg, "")
	resultSignDiff := g.builder.Xor(aNeg, resultNeg, "")
	return g.builder.And(operandSignDiff, resultSignDiff, "")
}

func (g *functionGenerator) mulWithOverflow(t types.Int, a, b llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], llvm.Value[llvm.IntT], error) {
	op := "umul"
	if t.Signed {
		op = "smul"
	}
	name := fmt.Sprintf("llvm.%s.with.overflow.i%d", op, t.Bits)
	intrinsic, ok := ir.FindIntrinsic(name)
	if !ok {
		return valueInt{}, valueInt{}, fmt.Errorf("LLVM intrinsic %s not found", name)
	}
	intType := g.ctx.Int(t.Bits)
	fn, ok := intrinsic.Declaration(g.module, []llvm.AnyType{intType})
	if !ok {
		return valueInt{}, valueInt{}, fmt.Errorf("declare LLVM intrinsic %s", name)
	}
	call := g.builder.Call[llvm.StructT](fn, []llvm.AnyValue{a.Dyn(), b.Dyn()}, "")
	result := g.builder.ExtractValue[llvm.IntT](call.Value, []uint32{0}, "")
	overflow := g.builder.ExtractValue[llvm.IntT](call.Value, []uint32{1}, "")
	return result, overflow, nil
}

func (g *functionGenerator) divRem(expr *hir.BinaryExpr, t types.Int, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	zero := g.intConst(t, 0)
	rightZero := g.builder.ICmp(llvm.IntEQ, right, zero, "")
	if !t.Signed {
		if err := g.branchOnTrap(rightZero); err != nil {
			return valueInt{}, err
		}
		if expr.Op == hir.Div {
			return g.builder.UDiv(left, right, ""), nil
		}
		return g.builder.URem(left, right, ""), nil
	}

	minValue := g.intConst(t, uint64(1)<<(t.Bits-1))
	negOne := g.intConst(t, ^uint64(0))
	leftMin := g.builder.ICmp(llvm.IntEQ, left, minValue, "")
	rightNegOne := g.builder.ICmp(llvm.IntEQ, right, negOne, "")
	overflowPair := g.builder.And(leftMin, rightNegOne, "")
	if expr.Op == hir.Div {
		cond := g.builder.Or(rightZero, overflowPair, "")
		if err := g.branchOnTrap(cond); err != nil {
			return valueInt{}, err
		}
		return g.builder.SDiv(left, right, ""), nil
	}

	if err := g.branchOnTrap(rightZero); err != nil {
		return valueInt{}, err
	}
	safeRight := g.builder.Select(overflowPair, g.intConst(t, 1), right, "")
	rem := g.builder.SRem(left, safeRight, "")
	return g.builder.Select(overflowPair, zero, rem, ""), nil
}

func (g *functionGenerator) shift(t types.Int, op hir.BinaryOp, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	tooLarge := g.builder.ICmp(llvm.IntUGE, right, g.intConst(t, uint64(t.Bits)), "")
	if err := g.branchOnTrap(tooLarge); err != nil {
		return valueInt{}, err
	}
	if op == hir.Shl {
		return g.builder.Shl(left, right, ""), nil
	}
	if t.Signed {
		return g.builder.AShr(left, right, ""), nil
	}
	return g.builder.LShr(left, right, ""), nil
}

func (g *functionGenerator) branchOnTrap(cond llvm.ValueRef[llvm.IntT]) error {
	var trapFn ir.Function
	first := !g.hasTrapBlock
	if first {
		fn, ok := g.trapIntrinsic.Declaration(g.module, nil)
		if !ok {
			return fmt.Errorf("declare llvm.trap intrinsic")
		}
		trapFn = fn
		g.trapBlock = g.fn.NewBlock("trap")
		g.hasTrapBlock = true
	}
	cont := g.fn.NewBlock("cont")
	g.builder.CondBr(cond, g.trapBlock, cont)
	if first {
		g.builder.MoveToEnd(g.trapBlock)
		g.builder.Call[llvm.VoidT](trapFn, nil, "")
		g.builder.Unreachable()
	}
	g.builder.MoveToEnd(cont)
	return nil
}

func (g *functionGenerator) intConst(t types.Int, v uint64) llvm.Value[llvm.IntT] {
	return g.ctx.ConstInt(g.ctx.Int(t.Bits), v).Value
}
