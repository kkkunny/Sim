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

// GraphNode 描述规范类型图中的一个节点：Label 是节点自身的语义标签，Edges
// 按确定字段顺序指向子类型节点。CanonicalGraphKey 将其按双模拟等价类最小化后
// 规范序列化，供 types.Key 与 LIR 指纹共享同一套图规范化实现。
type GraphNode struct {
	Label string
	Edges []int
}

type typeGraph struct {
	nodes []GraphNode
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
	g.nodes = append(g.nodes, GraphNode{})
	label, children := typeNodeShape(t)
	g.nodes[id].Label = label
	if len(children) > 0 {
		edges := make([]int, len(children))
		for i, child := range children {
			edges[i] = g.node(child)
		}
		g.nodes[id].Edges = edges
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

// CanonicalGraphKey 将带标签有向图按双模拟等价类最小化，并从 root 按固定边顺序
// 规范序列化。小规模图保留历史嵌套回引编码（HIR dump 解码依赖该格式）；当展开
// 规模超过预算时改用线性邻接表编码，避免共享 DAG/递归环造成指数级展开。两种编码
// 都是共享方式无关且确定性的；完整节点不会在紧凑编码中重复展开。
func CanonicalGraphKey(root int, nodes []GraphNode) string {
	class, classCount, representative := minimizeGraphClasses(root, nodes)
	if key, ok := writeLegacyGraphKey(root, class, classCount, representative, nodes); ok {
		return key
	}
	return writeCompactGraphKey(root, class, classCount, representative, nodes)
}

func minimizeGraphClasses(root int, nodes []GraphNode) ([]int, int, []int) {
	n := len(nodes)
	if n == 0 || root < 0 || root >= n {
		return nil, 0, nil
	}
	class := make([]int, n)
	labelClass := make(map[string]int)
	classCount := 0
	for i := range nodes {
		id, ok := labelClass[nodes[i].Label]
		if !ok {
			id = classCount
			classCount++
			labelClass[nodes[i].Label] = id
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
			writeKeyUint(&b, uint64(len(nodes[i].Edges)))
			for _, to := range nodes[i].Edges {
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

	representative := make([]int, classCount)
	for i := range representative {
		representative[i] = -1
	}
	for i := range nodes {
		if representative[class[i]] < 0 {
			representative[class[i]] = i
		}
	}
	return class, classCount, representative
}

const legacyGraphKeyNodeBudget = 512

// writeLegacyGraphKey 复现历史嵌套序列化格式，但带有展开节点预算；超限时返回
// ok=false，由线性编码接管。预算保证任何图上的最坏工作量有界。
func writeLegacyGraphKey(root int, class []int, classCount int, representative []int, nodes []GraphNode) (string, bool) {
	if len(class) == 0 || classCount == 0 || root < 0 || root >= len(class) {
		return "", true
	}
	rootClass := class[root]
	var b strings.Builder
	active := make(map[int]int)
	visited := 0
	ok := true
	var write func(classID int)
	write = func(classID int) {
		if !ok {
			return
		}
		if depth, exists := active[classID]; exists {
			visited++
			if visited > legacyGraphKeyNodeBudget {
				ok = false
				return
			}
			b.WriteByte('@')
			b.WriteString(strconv.Itoa(len(active) - depth))
			b.WriteByte(';')
			return
		}
		visited++
		if visited > legacyGraphKeyNodeBudget {
			ok = false
			return
		}
		active[classID] = len(active)
		node := nodes[representative[classID]]
		writeKeyPart(&b, node.Label)
		writeKeyUint(&b, uint64(len(node.Edges)))
		for _, to := range node.Edges {
			write(class[to])
			if !ok {
				return
			}
		}
		delete(active, classID)
	}
	write(rootClass)
	if !ok {
		return "", false
	}
	return b.String(), true
}

// writeCompactGraphKey 从 root 按固定边顺序为等价类分配规范编号，然后每个类只
// 序列化一次，输出规模与可达等价类数量成线性。共享 DAG 与递归环都不会重复展开。
func writeCompactGraphKey(root int, class []int, classCount int, representative []int, nodes []GraphNode) string {
	if len(class) == 0 || classCount == 0 || root < 0 || root >= len(class) {
		return ""
	}
	rootClass := class[root]
	canonical := make([]int, classCount)
	for i := range canonical {
		canonical[i] = -1
	}
	canonical[rootClass] = 0
	order := []int{rootClass}
	type frame struct {
		classID int
		next    int
	}
	stack := []frame{{classID: rootClass}}
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		node := nodes[representative[top.classID]]
		if top.next >= len(node.Edges) {
			stack = stack[:len(stack)-1]
			continue
		}
		toClass := class[node.Edges[top.next]]
		top.next++
		if canonical[toClass] >= 0 {
			continue
		}
		canonical[toClass] = len(order)
		order = append(order, toClass)
		stack = append(stack, frame{classID: toClass})
	}
	var b strings.Builder
	for _, c := range order {
		node := nodes[representative[c]]
		writeKeyPart(&b, node.Label)
		writeKeyUint(&b, uint64(len(node.Edges)))
		for _, to := range node.Edges {
			writeKeyUint(&b, uint64(canonical[class[to]]))
		}
	}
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
	g.node(t)
	return CanonicalGraphKey(0, g.nodes)
}

// Key 返回类型的稳定规范键，用于泛型实例缓存与去重。
// 键只依赖类型图的结构与字面量，不包含指针地址；递归类型图按双模拟等价类最小化后
// 以规范节点编号线性序列化，因此相同类型无论创建顺序、指针或共享方式如何都得到相同键。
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
