package codegen

import (
	"fmt"
	"math"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) binaryOp(op lir.BinaryOp, operandType, resultType types.Type, left, right value) (value, error) {
	switch op {
	case lir.Eq, lir.Ne, lir.Lt, lir.Le, lir.Gt, lir.Ge:
		return g.compare(op, operandType, left, right)
	}
	if op == lir.BitAnd || op == lir.BitOr || op == lir.BitXor || op == lir.Shl || op == lir.Shr {
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		t, ok := resultType.(types.Int)
		if !ok {
			return value{}, fmt.Errorf("bitwise operator requires integer result, found %s", resultType)
		}
		switch op {
		case lir.BitAnd:
			return g.builder.And(l, r, "").Dyn(), nil
		case lir.BitOr:
			return g.builder.Or(l, r, "").Dyn(), nil
		case lir.BitXor:
			return g.builder.Xor(l, r, "").Dyn(), nil
		case lir.Shl, lir.Shr:
			result, err := g.shift(t, op, l, r)
			if err != nil {
				return value{}, err
			}
			return result.Dyn(), nil
		}
	}
	switch t := resultType.(type) {
	case types.Float:
		l, err := g.asFloat(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asFloat(right)
		if err != nil {
			return value{}, err
		}
		switch op {
		case lir.Add:
			return g.builder.FAdd(l, r, "").Dyn(), nil
		case lir.Sub:
			return g.builder.FSub(l, r, "").Dyn(), nil
		case lir.Mul:
			return g.builder.FMul(l, r, "").Dyn(), nil
		case lir.Div:
			return g.builder.FDiv(l, r, "").Dyn(), nil
		case lir.Rem:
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
		result, err := g.intBinary(op, t, l, r)
		if err != nil {
			return value{}, err
		}
		return result.Dyn(), nil
	}
	return value{}, fmt.Errorf("operator is not implemented for %s", resultType)
}

func (g *functionGenerator) castValue(sourceType, targetType types.Type, operand value) (value, error) {
	if isPointerLikeType(sourceType) && isPointerLikeType(targetType) {
		return operand, nil
	}
	srcBase := types.Underlying(sourceType)
	dstBase := types.Underlying(targetType)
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
			var lowerOK, upperOK llvm.Value[llvm.IntT]
			if dst.Signed {
				// 有效区间为 x > -2^(B-1)-1 且 x < 2^(B-1)。
				// 下界阈值需要 B 位有效精度：若源浮点可精确表示，使用严格大于；
				// 否则它舍入为可表示的下界 -2^(B-1)，应改为大于等于。
				threshold := -math.Ldexp(1, int(dst.Bits-1)) - 1
				mantissaBits := 53
				if src.Bits == 32 {
					mantissaBits = 24
				}
				if int(dst.Bits) <= mantissaBits {
					lowerConst := g.ctx.ConstFloat(srcFloat, threshold).Value
					lowerOK = g.builder.FCmp(llvm.FloatOGT, v, lowerConst, "")
				} else {
					minConst := g.ctx.ConstFloat(srcFloat, -math.Ldexp(1, int(dst.Bits-1))).Value
					lowerOK = g.builder.FCmp(llvm.FloatOGE, v, minConst, "")
				}
				upperConst := g.ctx.ConstFloat(srcFloat, math.Ldexp(1, int(dst.Bits-1))).Value
				upperOK = g.builder.FCmp(llvm.FloatOLT, v, upperConst, "")
			} else {
				lowerConst := g.ctx.ConstFloat(srcFloat, -1).Value
				lowerOK = g.builder.FCmp(llvm.FloatOGT, v, lowerConst, "")
				upperConst := g.ctx.ConstFloat(srcFloat, math.Ldexp(1, int(dst.Bits))).Value
				upperOK = g.builder.FCmp(llvm.FloatOLT, v, upperConst, "")
			}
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
	return value{}, fmt.Errorf("unsupported cast from %s to %s", sourceType, targetType)
}

func isPointerLikeType(t types.Type) bool {
	switch t.(type) {
	case *types.Ref, *types.Ptr:
		return true
	default:
		return false
	}
}

func (g *functionGenerator) intBinary(op lir.BinaryOp, t types.Int, left, right llvm.Value[llvm.IntT]) (llvm.Value[llvm.IntT], error) {
	switch op {
	case lir.Add:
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
	case lir.Sub:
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
	case lir.Mul:
		result, overflow, err := g.mulWithOverflow(t, left, right)
		if err != nil {
			return valueInt{}, err
		}
		if err := g.branchOnTrap(overflow); err != nil {
			return valueInt{}, err
		}
		return result, nil
	case lir.Div, lir.Rem:
		return g.divRem(op, t, left, right)
	default:
		return valueInt{}, fmt.Errorf("unsupported integer operator %d", op)
	}
}

func (g *functionGenerator) compare(op lir.BinaryOp, operandType types.Type, left, right value) (value, error) {
	switch t := operandType.(type) {
	case types.Int:
		l, err := g.asInt(left)
		if err != nil {
			return value{}, err
		}
		r, err := g.asInt(right)
		if err != nil {
			return value{}, err
		}
		pred := intComparePredicate(op, t.Signed)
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
		pred := intComparePredicate(op, false)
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
		pred, err := floatComparePredicate(op)
		if err != nil {
			return value{}, err
		}
		return g.builder.FCmp(pred, l, r, "").Dyn(), nil
	default:
		return value{}, fmt.Errorf("comparison is not implemented for %s", operandType)
	}
}

func intComparePredicate(op lir.BinaryOp, signed bool) llvm.IntPred {
	switch op {
	case lir.Eq:
		return llvm.IntEQ
	case lir.Ne:
		return llvm.IntNE
	case lir.Lt:
		if signed {
			return llvm.IntSLT
		}
		return llvm.IntULT
	case lir.Le:
		if signed {
			return llvm.IntSLE
		}
		return llvm.IntULE
	case lir.Gt:
		if signed {
			return llvm.IntSGT
		}
		return llvm.IntUGT
	case lir.Ge:
		if signed {
			return llvm.IntSGE
		}
		return llvm.IntUGE
	default:
		panic("not a comparison operator")
	}
}

func floatComparePredicate(op lir.BinaryOp) (llvm.FloatPred, error) {
	switch op {
	case lir.Eq:
		return llvm.FloatOEQ, nil
	case lir.Ne:
		return llvm.FloatUNE, nil
	case lir.Lt:
		return llvm.FloatOLT, nil
	case lir.Le:
		return llvm.FloatOLE, nil
	case lir.Gt:
		return llvm.FloatOGT, nil
	case lir.Ge:
		return llvm.FloatOGE, nil
	default:
		return 0, fmt.Errorf("unsupported float comparison")
	}
}

func (g *functionGenerator) unaryOp(op lir.UnaryOp, resultType types.Type, operand value) (value, error) {
	switch op {
	case lir.Pos:
		return operand, nil
	case lir.Not:
		v, err := g.asInt(operand)
		if err != nil {
			return value{}, err
		}
		return g.builder.Xor(v, g.ctx.ConstBool(true), "").Dyn(), nil
	case lir.IsNull:
		return g.builder.IsNull(operand, "").Dyn(), nil
	case lir.Neg:
		switch resultType.(type) {
		case types.Float:
			v, err := g.asFloat(operand)
			if err != nil {
				return value{}, err
			}
			return g.builder.FNeg(v, "").Dyn(), nil
		case types.Int:
			t := resultType.(types.Int)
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
	return value{}, fmt.Errorf("unsupported unary operator on %s", resultType)
}
