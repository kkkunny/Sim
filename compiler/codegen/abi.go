package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

func isABIFunction(fn *lir.Function) bool {
	return fn != nil && (fn.External || fn.ExportSymbol != "")
}

// abiLLVMTypeOf 返回非 @repr(c) struct 值在 C ABI 边界上的 LLVM 表示。
func abiLLVMTypeOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type) (llvm.AnyType, error) {
	switch t := t.(type) {
	case *types.Function:
		return ctx.Ptr(0), nil
	default:
		return llvmTypeOf(ctx, layout, tctx, t)
	}
}

type abiValueKind uint8

const (
	abiValueScalar abiValueKind = iota
	abiValueFunctionPtr
	abiValueStructReg
	abiValueStructMem
	abiValueStr
	abiValueVoid
)

type abiStructPiece struct {
	llvmType llvm.AnyType
}

type abiStructInfo struct {
	llvmType llvm.AnyType
	size     uint64
	align    uint32
	memory   bool
	pieces   []abiStructPiece
	gpRegs   int
	sseRegs  int
}

type abiParamPlan struct {
	typ       types.Type
	kind      abiValueKind
	structInf *abiStructInfo
	llvmTypes []llvm.AnyType
	start     int
}

type abiResultPlan struct {
	typ       types.Type
	kind      abiValueKind
	structInf *abiStructInfo
	llvmType  llvm.AnyType
}

type abiCallPlan struct {
	params     []abiParamPlan
	paramTypes []llvm.AnyType
	result     abiResultPlan
	sret       bool
}

type abiPieceState struct {
	class     uint8 // 0 none, 1 SSE, 2 INTEGER
	usedEnd   int
	sseDouble bool
	sseFloats int
}

func (s *abiPieceState) mergeInteger(end int) {
	if s.class < 2 {
		s.class = 2
	}
	if end > s.usedEnd {
		s.usedEnd = end
	}
}

func (s *abiPieceState) mergeSSE(end int, isDouble bool) {
	if s.class == 0 {
		s.class = 1
	}
	if s.class == 1 {
		if isDouble {
			s.sseDouble = true
			s.sseFloats = 1
		} else {
			s.sseFloats++
		}
	}
	if end > s.usedEnd {
		s.usedEnd = end
	}
}

func abiStructInfoOf(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type) (*abiStructInfo, error) {
	if !abi.IsReprCStructType(tctx, t) {
		return nil, nil
	}
	llvmType, err := llvmTypeOf(ctx, layout, tctx, t)
	if err != nil {
		return nil, err
	}
	size := layout.ABISizeOfType(llvmType)
	align := layout.ABIAlignOfType(llvmType)
	if align == 0 {
		align = 1
	}
	info := &abiStructInfo{llvmType: llvmType, size: size, align: align}
	if size == 0 || size > 16 {
		info.memory = true
		return info, nil
	}
	nPieces := int((size + 7) / 8)
	states := make([]abiPieceState, nPieces)
	if err := classifyStruct(ctx, layout, tctx, t, 0, states); err != nil {
		return nil, err
	}
	for _, state := range states {
		var pieceType llvm.AnyType
		switch state.class {
		case 1:
			info.sseRegs++
			if state.sseDouble {
				pieceType = ctx.Float(llvm.FloatDouble)
			} else if state.sseFloats >= 2 {
				pieceType = ctx.Vec(ctx.Float(llvm.FloatSingle), 2)
			} else {
				pieceType = ctx.Float(llvm.FloatSingle)
			}
		case 2:
			info.gpRegs++
			switch {
			case state.usedEnd <= 1:
				pieceType = ctx.Int(8)
			case state.usedEnd <= 2:
				pieceType = ctx.Int(16)
			case state.usedEnd <= 4:
				pieceType = ctx.Int(32)
			default:
				pieceType = ctx.Int(64)
			}
		default:
			info.gpRegs++
			pieceType = ctx.Int(8)
		}
		info.pieces = append(info.pieces, abiStructPiece{llvmType: pieceType})
	}
	return info, nil
}

func classifyStruct(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, t types.Type, base uint64, states []abiPieceState) error {
	n, ok := t.(*types.Nominal)
	if !ok || !tctx.IsReprC(t) {
		return fmt.Errorf("type %s is not a @repr(c) struct", t)
	}
	st, ok := n.Underlying.(*types.Struct)
	if !ok {
		return fmt.Errorf("type %s is not a struct", t)
	}
	structLLVM, err := llvmTypeOf(ctx, layout, tctx, t)
	if err != nil {
		return err
	}
	for i, field := range st.Fields {
		fieldOff := base + layout.OffsetOfElement(structLLVM, uint32(i))
		if abi.IsReprCStructType(tctx, field.Type) {
			if err := classifyStruct(ctx, layout, tctx, field.Type, fieldOff, states); err != nil {
				return err
			}
			continue
		}
		fieldLLVM, err := llvmTypeOf(ctx, layout, tctx, field.Type)
		if err != nil {
			return err
		}
		fieldSize := layout.StoreSizeOfType(fieldLLVM)
		if fieldSize == 0 {
			fieldSize = 1
		}
		switch ft := field.Type.(type) {
		case types.Float:
			classifyFieldRange(fieldOff, fieldSize, states, true, ft.Bits == 64)
		case types.Bool, types.Int:
			classifyFieldRange(fieldOff, fieldSize, states, false, false)
		case *types.Nominal:
			if tctx.IsOpaque(ft) {
				classifyFieldRange(fieldOff, fieldSize, states, false, false)
			} else {
				return fmt.Errorf("@repr(c) field type %s has no x86-64 ABI classification", field.Type)
			}
		default:
			return fmt.Errorf("@repr(c) field type %s has no x86-64 ABI classification", field.Type)
		}
	}
	return nil
}

func classifyFieldRange(off, size uint64, states []abiPieceState, sse, isDouble bool) {
	startPiece := int(off / 8)
	end := off + size
	for piece := startPiece; piece < len(states); piece++ {
		pieceStart := uint64(piece * 8)
		if pieceStart >= end {
			break
		}
		endInPiece := end - pieceStart
		if endInPiece > 8 {
			endInPiece = 8
		}
		if sse {
			states[piece].mergeSSE(int(endInPiece), isDouble)
		} else {
			states[piece].mergeInteger(int(endInPiece))
		}
	}
}

func abiPlanForTypes(ctx *llvm.Context, layout *llvm.DataLayout, tctx *types.Context, params []types.Type, result types.Type) (*abiCallPlan, error) {
	plan := &abiCallPlan{}
	rp := abiResultPlan{typ: result}
	if info, err := abiStructInfoOf(ctx, layout, tctx, result); err != nil {
		return nil, err
	} else if info != nil {
		rp.structInf = info
		if info.memory {
			rp.kind = abiValueStructMem
			rp.llvmType = ctx.Void()
			plan.sret = true
		} else {
			rp.kind = abiValueStructReg
			if len(info.pieces) == 1 {
				rp.llvmType = info.pieces[0].llvmType
			} else {
				pieceTypes := make([]llvm.AnyType, len(info.pieces))
				for i, piece := range info.pieces {
					pieceTypes[i] = piece.llvmType
				}
				rp.llvmType = ctx.Struct(pieceTypes, false)
			}
		}
	} else if types.Equal(result, types.UnitType) {
		rp.kind = abiValueVoid
		rp.llvmType = ctx.Void()
	} else {
		rp.kind = abiValueScalar
		lt, err := abiLLVMTypeOf(ctx, layout, tctx, result)
		if err != nil {
			return nil, err
		}
		rp.llvmType = lt
	}
	plan.result = rp

	// x86-64 System V 按参数顺序消耗 GP/SSE 寄存器；多 eightbyte 的寄存器类
	// struct 必须整体装入寄存器，否则整个参数改走栈（byval），不能在寄存器与
	// 栈之间拆分，否则与 C 调用方约定不一致。
	usedGP, usedSSE := 0, 0
	if plan.sret {
		usedGP++
	}
	for _, param := range params {
		pp := abiParamPlan{typ: param}
		registerSlots := func(gp, sse int) {
			if gp > 0 {
				usedGP += gp
				if usedGP > 6 {
					usedGP = 6
				}
			}
			if sse > 0 {
				usedSSE += sse
				if usedSSE > 8 {
					usedSSE = 8
				}
			}
		}
		if info, err := abiStructInfoOf(ctx, layout, tctx, param); err != nil {
			return nil, err
		} else if info != nil {
			pp.structInf = info
			if info.memory {
				pp.kind = abiValueStructMem
				pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0)}
			} else if info.gpRegs > 6-usedGP || info.sseRegs > 8-usedSSE {
				pp.kind = abiValueStructMem
				pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0)}
			} else {
				pp.kind = abiValueStructReg
				for _, piece := range info.pieces {
					pp.llvmTypes = append(pp.llvmTypes, piece.llvmType)
				}
				registerSlots(info.gpRegs, info.sseRegs)
			}
		} else if _, ok := param.(*types.Function); ok {
			pp.kind = abiValueFunctionPtr
			pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0)}
			registerSlots(1, 0)
		} else if _, ok := param.(types.Str); ok {
			pp.kind = abiValueStr
			pp.llvmTypes = []llvm.AnyType{ctx.Ptr(0), ctx.Int(64)}
			registerSlots(2, 0)
		} else {
			pp.kind = abiValueScalar
			lt, err := abiLLVMTypeOf(ctx, layout, tctx, param)
			if err != nil {
				return nil, err
			}
			pp.llvmTypes = []llvm.AnyType{lt}
			if _, ok := param.(types.Float); ok {
				registerSlots(0, 1)
			} else {
				registerSlots(1, 0)
			}
		}
		plan.params = append(plan.params, pp)
	}

	idx := 0
	if plan.sret {
		plan.paramTypes = append(plan.paramTypes, ctx.Ptr(0))
		idx++
	}
	for i := range plan.params {
		plan.params[i].start = idx
		plan.paramTypes = append(plan.paramTypes, plan.params[i].llvmTypes...)
		idx += len(plan.params[i].llvmTypes)
	}
	return plan, nil
}

func (s *sharedCodegen) planABI(params []types.Type, result types.Type) (*abiCallPlan, error) {
	return abiPlanForTypes(s.ctx, s.layout, s.tctx, params, result)
}

func (s *sharedCodegen) planABIForFunction(fn *lir.Function) (*abiCallPlan, error) {
	if fn == nil {
		return nil, fmt.Errorf("missing ABI function")
	}
	if plan, ok := s.abiPlans[fn.Symbol]; ok {
		return plan, nil
	}
	params := make([]types.Type, len(fn.Params))
	for i, paramID := range fn.Params {
		params[i] = fn.LocalType(paramID)
	}
	plan, err := s.planABI(params, functionResult(fn))
	if err != nil {
		return nil, err
	}
	s.abiPlans[fn.Symbol] = plan
	return plan, nil
}

func applyABIFunctionAttrs(ctx *llvm.Context, fn ir.Function, plan *abiCallPlan) {
	if plan == nil {
		return
	}
	if plan.sret {
		info := plan.result.structInf
		fn.AddAttr(llvm.AttrParam(0), ctx.SRetAttr(info.llvmType))
		fn.AddAttr(llvm.AttrParam(0), ctx.AlignAttr(info.align))
	}
	for _, param := range plan.params {
		if param.kind != abiValueStructMem {
			continue
		}
		info := param.structInf
		fn.AddAttr(llvm.AttrParam(uint(param.start)), ctx.ByValAttr(info.llvmType))
		fn.AddAttr(llvm.AttrParam(uint(param.start)), ctx.AlignAttr(info.align))
	}
}
