package analyze

import (
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

// typeMetaStore 保存程序级类型源码位置元数据，供所有包的 Analyzer 共享。
type typeMetaStore struct {
	structFieldPos map[*types.Struct][]reader.Position
	enumVariantPos map[*types.Enum][]reader.Position
}

func newTypeMetaStore() *typeMetaStore {
	return &typeMetaStore{
		structFieldPos: make(map[*types.Struct][]reader.Position),
		enumVariantPos: make(map[*types.Enum][]reader.Position),
	}
}

func (s *typeMetaStore) setFieldPos(st *types.Struct, positions []reader.Position) {
	if s == nil || st == nil {
		return
	}
	s.structFieldPos[st] = append([]reader.Position(nil), positions...)
}

func (s *typeMetaStore) setVariantPos(en *types.Enum, positions []reader.Position) {
	if s == nil || en == nil {
		return
	}
	s.enumVariantPos[en] = append([]reader.Position(nil), positions...)
}

func (a *Analyzer) fieldPos(st *types.Struct, idx int) reader.Position {
	if st == nil || a.typeMeta == nil {
		return reader.Position{}
	}
	positions := a.typeMeta.structFieldPos[st]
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
	if en == nil || a.typeMeta == nil {
		return reader.Position{}
	}
	positions := a.typeMeta.enumVariantPos[en]
	if idx < 0 || idx >= len(positions) {
		return reader.Position{}
	}
	return positions[idx]
}
