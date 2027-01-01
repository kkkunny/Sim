package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type functionGenerator struct {
	ctx           *llvm.Context
	builder       *ir.Builder
	module        *ir.Module
	fn            ir.Function
	fnLIR         *lir.Function
	shared        *sharedCodegen
	resultType    types.Type
	trapIntrinsic ir.Intrinsic
	slots         map[lir.LocalID]ir.Alloca
	abiPlan       *abiCallPlan
	sretPtr       llvm.Value[llvm.PtrT]

	trapBlock    ir.Block
	hasTrapBlock bool
	blocks       map[lir.BlockID]ir.Block
	layout       *llvm.DataLayout
}

func functionResult(fn *lir.Function) types.Type {
	if fn == nil || fn.Result == nil {
		return types.UnitType
	}
	return fn.Result
}

func floatLLVMType(ctx *llvm.Context, t types.Float) llvm.FloatType {
	if t.Bits == 32 {
		return ctx.Float(llvm.FloatSingle)
	}
	return ctx.Float(llvm.FloatDouble)
}

type valueInt = llvm.Value[llvm.IntT]

type enumLLVMInfo struct {
	llvmType     llvm.AnyType
	hasUnion     bool
	payloadIndex uint32
	unionElem    llvm.IntType
	unionCount   uint64
}

// typeMapper 在单个模块的代码生成过程中把 Sim 类型映射为 LLVM 类型，并按类型
// 节点身份缓存结果。共享类型 DAG（如嵌套重复元组）因此只构造一次 LLVM 类型，
// 不会沿每条路径指数级重建；active 集合同时拒绝按值递归的非法类型图。
type typeMapper struct {
	ctx         *llvm.Context
	layout      *llvm.DataLayout
	tctx        *types.Context
	types       map[types.Type]llvm.AnyType
	enums       map[*types.Enum]enumLLVMInfo
	active      map[types.Type]bool
	activeEnums map[*types.Enum]bool
	sizeCache   map[types.Type]int
	sizeActive  map[types.Type]bool
	namedCount  int
}

const maxLiteralLLVMTypeNodes = 16

func newTypeMapper(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context) *typeMapper {
	return &typeMapper{
		ctx:         ctx,
		layout:      layout,
		tctx:        tctx,
		types:       make(map[types.Type]llvm.AnyType),
		enums:       make(map[*types.Enum]enumLLVMInfo),
		active:      make(map[types.Type]bool),
		activeEnums: make(map[*types.Enum]bool),
		sizeCache:   make(map[types.Type]int),
		sizeActive:  make(map[types.Type]bool),
	}
}

func (m *typeMapper) typeNodeSize(t types.Type) int {
	if t == nil {
		return 1
	}
	if size, ok := m.sizeCache[t]; ok {
		return size
	}
	if m.sizeActive[t] {
		return maxLiteralLLVMTypeNodes + 1
	}
	m.sizeActive[t] = true
	size := 1
	add := func(child types.Type) {
		if size > maxLiteralLLVMTypeNodes {
			return
		}
		size += m.typeNodeSize(child)
		if size > maxLiteralLLVMTypeNodes {
			size = maxLiteralLLVMTypeNodes + 1
		}
	}
	switch t := t.(type) {
	case *types.Tuple:
		if t != nil {
			for _, elem := range t.Elems {
				add(elem)
			}
		}
	case *types.Struct:
		if t != nil {
			for _, field := range t.Fields {
				add(field.Type)
			}
		}
	case *types.Array:
		if t != nil {
			add(t.Elem)
		}
	case *types.Nominal:
		if t != nil && t.Underlying != nil && !m.tctx.IsOpaque(t) {
			add(t.Underlying)
		}
	case *types.Enum:
		// 多 variant 枚举的 LLVM 表示只有 tag 与字节 union，单 variant 直接复用
		// payload 类型（其聚合子类型在 typeOf 中单独命名），因此枚举本身视为叶节点。
	default:
	}
	delete(m.sizeActive, t)
	m.sizeCache[t] = size
	return size
}

func (m *typeMapper) shouldNameType(t types.Type) bool {
	switch t.(type) {
	case *types.Tuple, *types.Struct:
		return m.typeNodeSize(t) > maxLiteralLLVMTypeNodes
	default:
		return false
	}
}

func (m *typeMapper) namedStruct(t types.Type, elems []llvm.AnyType) llvm.AnyType {
	name := fmt.Sprintf("_sim_ty_%d", m.namedCount)
	m.namedCount++
	named := m.ctx.NamedStruct(name)
	named.SetBody(elems, false)
	return named
}

func (m *typeMapper) enumInfo(e *types.Enum) (enumLLVMInfo, error) {
	if e == nil {
		return enumLLVMInfo{}, fmt.Errorf("missing enum type")
	}
	if info, ok := m.enums[e]; ok {
		return info, nil
	}
	if m.activeEnums[e] {
		return enumLLVMInfo{}, fmt.Errorf("recursive value type %s", e)
	}
	m.activeEnums[e] = true
	defer delete(m.activeEnums, e)
	info, err := m.computeEnumInfo(e)
	if err != nil {
		return enumLLVMInfo{}, err
	}
	m.enums[e] = info
	return info, nil
}

func (m *typeMapper) computeEnumInfo(e *types.Enum) (enumLLVMInfo, error) {
	switch len(e.Variants) {
	case 0:
		return enumLLVMInfo{llvmType: m.ctx.Struct([]llvm.AnyType{}, false)}, nil
	case 1:
		if e.Variants[0].Type == nil {
			return enumLLVMInfo{llvmType: m.ctx.Struct([]llvm.AnyType{}, false)}, nil
		}
		payloadType, err := m.typeOf(e.Variants[0].Type)
		if err != nil {
			return enumLLVMInfo{}, fmt.Errorf("enum payload %s: %w", e.Variants[0].Name, err)
		}
		return enumLLVMInfo{llvmType: payloadType}, nil
	}
	tagType := m.ctx.Int(e.TagBits)
	fields := []llvm.AnyType{tagType}
	var maxSize uint64
	maxAlign := uint32(1)
	for _, variant := range e.Variants {
		if variant.Type == nil {
			continue
		}
		payloadType, err := m.typeOf(variant.Type)
		if err != nil {
			return enumLLVMInfo{}, fmt.Errorf("enum payload %s: %w", variant.Name, err)
		}
		size := m.layout.StoreSizeOfType(payloadType)
		align := m.layout.ABIAlignOfType(payloadType)
		if align == 0 {
			align = 1
		}
		if size > maxSize {
			maxSize = size
		}
		if align > maxAlign {
			maxAlign = align
		}
	}
	info := enumLLVMInfo{payloadIndex: 1}
	if maxSize > 0 {
		elemType := m.ctx.Int(maxAlign * 8)
		count := (maxSize + uint64(maxAlign) - 1) / uint64(maxAlign)
		fields = append(fields, m.ctx.Array(elemType, count))
		info.hasUnion = true
		info.unionElem = elemType
		info.unionCount = count
	}
	info.llvmType = m.ctx.Struct(fields, false)
	return info, nil
}

func (m *typeMapper) typeOf(t types.Type) (llvm.AnyType, error) {
	if t == nil {
		return nil, fmt.Errorf("unsupported value type <nil>")
	}
	if v, ok := m.types[t]; ok {
		return v, nil
	}
	if m.active[t] {
		return nil, fmt.Errorf("recursive value type %s", t)
	}
	m.active[t] = true
	defer delete(m.active, t)
	var result llvm.AnyType
	switch t := t.(type) {
	case types.Bool:
		result = m.ctx.Int(1)
	case types.Int:
		result = m.ctx.Int(t.Bits)
	case types.Float:
		result = floatLLVMType(m.ctx, t)
	case types.Str:
		result = m.ctx.Struct([]llvm.AnyType{m.ctx.Ptr(0), m.ctx.Int(64), m.ctx.Int(8)}, false)
	case *types.Tuple:
		elems := make([]llvm.AnyType, len(t.Elems))
		for i, elem := range t.Elems {
			elemType, err := m.typeOf(elem)
			if err != nil {
				return nil, err
			}
			elems[i] = elemType
		}
		if m.shouldNameType(t) {
			result = m.namedStruct(t, elems)
		} else {
			result = m.ctx.Struct(elems, false)
		}
	case *types.Array:
		elem, err := m.typeOf(t.Elem)
		if err != nil {
			return nil, err
		}
		result = m.ctx.Array(elem, t.Length)
	case *types.Struct:
		fields := make([]llvm.AnyType, len(t.Fields))
		for i, field := range t.Fields {
			fieldType, err := m.typeOf(field.Type)
			if err != nil {
				return nil, fmt.Errorf("struct field %s: %w", field.Name, err)
			}
			fields[i] = fieldType
		}
		if m.shouldNameType(t) {
			result = m.namedStruct(t, fields)
		} else {
			result = m.ctx.Struct(fields, false)
		}
	case *types.Enum:
		info, err := m.enumInfo(t)
		if err != nil {
			return nil, err
		}
		result = info.llvmType
	case *types.Ref:
		result = m.ctx.Ptr(0)
	case *types.Ptr:
		result = m.ctx.Ptr(0)
	case *types.Function:
		result = m.ctx.Struct([]llvm.AnyType{m.ctx.Ptr(0), m.ctx.Ptr(0)}, false)
	case *types.Nominal:
		if m.tctx.IsOpaque(t) {
			result = m.ctx.Ptr(0)
		} else {
			inner, err := m.typeOf(t.Underlying)
			if err != nil {
				return nil, err
			}
			result = inner
		}
	case types.Unit, types.Never:
		result = m.ctx.Void()
	default:
		return nil, fmt.Errorf("unsupported value type %s", t)
	}
	m.types[t] = result
	return result, nil
}

func (m *typeMapper) typesOf(ts []types.Type) ([]llvm.AnyType, error) {
	result := make([]llvm.AnyType, len(ts))
	for i, t := range ts {
		v, err := m.typeOf(t)
		if err != nil {
			return nil, err
		}
		result[i] = v
	}
	return result, nil
}
