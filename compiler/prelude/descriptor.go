package prelude

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/hir"
)

// 标准库路径常量与判定集中在此，避免分析器、加载器与 lowering 各自维护前缀判断。
const (
	PackagePath        = "std"
	PreludePackagePath = "std/prelude"
	MetaPackagePath    = "std/meta"
)

// 编译器内建类型与 trait 的名字常量；分析器与 prelude 表共享同一来源。
const (
	OrderingTypeName = "Ordering"
	OptionEnumName   = "Option"
	ResultEnumName   = "Result"
	FromTraitName    = "From"
	IntoTraitName    = "Into"
	TryTraitName     = "Try"
)

// IsStdPath 报告路径是否属于标准库（根包 std 或 std/ 下的子包）。
func IsStdPath(path string) bool {
	return path == PackagePath || IsStdSubpackage(path)
}

// IsStdSubpackage 报告路径是否是标准库根包下的子包（std/...）。
func IsStdSubpackage(path string) bool {
	return strings.HasPrefix(path, PackagePath+"/")
}

// StdSubpackagePath 返回 std/... 子包相对标准库根的路径。
func StdSubpackagePath(path string) (string, bool) {
	if !IsStdSubpackage(path) {
		return "", false
	}
	return strings.TrimPrefix(path, PackagePath+"/"), true
}

// IsPreludePath 报告路径是否是自动导入的 prelude 包。
func IsPreludePath(path string) bool {
	return path == PreludePackagePath
}

// IsMetaPath 报告路径是否是标准库 meta 包。
func IsMetaPath(path string) bool {
	return path == MetaPackagePath
}

// VariantDescriptor 描述编译器内建枚举的一个变体；变体顺序即判别值顺序。
type VariantDescriptor struct {
	Name       string
	PayloadArg int // 枚举类型实参下标；-1 表示无载荷的单元变体。
}

// HasPayload 报告变体是否携带载荷。
func (v VariantDescriptor) HasPayload() bool {
	return v.PayloadArg >= 0
}

// TryDescriptor 描述预导入枚举对内建 Try trait 的实现能力。
type TryDescriptor struct {
	OutputArg           int    // 作为 Try::Output 的类型实参下标
	ResidualArg         int    // 作为 Try::Residual 的类型实参下标；-1 表示单位元组
	FromResidualVariant string // Try::from_residual 构造的变体名
	BranchIdentity      bool   // branch 直接返回 self（Result），否则匹配并重包（Option）
	BranchOkVariant     string // 非恒等 branch 中成功变体的名字
	BranchFailVariant   string // 非恒等 branch 中失败变体的名字
	ControlEnum         string // branch 结果使用的控制枚举（Result）
	ControlOkVariant    string // 控制枚举的成功变体名
	ControlFailVariant  string // 控制枚举的失败变体名
}

// EnumDescriptor 描述编译器内建枚举（Ordering 以及预导入泛型 Option/Result）。
type EnumDescriptor struct {
	Name             string
	TypeParams       []string
	Variants         []VariantDescriptor
	MustUse          bool
	Copy             bool
	CopyIfArgs       bool
	InferFromPayload bool // 无期望类型时能否从单个载荷推断类型实参（Option）
	Try              *TryDescriptor
}

// Arity 返回枚举的类型参数个数。
func (d *EnumDescriptor) Arity() int {
	return len(d.TypeParams)
}

// IsGeneric 报告枚举是否带类型参数。
func (d *EnumDescriptor) IsGeneric() bool {
	return len(d.TypeParams) > 0
}

// VariantIndex 返回变体在判别值顺序中的下标。
func (d *EnumDescriptor) VariantIndex(name string) (int, bool) {
	for i, variant := range d.Variants {
		if variant.Name == name {
			return i, true
		}
	}
	return 0, false
}

// VariantNames 按判别值顺序返回全部变体名。
func (d *EnumDescriptor) VariantNames() []string {
	names := make([]string, len(d.Variants))
	for i, variant := range d.Variants {
		names[i] = variant.Name
	}
	return names
}

// 内建枚举按稳定顺序登记；BuiltinTypeNames 与 prelude 导出表均依赖该顺序。
var (
	resultEnum = &EnumDescriptor{
		Name:       ResultEnumName,
		TypeParams: []string{"T", "E"},
		Variants: []VariantDescriptor{
			{Name: "Ok", PayloadArg: 0},
			{Name: "Err", PayloadArg: 1},
		},
		MustUse:    true,
		CopyIfArgs: true,
		Try: &TryDescriptor{
			OutputArg:           0,
			ResidualArg:         1,
			FromResidualVariant: "Err",
			BranchIdentity:      true,
			ControlEnum:         ResultEnumName,
			ControlOkVariant:    "Ok",
			ControlFailVariant:  "Err",
		},
	}
	optionEnum = &EnumDescriptor{
		Name:       OptionEnumName,
		TypeParams: []string{"T"},
		Variants: []VariantDescriptor{
			{Name: "None", PayloadArg: -1},
			{Name: "Some", PayloadArg: 0},
		},
		MustUse:          true,
		CopyIfArgs:       true,
		InferFromPayload: true,
		Try: &TryDescriptor{
			OutputArg:           0,
			ResidualArg:         -1,
			FromResidualVariant: "None",
			BranchIdentity:      false,
			BranchOkVariant:     "Some",
			BranchFailVariant:   "None",
			ControlEnum:         ResultEnumName,
			ControlOkVariant:    "Ok",
			ControlFailVariant:  "Err",
		},
	}
	orderingEnum = &EnumDescriptor{
		Name: OrderingTypeName,
		Variants: []VariantDescriptor{
			{Name: "Less", PayloadArg: -1},
			{Name: "Equal", PayloadArg: -1},
			{Name: "Greater", PayloadArg: -1},
		},
		Copy: true,
	}
	builtinEnums = []*EnumDescriptor{orderingEnum, optionEnum, resultEnum}
)

// BuiltinEnumDescriptors 返回全部编译器内建枚举描述符（按稳定顺序）。
func BuiltinEnumDescriptors() []*EnumDescriptor {
	return append([]*EnumDescriptor(nil), builtinEnums...)
}

// BuiltinTypeDescriptors 返回非泛型内建类型描述符（Ordering）。
func BuiltinTypeDescriptors() []*EnumDescriptor {
	var result []*EnumDescriptor
	for _, desc := range builtinEnums {
		if !desc.IsGeneric() {
			result = append(result, desc)
		}
	}
	return result
}

// GenericEnumDescriptors 返回预导入泛型枚举描述符（Option、Result）。
func GenericEnumDescriptors() []*EnumDescriptor {
	var result []*EnumDescriptor
	for _, desc := range builtinEnums {
		if desc.IsGeneric() {
			result = append(result, desc)
		}
	}
	return result
}

// LookupBuiltinType 按名字查找非泛型内建类型描述符。
func LookupBuiltinType(name string) (*EnumDescriptor, bool) {
	for _, desc := range builtinEnums {
		if !desc.IsGeneric() && desc.Name == name {
			return desc, true
		}
	}
	return nil, false
}

// LookupGenericEnum 按名字查找预导入泛型枚举描述符。
func LookupGenericEnum(name string) (*EnumDescriptor, bool) {
	for _, desc := range builtinEnums {
		if desc.IsGeneric() && desc.Name == name {
			return desc, true
		}
	}
	return nil, false
}

// TraitKind 描述内建 trait 的构造方式。
type TraitKind uint8

const (
	TraitKindMarker TraitKind = iota
	TraitKindDrop
	TraitKindBinaryOp
	TraitKindUnaryOp
	TraitKindPartialEq
	TraitKindEq
	TraitKindPartialOrd
	TraitKindOrd
	TraitKindIndex
	TraitKindTry
	TraitKindConversion
)

// GenericMethodDescriptor 描述内建泛型 trait 的唯一方法签名模板。
type GenericMethodDescriptor struct {
	Name           string
	ParamName      string
	ParamFromSelf  bool // 参数类型是 Self，否则是 args[ParamArg]
	ParamArg       int
	ResultFromSelf bool // 返回类型是 Self，否则是 args[ResultArg]
	ResultArg      int
	Receiver       hir.ReceiverKind
}

// ConversionConflict 描述内建转换 trait 与用户 impl 的冲突规则。
type ConversionConflict uint8

const (
	ConversionConflictNone ConversionConflict = iota
	ConversionConflictAny
	ConversionConflictTargetMatchesArg
)

// ConversionCapability 描述 From/Into 等内建转换 trait 的能力。
type ConversionCapability struct {
	Conflict             ConversionConflict
	FromIdentity         bool // From<T> for T 提供恒等实现
	ViaTrait             string
	ViaMethod            string
	InferFromExpectedLit bool // 从期望数值/字符字面量推断 From 的类型实参
}

// TraitDescriptor 描述编译器内建的标准库 trait。
type TraitDescriptor struct {
	Name        string
	TypeParams  []string
	Kind        TraitKind
	MethodName  string
	Supertraits []string
	AssocTypes  []string
	Method      *GenericMethodDescriptor
	Conversion  *ConversionCapability
}

// Arity 返回 trait 的类型参数个数。
func (d *TraitDescriptor) Arity() int {
	return len(d.TypeParams)
}

// IsGeneric 报告 trait 是否带类型参数。
func (d *TraitDescriptor) IsGeneric() bool {
	return len(d.TypeParams) > 0
}

// IsTry 报告 trait 是否拥有内建 Try 实现能力。
func (d *TraitDescriptor) IsTry() bool {
	return d.Kind == TraitKindTry
}

// MethodDisplayName 返回 `Trait::method` 形式的显示名。
func (d *TraitDescriptor) MethodDisplayName() string {
	if d.Method != nil {
		return d.Name + "::" + d.Method.Name
	}
	if d.MethodName != "" {
		return d.Name + "::" + d.MethodName
	}
	return d.Name
}

// 内建 Try trait 的方法名。
const (
	TryBranchMethodName       = "branch"
	TryFromResidualMethodName = "from_residual"
)

// 非泛型内建 trait 按稳定顺序登记；BuiltinTraitNames 与 prelude 导出表依赖该顺序。
var builtinTraits = []*TraitDescriptor{
	{Name: "Copy", Kind: TraitKindMarker},
	{Name: "Drop", Kind: TraitKindDrop, MethodName: "drop"},
	{Name: "Add", Kind: TraitKindBinaryOp, MethodName: "add"},
	{Name: "Sub", Kind: TraitKindBinaryOp, MethodName: "sub"},
	{Name: "Mul", Kind: TraitKindBinaryOp, MethodName: "mul"},
	{Name: "Div", Kind: TraitKindBinaryOp, MethodName: "div"},
	{Name: "Rem", Kind: TraitKindBinaryOp, MethodName: "rem"},
	{Name: "BitAnd", Kind: TraitKindBinaryOp, MethodName: "bitand"},
	{Name: "BitOr", Kind: TraitKindBinaryOp, MethodName: "bitor"},
	{Name: "BitXor", Kind: TraitKindBinaryOp, MethodName: "bitxor"},
	{Name: "Shl", Kind: TraitKindBinaryOp, MethodName: "shl"},
	{Name: "Shr", Kind: TraitKindBinaryOp, MethodName: "shr"},
	{Name: "Neg", Kind: TraitKindUnaryOp, MethodName: "neg"},
	{Name: "Not", Kind: TraitKindUnaryOp, MethodName: "not"},
	{Name: "PartialEq", Kind: TraitKindPartialEq, MethodName: "eq"},
	{Name: "Eq", Kind: TraitKindEq, Supertraits: []string{"PartialEq"}},
	{Name: "PartialOrd", Kind: TraitKindPartialOrd, MethodName: "partial_cmp"},
	{Name: "Ord", Kind: TraitKindOrd, MethodName: "cmp", Supertraits: []string{"PartialOrd", "Eq"}},
	{Name: "Index", Kind: TraitKindIndex, MethodName: "index", AssocTypes: []string{"Output"}},
	{Name: TryTraitName, Kind: TraitKindTry, AssocTypes: []string{"Output", "Residual"}},
}

// 内建泛型 trait 按稳定顺序登记；From/Into 的方法与转换能力均来自这里。
var genericTraits = []*TraitDescriptor{
	{
		Name:       FromTraitName,
		TypeParams: []string{"T"},
		Kind:       TraitKindConversion,
		Method: &GenericMethodDescriptor{
			Name:           "from",
			ParamName:      "x",
			ParamFromSelf:  false,
			ParamArg:       0,
			ResultFromSelf: true,
			Receiver:       hir.ReceiverNone,
		},
		Conversion: &ConversionCapability{
			Conflict:             ConversionConflictTargetMatchesArg,
			FromIdentity:         true,
			InferFromExpectedLit: true,
		},
	},
	{
		Name:       IntoTraitName,
		TypeParams: []string{"T"},
		Kind:       TraitKindConversion,
		Method: &GenericMethodDescriptor{
			Name:           "into",
			ParamName:      "self",
			ParamFromSelf:  true,
			ResultFromSelf: false,
			ResultArg:      0,
			Receiver:       hir.ReceiverValue,
		},
		Conversion: &ConversionCapability{
			Conflict:  ConversionConflictAny,
			ViaTrait:  FromTraitName,
			ViaMethod: "from",
		},
	},
}

// LookupBuiltinTrait 按名字查找非泛型内建 trait 描述符。
func LookupBuiltinTrait(name string) (*TraitDescriptor, bool) {
	for _, desc := range builtinTraits {
		if desc.Name == name {
			return desc, true
		}
	}
	return nil, false
}

// LookupGenericTrait 按名字查找内建泛型 trait 描述符。
func LookupGenericTrait(name string) (*TraitDescriptor, bool) {
	for _, desc := range genericTraits {
		if desc.Name == name {
			return desc, true
		}
	}
	return nil, false
}

// GenericTraitByMethod 按方法名查找声明该方法的泛型 trait 描述符。
func GenericTraitByMethod(method string) (*TraitDescriptor, bool) {
	for _, desc := range genericTraits {
		if desc.Method != nil && desc.Method.Name == method {
			return desc, true
		}
	}
	return nil, false
}
