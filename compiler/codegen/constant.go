package codegen

import (
	"fmt"
	"math"

	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

// buildGlobalConstant 将递归的 LIR 常量值按类型构造为 LLVM 常量。
func buildGlobalConstant(m *typeMapper, typ types.Type, value lir.ConstValue) (llvm.AnyValue, error) {
	ctx := m.ctx
	if typ == nil {
		return nil, fmt.Errorf("constant has nil type")
	}
	base := types.Underlying(typ)
	switch value.Kind {
	case lir.ConstBool:
		if _, ok := base.(types.Bool); !ok {
			return nil, fmt.Errorf("bool initializer has non-bool type %s", typ)
		}
		var n uint64
		if value.Bool {
			n = 1
		}
		return ctx.ConstInt(ctx.Int(1), n).Dyn(), nil
	case lir.ConstInt:
		intType, ok := base.(types.Int)
		if !ok {
			return nil, fmt.Errorf("integer initializer has non-integer type %s", typ)
		}
		return ctx.ConstInt(ctx.Int(intType.Bits), value.Int).Dyn(), nil
	case lir.ConstFloat:
		floatType, ok := base.(types.Float)
		if !ok {
			return nil, fmt.Errorf("float initializer has non-float type %s", typ)
		}
		return ctx.ConstFloat(floatLLVMType(ctx, floatType), value.Float).Dyn(), nil
	case lir.ConstNull:
		return ctx.ConstNull(ctx.Ptr(0)).Dyn(), nil
	case lir.ConstZero:
		llvmType, err := m.typeOf(typ)
		if err != nil {
			return nil, err
		}
		return ctx.ConstZero(llvmType.DynType()).Dyn(), nil
	case lir.ConstStr:
		return nil, fmt.Errorf("string initializer is not supported for global type %s", typ)
	case lir.ConstArray:
		arr, ok := base.(*types.Array)
		if !ok {
			return nil, fmt.Errorf("array initializer has non-array type %s", typ)
		}
		if uint64(len(value.Elems)) != arr.Length {
			return nil, fmt.Errorf("array initializer has %d element(s), want %d for %s", len(value.Elems), arr.Length, typ)
		}
		arrayType, err := m.typeOf(typ)
		if err != nil {
			return nil, err
		}
		if len(value.Elems) == 0 {
			return ctx.ConstZero(arrayType.DynType()).Dyn(), nil
		}
		elemLLVM, err := m.typeOf(arr.Elem)
		if err != nil {
			return nil, err
		}
		elems := make([]llvm.AnyValue, len(value.Elems))
		for i, elem := range value.Elems {
			v, err := buildGlobalConstant(m, arr.Elem, elem)
			if err != nil {
				return nil, fmt.Errorf("array element %d: %w", i, err)
			}
			elems[i] = v
		}
		return ctx.ConstArray(elemLLVM, elems...).Dyn(), nil
	case lir.ConstTuple:
		tuple, ok := base.(*types.Tuple)
		if !ok {
			return nil, fmt.Errorf("tuple initializer has non-tuple type %s", typ)
		}
		if len(value.Elems) != len(tuple.Elems) {
			return nil, fmt.Errorf("tuple initializer has %d element(s), want %d for %s", len(value.Elems), len(tuple.Elems), typ)
		}
		elems := make([]llvm.AnyValue, len(value.Elems))
		for i, elem := range value.Elems {
			v, err := buildGlobalConstant(m, tuple.Elems[i], elem)
			if err != nil {
				return nil, fmt.Errorf("tuple element %d: %w", i, err)
			}
			elems[i] = v
		}
		return buildAggregateConstant(m, typ, elems)
	case lir.ConstStruct:
		st, ok := base.(*types.Struct)
		if !ok {
			return nil, fmt.Errorf("struct initializer has non-struct type %s", typ)
		}
		if len(value.Elems) != len(st.Fields) {
			return nil, fmt.Errorf("struct initializer has %d field(s), want %d for %s", len(value.Elems), len(st.Fields), typ)
		}
		fields := make([]llvm.AnyValue, len(value.Elems))
		for i, field := range value.Elems {
			v, err := buildGlobalConstant(m, st.Fields[i].Type, field)
			if err != nil {
				return nil, fmt.Errorf("struct field %s: %w", st.Fields[i].Name, err)
			}
			fields[i] = v
		}
		return buildAggregateConstant(m, typ, fields)
	case lir.ConstEnum:
		en, ok := base.(*types.Enum)
		if !ok {
			return nil, fmt.Errorf("enum initializer has non-enum type %s", typ)
		}
		return buildEnumConstant(m, en, typ, value)
	default:
		return nil, fmt.Errorf("unsupported global initializer kind %d", value.Kind)
	}
}

// buildAggregateConstant 按 typ 映射得到的 LLVM 结构体类型构造聚合常量：
// 大型元组/结构体会映射为命名结构体，其初始化器必须使用同一命名类型，
// 不能退化为字面量结构体常量。
func buildAggregateConstant(m *typeMapper, typ types.Type, elems []llvm.AnyValue) (llvm.AnyValue, error) {
	llvmType, err := m.typeOf(typ)
	if err != nil {
		return nil, err
	}
	st, ok := llvmType.(llvm.StructType)
	if !ok {
		return nil, fmt.Errorf("aggregate constant type %s maps to non-struct LLVM type", typ)
	}
	if st.Name() != "" {
		return m.ctx.ConstNamedStruct(st, elems...).Dyn(), nil
	}
	return m.ctx.ConstStruct(false, elems...).Dyn(), nil
}

func buildEnumConstant(m *typeMapper, en *types.Enum, typ types.Type, value lir.ConstValue) (llvm.AnyValue, error) {
	ctx := m.ctx
	layout := m.layout
	if len(en.Variants) == 0 {
		return nil, fmt.Errorf("cannot initialize empty enum %s", typ)
	}
	if value.VariantIndex < 0 || value.VariantIndex >= len(en.Variants) {
		return nil, fmt.Errorf("enum initializer variant index %d out of range for %s", value.VariantIndex, typ)
	}
	variant := en.Variants[value.VariantIndex]
	if variant.Type == nil && len(value.Elems) != 0 {
		return nil, fmt.Errorf("unit enum variant %s has unexpected payload", variant.Name)
	}
	if variant.Type != nil && len(value.Elems) != 1 {
		return nil, fmt.Errorf("enum variant %s requires one payload value", variant.Name)
	}
	info, err := m.enumInfo(en)
	if err != nil {
		return nil, err
	}
	if len(en.Variants) == 1 {
		if variant.Type == nil {
			return ctx.ConstZero(info.llvmType.DynType()).Dyn(), nil
		}
		return buildGlobalConstant(m, variant.Type, value.Elems[0])
	}
	tagType := ctx.Int(en.TagBits)
	tag := ctx.ConstInt(tagType, variant.Discriminant).Dyn()
	if !info.hasUnion {
		return ctx.ConstStruct(false, tag).Dyn(), nil
	}
	elemBytes := layout.StoreSizeOfType(info.unionElem)
	if elemBytes == 0 || elemBytes > 8 {
		return nil, fmt.Errorf("enum %s union element size %d is unsupported", typ, elemBytes)
	}
	unionBytes := info.unionCount * elemBytes
	payload := make([]byte, unionBytes)
	if variant.Type != nil {
		if err := writeConstBytes(m, variant.Type, value.Elems[0], payload, 0); err != nil {
			return nil, fmt.Errorf("enum %s payload: %w", typ, err)
		}
	}
	elems := make([]llvm.AnyValue, info.unionCount)
	for i := uint64(0); i < info.unionCount; i++ {
		var word uint64
		for j := uint64(0); j < elemBytes; j++ {
			word |= uint64(payload[i*elemBytes+j]) << (8 * j)
		}
		elems[i] = ctx.ConstInt(info.unionElem, word).Dyn()
	}
	unionValue := ctx.ConstArray(info.unionElem, elems...).Dyn()
	return ctx.ConstStruct(false, tag, unionValue).Dyn(), nil
}

// writeConstBytes 按目标数据布局把小端标量/聚合常量编码到 buf 的 off 偏移处。
// 当前唯一支持的 ABI 策略 x86-64 System V 为小端。
func writeConstBytes(m *typeMapper, typ types.Type, value lir.ConstValue, buf []byte, off uint64) error {
	layout := m.layout
	base := types.Underlying(typ)
	switch t := base.(type) {
	case types.Bool:
		if value.Kind != lir.ConstBool {
			return fmt.Errorf("expected bool value for %s", typ)
		}
		if off >= uint64(len(buf)) {
			return fmt.Errorf("value of %s at offset %d exceeds %d bytes", typ, off, len(buf))
		}
		if value.Bool {
			buf[off] = 1
		} else {
			buf[off] = 0
		}
		return nil
	case types.Int:
		if value.Kind != lir.ConstInt {
			return fmt.Errorf("expected integer value for %s", typ)
		}
		return writeUintBytes(value.Int, uint64((t.Bits+7)/8), buf, off, typ)
	case types.Float:
		if value.Kind != lir.ConstFloat {
			return fmt.Errorf("expected float value for %s", typ)
		}
		if t.Bits == 32 {
			return writeUintBytes(uint64(math.Float32bits(float32(value.Float))), 4, buf, off, typ)
		}
		return writeUintBytes(math.Float64bits(value.Float), 8, buf, off, typ)
	case *types.Array:
		if value.Kind != lir.ConstArray {
			return fmt.Errorf("expected array value for %s", typ)
		}
		if uint64(len(value.Elems)) != t.Length {
			return fmt.Errorf("array value has %d element(s), want %d for %s", len(value.Elems), t.Length, typ)
		}
		elemLLVM, err := m.typeOf(t.Elem)
		if err != nil {
			return err
		}
		stride := layout.ABISizeOfType(elemLLVM)
		for i, elem := range value.Elems {
			if err := writeConstBytes(m, t.Elem, elem, buf, off+uint64(i)*stride); err != nil {
				return fmt.Errorf("array element %d: %w", i, err)
			}
		}
		return nil
	case *types.Tuple:
		if value.Kind != lir.ConstTuple {
			return fmt.Errorf("expected tuple value for %s", typ)
		}
		if len(value.Elems) != len(t.Elems) {
			return fmt.Errorf("tuple value has %d element(s), want %d for %s", len(value.Elems), len(t.Elems), typ)
		}
		stLLVM, err := m.typeOf(typ)
		if err != nil {
			return err
		}
		for i, elem := range value.Elems {
			fieldOff := off + layout.OffsetOfElement(stLLVM, uint32(i))
			if err := writeConstBytes(m, t.Elems[i], elem, buf, fieldOff); err != nil {
				return fmt.Errorf("tuple element %d: %w", i, err)
			}
		}
		return nil
	case *types.Struct:
		if value.Kind != lir.ConstStruct {
			return fmt.Errorf("expected struct value for %s", typ)
		}
		if len(value.Elems) != len(t.Fields) {
			return fmt.Errorf("struct value has %d field(s), want %d for %s", len(value.Elems), len(t.Fields), typ)
		}
		stLLVM, err := m.typeOf(typ)
		if err != nil {
			return err
		}
		for i, field := range value.Elems {
			fieldOff := off + layout.OffsetOfElement(stLLVM, uint32(i))
			if err := writeConstBytes(m, t.Fields[i].Type, field, buf, fieldOff); err != nil {
				return fmt.Errorf("struct field %s: %w", t.Fields[i].Name, err)
			}
		}
		return nil
	case *types.Enum:
		if value.Kind != lir.ConstEnum {
			return fmt.Errorf("expected enum value for %s", typ)
		}
		if len(t.Variants) == 0 || value.VariantIndex < 0 || value.VariantIndex >= len(t.Variants) {
			return fmt.Errorf("invalid enum variant index %d for %s", value.VariantIndex, typ)
		}
		variant := t.Variants[value.VariantIndex]
		if variant.Type == nil {
			if len(value.Elems) != 0 {
				return fmt.Errorf("unit variant %s has payload", variant.Name)
			}
			if len(t.Variants) > 1 {
				return writeUintBytes(variant.Discriminant, uint64((t.TagBits+7)/8), buf, off, typ)
			}
			return nil
		}
		if len(value.Elems) != 1 {
			return fmt.Errorf("enum variant %s requires one payload value", variant.Name)
		}
		if len(t.Variants) == 1 {
			return writeConstBytes(m, variant.Type, value.Elems[0], buf, off)
		}
		if err := writeUintBytes(variant.Discriminant, uint64((t.TagBits+7)/8), buf, off, typ); err != nil {
			return err
		}
		info, err := m.enumInfo(t)
		if err != nil {
			return err
		}
		unionOff := off
		if info.hasUnion {
			unionOff += layout.OffsetOfElement(info.llvmType, 1)
		}
		return writeConstBytes(m, variant.Type, value.Elems[0], buf, unionOff)
	case *types.Ptr, *types.Ref, *types.Function:
		if value.Kind != lir.ConstNull {
			return fmt.Errorf("unsupported non-null pointer constant for %s", typ)
		}
		return writeUintBytes(0, 8, buf, off, typ)
	default:
		return fmt.Errorf("unsupported constant payload type %s", typ)
	}
}

func writeUintBytes(v uint64, size uint64, buf []byte, off uint64, typ types.Type) error {
	if off+size > uint64(len(buf)) {
		return fmt.Errorf("value of %s at offset %d (+%d) exceeds %d bytes", typ, off, size, len(buf))
	}
	for i := uint64(0); i < size; i++ {
		buf[off+i] = byte(v >> (8 * i))
	}
	return nil
}
