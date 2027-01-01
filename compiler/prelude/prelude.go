// Package prelude 集中定义编译器预导入的标准库内建声明。
// Option/Result/Ordering 与 Copy/Drop/运算符等内建 trait 由这里显式构造并作为
// std/prelude 的公开导出参与限定/别名/通配导入；它们是依赖编译器内建语义的
// 标准库边界，其余标准库声明来自内嵌 std 源码。
package prelude

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

// IsGenericName 报告名字是否是预导入的泛型枚举。
func IsGenericName(name string) bool {
	_, ok := LookupGenericEnum(name)
	return ok
}

// GenericArity 返回预导入泛型枚举的类型参数个数。
func GenericArity(name string) (int, bool) {
	desc, ok := LookupGenericEnum(name)
	if !ok {
		return 0, false
	}
	return desc.Arity(), true
}

func VariantNames(name string) []string {
	desc, ok := LookupGenericEnum(name)
	if !ok {
		return nil
	}
	return desc.VariantNames()
}

func VariantTemplate(name, variant string) (int, bool) {
	desc, ok := LookupGenericEnum(name)
	if !ok {
		return 0, false
	}
	return desc.VariantIndex(variant)
}

// GenericInstance 报告类型是否是某个预导入泛型枚举的实例。
func GenericInstance(t types.Type, want string) (*types.Nominal, *types.Enum, bool) {
	n, ok := t.(*types.Nominal)
	if !ok || n.PackagePath != PackagePath || n.Name != want || len(n.TypeArgs) == 0 {
		return nil, nil, false
	}
	en, ok := n.Underlying.(*types.Enum)
	if !ok {
		return nil, nil, false
	}
	return n, en, true
}

// Instantiate 返回预导入泛型枚举的规范实例。
func Instantiate(ctx *types.Context, name string, args []types.Type) (*types.Nominal, bool) {
	desc, ok := LookupGenericEnum(name)
	if !ok || len(args) != desc.Arity() {
		return nil, false
	}
	return instantiateEnum(ctx, desc, args), true
}

// Ordering 返回标准库预导入的 Ordering 枚举类型。
func Ordering(ctx *types.Context) *types.Nominal {
	return instantiateEnum(ctx, orderingEnum, nil)
}

// BuiltinType 返回非泛型预导入类型（Ordering）的规范名义类型。
func BuiltinType(ctx *types.Context, name string) (*types.Nominal, bool) {
	desc, ok := LookupBuiltinType(name)
	if !ok {
		return nil, false
	}
	return instantiateEnum(ctx, desc, nil), true
}

func instantiateEnum(ctx *types.Context, desc *EnumDescriptor, args []types.Type) *types.Nominal {
	key := types.NominalKey{PackagePath: PackagePath, Name: desc.Name}
	var n *types.Nominal
	if desc.IsGeneric() {
		n = ctx.GenericNominal(key, args)
	} else {
		n = ctx.Nominal(key)
	}
	if n.Underlying != nil {
		return n
	}
	variants := make([]types.EnumVariant, len(desc.Variants))
	for i, variantDesc := range desc.Variants {
		variant := types.EnumVariant{Name: variantDesc.Name, Discriminant: uint64(i)}
		if variantDesc.HasPayload() {
			variant.Type = args[variantDesc.PayloadArg]
		}
		variants[i] = variant
	}
	ctx.SetNominalUnderlying(n, ctx.NewEnum(PackagePath, variants, types.TagBitsForVariantCount(len(variants))))
	ctx.SetNominalInfo(n, types.NominalInfo{
		MustUse:    desc.MustUse,
		Copy:       desc.Copy,
		CopyIfArgs: desc.CopyIfArgs,
	})
	return n
}

// BuiltinTypeNames 返回编译器向诊断候选列表公开的预导入类型名。
func BuiltinTypeNames() []string {
	names := make([]string, len(builtinEnums))
	for i, desc := range builtinEnums {
		names[i] = desc.Name
	}
	return names
}

// IsBuiltinTypeName 报告名字是否是预导入的非泛型类型名。
func IsBuiltinTypeName(name string) bool {
	_, ok := LookupBuiltinType(name)
	return ok
}

// BuiltinGenericTraitArity 返回预导入泛型 trait 的类型参数个数。
func BuiltinGenericTraitArity(name string) (int, bool) {
	desc, ok := LookupGenericTrait(name)
	if !ok {
		return 0, false
	}
	return desc.Arity(), true
}

// BuiltinGenericTrait 返回预导入泛型 trait 的具体实例（From<T>/Into<T>）。
func BuiltinGenericTrait(name string, args []types.Type) *hir.Trait {
	desc, ok := LookupGenericTrait(name)
	if !ok || len(args) != desc.Arity() || desc.Method == nil {
		return nil
	}
	trait := &hir.Trait{
		Name:        desc.Name,
		PackagePath: PackagePath,
		Pub:         true,
		Builtin:     true,
		TypeArgs:    builtinTypeArgsKey(args),
		GenericArgs: append([]types.Type(nil), args...),
	}
	var paramType types.Type = types.SelfType
	if !desc.Method.ParamFromSelf {
		paramType = args[desc.Method.ParamArg]
	}
	var resultType types.Type = types.SelfType
	if !desc.Method.ResultFromSelf {
		resultType = args[desc.Method.ResultArg]
	}
	fn := &hir.Function{
		Name:        desc.Method.Name,
		DisplayName: desc.MethodDisplayName(),
		Result:      resultType,
		Params: []*hir.Param{{
			Local: &hir.Local{Name: desc.Method.ParamName, Type: paramType},
		}},
	}
	trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: desc.Method.Receiver}}
	return trait
}

func builtinTypeArgsKey(args []types.Type) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = types.Key(arg)
	}
	return strings.Join(parts, ",")
}

// BuiltinTraitNames 返回编译器内建声明的标准库 trait 名称（不含泛型 From/Into）。
func BuiltinTraitNames() []string {
	names := make([]string, len(builtinTraits))
	for i, desc := range builtinTraits {
		names[i] = desc.Name
	}
	return names
}

// BuiltinGenericTraitNames 返回编译器内建声明的泛型 trait 名称。
func BuiltinGenericTraitNames() []string {
	names := make([]string, len(genericTraits))
	for i, desc := range genericTraits {
		names[i] = desc.Name
	}
	return names
}

// BuiltinTrait 返回编译器内建声明的标准库 trait（Copy/Drop/运算符等）。
func BuiltinTrait(ctx *types.Context, name string) *hir.Trait {
	desc, ok := LookupBuiltinTrait(name)
	if !ok {
		return nil
	}
	trait := &hir.Trait{Name: desc.Name, PackagePath: PackagePath, Builtin: true}
	for _, parentName := range desc.Supertraits {
		if parent := BuiltinTrait(ctx, parentName); parent != nil {
			trait.Supertraits = append(trait.Supertraits, parent.Key())
		}
	}
	for _, assocName := range desc.AssocTypes {
		trait.AssocTypes = append(trait.AssocTypes, &hir.TraitAssocType{Name: assocName})
	}
	switch desc.Kind {
	case TraitKindMarker, TraitKindEq:
	case TraitKindDrop:
		fn := &hir.Function{
			Name:        desc.MethodName,
			Result:      types.UnitType,
			DisplayName: desc.MethodDisplayName(),
			Params: []*hir.Param{{
				Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, true)},
			}},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverMutable}}
	case TraitKindPartialEq:
		fn := &hir.Function{
			Name: desc.MethodName, Result: types.BoolType, DisplayName: desc.MethodDisplayName(),
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "rhs", Type: ctx.Ref(types.SelfType, false)}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case TraitKindPartialOrd:
		optionOrdering, _ := Instantiate(ctx, optionEnum.Name, []types.Type{Ordering(ctx)})
		fn := &hir.Function{
			Name: desc.MethodName, Result: optionOrdering, DisplayName: desc.MethodDisplayName(),
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "rhs", Type: ctx.Ref(types.SelfType, false)}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case TraitKindIndex:
		fn := &hir.Function{
			Name: desc.MethodName, Result: ctx.Projection(PackagePath+"::"+desc.Name, desc.AssocTypes[0]), DisplayName: desc.MethodDisplayName(),
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "i", Type: types.Usize}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case TraitKindTry:
		output := ctx.Projection(PackagePath+"::"+desc.Name, desc.AssocTypes[0])
		residual := ctx.Projection(PackagePath+"::"+desc.Name, desc.AssocTypes[1])
		branchResult, _ := Instantiate(ctx, resultEnum.Name, []types.Type{output, residual})
		branch := &hir.Function{
			Name: TryBranchMethodName, Result: branchResult, DisplayName: desc.Name + "::" + TryBranchMethodName,
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: types.SelfType}},
			},
		}
		fromResidual := &hir.Function{
			Name: TryFromResidualMethodName, Result: types.SelfType, DisplayName: desc.Name + "::" + TryFromResidualMethodName,
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "residual", Type: residual}},
			},
		}
		trait.Methods = []*hir.TraitMethod{
			{Fn: branch, Receiver: hir.ReceiverValue},
			{Fn: fromResidual, Receiver: hir.ReceiverNone},
		}
	case TraitKindOrd:
		fn := &hir.Function{
			Name: desc.MethodName, Result: Ordering(ctx), DisplayName: desc.MethodDisplayName(),
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "rhs", Type: ctx.Ref(types.SelfType, false)}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case TraitKindUnaryOp:
		trait.Methods = []*hir.TraitMethod{{Fn: &hir.Function{
			Name: desc.MethodName, Result: types.SelfType, DisplayName: desc.MethodDisplayName(),
			Params: []*hir.Param{{Local: &hir.Local{Name: "self", Type: types.SelfType}}},
		}, Receiver: hir.ReceiverValue}}
	case TraitKindBinaryOp:
		trait.Methods = []*hir.TraitMethod{{Fn: builtinBinaryFn(desc.MethodName, types.SelfType), Receiver: hir.ReceiverValue}}
	}
	return trait
}

func builtinBinaryFn(name string, operand types.Type) *hir.Function {
	return &hir.Function{
		Name:        name,
		Result:      types.SelfType,
		DisplayName: name,
		Params: []*hir.Param{
			{Local: &hir.Local{Name: "self", Type: operand}},
			{Local: &hir.Local{Name: "rhs", Type: operand}},
		},
	}
}
