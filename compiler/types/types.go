package types

import (
	"fmt"
	"math/bits"

	"github.com/kkkunny/Sim/compiler/reader"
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

// Unit 是表达式位置上的 unit 结果类型，仅用于赋值表达式；不能存储到绑定中。
// Nominal 表示名义新类型 type Name T：与底层类型不同、按声明身份判定等价。
// GenericKey/TypeArgs 非空时表示标准库预导入泛型类型的实例（如 Option<i32>）。
type Nominal struct {
	Name       string
	Underlying Type
	GenericKey string
	TypeArgs   []Type
	MustUse    bool
	// Copy 表示该名义类型通过语义分析的结构条件检查并显式实现了 Copy。
	// 用户声明的名义类型即使底层/字段全是 Copy，也必须显式 impl Copy。
	Copy bool
	// ReprC 表示该 nominal 是 @repr(c) struct，采用 C ABI 字段布局并可用于 ABI 边界。
	ReprC bool
	// Opaque 表示该 nominal 是 @opaque 外部不透明句柄（指针宽度，Copy 且无零值）。
	Opaque bool
}

func (*Nominal) typeNode()        {}
func (n *Nominal) String() string { return formatType(n, make(map[Type]bool)) }

// IsMustUse 报告类型是否在类型声明上标注了 @must_use。
func IsMustUse(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && n.MustUse
}

// IsPreludeGenericName 报告名字是否是预导入的泛型枚举。
func IsPreludeGenericName(name string) bool {
	return name == "Option" || name == "Result"
}

// PreludeGenericArity 返回预导入泛型枚举的类型参数个数。
func PreludeGenericArity(name string) (int, bool) {
	switch name {
	case "Option":
		return 1, true
	case "Result":
		return 2, true
	default:
		return 0, false
	}
}

func preludeGenericKey(name string) string {
	return "std::prelude::" + name
}

// InstantiatePreludeGeneric 用具体类型实参构造预导入泛型枚举实例。
func InstantiatePreludeGeneric(name string, args []Type) (*Nominal, bool) {
	arity, ok := PreludeGenericArity(name)
	if !ok || len(args) != arity {
		return nil, false
	}
	var variants []EnumVariant
	switch name {
	case "Option":
		variants = []EnumVariant{
			{Name: "None", Discriminant: 0},
			{Name: "Some", Type: args[0], Discriminant: 1},
		}
	case "Result":
		variants = []EnumVariant{
			{Name: "Ok", Type: args[0], Discriminant: 0},
			{Name: "Err", Type: args[1], Discriminant: 1},
		}
	default:
		return nil, false
	}
	en := &Enum{
		PackagePath: "std",
		Variants:    variants,
		TagBits:     TagBitsForVariantCount(len(variants)),
	}
	nominal := &Nominal{
		Name:       name,
		Underlying: en,
		GenericKey: preludeGenericKey(name),
		TypeArgs:   append([]Type(nil), args...),
		MustUse:    true,
	}
	return nominal, true
}

var preludeOrdering = &Nominal{
	Name: "Ordering",
	Underlying: &Enum{
		PackagePath: "std",
		Variants: []EnumVariant{
			{Name: "Less", Discriminant: 0},
			{Name: "Equal", Discriminant: 1},
			{Name: "Greater", Discriminant: 2},
		},
		TagBits: TagBitsForVariantCount(3),
	},
}

// PreludeOrdering 返回标准库预导入的 Ordering 枚举类型。
func PreludeOrdering() Type {
	return preludeOrdering
}

// Underlying 递归剥去名义包装，返回最底层类型。
func Underlying(t Type) Type {
	for {
		n, ok := t.(*Nominal)
		if !ok || n.Underlying == nil {
			return t
		}
		t = n.Underlying
	}
}

type Tuple struct {
	Elems []Type
}

func (*Tuple) typeNode()        {}
func (t *Tuple) String() string { return formatType(t, make(map[Type]bool)) }

func NewTuple(elems []Type) *Tuple {
	return &Tuple{Elems: elems}
}

type Array struct {
	Length uint64
	Elem   Type
}

func (*Array) typeNode()        {}
func (a *Array) String() string { return formatType(a, make(map[Type]bool)) }

func NewArray(length uint64, elem Type) *Array {
	return &Array{Length: length, Elem: elem}
}

type StructField struct {
	Name    string
	Type    Type
	Pub     bool
	Mutable bool
	Pos     reader.Position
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
	Pos          reader.Position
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

type Unit struct{}

func (Unit) typeNode()      {}
func (Unit) String() string { return "unit" }

// Self 是 trait/impl 上下文中的实现类型占位符；只能在方法签名与默认方法体中解析。
type Self struct{}

func (Self) typeNode()      {}
func (Self) String() string { return "Self" }

// Ref 表示单层借用类型 &T / &mut T。Elem 不能是另一个 Ref。
type Ref struct {
	Elem    Type
	Mutable bool
}

func (*Ref) typeNode() {}

func (r *Ref) String() string { return formatType(r, make(map[Type]bool)) }

// Projection 表示 trait 声明上下文中尚未具体化的关联类型 Self::Item。
type Projection struct {
	Trait string
	Name  string
}

func (*Projection) typeNode() {}

func (p *Projection) String() string { return "Self::" + p.Name }

// Function 表示函数类型 (...params) -> result；顶层函数与闭包共享该类型。
type Function struct {
	Params []Type
	Result Type
}

func (*Function) typeNode() {}

func (f *Function) String() string { return formatType(f, make(map[Type]bool)) }

// formatType 渲染类型文本；visiting 记录递归路径，避免递归函数类型导致无限展开。
func formatType(t Type, visiting map[Type]bool) string {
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
		if t.GenericKey != "" || len(t.TypeArgs) > 0 {
			result := t.Name + "<"
			for i, arg := range t.TypeArgs {
				if i > 0 {
					result += ", "
				}
				result += formatType(arg, visiting)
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
			result += formatType(elem, visiting)
		}
		return result + ")"
	case *Array:
		return fmt.Sprintf("[%d]%s", t.Length, formatType(t.Elem, visiting))
	case *Struct:
		if len(t.Fields) == 0 {
			return "struct {}"
		}
		result := "struct {"
		for i, field := range t.Fields {
			if i > 0 {
				result += ","
			}
			result += " " + field.Name + ": " + formatType(field.Type, visiting)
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
				result += ": " + formatType(variant.Type, visiting)
			}
		}
		return result + " }"
	case Self:
		return "Self"
	case *Projection:
		return "Self::" + t.Name
	case *Ref:
		if t.Mutable {
			return "&mut " + formatType(t.Elem, visiting)
		}
		return "&" + formatType(t.Elem, visiting)
	case *Function:
		result := "("
		for i, param := range t.Params {
			if i > 0 {
				result += ", "
			}
			result += formatType(param, visiting)
		}
		result += ") -> "
		if t.Result == nil {
			return result + "unit"
		}
		return result + formatType(t.Result, visiting)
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
	default:
		return nil, false
	}
}

func Equal(a, b Type) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a == b {
		return true
	}
	if na, ok := a.(*Nominal); ok {
		nb, ok := b.(*Nominal)
		if !ok {
			return false
		}
		if na.GenericKey != "" || nb.GenericKey != "" {
			if na.GenericKey == "" || na.GenericKey != nb.GenericKey || len(na.TypeArgs) != len(nb.TypeArgs) {
				return false
			}
			for i := range na.TypeArgs {
				if !Equal(na.TypeArgs[i], nb.TypeArgs[i]) {
					return false
				}
			}
			return true
		}
		return na == nb
	}
	if aa, ok := a.(*Array); ok {
		ab, ok := b.(*Array)
		return ok && aa.Length == ab.Length && Equal(aa.Elem, ab.Elem)
	}
	if ta, ok := a.(*Tuple); ok {
		tb, ok := b.(*Tuple)
		if !ok || len(ta.Elems) != len(tb.Elems) {
			return false
		}
		for i := range ta.Elems {
			if !Equal(ta.Elems[i], tb.Elems[i]) {
				return false
			}
		}
		return true
	}
	if pa, ok := a.(*Projection); ok {
		pb, ok := b.(*Projection)
		return ok && pa.Trait == pb.Trait && pa.Name == pb.Name
	}
	if ra, ok := a.(*Ref); ok {
		rb, ok := b.(*Ref)
		return ok && ra.Mutable == rb.Mutable && Equal(ra.Elem, rb.Elem)
	}
	if fa, ok := a.(*Function); ok {
		fb, ok := b.(*Function)
		if !ok || len(fa.Params) != len(fb.Params) || !Equal(fa.Result, fb.Result) {
			return false
		}
		for i := range fa.Params {
			if !Equal(fa.Params[i], fb.Params[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}

func IsNever(t Type) bool {
	_, ok := t.(Never)
	return ok
}

// HasZero 报告类型是否具有零值。暂无零值类型将在后续特性中加入。
func HasZero(t Type) bool {
	return hasZero(t, make(map[Type]bool))
}

func hasZero(t Type, visiting map[Type]bool) bool {
	if t == nil {
		return false
	}
	if visiting[t] {
		// 递归环只能经由函数类型等间接构造形成；环上假定可构造零值。
		return true
	}
	visiting[t] = true
	switch t := t.(type) {
	case *Nominal:
		if t.Underlying == nil {
			return false
		}
		return hasZero(t.Underlying, visiting)
	case Bool, Int, Float, Str:
		return true
	case *Array:
		if t.Length == 0 {
			return true
		}
		return hasZero(t.Elem, visiting)
	case *Tuple:
		for _, elem := range t.Elems {
			if !hasZero(elem, visiting) {
				return false
			}
		}
		return true
	case *Struct:
		for _, field := range t.Fields {
			if !hasZero(field.Type, visiting) {
				return false
			}
		}
		return true
	case *Enum:
		if len(t.Variants) == 0 {
			return false
		}
		first := t.Variants[0]
		return first.Type == nil || hasZero(first.Type, visiting)
	case *Ref:
		return false
	case *Function:
		if t.Result == nil || Equal(t.Result, UnitType) {
			return true
		}
		return hasZero(t.Result, visiting)
	default:
		return false
	}
}
