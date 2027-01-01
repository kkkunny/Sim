package types

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// canonicalNaNBits 是所有 NaN 在类型身份中的唯一规范位模式。
const canonicalNaNBits uint64 = 0x7ff8000000000000

// canonicalFloatBits 返回 float64 的类型身份规范位模式：-0.0 与 +0.0 等价，
// 所有 NaN（忽略 payload/signaling）等价，其余值按 IEEE-754 位模式比较。
func canonicalFloatBits(f float64) uint64 {
	if math.IsNaN(f) {
		return canonicalNaNBits
	}
	if f == 0 {
		return 0
	}
	return math.Float64bits(f)
}

// writeKeyPart 以长度前缀编码一个字符串片段，确保任意分隔符、冒号或空串都不会造成歧义。
func writeKeyPart(b *strings.Builder, part string) {
	b.WriteString(strconv.Itoa(len(part)))
	b.WriteByte(':')
	b.WriteString(part)
}

func writeKeyUint(b *strings.Builder, n uint64) {
	b.WriteString(strconv.FormatUint(n, 10))
	b.WriteByte(';')
}

func writeKeyBool(b *strings.Builder, v bool) {
	if v {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(';')
}

func writeConstValueKey(b *strings.Builder, v ConstValue) {
	writeKeyUint(b, uint64(v.Kind))
	switch v.Kind {
	case ConstInt:
		b.WriteString("i")
		writeKeyUint(b, v.Int)
	case ConstBool:
		b.WriteString("b")
		writeKeyBool(b, v.Bool)
	case ConstFloat:
		b.WriteString("f")
		writeKeyUint(b, canonicalFloatBits(v.Float))
	case ConstStr:
		b.WriteString("s")
		writeKeyPart(b, v.Str)
	default:
		// 未知类别保留全部原始字段，避免丢失信息；已知类别只编码其有效字段。
		b.WriteString("x")
		writeKeyUint(b, v.Int)
		writeKeyBool(b, v.Bool)
		writeKeyUint(b, canonicalFloatBits(v.Float))
		writeKeyPart(b, v.Str)
	}
}

type typeGraphNode struct {
	label string
	edges []int
}

type typeGraph struct {
	nodes []typeGraphNode
	ids   map[Type]int
}

func newTypeGraph() *typeGraph {
	return &typeGraph{ids: make(map[Type]int)}
}

func (g *typeGraph) node(t Type) int {
	if id, ok := g.ids[t]; ok {
		return id
	}
	id := len(g.nodes)
	g.ids[t] = id
	g.nodes = append(g.nodes, typeGraphNode{})
	label, children := typeNodeShape(t)
	g.nodes[id].label = label
	if len(children) > 0 {
		edges := make([]int, len(children))
		for i, child := range children {
			edges[i] = g.node(child)
		}
		g.nodes[id].edges = edges
	}
	return id
}

func intShapeLabel(t Int) string {
	var b strings.Builder
	b.WriteString("int:")
	writeKeyUint(&b, uint64(t.Bits))
	writeKeyBool(&b, t.Signed)
	writeKeyBool(&b, t.Word)
	return b.String()
}

func floatShapeLabel(t Float) string {
	var b strings.Builder
	b.WriteString("float:")
	writeKeyUint(&b, uint64(t.Bits))
	return b.String()
}

func typeNodeShape(t Type) (string, []Type) {
	if t == nil {
		return "nil", nil
	}
	switch t := t.(type) {
	case Bool:
		return "bool", nil
	case Int:
		return intShapeLabel(t), nil
	case Float:
		return floatShapeLabel(t), nil
	case Str:
		return "str", nil
	case Unit:
		return "unit", nil
	case Never:
		return "never", nil
	case MetaType:
		return "meta", nil
	case Self:
		return "self", nil
	case *Nominal:
		if t == nil {
			return "nilptr:Nominal", nil
		}
		var b strings.Builder
		if t.variant {
			b.WriteString("NominalVariant")
		} else {
			b.WriteString("Nominal")
		}
		writeKeyPart(&b, t.PackagePath)
		writeKeyPart(&b, t.Name)
		writeKeyUint(&b, uint64(len(t.TypeArgs)))
		if !t.variant {
			return b.String(), t.TypeArgs
		}
		children := make([]Type, 0, len(t.TypeArgs)+1)
		children = append(children, t.TypeArgs...)
		children = append(children, t.Underlying)
		return b.String(), children
	case *Tuple:
		if t == nil {
			return "nilptr:Tuple", nil
		}
		var b strings.Builder
		b.WriteString("Tuple")
		writeKeyUint(&b, uint64(len(t.Elems)))
		return b.String(), t.Elems
	case *Array:
		if t == nil {
			return "nilptr:Array", nil
		}
		var b strings.Builder
		b.WriteString("Array")
		writeKeyUint(&b, t.Length)
		return b.String(), []Type{t.Elem}
	case *ArrayPattern:
		if t == nil {
			return "nilptr:ArrayPattern", nil
		}
		var b strings.Builder
		b.WriteString("ArrayPattern")
		writeKeyPart(&b, t.LengthParam)
		return b.String(), []Type{t.LengthType, t.Elem}
	case *Struct:
		if t == nil {
			return "nilptr:Struct", nil
		}
		var b strings.Builder
		b.WriteString("Struct")
		writeKeyPart(&b, t.PackagePath)
		writeKeyUint(&b, uint64(len(t.Fields)))
		children := make([]Type, len(t.Fields))
		for i, field := range t.Fields {
			writeKeyPart(&b, field.Name)
			writeKeyBool(&b, field.Pub)
			writeKeyBool(&b, field.Mutable)
			children[i] = field.Type
		}
		return b.String(), children
	case *Enum:
		if t == nil {
			return "nilptr:Enum", nil
		}
		var b strings.Builder
		b.WriteString("Enum")
		writeKeyPart(&b, t.PackagePath)
		writeKeyUint(&b, uint64(t.TagBits))
		writeKeyUint(&b, uint64(len(t.Variants)))
		children := make([]Type, len(t.Variants))
		for i, variant := range t.Variants {
			writeKeyPart(&b, variant.Name)
			writeKeyUint(&b, variant.Discriminant)
			children[i] = variant.Type
		}
		return b.String(), children
	case *Ref:
		if t == nil {
			return "nilptr:Ref", nil
		}
		var b strings.Builder
		b.WriteString("Ref")
		writeKeyBool(&b, t.Mutable)
		return b.String(), []Type{t.Elem}
	case *Ptr:
		if t == nil {
			return "nilptr:Ptr", nil
		}
		if t.Elem == nil {
			return "PtrRaw", nil
		}
		return "Ptr", []Type{t.Elem}
	case *Projection:
		if t == nil {
			return "nilptr:Projection", nil
		}
		var b strings.Builder
		b.WriteString("Projection")
		writeKeyPart(&b, t.Trait)
		writeKeyPart(&b, t.Name)
		return b.String(), nil
	case *Function:
		if t == nil {
			return "nilptr:Function", nil
		}
		var b strings.Builder
		b.WriteString("Function")
		writeKeyUint(&b, uint64(len(t.Params)))
		children := make([]Type, 0, len(t.Params)+1)
		children = append(children, t.Params...)
		children = append(children, t.Result)
		return b.String(), children
	case *ConstArg:
		if t == nil {
			return "nilptr:ConstArg", nil
		}
		var b strings.Builder
		b.WriteString("ConstArg")
		writeConstValueKey(&b, t.Value)
		return b.String(), []Type{t.ValueType}
	default:
		return fmt.Sprintf("unknown:%T", t), nil
	}
}

// canonicalGraphKey 将类型图按双模拟等价类最小化，从根节点按固定边顺序序列化。
// 回引使用当前遍历路径上的相对深度（而非指针地址或全局编号），所以最小化后
// 同构的根得到相同键，且与分配顺序、指针值及图共享方式无关。
func canonicalGraphKey(root int, nodes []typeGraphNode) string {
	n := len(nodes)
	class := make([]int, n)
	labelClass := make(map[string]int)
	classCount := 0
	for i := range nodes {
		id, ok := labelClass[nodes[i].label]
		if !ok {
			id = classCount
			classCount++
			labelClass[nodes[i].label] = id
		}
		class[i] = id
	}
	for {
		signatures := make(map[string]int)
		next := make([]int, n)
		count := 0
		for i := range nodes {
			var b strings.Builder
			writeKeyUint(&b, uint64(class[i]))
			writeKeyUint(&b, uint64(len(nodes[i].edges)))
			for _, to := range nodes[i].edges {
				writeKeyUint(&b, uint64(class[to]))
			}
			sig := b.String()
			id, ok := signatures[sig]
			if !ok {
				id = count
				count++
				signatures[sig] = id
			}
			next[i] = id
		}
		class = next
		if count == classCount {
			classCount = count
			break
		}
		classCount = count
	}

	representative := make(map[int]int, classCount)
	for i := range nodes {
		if _, ok := representative[class[i]]; !ok {
			representative[class[i]] = i
		}
	}

	var b strings.Builder
	active := make(map[int]int)
	var write func(classID int)
	write = func(classID int) {
		if depth, ok := active[classID]; ok {
			b.WriteByte('@')
			b.WriteString(strconv.Itoa(len(active) - depth))
			b.WriteByte(';')
			return
		}
		active[classID] = len(active)
		node := nodes[representative[classID]]
		writeKeyPart(&b, node.label)
		writeKeyUint(&b, uint64(len(node.edges)))
		for _, to := range node.edges {
			write(class[to])
		}
		delete(active, classID)
	}
	write(class[root])
	return b.String()
}

// typeKeyCached 由类型上下文中驻留的指针类型实现，用于缓存其规范键。
// 手工构造的原始副本不设置缓存，Key 会回退到完整图规范化计算。
type typeKeyCached interface {
	cachedTypeKey() string
	setCachedTypeKey(string)
}

func (t *Nominal) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *Nominal) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func (t *Tuple) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *Tuple) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func (t *Array) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *Array) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func (t *ArrayPattern) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *ArrayPattern) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func (t *Ref) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *Ref) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func (t *Projection) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *Projection) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func (t *Function) cachedTypeKey() string {
	if t == nil {
		return ""
	}
	return t.cachedKey
}
func (t *Function) setCachedTypeKey(key string) {
	if t != nil {
		t.cachedKey = key
	}
}

func simpleGraphKey(label string) string {
	var b strings.Builder
	writeKeyPart(&b, label)
	writeKeyUint(&b, 0)
	return b.String()
}

var (
	nilTypeKey   = simpleGraphKey("nil")
	boolTypeKey  = simpleGraphKey("bool")
	strTypeKey   = simpleGraphKey("str")
	unitTypeKey  = simpleGraphKey("unit")
	neverTypeKey = simpleGraphKey("never")
	metaTypeKey  = simpleGraphKey("meta")
	selfTypeKey  = simpleGraphKey("self")

	intTypeKeys = map[Int]string{
		I8:    simpleGraphKey(intShapeLabel(I8)),
		I16:   simpleGraphKey(intShapeLabel(I16)),
		I32:   simpleGraphKey(intShapeLabel(I32)),
		I64:   simpleGraphKey(intShapeLabel(I64)),
		U8:    simpleGraphKey(intShapeLabel(U8)),
		U16:   simpleGraphKey(intShapeLabel(U16)),
		U32:   simpleGraphKey(intShapeLabel(U32)),
		U64:   simpleGraphKey(intShapeLabel(U64)),
		Usize: simpleGraphKey(intShapeLabel(Usize)),
		Isize: simpleGraphKey(intShapeLabel(Isize)),
	}
	floatTypeKeys = map[Float]string{
		F32: simpleGraphKey(floatShapeLabel(F32)),
		F64: simpleGraphKey(floatShapeLabel(F64)),
	}
)

// scalarTypeKey 快速返回标量类型与 nil 的规范键；其结果与单节点图最小化完全一致。
func scalarTypeKey(t Type) (string, bool) {
	switch t := t.(type) {
	case nil:
		return nilTypeKey, true
	case Bool:
		return boolTypeKey, true
	case Int:
		if key, ok := intTypeKeys[t]; ok {
			return key, true
		}
		return simpleGraphKey(intShapeLabel(t)), true
	case Float:
		if key, ok := floatTypeKeys[t]; ok {
			return key, true
		}
		return simpleGraphKey(floatShapeLabel(t)), true
	case Str:
		return strTypeKey, true
	case Unit:
		return unitTypeKey, true
	case Never:
		return neverTypeKey, true
	case MetaType:
		return metaTypeKey, true
	case Self:
		return selfTypeKey, true
	default:
		return "", false
	}
}

// computeKey 从类型图计算规范键，不读取也不写入任何缓存。
func computeKey(t Type) string {
	g := newTypeGraph()
	root := g.node(t)
	return canonicalGraphKey(root, g.nodes)
}

// Key 返回类型的稳定规范键，用于泛型实例缓存与去重。
// 键只依赖类型图的结构与字面量，不包含指针地址；递归类型图按双模拟等价类最小化后
// 以固定顺序和相对路径回引编码，因此相同类型无论创建顺序、指针或共享方式如何都得到相同键。
// 由 types.Context 驻留的规范类型会命中其缓存键；手工副本按需回退到完整计算。
func Key(t Type) string {
	if key, ok := scalarTypeKey(t); ok {
		return key
	}
	if cached, ok := t.(typeKeyCached); ok {
		if key := cached.cachedTypeKey(); key != "" {
			return key
		}
	}
	return computeKey(t)
}
