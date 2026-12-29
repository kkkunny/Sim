package codegen

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
	"github.com/kkkunny/go-llvm"
)

func (g *functionGenerator) enumLit(e *hir.EnumLit) (value, bool, error) {
	_, en, ok := types.AsEnum(e.Type)
	if !ok {
		return value{}, false, fmt.Errorf("enum literal has non-enum type %s", e.Type)
	}
	if e.VariantIndex < 0 || e.VariantIndex >= len(en.Variants) {
		return value{}, false, fmt.Errorf("enum literal %s has invalid variant index %d", e.Type, e.VariantIndex)
	}
	variant := en.Variants[e.VariantIndex]
	info, err := enumLLVMInfoOf(g.ctx, g.layout, g.shared.typeCtx, en)
	if err != nil {
		return value{}, false, err
	}

	var payload value
	hasPayload := false
	if e.Payload != nil {
		v, hasValue, err := g.expr(e.Payload)
		if err != nil {
			return value{}, false, err
		}
		if g.term {
			return value{}, false, nil
		}
		if !hasValue {
			return value{}, false, fmt.Errorf("enum variant %s payload has no value", variant.Name)
		}
		payload = v
		hasPayload = true
	}

	switch len(en.Variants) {
	case 0:
		return value{}, false, fmt.Errorf("empty enum %s cannot be constructed", e.Type)
	case 1:
		if variant.Type == nil {
			return g.ctx.ConstZero(info.llvmType.DynType()).Dyn(), true, nil
		}
		if !hasPayload {
			return value{}, false, fmt.Errorf("enum variant %s requires a payload", variant.Name)
		}
		return payload, true, nil
	}

	if variant.Type != nil && !hasPayload {
		return value{}, false, fmt.Errorf("enum variant %s requires a payload", variant.Name)
	}
	slot := g.builder.Alloca(info.llvmType, "enum.tmp")
	g.builder.Store(g.ctx.ConstZero(info.llvmType.DynType()).Dyn(), slot)
	zero := g.ctx.ConstInt(g.ctx.Int(32), 0).Value
	one := g.ctx.ConstInt(g.ctx.Int(32), 1).Value
	tag := g.ctx.ConstInt(g.ctx.Int(en.TagBits), variant.Discriminant)
	tagPtr := g.builder.GEP(info.llvmType, slot, []llvm.ValueRef[llvm.IntT]{zero, zero}, "")
	g.builder.Store(tag, tagPtr)
	if variant.Type != nil && info.hasUnion {
		payloadPtr := g.builder.GEP(info.llvmType, slot, []llvm.ValueRef[llvm.IntT]{zero, one}, "")
		g.builder.Store(payload, payloadPtr)
	}
	loaded := g.builder.Load[llvm.DynT](slot, info.llvmType.DynType(), "")
	return loaded.Value, true, nil
}
