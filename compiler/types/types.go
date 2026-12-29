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

// Unit 是表达式位置上的 unit 结果类型，仅用于赋值表达式；不能存储到绑定中。
// ConstKind 是编译期泛型实参值的类别（仅标量编译期值可作泛型实参）。
type ConstKind uint8

const (
	ConstInt ConstKind = iota + 1
	ConstBool
	ConstFloat
	ConstStr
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
}

func (*Nominal) typeNode()        {}
func (n *Nominal) String() string { return formatType(n, make(map[Type]bool)) }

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

type Array struct {
	Length uint64
	Elem   Type
}

func (*Array) typeNode()        {}
func (a *Array) String() string { return formatType(a, make(map[Type]bool)) }

// ArrayPattern 仅用于泛型 impl 目标模式中长度由 const 泛型参数决定的数组类型。
type ArrayPattern struct {
	LengthParam string
	LengthType  Type
	Elem        Type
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
// Key 返回类型的稳定规范键，用于泛型实例缓存与去重。
func Key(t Type) string {
	return typeKey(t, make(map[Type]bool))
}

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
		if len(t.TypeArgs) > 0 {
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
	case *ArrayPattern:
		return fmt.Sprintf("[%s]%s", t.LengthParam, formatType(t.Elem, visiting))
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
	case MetaType:
		return "type"
	case Self:
		return "Self"
	case *Projection:
		return "Self::" + t.Name
	case *Ref:
		if t.Mutable {
			return "&mut " + formatType(t.Elem, visiting)
		}
		return "&" + formatType(t.Elem, visiting)
	case *Ptr:
		if t.Elem == nil {
			return "ptr"
		}
		return "*" + formatType(t.Elem, visiting)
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

func Equal(a, b Type) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a == b {
		return true
	}
	if isScalarType(a) || isScalarType(b) {
		return false
	}
	return equalTypes(a, b, make(map[[2]Type]bool))
}

func isScalarType(t Type) bool {
	switch t.(type) {
	case Bool, Int, Float, Str, Unit, Never, Self, MetaType:
		return true
	default:
		return false
	}
}

func equalTypes(a, b Type, seen map[[2]Type]bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a == b {
		return true
	}
	pair := [2]Type{a, b}
	if seen[pair] {
		return true
	}
	seen[pair] = true
	if na, ok := a.(*Nominal); ok {
		nb, ok := b.(*Nominal)
		if !ok {
			return false
		}
		if na.PackagePath != nb.PackagePath || na.Name != nb.Name || len(na.TypeArgs) != len(nb.TypeArgs) {
			return false
		}
		for i := range na.TypeArgs {
			if !equalTypes(na.TypeArgs[i], nb.TypeArgs[i], seen) {
				return false
			}
		}
		return true
	}
	if aa, ok := a.(*Array); ok {
		ab, ok := b.(*Array)
		return ok && aa.Length == ab.Length && equalTypes(aa.Elem, ab.Elem, seen)
	}
	if aa, ok := a.(*ArrayPattern); ok {
		ab, ok := b.(*ArrayPattern)
		return ok && aa.LengthParam == ab.LengthParam && equalTypes(aa.LengthType, ab.LengthType, seen) && equalTypes(aa.Elem, ab.Elem, seen)
	}
	if ta, ok := a.(*Tuple); ok {
		tb, ok := b.(*Tuple)
		if !ok || len(ta.Elems) != len(tb.Elems) {
			return false
		}
		for i := range ta.Elems {
			if !equalTypes(ta.Elems[i], tb.Elems[i], seen) {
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
		return ok && ra.Mutable == rb.Mutable && equalTypes(ra.Elem, rb.Elem, seen)
	}
	if pa, ok := a.(*Ptr); ok {
		pb, ok := b.(*Ptr)
		if !ok || (pa.Elem == nil) != (pb.Elem == nil) {
			return false
		}
		return pa.Elem == nil || equalTypes(pa.Elem, pb.Elem, seen)
	}
	if fa, ok := a.(*Function); ok {
		fb, ok := b.(*Function)
		if !ok || len(fa.Params) != len(fb.Params) || !equalTypes(fa.Result, fb.Result, seen) {
			return false
		}
		for i := range fa.Params {
			if !equalTypes(fa.Params[i], fb.Params[i], seen) {
				return false
			}
		}
		return true
	}
	if ca, ok := a.(*ConstArg); ok {
		cb, ok := b.(*ConstArg)
		if !ok || ca == nil || cb == nil {
			return ca == cb
		}
		if ca.Value.Kind != cb.Value.Kind || ca.Value.Int != cb.Value.Int ||
			ca.Value.Bool != cb.Value.Bool || ca.Value.Float != cb.Value.Float || ca.Value.Str != cb.Value.Str {
			return false
		}
		return equalTypes(ca.ValueType, cb.ValueType, seen)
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
