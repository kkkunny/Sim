package types

import (
	"fmt"
	"strings"
)

// NominalKey 是名义类型在程序中的稳定身份：声明它的包路径与名字。
type NominalKey struct {
	PackagePath string
	Name        string
}

func (k NominalKey) String() string {
	if k.PackagePath == "" {
		return k.Name
	}
	return k.PackagePath + "::" + k.Name
}

// NominalInfo 保存名义类型的语义属性；这些属性属于类型上下文，而不存放在类型节点上。
type NominalInfo struct {
	MustUse bool
	ReprC   bool
	Opaque  bool
	Copy    bool
	// CopyIfArgs 表示泛型名义类型在全部类型实参都是 Copy 时结构上为 Copy
	// （例如标准库预导入的 Option/Result）。待显式泛型 impl 落地后可移入 trait 求解。
	CopyIfArgs bool
}

// Context 持有一次编译中的所有类型定义，负责类型驻留、规范化与属性查询。
type Context struct {
	nominals    map[string]*Nominal
	infos       map[string]NominalInfo
	tuples      map[string]*Tuple
	arrays      map[string]*Array
	refs        map[string]*Ref
	functions   map[string]*Function
	projections map[string]*Projection
}

func NewContext() *Context {
	return &Context{
		nominals:    make(map[string]*Nominal),
		infos:       make(map[string]NominalInfo),
		tuples:      make(map[string]*Tuple),
		arrays:      make(map[string]*Array),
		refs:        make(map[string]*Ref),
		functions:   make(map[string]*Function),
		projections: make(map[string]*Projection),
	}
}

// Nominal 返回 key 对应的规范非泛型名义类型；不存在时创建占位定义。
func (c *Context) Nominal(key NominalKey) *Nominal {
	return c.nominalInstance(key, nil)
}

// GenericNominal 返回 key 与类型实参对应的规范泛型实例。
func (c *Context) GenericNominal(key NominalKey, args []Type) *Nominal {
	return c.nominalInstance(key, args)
}

func (c *Context) nominalInstance(key NominalKey, args []Type) *Nominal {
	internKey := nominalInstanceKey(key.PackagePath, key.Name, args)
	if existing, ok := c.nominals[internKey]; ok {
		return existing
	}
	n := &Nominal{
		PackagePath: key.PackagePath,
		Name:        key.Name,
		TypeArgs:    append([]Type(nil), args...),
	}
	c.nominals[internKey] = n
	return n
}

func nominalInstanceKey(packagePath, name string, args []Type) string {
	var b strings.Builder
	writeKeyPart(&b, packagePath)
	writeKeyPart(&b, name)
	if len(args) > 0 {
		b.WriteByte('(')
		visiting := make(map[Type]bool)
		for _, arg := range args {
			writeKeyPart(&b, typeKey(arg, visiting))
		}
		b.WriteByte(')')
	}
	return b.String()
}

func nominalKeyOf(n *Nominal) string {
	if n == nil {
		return ""
	}
	return nominalInstanceKey(n.PackagePath, n.Name, n.TypeArgs)
}

// SetNominalUnderlying 为已驻留的名义类型设置底层表示。
func (c *Context) SetNominalUnderlying(n *Nominal, underlying Type) {
	if n == nil {
		return
	}
	n.Underlying = underlying
}

func (c *Context) NominalInfo(n *Nominal) NominalInfo {
	if n == nil {
		return NominalInfo{}
	}
	return c.infos[nominalKeyOf(n)]
}

func (c *Context) SetNominalInfo(n *Nominal, info NominalInfo) {
	if n == nil {
		return
	}
	c.infos[nominalKeyOf(n)] = info
}

func (c *Context) IsMustUse(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && c.NominalInfo(n).MustUse
}

func (c *Context) IsReprC(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && c.NominalInfo(n).ReprC
}

func (c *Context) IsOpaque(t Type) bool {
	n, ok := t.(*Nominal)
	return ok && c.NominalInfo(n).Opaque
}

// IsCopy 报告类型在上下文语义下是否具有 Copy 语义。
func (c *Context) IsCopy(t Type) bool {
	switch t := t.(type) {
	case Bool, Int, Float, Unit, MetaType:
		return true
	case Str, Never, Self:
		return false
	case *Ref:
		return t != nil && !t.Mutable
	case *Tuple:
		if t == nil {
			return false
		}
		for _, elem := range t.Elems {
			if !c.IsCopy(elem) {
				return false
			}
		}
		return true
	case *Array:
		if t == nil {
			return false
		}
		return c.IsCopy(t.Elem)
	case *Nominal:
		if t == nil {
			return false
		}
		info := c.NominalInfo(t)
		if info.Opaque || info.Copy {
			return true
		}
		if info.CopyIfArgs {
			for _, arg := range t.TypeArgs {
				if !c.IsCopy(arg) {
					return false
				}
			}
			return true
		}
		return false
	default:
		return false
	}
}

func (c *Context) Tuple(elems []Type) *Tuple {
	key := tupleKey(elems, make(map[Type]bool))
	if existing, ok := c.tuples[key]; ok {
		return existing
	}
	t := &Tuple{Elems: append([]Type(nil), elems...)}
	c.tuples[key] = t
	return t
}

func (c *Context) Array(length uint64, elem Type) *Array {
	key := fmt.Sprintf("%d:%s", length, typeKey(elem, make(map[Type]bool)))
	if existing, ok := c.arrays[key]; ok {
		return existing
	}
	t := &Array{Length: length, Elem: elem}
	c.arrays[key] = t
	return t
}

func (c *Context) Ref(elem Type, mutable bool) *Ref {
	key := typeKey(&Ref{Elem: elem, Mutable: mutable}, make(map[Type]bool))
	if existing, ok := c.refs[key]; ok {
		return existing
	}
	t := &Ref{Elem: elem, Mutable: mutable}
	c.refs[key] = t
	return t
}

func (c *Context) Function(params []Type, result Type) *Function {
	key := functionKey(params, result, make(map[Type]bool))
	if existing, ok := c.functions[key]; ok {
		return existing
	}
	t := &Function{Params: append([]Type(nil), params...), Result: result}
	c.functions[key] = t
	return t
}

// NewFunctionPlaceholder 创建未驻留的函数类型占位符，仅供递归函数类型别名在解析期间回填。
func (c *Context) NewFunctionPlaceholder() *Function {
	return &Function{}
}

func (c *Context) Projection(trait, name string) *Projection {
	var b strings.Builder
	b.WriteString("P")
	writeKeyPart(&b, trait)
	writeKeyPart(&b, name)
	key := b.String()
	if existing, ok := c.projections[key]; ok {
		return existing
	}
	t := &Projection{Trait: trait, Name: name}
	c.projections[key] = t
	return t
}

func (c *Context) NewStruct(packagePath string, fields []StructField) *Struct {
	return &Struct{PackagePath: packagePath, Fields: append([]StructField(nil), fields...)}
}

func (c *Context) NewEnum(packagePath string, variants []EnumVariant, tagBits uint32) *Enum {
	return &Enum{PackagePath: packagePath, Variants: append([]EnumVariant(nil), variants...), TagBits: tagBits}
}

func tupleKey(elems []Type, visiting map[Type]bool) string {
	var b strings.Builder
	b.WriteString("T(")
	for _, elem := range elems {
		writeKeyPart(&b, typeKey(elem, visiting))
	}
	b.WriteByte(')')
	return b.String()
}

func functionKey(params []Type, result Type, visiting map[Type]bool) string {
	var b strings.Builder
	b.WriteString("F(")
	for _, param := range params {
		writeKeyPart(&b, typeKey(param, visiting))
	}
	b.WriteString(")->")
	writeKeyPart(&b, typeKey(result, visiting))
	return b.String()
}

func writeKeyPart(b *strings.Builder, part string) {
	fmt.Fprintf(b, "%d:%s", len(part), part)
}

func typeKey(t Type, visiting map[Type]bool) string {
	if t == nil {
		return "nil"
	}
	if _, ok := t.(*Nominal); !ok {
		if visiting[t] {
			return fmt.Sprintf("@%p", t)
		}
	}
	switch t := t.(type) {
	case Bool:
		return "bool"
	case Int:
		return fmt.Sprintf("int:%d:%t:%t", t.Bits, t.Signed, t.Word)
	case Float:
		return fmt.Sprintf("float:%d", t.Bits)
	case Str:
		return "str"
	case Unit:
		return "unit"
	case Never:
		return "never"
	case MetaType:
		return "meta:type"
	case Self:
		return "self"
	case *Nominal:
		if t == nil {
			return "nominal:nil"
		}
		if visiting[t] {
			return fmt.Sprintf("@%p", t)
		}
		visiting[t] = true
		defer delete(visiting, t)
		var b strings.Builder
		b.WriteString("N")
		writeKeyPart(&b, t.PackagePath)
		writeKeyPart(&b, t.Name)
		if len(t.TypeArgs) > 0 {
			b.WriteByte('(')
			for _, arg := range t.TypeArgs {
				writeKeyPart(&b, typeKey(arg, visiting))
			}
			b.WriteByte(')')
		}
		return b.String()
	case *Tuple:
		if t == nil {
			return "tuple:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		var b strings.Builder
		b.WriteString("T(")
		for _, elem := range t.Elems {
			writeKeyPart(&b, typeKey(elem, visiting))
		}
		b.WriteByte(')')
		return b.String()
	case *Array:
		if t == nil {
			return "array:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		return fmt.Sprintf("A%d:%s", t.Length, typeKey(t.Elem, visiting))
	case *ArrayPattern:
		if t == nil {
			return "arraypattern:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		return fmt.Sprintf("AP%s:%s:%s", t.LengthParam, typeKey(t.LengthType, visiting), typeKey(t.Elem, visiting))
	case *Struct:
		if t == nil {
			return "struct:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		var b strings.Builder
		b.WriteString("S")
		writeKeyPart(&b, t.PackagePath)
		for _, field := range t.Fields {
			writeKeyPart(&b, field.Name)
			writeKeyPart(&b, typeKey(field.Type, visiting))
			if field.Pub {
				b.WriteByte('p')
			} else {
				b.WriteByte('-')
			}
			if field.Mutable {
				b.WriteByte('m')
			} else {
				b.WriteByte('-')
			}
		}
		return b.String()
	case *Enum:
		if t == nil {
			return "enum:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		var b strings.Builder
		b.WriteString("E")
		writeKeyPart(&b, t.PackagePath)
		fmt.Fprintf(&b, "%d:", t.TagBits)
		for _, variant := range t.Variants {
			writeKeyPart(&b, variant.Name)
			writeKeyPart(&b, typeKey(variant.Type, visiting))
			fmt.Fprintf(&b, "%d;", variant.Discriminant)
		}
		return b.String()
	case *Ref:
		if t == nil {
			return "ref:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		return fmt.Sprintf("&%t:%s", t.Mutable, typeKey(t.Elem, visiting))
	case *Ptr:
		if t == nil {
			return "ptr:nil"
		}
		if t.Elem == nil {
			return "ptr"
		}
		return "p:" + typeKey(t.Elem, visiting)
	case *Projection:
		if t == nil {
			return "projection:nil"
		}
		return "P" + t.Trait + "::" + t.Name
	case *Function:
		if t == nil {
			return "function:nil"
		}
		visiting[t] = true
		defer delete(visiting, t)
		var b strings.Builder
		b.WriteString("F(")
		for _, param := range t.Params {
			writeKeyPart(&b, typeKey(param, visiting))
		}
		b.WriteString(")->")
		writeKeyPart(&b, typeKey(t.Result, visiting))
		return b.String()
	case *ConstArg:
		if t == nil {
			return "const:nil"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "C%d:%d:%t:%g:", t.Value.Kind, t.Value.Int, t.Value.Bool, t.Value.Float)
		writeKeyPart(&b, t.Value.Str)
		writeKeyPart(&b, typeKey(t.ValueType, visiting))
		return b.String()
	default:
		return fmt.Sprintf("%T", t)
	}
}
