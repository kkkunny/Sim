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

const PackagePath = "std"

// IsGenericName 报告名字是否是预导入的泛型枚举。
func IsGenericName(name string) bool {
	return name == "Option" || name == "Result"
}

// GenericArity 返回预导入泛型枚举的类型参数个数。
func GenericArity(name string) (int, bool) {
	switch name {
	case "Option":
		return 1, true
	case "Result":
		return 2, true
	default:
		return 0, false
	}
}

func VariantNames(name string) []string {
	switch name {
	case "Option":
		return []string{"None", "Some"}
	case "Result":
		return []string{"Ok", "Err"}
	default:
		return nil
	}
}

func VariantTemplate(name, variant string) (int, bool) {
	switch name {
	case "Option":
		if variant == "None" {
			return 0, true
		}
		if variant == "Some" {
			return 1, true
		}
	case "Result":
		if variant == "Ok" {
			return 0, true
		}
		if variant == "Err" {
			return 1, true
		}
	}
	return 0, false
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
	arity, ok := GenericArity(name)
	if !ok || len(args) != arity {
		return nil, false
	}
	n := ctx.GenericNominal(types.NominalKey{PackagePath: PackagePath, Name: name}, args)
	if n.Underlying != nil {
		return n, true
	}
	var variants []types.EnumVariant
	switch name {
	case "Option":
		variants = []types.EnumVariant{
			{Name: "None", Discriminant: 0},
			{Name: "Some", Type: args[0], Discriminant: 1},
		}
	case "Result":
		variants = []types.EnumVariant{
			{Name: "Ok", Type: args[0], Discriminant: 0},
			{Name: "Err", Type: args[1], Discriminant: 1},
		}
	}
	ctx.SetNominalUnderlying(n, ctx.NewEnum(PackagePath, variants, types.TagBitsForVariantCount(len(variants))))
	ctx.SetNominalInfo(n, types.NominalInfo{MustUse: true, CopyIfArgs: true})
	return n, true
}

// Ordering 返回标准库预导入的 Ordering 枚举类型。
func Ordering(ctx *types.Context) *types.Nominal {
	n := ctx.Nominal(types.NominalKey{PackagePath: PackagePath, Name: "Ordering"})
	if n.Underlying == nil {
		variants := []types.EnumVariant{
			{Name: "Less", Discriminant: 0},
			{Name: "Equal", Discriminant: 1},
			{Name: "Greater", Discriminant: 2},
		}
		ctx.SetNominalUnderlying(n, ctx.NewEnum(PackagePath, variants, types.TagBitsForVariantCount(len(variants))))
		ctx.SetNominalInfo(n, types.NominalInfo{Copy: true})
	}
	return n
}

// BuiltinTypeNames 返回编译器向诊断候选列表公开的预导入类型名。
func BuiltinTypeNames() []string {
	return []string{"Ordering", "Option", "Result"}
}

// IsBuiltinTypeName 报告名字是否是预导入的非泛型类型名。
func IsBuiltinTypeName(name string) bool {
	return name == "Ordering"
}

// BuiltinGenericTraitArity 返回预导入泛型 trait 的类型参数个数。
func BuiltinGenericTraitArity(name string) (int, bool) {
	switch name {
	case "From", "Into":
		return 1, true
	default:
		return 0, false
	}
}

// BuiltinGenericTrait 返回预导入泛型 trait 的具体实例（From<T>/Into<T>）。
func BuiltinGenericTrait(name string, args []types.Type) *hir.Trait {
	arity, ok := BuiltinGenericTraitArity(name)
	if !ok || len(args) != arity {
		return nil
	}
	trait := &hir.Trait{
		Name:        name,
		PackagePath: PackagePath,
		Pub:         true,
		Builtin:     true,
		TypeArgs:    builtinTypeArgsKey(args),
		GenericArgs: append([]types.Type(nil), args...),
	}
	switch name {
	case "From":
		fn := &hir.Function{
			Name:        "from",
			DisplayName: "From::from",
			Result:      types.SelfType,
			Params: []*hir.Param{{
				Local: &hir.Local{Name: "x", Type: args[0]},
			}},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverNone}}
	case "Into":
		fn := &hir.Function{
			Name:        "into",
			DisplayName: "Into::into",
			Result:      args[0],
			Params: []*hir.Param{{
				Local: &hir.Local{Name: "self", Type: types.SelfType},
			}},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverValue}}
	}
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
	return []string{
		"Copy", "Drop", "Add", "Sub", "Mul", "Div", "Rem",
		"BitAnd", "BitOr", "BitXor", "Shl", "Shr", "Neg", "Not",
		"PartialEq", "Eq", "PartialOrd", "Ord", "Index", "Try",
	}
}

// BuiltinGenericTraitNames 返回编译器内建声明的泛型 trait 名称。
func BuiltinGenericTraitNames() []string {
	return []string{"From", "Into"}
}

// BuiltinTrait 返回编译器内建声明的标准库 trait（Copy/Drop/运算符等）。
func BuiltinTrait(ctx *types.Context, name string) *hir.Trait {
	switch name {
	case "Copy", "Drop", "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor", "Shl", "Shr", "Neg", "Not", "PartialEq", "Eq", "PartialOrd", "Ord", "Index", "Try":
	default:
		return nil
	}
	trait := &hir.Trait{Name: name, PackagePath: PackagePath, Builtin: true}
	switch name {
	case "Drop":
		fn := &hir.Function{
			Name:        "drop",
			Result:      types.UnitType,
			DisplayName: "Drop::drop",
			Params: []*hir.Param{{
				Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, true)},
			}},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverMutable}}
	case "PartialEq":
		fn := &hir.Function{
			Name: "eq", Result: types.BoolType, DisplayName: "PartialEq::eq",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "rhs", Type: ctx.Ref(types.SelfType, false)}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Eq":
		trait.Supertraits = []hir.TraitKey{BuiltinTrait(ctx, "PartialEq").Key()}
	case "PartialOrd":
		optionOrdering, _ := Instantiate(ctx, "Option", []types.Type{Ordering(ctx)})
		fn := &hir.Function{
			Name: "partial_cmp", Result: optionOrdering, DisplayName: "PartialOrd::partial_cmp",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "rhs", Type: ctx.Ref(types.SelfType, false)}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Index":
		trait.AssocTypes = []*hir.TraitAssocType{{Name: "Output"}}
		fn := &hir.Function{
			Name: "index", Result: ctx.Projection(PackagePath+"::Index", "Output"), DisplayName: "Index::index",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "i", Type: types.Usize}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Try":
		trait.AssocTypes = []*hir.TraitAssocType{{Name: "Output"}, {Name: "Residual"}}
		output := ctx.Projection(PackagePath+"::Try", "Output")
		residual := ctx.Projection(PackagePath+"::Try", "Residual")
		branchResult, _ := Instantiate(ctx, "Result", []types.Type{output, residual})
		branch := &hir.Function{
			Name: "branch", Result: branchResult, DisplayName: "Try::branch",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: types.SelfType}},
			},
		}
		fromResidual := &hir.Function{
			Name: "from_residual", Result: types.SelfType, DisplayName: "Try::from_residual",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "residual", Type: residual}},
			},
		}
		trait.Methods = []*hir.TraitMethod{
			{Fn: branch, Receiver: hir.ReceiverValue},
			{Fn: fromResidual, Receiver: hir.ReceiverNone},
		}
	case "Ord":
		trait.Supertraits = []hir.TraitKey{BuiltinTrait(ctx, "PartialOrd").Key(), BuiltinTrait(ctx, "Eq").Key()}
		fn := &hir.Function{
			Name: "cmp", Result: Ordering(ctx), DisplayName: "Ord::cmp",
			Params: []*hir.Param{
				{Local: &hir.Local{Name: "self", Type: ctx.Ref(types.SelfType, false)}},
				{Local: &hir.Local{Name: "rhs", Type: ctx.Ref(types.SelfType, false)}},
			},
		}
		trait.Methods = []*hir.TraitMethod{{Fn: fn, Receiver: hir.ReceiverShared}}
	case "Neg", "Not":
		methodName := "neg"
		if name == "Not" {
			methodName = "not"
		}
		trait.Methods = []*hir.TraitMethod{{Fn: &hir.Function{
			Name: methodName, Result: types.SelfType, DisplayName: name + "::" + methodName,
			Params: []*hir.Param{{Local: &hir.Local{Name: "self", Type: types.SelfType}}},
		}, Receiver: hir.ReceiverValue}}
	case "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor", "Shl", "Shr":
		methodName := map[string]string{
			"Add": "add", "Sub": "sub", "Mul": "mul", "Div": "div", "Rem": "rem",
			"BitAnd": "bitand", "BitOr": "bitor", "BitXor": "bitxor", "Shl": "shl", "Shr": "shr",
		}[name]
		trait.Methods = []*hir.TraitMethod{{Fn: builtinBinaryFn(methodName, types.SelfType), Receiver: hir.ReceiverValue}}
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
