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
	functions     map[*hir.Function]ir.Function
	resultType    types.Type
	trapIntrinsic ir.Intrinsic
	slots         map[*hir.Local]ir.Alloca

	trapBlock     ir.Block
	hasTrapBlock  bool
	term          bool
	loops         []loopContext
	stringCounter *int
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

func llvmTypeOf(ctx *llvm.Context, t types.Type) (llvm.AnyType, error) {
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
			elemType, err := llvmTypeOf(ctx, elem)
			if err != nil {
				return nil, err
			}
			elems[i] = elemType
		}
		return ctx.Struct(elems, false), nil
	case *types.Array:
		elem, err := llvmTypeOf(ctx, t.Elem)
		if err != nil {
			return nil, err
		}
		return ctx.Array(elem, t.Length), nil
	case *types.Struct:
		fields := make([]llvm.AnyType, len(t.Fields))
		for i, field := range t.Fields {
			fieldType, err := llvmTypeOf(ctx, field.Type)
			if err != nil {
				return nil, fmt.Errorf("struct field %s: %w", field.Name, err)
			}
			fields[i] = fieldType
		}
		return ctx.Struct(fields, false), nil
	case *types.Nominal:
		return llvmTypeOf(ctx, t.Underlying)
	case types.Unit:
		return ctx.Void(), nil
	default:
		return nil, fmt.Errorf("unsupported value type %s", t)
	}
}

func llvmTypes(ctx *llvm.Context, ts []types.Type) ([]llvm.AnyType, error) {
	result := make([]llvm.AnyType, len(ts))
	for i, t := range ts {
		v, err := llvmTypeOf(ctx, t)
		if err != nil {
			return nil, err
		}
		result[i] = v
	}
	return result, nil
}
