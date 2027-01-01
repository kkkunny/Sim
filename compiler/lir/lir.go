// Package lir 定义目标无关、已具体化的低层执行 IR：
// 基本块 + 扁平局部量/place + 显式控制流与显式 drop/closure 操作。
package lir

import (
	"fmt"
	"sync"

	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

type LocalID uint32
type BlockID uint32

type Local struct {
	ID   LocalID
	Name string
	Type types.Type
}

type Function struct {
	Symbol       symbol.Key
	Name         string
	DisplayName  string
	Pos          reader.Position
	HasEnv       bool
	External     bool
	ImportSymbol string
	ExportSymbol string
	Params       []LocalID
	Result       types.Type
	Locals       []Local
	Blocks       []*Block
}

func (f *Function) LocalType(id LocalID) types.Type {
	if f == nil || int(id) < 0 || int(id) >= len(f.Locals) {
		return nil
	}
	return f.Locals[id].Type
}

func (f *Function) ResultType() types.Type {
	if f == nil || f.Result == nil {
		return types.UnitType
	}
	return f.Result
}

type Package struct {
	Path      string
	Functions []*Function
	Globals   []*Global
}

type Program struct {
	Types    *types.Context
	Packages []*Package
	Main     *Function

	// DropGlues 按类型键登记可供后端 ABI 适配层调用的析构胶水函数。
	DropGlues map[string]symbol.Key

	// DropTypes 记录 lowering 判定需要析构清理的类型键，用于后端在 DropGlues
	// 缺少对应条目时报告内部错误，而不是静默跳过清理。
	DropTypes map[string]bool

	globalIndexMu sync.RWMutex
	globalIndex   map[symbol.Key]*Global

	// 记录最近一次完整验证成功时的语义指纹以及每个函数/全局的类型摘要，
	// 供代码生成准备阶段复用验证结果而不重复哈希；所有访问均由 verifiedMu 保护。
	verifiedMu                     sync.RWMutex
	verifiedFingerprint            uint64
	verifiedFunctionFingerprints   map[*Function]uint64
	verifiedGlobalTypeFingerprints map[*Global]uint64
	verified                       bool
}

// DropGlue 返回类型对应的显式析构胶水函数符号。
func (p *Program) DropGlue(t types.Type) (symbol.Key, bool) {
	if p == nil || t == nil || p.DropGlues == nil {
		return symbol.Key{}, false
	}
	key, ok := p.DropGlues[types.Key(t)]
	return key, ok
}

// RequiresDrop 报告 lowering 是否判定该类型需要析构清理。
func (p *Program) RequiresDrop(t types.Type) bool {
	if p == nil || t == nil || p.DropTypes == nil {
		return false
	}
	return p.DropTypes[types.Key(t)]
}

func (p *Program) Functions() []*Function {
	if p == nil {
		return nil
	}
	var result []*Function
	for _, pkg := range p.Packages {
		if pkg == nil {
			continue
		}
		for _, fn := range pkg.Functions {
			if fn != nil {
				result = append(result, fn)
			}
		}
	}
	return result
}

// InvalidateGlobalIndex 清除全局变量查找索引；修改 Packages/Globals 后调用。
func (p *Program) InvalidateGlobalIndex() {
	if p != nil {
		p.globalIndexMu.Lock()
		p.globalIndex = nil
		p.globalIndexMu.Unlock()
	}
}

func (p *Program) Global(key symbol.Key) (*Global, bool) {
	if p == nil {
		return nil, false
	}
	p.globalIndexMu.RLock()
	index := p.globalIndex
	if index != nil {
		g, ok := index[key]
		p.globalIndexMu.RUnlock()
		return g, ok
	}
	p.globalIndexMu.RUnlock()

	index = make(map[symbol.Key]*Global)
	for _, pkg := range p.Packages {
		if pkg == nil {
			continue
		}
		for _, g := range pkg.Globals {
			if g != nil {
				index[g.Symbol] = g
			}
		}
	}
	p.globalIndexMu.Lock()
	if p.globalIndex == nil {
		p.globalIndex = index
	}
	index = p.globalIndex
	p.globalIndexMu.Unlock()
	g, ok := index[key]
	return g, ok
}

type Global struct {
	Symbol       symbol.Key
	Name         string
	Type         types.Type
	Mutable      bool
	External     bool
	ImportSymbol string
	HasInit      bool
	Init         ConstValue
	Pos          reader.Position
}

type Block struct {
	ID    BlockID
	Name  string
	Insts []Inst
	Term  Terminator
}

type Place struct {
	IsGlobal bool
	Local    LocalID
	Global   symbol.Key
	Projs    []Projection
}

func LocalPlace(id LocalID) Place {
	return Place{Local: id}
}

func GlobalPlace(key symbol.Key) Place {
	return Place{IsGlobal: true, Global: key}
}

func (p Place) With(proj Projection) Place {
	out := p
	out.Projs = append(append([]Projection(nil), p.Projs...), proj)
	return out
}

type ProjectionKind uint8

const (
	ProjDeref ProjectionKind = iota + 1
	ProjField
	ProjTuple
	ProjArrayConst
	ProjArrayDynamic
	ProjVariantPayload
	ProjEnumTag
	ProjFnCode
	ProjFnEnv
)

type Projection struct {
	Kind       ProjectionKind
	Index      uint64
	IndexLocal LocalID // 仅 ProjArrayDynamic 使用
}

// PlaceType 计算 place 的最终类型。它只依赖具体类型结构，不依赖目标布局。
func (p *Program) PlaceType(fn *Function, place Place) (types.Type, error) {
	var cur types.Type
	if place.IsGlobal {
		g, ok := p.Global(place.Global)
		if !ok {
			return nil, fmt.Errorf("unknown global %s", place.Global)
		}
		cur = g.Type
	} else {
		cur = fn.LocalType(place.Local)
		if cur == nil {
			return nil, fmt.Errorf("unknown local %d", place.Local)
		}
	}
	for _, proj := range place.Projs {
		next, err := projectType(p.Types, cur, proj)
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

func projectType(tctx *types.Context, cur types.Type, proj Projection) (types.Type, error) {
	switch proj.Kind {
	case ProjDeref:
		switch t := cur.(type) {
		case *types.Ref:
			if t.Elem == nil {
				return nil, fmt.Errorf("deref reference without element type")
			}
			return t.Elem, nil
		case *types.Ptr:
			if t.Elem == nil {
				return nil, fmt.Errorf("deref untyped pointer")
			}
			return t.Elem, nil
		default:
			return nil, fmt.Errorf("deref non-pointer type %s", cur)
		}
	case ProjField:
		_, st, ok := types.AsStruct(cur)
		if !ok {
			return nil, fmt.Errorf("field projection on non-struct type %s", cur)
		}
		if proj.Index >= uint64(len(st.Fields)) {
			return nil, fmt.Errorf("field index %d out of range for %s", proj.Index, cur)
		}
		return st.Fields[proj.Index].Type, nil
	case ProjTuple:
		t, ok := cur.(*types.Tuple)
		if !ok {
			return nil, fmt.Errorf("tuple projection on non-tuple type %s", cur)
		}
		if proj.Index >= uint64(len(t.Elems)) {
			return nil, fmt.Errorf("tuple index %d out of range for %s", proj.Index, cur)
		}
		return t.Elems[proj.Index], nil
	case ProjArrayConst, ProjArrayDynamic:
		arr, ok := types.Underlying(cur).(*types.Array)
		if !ok {
			return nil, fmt.Errorf("array projection on non-array type %s", cur)
		}
		if proj.Kind == ProjArrayConst && proj.Index >= arr.Length {
			return nil, fmt.Errorf("array index %d out of range for %s", proj.Index, cur)
		}
		return arr.Elem, nil
	case ProjVariantPayload:
		_, en, ok := types.AsEnum(cur)
		if !ok {
			return nil, fmt.Errorf("variant payload projection on non-enum type %s", cur)
		}
		if proj.Index >= uint64(len(en.Variants)) {
			return nil, fmt.Errorf("variant index %d out of range for %s", proj.Index, cur)
		}
		payload := en.Variants[proj.Index].Type
		if payload == nil {
			return nil, fmt.Errorf("variant %d of %s has no payload", proj.Index, cur)
		}
		return payload, nil
	case ProjEnumTag:
		_, en, ok := types.AsEnum(cur)
		if !ok {
			return nil, fmt.Errorf("enum tag projection on non-enum type %s", cur)
		}
		return types.Int{Bits: en.TagBits, Signed: false}, nil
	case ProjFnCode, ProjFnEnv:
		if _, ok := types.Underlying(cur).(*types.Function); !ok {
			return nil, fmt.Errorf("function projection on non-function type %s", cur)
		}
		return &types.Ptr{}, nil
	default:
		return nil, fmt.Errorf("unknown projection kind %d", proj.Kind)
	}
}
