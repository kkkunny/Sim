package types

import (
	"fmt"
	"math/bits"
)

type Type interface {
	typeNode()
	String() string
}

type Bool struct{}

func (Bool) typeNode()      {}
func (Bool) String() string { return "bool" }

type Int struct {
	Bits   uint32
	Signed bool
	Word   bool
}

func (Int) typeNode() {}
func (t Int) String() string {
	if t.Word {
		if t.Signed {
			return "isize"
		}
		return "usize"
	}
	prefix := "u"
	if t.Signed {
		prefix = "i"
	}
	return fmt.Sprintf("%s%d", prefix, t.Bits)
}

// ConstKind 是编译期泛型实参值的类别（仅标量编译期值可作泛型实参）。
type ConstKind uint8

const (
	ConstInt ConstKind = iota + 1
	ConstBool
	ConstFloat
	ConstStr
	// ConstSymbolic 标记仅用于分析器探针的符号 const 值，不表示任何具体标量；
	// 规范键保留其全部负载字段，因此不会与任何真实 const 实参碰撞。
	ConstSymbolic
)

// ConstValue 是编译期标量值的类型无关表示。
type ConstValue struct {
	Kind  ConstKind
	Int   uint64
	Bool  bool
	Float float64
	Str   string
}

// ConstArg 把编译期值编码为类型实参，供泛型实例化、规范键与相等判定使用。
// 相等与规范键由 ValueType、Value.Kind 及对应负载决定：浮点 -0.0/+0.0 归一为
// +0.0，所有 NaN 归一为同一规范 quiet NaN；与 Kind 无关的未使用字段被忽略。
type ConstArg struct {
	Value     ConstValue
	ValueType Type
}

func (*ConstArg) typeNode() {}
func (c *ConstArg) String() string {
	if c == nil {
		return "<const>"
	}
	switch c.Value.Kind {
	case ConstBool:
		if c.Value.Bool {
			return "true"
		}
		return "false"
	case ConstStr:
		return fmt.Sprintf("%q", c.Value.Str)
	case ConstFloat:
		return fmt.Sprintf("%g", c.Value.Float)
	case ConstSymbolic:
		return "$const_probe"
	default:
		if t, ok := c.ValueType.(Int); ok && t.Signed {
			return fmt.Sprintf("%d", int64(c.Value.Int))
		}
		return fmt.Sprintf("%d", c.Value.Int)
	}
}

// Nominal 表示名义新类型 type Name T 或 struct/enum 声明：与底层类型不同，按包路径与
// 名字（以及泛型实参）判定等价。属性由 types.Context 持有与查询。
type Nominal struct {
	PackagePath string
	Name        string
	TypeArgs    []Type
	Underlying  Type
	cachedKey   string
	// variant 标记由 Substitute 在重写底层类型后生成的规范变体：它与同身份
	// 原始名义类型共享包路径、名字与类型实参，但键与相等性同时包含底层类型，
	// 因而在 Context 中可以独立驻留且不会被普通名义查找折叠回旧实例。
	// 变体的底层类型变更必须经由 Context.SetNominalUnderlying，由其维护唯一
	// 规范索引并刷新缓存键；结构副本上的 cachedKey 不可作为规范身份使用。
	variant bool
}

func (*Nominal) typeNode()        {}
func (n *Nominal) String() string { return formatType(n, make(map[Type]bool)) }

// IsVariant 报告名义类型是否为由 Substitute 生成的规范变体：其键与等价性
// 同时包含底层类型，而不是仅由声明身份与类型实参决定。
func (n *Nominal) IsVariant() bool {
	return n != nil && n.variant
}

// Underlying 递归剥去名义包装，返回最底层类型。检测到底层类型环时停止并返回环上的名义类型。
func Underlying(t Type) Type {
	seen := make(map[*Nominal]bool)
	for {
		n, ok := t.(*Nominal)
		if !ok || n == nil || n.Underlying == nil {
			return t
		}
		if seen[n] {
			return t
		}
		seen[n] = true
		t = n.Underlying
	}
}

type Tuple struct {
	Elems     []Type
	cachedKey string
}

func (*Tuple) typeNode()        {}
func (t *Tuple) String() string { return formatType(t, make(map[Type]bool)) }

type Array struct {
	Length    uint64
	Elem      Type
	cachedKey string
}

func (*Array) typeNode()        {}
func (a *Array) String() string { return formatType(a, make(map[Type]bool)) }

// ArrayPattern 仅用于泛型 impl 目标模式中长度由 const 泛型参数决定的数组类型。
type ArrayPattern struct {
	LengthParam string
	LengthType  Type
	Elem        Type
	cachedKey   string
}

func (*ArrayPattern) typeNode()        {}
func (a *ArrayPattern) String() string { return formatType(a, make(map[Type]bool)) }

type StructField struct {
	Name    string
	Type    Type
	Pub     bool
	Mutable bool
}

type Struct struct {
	PackagePath string
	Fields      []StructField
}

func (*Struct) typeNode()        {}
func (s *Struct) String() string { return formatType(s, make(map[Type]bool)) }

// AsStruct 返回类型对应的 struct 声明信息；仅当类型直接是 struct 名义类型时成功，
// 不穿过普通名义新类型包装。
func AsStruct(t Type) (*Nominal, *Struct, bool) {
	switch t := t.(type) {
	case *Nominal:
		s, ok := t.Underlying.(*Struct)
		if !ok {
			return nil, nil, false
		}
		return t, s, true
	case *Struct:
		return nil, t, true
	default:
		return nil, nil, false
	}
}

func (s *Struct) FieldIndex(name string) int {
	for i, field := range s.Fields {
		if field.Name == name {
			return i
		}
	}
	return -1
}

type EnumVariant struct {
	Name         string
	Type         Type // nil 表示单元变体
	Discriminant uint64
}

type Enum struct {
	PackagePath string
	Variants    []EnumVariant
	TagBits     uint32
}

func (*Enum) typeNode()        {}
func (e *Enum) String() string { return formatType(e, make(map[Type]bool)) }

func (e *Enum) VariantIndex(name string) int {
	for i, variant := range e.Variants {
		if variant.Name == name {
			return i
		}
	}
	return -1
}

// AsEnum 返回类型对应的 enum 声明信息；仅当类型直接是 enum 名义类型时成功，
// 不穿过普通名义新类型包装。
func AsEnum(t Type) (*Nominal, *Enum, bool) {
	switch t := t.(type) {
	case *Nominal:
		e, ok := t.Underlying.(*Enum)
		if !ok {
			return nil, nil, false
		}
		return t, e, true
	case *Enum:
		return nil, t, true
	default:
		return nil, nil, false
	}
}

// TagBitsForVariantCount 返回按变体数量选择的最小字节宽整数宽度；空 enum 不存储 tag。
func TagBitsForVariantCount(count int) uint32 {
	switch {
	case count <= 0:
		return 0
	case count <= 1<<8:
		return 8
	case count <= 1<<16:
		return 16
	case count <= 1<<32:
		return 32
	default:
		return 64
	}
}

type Str struct{}

func (Str) typeNode()      {}
func (Str) String() string { return "str" }

type Float struct {
	Bits uint32
}

func (Float) typeNode() {}
func (t Float) String() string {
	return fmt.Sprintf("f%d", t.Bits)
}

// MetaType 是编译期专用类型 `type`：其值为一个具体类型值，不能出现在运行期位置。
type MetaType struct{}

func (MetaType) typeNode()      {}
func (MetaType) String() string { return "type" }

// Unit 是表达式位置上的 unit 结果类型，仅用于赋值表达式；不能存储到绑定中。
type Unit struct{}

func (Unit) typeNode()      {}
func (Unit) String() string { return "unit" }

// Self 是 trait/impl 上下文中的实现类型占位符；只能在方法签名与默认方法体中解析。
type Self struct{}

func (Self) typeNode()      {}
func (Self) String() string { return "Self" }

// Ptr 是 LIR 与后端使用的内部指针类型；Elem 为 nil 时表示无类型原始指针。
// 它不暴露给语言语法，也不参与用户类型检查。
type Ptr struct {
	Elem Type
}

func (*Ptr) typeNode() {}
func (p *Ptr) String() string {
	if p == nil || p.Elem == nil {
		return "ptr"
	}
	return "*" + p.Elem.String()
}

// Ref 表示单层借用类型 &T / &mut T。Elem 不能是另一个 Ref。
type Ref struct {
	Elem      Type
	Mutable   bool
	cachedKey string
}

func (*Ref) typeNode() {}

func (r *Ref) String() string { return formatType(r, make(map[Type]bool)) }

// Projection 表示 trait 声明上下文中尚未具体化的关联类型 Self::Item。
type Projection struct {
	Trait     string
	Name      string
	cachedKey string
}

func (*Projection) typeNode() {}

func (p *Projection) String() string { return "Self::" + p.Name }

// Function 表示函数类型 (...params) -> result；顶层函数与闭包共享该类型。
type Function struct {
	Params    []Type
	Result    Type
	cachedKey string
}

func (*Function) typeNode() {}

func (f *Function) String() string { return formatType(f, make(map[Type]bool)) }

// FormatOptions 控制类型文本渲染的钩子；零值保持默认格式。
type FormatOptions struct {
	// NominalName 可替换某个名义类型的默认渲染；handled 为 true 时 text 作为
	// 整个名义类型的文本（不再展开类型实参）。
	NominalName func(*Nominal) (text string, handled bool)
	// ArrayLengthParam 映射 ArrayPattern 的长度参数名。
	ArrayLengthParam func(string) string
}

// FormatType 按 opts 渲染类型文本，使用当前遍历路径避免递归类型无限展开。
func FormatType(t Type, opts FormatOptions) string {
	return formatTypeOptions(t, make(map[Type]bool), opts)
}

// formatType 渲染类型文本；visiting 记录递归路径，避免递归函数类型导致无限展开。
func formatType(t Type, visiting map[Type]bool) string {
	return formatTypeOptions(t, visiting, FormatOptions{})
}

func formatTypeOptions(t Type, visiting map[Type]bool, opts FormatOptions) string {
	if t == nil {
		return "<nil>"
	}
	if visiting[t] {
		return "..."
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t := t.(type) {
	case Bool:
		return "bool"
	case Int:
		return t.String()
	case Float:
		return fmt.Sprintf("f%d", t.Bits)
	case Str:
		return "str"
	case Unit:
		return "unit"
	case Never:
		return "never"
	case *Nominal:
		if opts.NominalName != nil {
			if text, handled := opts.NominalName(t); handled {
				return text
			}
		}
		if len(t.TypeArgs) > 0 {
			result := t.Name + "<"
			for i, arg := range t.TypeArgs {
				if i > 0 {
					result += ", "
				}
				result += formatTypeOptions(arg, visiting, opts)
			}
			return result + ">"
		}
		return t.Name
	case *Tuple:
		if len(t.Elems) == 0 {
			return "()"
		}
		result := "("
		for i, elem := range t.Elems {
			if i > 0 {
				result += ", "
			}
			result += formatTypeOptions(elem, visiting, opts)
		}
		return result + ")"
	case *Array:
		return fmt.Sprintf("[%d]%s", t.Length, formatTypeOptions(t.Elem, visiting, opts))
	case *ArrayPattern:
		length := t.LengthParam
		if opts.ArrayLengthParam != nil {
			length = opts.ArrayLengthParam(length)
		}
		return fmt.Sprintf("[%s]%s", length, formatTypeOptions(t.Elem, visiting, opts))
	case *Struct:
		if len(t.Fields) == 0 {
			return "struct {}"
		}
		result := "struct {"
		for i, field := range t.Fields {
			if i > 0 {
				result += ","
			}
			result += " " + field.Name + ": " + formatTypeOptions(field.Type, visiting, opts)
		}
		return result + " }"
	case *Enum:
		if len(t.Variants) == 0 {
			return "enum {}"
		}
		result := "enum {"
		for i, variant := range t.Variants {
			if i > 0 {
				result += ","
			}
			result += " " + variant.Name
			if variant.Type != nil {
				result += ": " + formatTypeOptions(variant.Type, visiting, opts)
			}
		}
		return result + " }"
	case MetaType:
		return "type"
	case Self:
		return "Self"
	case *Projection:
		return "Self::" + t.Name
	case *Ref:
		if t.Mutable {
			return "&mut " + formatTypeOptions(t.Elem, visiting, opts)
		}
		return "&" + formatTypeOptions(t.Elem, visiting, opts)
	case *Ptr:
		if t.Elem == nil {
			return "ptr"
		}
		return "*" + formatTypeOptions(t.Elem, visiting, opts)
	case *Function:
		result := "("
		for i, param := range t.Params {
			if i > 0 {
				result += ", "
			}
			result += formatTypeOptions(param, visiting, opts)
		}
		result += ") -> "
		if t.Result == nil {
			return result + "unit"
		}
		return result + formatTypeOptions(t.Result, visiting, opts)
	case *ConstArg:
		return t.String()
	default:
		return fmt.Sprintf("<%T>", t)
	}
}

// Never 表示总是终止当前控制流的表达式/语句类型（return/break/continue 等）。
type Never struct{}

func (Never) typeNode()      {}
func (Never) String() string { return "never" }

var (
	SelfType  = Self{}
	BoolType  = Bool{}
	UnitType  = Unit{}
	NeverType = Never{}
	I8        = Int{Bits: 8, Signed: true}
	I16       = Int{Bits: 16, Signed: true}
	I32       = Int{Bits: 32, Signed: true}
	I64       = Int{Bits: 64, Signed: true}
	U8        = Int{Bits: 8, Signed: false}
	U16       = Int{Bits: 16, Signed: false}
	U32       = Int{Bits: 32, Signed: false}
	U64       = Int{Bits: 64, Signed: false}
	F32       = Float{Bits: 32}
	F64       = Float{Bits: 64}
	StrType   = Str{}
	Usize     = Int{Bits: uint32(bits.UintSize), Signed: false, Word: true}
	Isize     = Int{Bits: uint32(bits.UintSize), Signed: true, Word: true}
)

// IsMetaType 报告类型是否是编译期专用类型值类型 `type`。
func IsMetaType(t Type) bool {
	_, ok := t.(MetaType)
	return ok
}

func Builtin(name string) (Type, bool) {
	switch name {
	case "bool":
		return BoolType, true
	case "i8":
		return I8, true
	case "i16":
		return I16, true
	case "i32":
		return I32, true
	case "i64":
		return I64, true
	case "u8":
		return U8, true
	case "u16":
		return U16, true
	case "u32":
		return U32, true
	case "u64":
		return U64, true
	case "usize":
		return Usize, true
	case "isize":
		return Isize, true
	case "f32":
		return F32, true
	case "f64":
		return F64, true
	case "str":
		return StrType, true
	case "unit":
		return UnitType, true
	case "type":
		return MetaType{}, true
	default:
		return nil, false
	}
}

// Equal 报告两个类型是否具有相同的规范键。Equal 与 Key 共用同一套规范编码，
// 因此结构相同的递归类型（不同指针）相等，而不同名义身份、投影或 const 实参不等。
func Equal(a, b Type) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a == b {
		return true
	}
	return Key(a) == Key(b)
}

func IsNever(t Type) bool {
	_, ok := t.(Never)
	return ok
}
