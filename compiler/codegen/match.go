package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
)

type matchSource struct {
	node    *dropNode
	steps   []dropStep
	cleared bool
}

func (s *matchSource) withStep(step dropStep) *matchSource {
	if s == nil {
		return nil
	}
	copied := *s
	copied.steps = append(append([]dropStep(nil), s.steps...), step)
	return &copied
}

func (s *matchSource) clearedCopy() *matchSource {
	if s == nil {
		return nil
	}
	copied := *s
	copied.cleared = true
	return &copied
}

func (g *functionGenerator) patternMovesValue(pattern hir.Pattern, typ types.Type) bool {
	if pattern == nil || typ == nil || g.shared.typeCtx.IsCopy(typ) {
		return false
	}
	switch p := pattern.(type) {
	case *hir.BindingPattern:
		return true
	case *hir.TuplePattern:
		tuple, ok := typ.(*types.Tuple)
		if !ok {
			return false
		}
		for i, elem := range p.Elems {
			if i < len(tuple.Elems) && g.patternMovesValue(elem, tuple.Elems[i]) {
				return true
			}
		}
		return false
	case *hir.VariantPattern:
		if p.Payload == nil {
			return false
		}
		_, en, ok := types.AsEnum(p.EnumType)
		if !ok || p.VariantIndex < 0 || p.VariantIndex >= len(en.Variants) {
			return false
		}
		variant := en.Variants[p.VariantIndex]
		if variant.Type == nil {
			return false
		}
		return g.patternMovesValue(p.Payload, variant.Type)
	default:
		return false
	}
}

func (g *functionGenerator) clearMatchSource(src *matchSource) {
	if src == nil || src.cleared || src.node == nil {
		return
	}
	node := findDropNode(src.node, src.steps)
	if node != nil {
		g.setNodeFlags(node, false)
	}
}

func (g *functionGenerator) matchExpr(expr *hir.MatchExpr) (value, bool, error) {
	scrutinee, hasScrutinee, err := g.expr(expr.Scrutinee)
	if err != nil {
		return value{}, false, err
	}
	if g.term {
		return value{}, false, nil
	}
	if !hasScrutinee {
		return value{}, false, fmt.Errorf("match scrutinee has no value")
	}

	var source *matchSource
	if expr.ScrutineeTemp != nil {
		scrutineeType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, expr.ScrutineeTemp.Type)
		if err != nil {
			return value{}, false, err
		}
		slot := g.builder.Alloca(scrutineeType, expr.ScrutineeTemp.Name)
		g.slots[expr.ScrutineeTemp] = slot
		g.builder.Store(scrutinee, slot)
		if err := g.ensureLocalDrop(expr.ScrutineeTemp, slot); err != nil {
			return value{}, false, err
		}
		g.initLocalDrop(expr.ScrutineeTemp)
		source = &matchSource{node: g.dropStates[expr.ScrutineeTemp]}
	} else if g.shared.needsDrop(expr.ScrutineeType) {
		if local, steps, ok := g.resolveLocalPlace(expr.Scrutinee); ok && g.dropStates[local] != nil {
			source = &matchSource{node: g.dropStates[local], steps: steps}
		}
	}

	needValue := !types.Equal(expr.Type, types.UnitType) && !types.IsNever(expr.Type)
	var resultSlot ir.Alloca
	var resultLLVMType llvm.AnyType
	if needValue {
		resultLLVMType, err = llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, expr.Type)
		if err != nil {
			return value{}, false, err
		}
		resultSlot = g.builder.Alloca(resultLLVMType, "match.result")
	}
	endBlock := g.fn.NewBlock("match.end")
	anyFallthrough := false
	for _, arm := range expr.Arms {
		failBlock := g.fn.NewBlock("match.next")
		successBlock := g.fn.NewBlock("match.arm")
		if err := g.matchPattern(arm.Pattern, scrutinee, expr.ScrutineeType, failBlock, successBlock, source); err != nil {
			return value{}, false, err
		}
		g.builder.MoveToEnd(successBlock)
		g.term = false
		armValue, hasValue, err := g.expr(arm.Value)
		if err != nil {
			return value{}, false, err
		}
		if !g.term {
			if err := g.runCleanup(arm.Cleanup); err != nil {
				return value{}, false, err
			}
		}
		if !g.term {
			if needValue {
				if !hasValue {
					return value{}, false, fmt.Errorf("match arm has no value")
				}
				g.builder.Store(armValue, resultSlot)
			}
			g.builder.Br(endBlock)
			anyFallthrough = true
		}
		g.builder.MoveToEnd(failBlock)
		g.term = false
	}

	if err := g.branchOnTrap(g.ctx.ConstBool(true)); err != nil {
		return value{}, false, err
	}
	g.builder.Unreachable()
	g.term = true

	g.builder.MoveToEnd(endBlock)
	if !anyFallthrough {
		g.builder.Unreachable()
		g.term = true
		return value{}, false, nil
	}
	g.term = false
	if expr.ScrutineeTemp != nil {
		if err := g.dropLocal(expr.ScrutineeTemp); err != nil {
			return value{}, false, err
		}
	}
	if needValue {
		loaded := g.builder.Load[llvm.DynT](resultSlot, resultLLVMType.DynType(), "match.value")
		return loaded.Value, true, nil
	}
	return value{}, false, nil
}

func (g *functionGenerator) matchPattern(pattern hir.Pattern, val value, valType types.Type, fail, success ir.Block, source *matchSource) error {
	switch p := pattern.(type) {
	case *hir.WildcardPattern:
		g.builder.Br(success)
		return nil
	case *hir.BindingPattern:
		slotType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, p.Local.Type)
		if err != nil {
			return err
		}
		slot := g.builder.Alloca(slotType, p.Local.Name)
		g.slots[p.Local] = slot
		g.builder.Store(val, slot)
		if err := g.ensureLocalDrop(p.Local, slot); err != nil {
			return err
		}
		g.initLocalDrop(p.Local)
		if !g.shared.typeCtx.IsCopy(p.Local.Type) {
			g.clearMatchSource(source)
		}
		g.builder.Br(success)
		return nil
	case *hir.LiteralPattern:
		if p.Kind == hir.PatternStr {
			return g.matchStringPattern(p, val, fail, success)
		}
		cond, err := g.literalPatternCond(p, val)
		if err != nil {
			return err
		}
		g.builder.CondBr(cond, success, fail)
		return nil
	case *hir.TuplePattern:
		tuple, ok := valType.(*types.Tuple)
		if !ok {
			return fmt.Errorf("tuple pattern matched non-tuple type %s", valType)
		}
		if len(p.Elems) == 0 {
			g.builder.Br(success)
			return nil
		}
		for i, elem := range p.Elems {
			nextSuccess := success
			var nextBlock ir.Block
			if i < len(p.Elems)-1 {
				nextBlock = g.fn.NewBlock("match.pat")
				nextSuccess = nextBlock
			}
			elemVal := g.builder.ExtractValue[llvm.DynT](val, []uint32{uint32(i)}, "")
			var elemSource *matchSource
			if source != nil {
				elemSource = source.withStep(dropStep{kind: dropPathTuple, index: uint64(i)})
			}
			if err := g.matchPattern(elem, elemVal, tuple.Elems[i], fail, nextSuccess, elemSource); err != nil {
				return err
			}
			if i < len(p.Elems)-1 {
				g.builder.MoveToEnd(nextBlock)
			}
		}
		return nil
	case *hir.VariantPattern:
		_, en, ok := types.AsEnum(p.EnumType)
		if !ok {
			return fmt.Errorf("variant pattern has non-enum type %s", p.EnumType)
		}
		if p.VariantIndex < 0 || p.VariantIndex >= len(en.Variants) {
			return fmt.Errorf("variant pattern has invalid variant index %d", p.VariantIndex)
		}
		variant := en.Variants[p.VariantIndex]
		if len(en.Variants) == 1 {
			if variant.Type == nil {
				g.builder.Br(success)
				return nil
			}
			if p.Payload == nil {
				return fmt.Errorf("variant pattern %s is missing payload", variant.Name)
			}
			childSource := source
			if g.patternMovesValue(p.Payload, variant.Type) {
				g.clearMatchSource(source)
				childSource = source.clearedCopy()
			}
			return g.matchPattern(p.Payload, val, variant.Type, fail, success, childSource)
		}
		info, err := enumLLVMInfoOf(g.ctx, g.layout, g.shared.typeCtx, en)
		if err != nil {
			return err
		}
		tagDyn := g.builder.ExtractValue[llvm.DynT](val, []uint32{0}, "")
		tag, err := tagDyn.As[llvm.IntT]()
		if err != nil {
			return err
		}
		expected := g.ctx.ConstInt(g.ctx.Int(en.TagBits), variant.Discriminant).Value
		cond := g.builder.ICmp(llvm.IntEQ, tag, expected, "")
		okBlock := g.fn.NewBlock("match.pat")
		g.builder.CondBr(cond, okBlock, fail)
		g.builder.MoveToEnd(okBlock)
		if variant.Type != nil {
			if p.Payload == nil {
				return fmt.Errorf("variant pattern %s is missing payload", variant.Name)
			}
			payload, err := g.enumPayloadValue(val, info, variant)
			if err != nil {
				return err
			}
			childSource := source
			if g.patternMovesValue(p.Payload, variant.Type) {
				g.clearMatchSource(source)
				childSource = source.clearedCopy()
			}
			return g.matchPattern(p.Payload, payload, variant.Type, fail, success, childSource)
		}
		g.builder.Br(success)
		return nil
	default:
		return fmt.Errorf("unsupported pattern %T", pattern)
	}
}

func (g *functionGenerator) enumPayloadValue(enumVal value, info enumLLVMInfo, variant types.EnumVariant) (value, error) {
	payloadType, err := llvmTypeOf(g.ctx, g.layout, g.shared.typeCtx, variant.Type)
	if err != nil {
		return value{}, err
	}
	if !info.hasUnion || g.layout.StoreSizeOfType(payloadType) == 0 {
		return g.ctx.ConstZero(payloadType.DynType()).Dyn(), nil
	}
	slot := g.builder.Alloca(info.llvmType, "match.enum")
	g.builder.Store(enumVal, slot)
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	payloadPtr := g.builder.GEP(info.llvmType, slot, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
	loaded := g.builder.Load[llvm.DynT](payloadPtr, payloadType.DynType(), "")
	return loaded.Value, nil
}

func (g *functionGenerator) literalPatternCond(pattern *hir.LiteralPattern, val value) (llvm.Value[llvm.IntT], error) {
	switch pattern.Kind {
	case hir.PatternInt:
		t, ok := pattern.Type.(types.Int)
		if !ok {
			return llvm.Value[llvm.IntT]{}, fmt.Errorf("integer pattern has non-integer type %s", pattern.Type)
		}
		actual, err := g.asInt(val)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		expected := g.ctx.ConstInt(g.ctx.Int(t.Bits), pattern.Int).Value
		return g.builder.ICmp(llvm.IntEQ, actual, expected, ""), nil
	case hir.PatternFloat:
		t, ok := pattern.Type.(types.Float)
		if !ok {
			return llvm.Value[llvm.IntT]{}, fmt.Errorf("float pattern has non-float type %s", pattern.Type)
		}
		actual, err := g.asFloat(val)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		expected := g.ctx.ConstFloat(floatLLVMType(g.ctx, t), pattern.Float).Value
		return g.builder.FCmp(llvm.FloatOEQ, actual, expected, ""), nil
	case hir.PatternBool:
		actual, err := g.asInt(val)
		if err != nil {
			return llvm.Value[llvm.IntT]{}, err
		}
		var n uint64
		if pattern.Bool {
			n = 1
		}
		expected := g.ctx.ConstInt(g.ctx.Int(1), n).Value
		return g.builder.ICmp(llvm.IntEQ, actual, expected, ""), nil
	default:
		return llvm.Value[llvm.IntT]{}, fmt.Errorf("unsupported literal pattern kind %d", pattern.Kind)
	}
}

func (g *functionGenerator) stringValueParts(v value) (llvm.Value[llvm.PtrT], llvm.Value[llvm.IntT], error) {
	ptrDyn := g.builder.ExtractValue[llvm.DynT](v, []uint32{0}, "")
	ptr, err := ptrDyn.As[llvm.PtrT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, llvm.Value[llvm.IntT]{}, err
	}
	lenDyn := g.builder.ExtractValue[llvm.DynT](v, []uint32{1}, "")
	length, err := lenDyn.As[llvm.IntT]()
	if err != nil {
		return llvm.Value[llvm.PtrT]{}, llvm.Value[llvm.IntT]{}, err
	}
	return ptr, length, nil
}

func (g *functionGenerator) matchStringPattern(pattern *hir.LiteralPattern, val value, fail, success ir.Block) error {
	literal, _, err := g.strLiteral(pattern.Str)
	if err != nil {
		return err
	}
	actualPtr, actualLen, err := g.stringValueParts(val)
	if err != nil {
		return err
	}
	expectedPtr, expectedLen, err := g.stringValueParts(literal)
	if err != nil {
		return err
	}
	lenEqual := g.builder.ICmp(llvm.IntEQ, actualLen, expectedLen, "")
	i64 := g.ctx.Int(64)
	idxSlot := g.builder.Alloca(i64, "match.str.idx")
	g.builder.Store(g.ctx.ConstInt(i64, 0), idxSlot)
	condBlock := g.fn.NewBlock("match.str.cond")
	bodyBlock := g.fn.NewBlock("match.str.body")
	g.builder.CondBr(lenEqual, condBlock, fail)

	g.builder.MoveToEnd(condBlock)
	loadedIdx := g.builder.Load[llvm.DynT](idxSlot, i64.DynType(), "")
	idx, err := loadedIdx.Value.As[llvm.IntT]()
	if err != nil {
		return err
	}
	inRange := g.builder.ICmp(llvm.IntULT, idx, expectedLen, "")
	g.builder.CondBr(inRange, bodyBlock, success)

	g.builder.MoveToEnd(bodyBlock)
	i8 := g.ctx.Int(8)
	actualBytePtr := g.builder.GEP(i8, actualPtr, []llvm.ValueRef[llvm.IntT]{idx}, "")
	expectedBytePtr := g.builder.GEP(i8, expectedPtr, []llvm.ValueRef[llvm.IntT]{idx}, "")
	actualByteDyn := g.builder.Load[llvm.DynT](actualBytePtr, i8.DynType(), "").Value
	actualByte, err := actualByteDyn.As[llvm.IntT]()
	if err != nil {
		return err
	}
	expectedByteDyn := g.builder.Load[llvm.DynT](expectedBytePtr, i8.DynType(), "").Value
	expectedByte, err := expectedByteDyn.As[llvm.IntT]()
	if err != nil {
		return err
	}
	byteEqual := g.builder.ICmp(llvm.IntEQ, actualByte, expectedByte, "")
	next := g.builder.Add(idx, g.ctx.ConstInt(i64, 1), "")
	g.builder.Store(next, idxSlot)
	g.builder.CondBr(byteEqual, condBlock, fail)
	return nil
}
