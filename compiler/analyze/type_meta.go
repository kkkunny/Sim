package analyze

import (
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

func (a *Analyzer) fieldPos(st *types.Struct, idx int) reader.Position {
	if st == nil {
		return reader.Position{}
	}
	positions := a.structFieldPos[st]
	if idx < 0 || idx >= len(positions) {
		return reader.Position{}
	}
	return positions[idx]
}

func (a *Analyzer) fieldPosOf(t types.Type, idx int) reader.Position {
	_, st, ok := types.AsStruct(t)
	if !ok {
		return reader.Position{}
	}
	return a.fieldPos(st, idx)
}

func (a *Analyzer) variantPos(en *types.Enum, idx int) reader.Position {
	if en == nil {
		return reader.Position{}
	}
	positions := a.enumVariantPos[en]
	if idx < 0 || idx >= len(positions) {
		return reader.Position{}
	}
	return positions[idx]
}
