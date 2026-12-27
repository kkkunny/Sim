package codegen

import (
	"fmt"
	"math"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) binary(expr *hir.BinaryExpr, left, right value) (value, error) {
	switch expr.Op {
	case hir.Eq, hir.Ne, hir.Lt, hir.Le, hir.Gt, hir.Ge:
		return g.compare(expr, left, right)
	}
	if expr.Op == hir.BitAnd || expr.Op == hir.BitOr || expr.Op == hir.BitXor || expr.Op == hir.Shl || expr.Op == hir.Shr {
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		t, ok := expr.Type.(types.Int)
		if !ok {
			return value{}, fmt.Errorf("bitwise operator %s requires integer result", expr.Op)
		}
		switch expr.Op {
		case hir.BitAnd:
			return g.builder.And(l, r, "").Dyn(), nil
		case hir.BitOr:
			return g.builder.Or(l, r, "").Dyn(), nil
		case hir.BitXor:
			return g.builder.Xor(l, r, "").Dyn(), nil
		case hir.Shl, hir.Shr:
			result, err := g.shift(t, expr.Op, l, r)
			if err != nil {
				return value{}, err
			}
			return result.Dyn(), nil
		}
	}
	switch t := expr.Type.(type) {
	case types.Float:
		l, err := g.asFloat(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asFloat(right)
		if err != nil {
			return value{}, err
		}
		switch expr.Op {
		case hir.Add:
			return g.builder.FAdd(l, r, "").Dyn(), nil
		case hir.Sub:
			return g.builder.FSub(l, r, "").Dyn(), nil
		case hir.Mul:
			return g.builder.FMul(l, r, "").Dyn(), nil
		case hir.Div:
			return g.builder.FDiv(l, r, "").Dyn(), nil
		case hir.Rem:
			return g.builder.FRem(l, r, "").Dyn(), nil
		}
	case types.Int:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		result, err := g.intBinary(expr, t, l, r)
		if err != nil {
			return value{}, err
		}
		return result.Dyn(), nil
	}
	return value{}, fmt.Errorf("operator %s is not implemented for %s", expr.Op, expr.Type)
}

func (g *functionGenerator) cast(expr *hir.CastExpr, operand value) (value, error) {
	srcBase := types.Underlying(expr.Source)
	dstBase := types.Underlying(expr.Type)
	if types.Equal(srcBase, dstBase) {
		return operand, nil
	}
	switch src := srcBase.(type) {
	case types.Int:
		switch dst := dstBase.(type) {
		case types.Int:
			v, err := g.asInt(operand)
			if err != nil {
				return value{}, err
			}
			if dst.Bits == src.Bits {
				return v.Dyn(), nil
			}
			targetInt := g.ctx.Int(dst.Bits)
			if dst.Bits < src.Bits {
				return g.builder.Trunc(v, targetInt, "").Dyn(), nil
			}
			if src.Signed {
				return g.builder.SExt(v, targetInt, "").Dyn(), nil
			}
			return g.builder.ZExt(v, targetInt, "").Dyn(), nil
		case types.Float:
			v, err := g.asInt(operand)
			if err != nil {
				return value{}, err
			}
			targetFloat := floatLLVMType(g.ctx, dst)
			if src.Signed {
				return g.builder.SIToFP(v, targetFloat, "").Dyn(), nil
			}
			return g.builder.UIToFP(v, targetFloat, "").Dyn(), nil
		}
	case types.Float:
		switch dst := dstBase.(type) {
		case types.Float:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			if dst.Bits == src.Bits {
				return v.Dyn(), nil
			}
			targetFloat := floatLLVMType(g.ctx, dst)
			if dst.Bits < src.Bits {
				return g.builder.FPTrunc(v, targetFloat, "").Dyn(), nil
			}
			return g.builder.FPExt(v, targetFloat, "").Dyn(), nil
		case types.Int:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			srcFloat := floatLLVMType(g.ctx, src)
			lower := -math.Ldexp(1, int(dst.Bits-1)) - 1
			if dst.Signed && dst.Bits == 64 {
				lower = -math.Ldexp(1, 63)
			}
			upper := math.Ldexp(1, int(dst.Bits)-1)
			if !dst.Signed {
				lower = -1
				upper = math.Ldexp(1, int(dst.Bits))
			}
			lowerConst := g.ctx.ConstFloat(srcFloat, lower).Value
			upperConst := g.ctx.ConstFloat(srcFloat, upper).Value
			lowerOK := g.builder.FCmp(llvm.FloatOGT, v, lowerConst, "")
			upperOK := g.builder.FCmp(llvm.FloatOLT, v, upperConst, "")
			valid := g.builder.And(lowerOK, upperOK, "")
			invalid := g.builder.Xor(valid, g.ctx.ConstBool(true), "")
			if err := g.branchOnTrap(invalid); err != nil {
				return value{}, err
			}
			targetInt := g.ctx.Int(dst.Bits)
			if dst.Signed {
				return g.builder.FPToSI(v, targetInt, "").Dyn(), nil
			}
			return g.builder.FPToUI(v, targetInt, "").Dyn(), nil
		}
	}
	return value{}, fmt.Errorf("unsupported cast from %s to %s", expr.Source, expr.Type)
}

func (g *functionGenerator) intBinary(expr *hir.BinaryExpr, t types.Int, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	switch expr.Op {
	case hir.Add:
		result := g.builder.Add(left, right, "")
		var overflow llvm.Value[llvm.IntT]
		if t.Signed {
			overflow = g.signedAddOverflow(t, left, right, result)
		} else {
			overflow = g.builder.ICmp(llvm.IntULT, result, left, "")
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return valueInt{}, err
		}
		return result, nil
	case hir.Sub:
		result := g.builder.Sub(left, right, "")
		var overflow llvm.Value[llvm.IntT]
		if t.Signed {
			overflow = g.signedSubOverflow(t, left, right, result)
		} else {
			overflow = g.builder.ICmp(llvm.IntULT, left, right, "")
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return valueInt{}, err
		}
		return result, nil
	case hir.Mul:
		result, overflow, err := g.mulWithOverflow(t, left, right)
		if err != nil {
			return valueInt{}, err
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return valueInt{}, err
		}
		return result, nil
	case hir.Div, hir.Rem:
		return g.divRem(expr, t, left, right)
	default:
		return valueInt{}, fmt.Errorf("unsupported integer operator %s", expr.Op)
	}
}

func (g *functionGenerator) compare(expr *hir.BinaryExpr, left, right value) (value, error) {
	switch t := expr.OperandType.(type) {
	case types.Int:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		pred := intComparePredicate(expr.Op, t.Signed)
		return g.builder.ICmp(pred, l, r, "").Dyn(), nil
	case types.Bool:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		pred := intComparePredicate(expr.Op, false)
		return g.builder.ICmp(pred, l, r, "").Dyn(), nil
	case types.Float:
		l, err := g.asFloat(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asFloat(right)
		if err != nil {
			return value{}, err
		}
		pred, err := floatComparePredicate(expr.Op)
		if err != nil {
			return value{}, err
		}
		return g.builder.FCmp(pred, l, r, "").Dyn(), nil
	default:
		return value{}, fmt.Errorf("comparison %s is not implemented for %s", expr.Op, expr.OperandType)
	}
}

func intComparePredicate(op hir.BinaryOp, signed bool) llvm.IntPred {
	switch op {
	case hir.Eq:
		return llvm.IntEQ
	case hir.Ne:
		return llvm.IntNE
	case hir.Lt:
		if signed {
			return llvm.IntSLT
		}
		return llvm.IntULT
	case hir.Le:
		if signed {
			return llvm.IntSLE
		}
		return llvm.IntULE
	case hir.Gt:
		if signed {
			return llvm.IntSGT
		}
		return llvm.IntUGT
	case hir.Ge:
		if signed {
			return llvm.IntSGE
		}
		return llvm.IntUGE
	default:
		panic("not a comparison operator")
	}
}

func floatComparePredicate(op hir.BinaryOp) (llvm.FloatPred, error) {
	switch op {
	case hir.Eq:
		return llvm.FloatOEQ, nil
	case hir.Ne:
		return llvm.FloatUNE, nil
	case hir.Lt:
		return llvm.FloatOLT, nil
	case hir.Le:
		return llvm.FloatOLE, nil
	case hir.Gt:
		return llvm.FloatOGT, nil
	case hir.Ge:
		return llvm.FloatOGE, nil
	default:
		return 0, fmt.Errorf("unsupported float comparison %s", op)
	}
}

func (g *functionGenerator) unary(expr *hir.UnaryExpr, operand value) (value, error) {
	switch expr.Op {
	case hir.Pos:
		return operand, nil
	case hir.Not:
		v, err := g.asInt(operand)
		if err != nil {
			return value{}, err
		}
		return g.builder.Xor(v, g.ctx.ConstBool(true), "").Dyn(), nil
	case hir.Neg:
		switch expr.Type.(type) {
		case types.Float:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			return g.builder.FNeg(v, "").Dyn(), nil
		case types.Int:
			t := expr.Type.(types.Int)
			v, err := g.asInt(operand)
			if err != nil {
				return value{}, err
			}
			result := g.builder.Neg(v, "")
			var overflow llvm.Value[llvm.IntT]
			if t.Signed {
				overflow = g.builder.ICmp(llvm.IntEQ, v, g.intConst(t, uint64(1)<<(t.Bits-1)), "")
			} else {
				overflow = g.builder.ICmp(llvm.IntNE, v, g.intConst(t, 0), "")
			}
			if err := g.branchOnTrap(overflow); err != nil {
				return value{}, err
			}
			return result.Dyn(), nil
		}
	}
	return value{}, fmt.Errorf("unsupported unary operator %s on %s", expr.Op, expr.Type)
}
