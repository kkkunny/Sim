package analyze

import (
	"math"

	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func integerLiteralValue(tok token.Token, target types.Int) (uint64, bool) {
	if tok.Lit.IntOverflow || !intValueFits(tok.Lit.Int, target) {
		return 0, false
	}
	return tok.Lit.Int, true
}

// negativeIntegerLiteralValue 处理直接加负号的整数字面量，允许有符号类型的最小负数，
// 返回按目标位宽截断后的二补码表示。
func negativeIntegerLiteralValue(tok token.Token, target types.Int) (uint64, bool) {
	if tok.Lit.IntOverflow {
		return 0, false
	}
	magnitude := tok.Lit.Int
	if magnitude == 0 {
		return 0, true
	}
	if !target.Signed {
		return 0, false
	}
	var maxMagnitude uint64
	if target.Bits == 64 {
		maxMagnitude = uint64(1) << 63
	} else {
		maxMagnitude = uint64(1) << (target.Bits - 1)
	}
	if magnitude > maxMagnitude {
		return 0, false
	}
	return ^magnitude + 1, true
}

func floatLiteralValue(tok token.Token, target types.Float) (float64, bool) {
	if target.Bits == 32 {
		return float64(tok.Lit.Float32), !tok.Lit.Float32Overflow
	}
	return tok.Lit.Float64, !tok.Lit.Float64Overflow
}

func intValueFits(value uint64, target types.Int) bool {
	if target.Signed {
		var maxValue uint64
		if target.Bits == 64 {
			maxValue = math.MaxInt64
		} else {
			maxValue = (uint64(1) << (target.Bits - 1)) - 1
		}
		return value <= maxValue
	}
	if target.Bits < 64 {
		return value <= (uint64(1)<<target.Bits)-1
	}
	return true
}
