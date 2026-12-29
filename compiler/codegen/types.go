package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type loopContext struct {
	breakBlock    ir.Block
	continueBlock ir.Block
	resultSlot    ir.Alloca
	resultType    types.Type
}

type functionGenerator struct {
	ctx           *llvm.Context
	builder       *ir.Builder
	module        *ir.Module
	fn            ir.Function
	fnHir         *hir.Function
	functions     map[hir.SymbolKey]ir.Function
	shared        *sharedCodegen
	env           llvm.Value[llvm.PtrT]
	resultType    types.Type
	trapIntrinsic ir.Intrinsic
	slots         map[*hir.Local]ir.Alloca
	dropStates    map[*hir.Local]*dropNode
	dropCounter   int
	abiPlan       *abiCallPlan
	sretPtr       llvm.Value[llvm.PtrT]

	trapBlock     ir.Block
	hasTrapBlock  bool
	term          bool
	loops         []loopContext
	stringCounter *int
	layout        *llvm.DataLayout
}

func functionResult(fn *hir.Function) types.Type {
	if fn.Result == nil {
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

type enumLLVMInfo struct {
	llvmType     llvm.AnyType
	hasUnion     bool
	payloadIndex uint32
}

func enumLLVMInfoOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, e *types.Enum) (enumLLVMInfo, error) {
	switch len(e.Variants) {
	case 0:
		return enumLLVMInfo{llvmType: ctx.Struct([]llvm.AnyType{}, false)}, nil
	case 1:
		if e.Variants[0].Type == nil {
			return enumLLVMInfo{llvmType: ctx.Struct([]llvm.AnyType{}, false)}, nil
		}
		payloadType, err := llvmTypeOf(ctx, layout, tctx, e.Variants[0].Type)
		if err != nil {
			return enumLLVMInfo{}, fmt.Errorf("enum payload %s: %w", e.Variants[0].Name, err)
		}
		return enumLLVMInfo{llvmType: payloadType}, nil
	}
	tagType := ctx.Int(e.TagBits)
	fields := []llvm.AnyType{tagType}
	var maxSize uint64
	maxAlign := uint32(1)
	for _, variant := range e.Variants {
		if variant.Type == nil {
			continue
		}
		payloadType, err := llvmTypeOf(ctx, layout, tctx, variant.Type)
		if err != nil {
			return enumLLVMInfo{}, fmt.Errorf("enum payload %s: %w", variant.Name, err)
		}
		size := layout.StoreSizeOfType(payloadType)
		align := layout.ABIAlignOfType(payloadType)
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
		elemType := ctx.Int(maxAlign * 8)
		count := (maxSize + uint64(maxAlign) - 1) / uint64(maxAlign)
		fields = append(fields, ctx.Array(elemType, count))
		info.hasUnion = true
	}
	info.llvmType = ctx.Struct(fields, false)
	return info, nil
}

func llvmTypeOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type) (llvm.AnyType, error) {
	switch t := t.(type) {
	case types.Bool:
		return ctx.Int(1), nil
	case types.Int:
		return ctx.Int(t.Bits), nil
	case types.Float:
		return floatLLVMType(ctx, t), nil
	case types.Str:
		return ctx.Struct([]llvm.AnyType{ctx.Ptr(0), ctx.Int(64)}, false), nil
	case *types.Tuple:
		elems := make([]llvm.AnyType, len(t.Elems))
		for i, elem := range t.Elems {
			elemType, err := llvmTypeOf(ctx, layout, tctx, elem)
			if err != nil {
				return nil, err
			}
			elems[i] = elemType
		}
		return ctx.Struct(elems, false), nil
	case *types.Array:
		elem, err := llvmTypeOf(ctx, layout, tctx, t.Elem)
		if err != nil {
			return nil, err
		}
		return ctx.Array(elem, t.Length), nil
	case *types.Struct:
		fields := make([]llvm.AnyType, len(t.Fields))
		for i, field := range t.Fields {
			fieldType, err := llvmTypeOf(ctx, layout, tctx, field.Type)
			if err != nil {
				return nil, fmt.Errorf("struct field %s: %w", field.Name, err)
			}
			fields[i] = fieldType
		}
		return ctx.Struct(fields, false), nil
	case *types.Enum:
		info, err := enumLLVMInfoOf(ctx, layout, tctx, t)
		if err != nil {
			return nil, err
		}
		return info.llvmType, nil
	case *types.Ref:
		return ctx.Ptr(0), nil
	case *types.Function:
		return ctx.Struct([]llvm.AnyType{ctx.Ptr(0), ctx.Ptr(0)}, false), nil
	case *types.Nominal:
		if tctx.IsOpaque(t) {
			return ctx.Ptr(0), nil
		}
		return llvmTypeOf(ctx, layout, tctx, t.Underlying)
	case types.Unit:
		return ctx.Void(), nil
	default:
		return nil, fmt.Errorf("unsupported value type %s", t)
	}
}

func llvmTypes(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, ts []types.Type) ([]llvm.AnyType, error) {
	result := make([]llvm.AnyType, len(ts))
	for i, t := range ts {
		v, err := llvmTypeOf(ctx, layout, tctx, t)
		if err != nil {
			return nil, err
		}
		result[i] = v
	}
	return result, nil
}
