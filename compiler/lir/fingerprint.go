package lir

import (
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

var (
	readerPositionType  = reflect.TypeOf(reader.Position{})
	readerSourceType    = reflect.TypeOf((*reader.Source)(nil))
	typesContextType    = reflect.TypeOf(types.Context{})
	typesContextPtrType = reflect.TypeOf((*types.Context)(nil))
	typesTypeInterface  = reflect.TypeOf((*types.Type)(nil)).Elem()
)

// Fingerprint 计算 LIR 程序全部语义状态（成员、函数/全局字段、指令与终结子、
// 以及可达类型图及其名义类型属性）的确定性摘要。用于复用未变化程序的验证结果，
// 并检测准备/验证后的原地修改。
//
// 摘要忽略源码位置（reader.Position/Source）、指针地址与 map 插入顺序；类型图
// 按结构语义（而非首次遍历顺序或共享方式）编码：共享 DAG 与由等价独立节点
// 组成的图得到相同结果，因此类型 DAG 共享与否不会造成伪变化。递归类型图
// 通过按双模拟等价类最小化后的规范序列化处理，同样与分配顺序和共享方式无关。
func Fingerprint(program *Program) uint64 {
	if program == nil {
		return 0
	}
	var tctx *types.Context
	if program.Types != nil {
		tctx = program.Types
	}
	h := newProgramHasher(tctx)
	h.hashReflect(reflect.ValueOf(program))
	return h.hash
}

const (
	// FNV-1a 64 位标准 offset basis 与 prime。
	fnvOffset uint64 = 14695981039346656037
	fnvPrime  uint64 = 1099511628211
)

// FunctionFingerprint 计算单个函数（含其签名、局部量、基本块与可达类型图）的
// 语义摘要，用于在跳过全程序指纹的按包生成快照中检测函数体原地修改。
func FunctionFingerprint(program *Program, fn *Function) uint64 {
	if program == nil || fn == nil {
		return 0
	}
	var tctx *types.Context
	if program.Types != nil {
		tctx = program.Types
	}
	h := newProgramHasher(tctx)
	h.hashReflect(reflect.ValueOf(fn))
	return h.hash
}

// FunctionFingerprints 一次性计算多个函数的语义摘要，并在函数间共享类型哈希缓存。
func FunctionFingerprints(program *Program, functions []*Function) map[*Function]uint64 {
	result := make(map[*Function]uint64, len(functions))
	if program == nil {
		return result
	}
	var tctx *types.Context
	if program.Types != nil {
		tctx = program.Types
	}
	shared := newProgramHasher(tctx)
	for _, fn := range functions {
		if fn == nil {
			continue
		}
		h := &programHasher{
			hash:        fnvOffset,
			tctx:        tctx,
			typeHashes:  shared.typeHashes,
			typeAcyclic: shared.typeAcyclic,
			typeActive:  shared.typeActive,
			ptrActive:   make(map[uintptr]int),
		}
		h.hashReflect(reflect.ValueOf(fn))
		result[fn] = h.hash
	}
	return result
}

// GlobalTypeFingerprints 一次性计算所有全局量类型的语义摘要，并共享类型哈希缓存。
func GlobalTypeFingerprints(program *Program, globals []*Global) map[*Global]uint64 {
	result := make(map[*Global]uint64, len(globals))
	if program == nil {
		return result
	}
	var tctx *types.Context
	if program.Types != nil {
		tctx = program.Types
	}
	shared := newProgramHasher(tctx)
	for _, g := range globals {
		if g == nil {
			continue
		}
		h := &programHasher{
			hash:        fnvOffset,
			tctx:        tctx,
			typeHashes:  shared.typeHashes,
			typeAcyclic: shared.typeAcyclic,
			typeActive:  shared.typeActive,
			ptrActive:   make(map[uintptr]int),
		}
		h.hashType(g.Type)
		result[g] = h.hash
	}
	return result
}

// TypeFingerprint 计算单个类型及其可达类型图的语义摘要。
func TypeFingerprint(tctx *types.Context, t types.Type) uint64 {
	h := newProgramHasher(tctx)
	h.hashType(t)
	return h.hash
}

func newProgramHasher(tctx *types.Context) *programHasher {
	return &programHasher{
		hash:        fnvOffset,
		tctx:        tctx,
		typeHashes:  make(map[types.Type]uint64),
		typeAcyclic: make(map[types.Type]bool),
		typeActive:  make(map[types.Type]bool),
		ptrActive:   make(map[uintptr]int),
	}
}

type programHasher struct {
	hash        uint64
	tctx        *types.Context
	typeHashes  map[types.Type]uint64
	typeAcyclic map[types.Type]bool
	typeActive  map[types.Type]bool
	ptrActive   map[uintptr]int
	ptrDepth    int
}

func (h *programHasher) writeByte(b byte) {
	h.hash ^= uint64(b)
	h.hash *= fnvPrime
}

func (h *programHasher) writeUint(v uint64) {
	for i := 0; i < 8; i++ {
		h.writeByte(byte(v >> (uint(i) * 8)))
	}
}

func (h *programHasher) writeString(s string) {
	h.writeUint(uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h.writeByte(s[i])
	}
}

func (h *programHasher) writeBool(v bool) {
	if v {
		h.writeByte(1)
	} else {
		h.writeByte(0)
	}
}

func (h *programHasher) writeTypeName(v reflect.Value) {
	if !v.IsValid() {
		h.writeString("<invalid>")
		return
	}
	t := v.Type()
	h.writeString(t.PkgPath())
	h.writeString(t.String())
}

func (h *programHasher) newSubHasher() *programHasher {
	return &programHasher{
		hash:        fnvOffset,
		tctx:        h.tctx,
		typeHashes:  h.typeHashes,
		typeAcyclic: h.typeAcyclic,
		typeActive:  h.typeActive,
		ptrActive:   make(map[uintptr]int),
	}
}

func hashTypeMarker(tag, name string) uint64 {
	h := newProgramHasher(nil)
	h.writeString(tag)
	h.writeString(name)
	return h.hash
}

func typeLeafHash(t types.Type) (uint64, bool) {
	if t == nil {
		return hashTypeMarker("<niltype>", ""), true
	}
	v := reflect.ValueOf(t)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return hashTypeMarker("<typedniltype>", v.Type().PkgPath()+"\x00"+v.Type().String()), true
	}
	return 0, false
}

func (h *programHasher) hashType(t types.Type) {
	h.writeString("<type>")
	h.writeUint(h.typeHash(t))
}

func (h *programHasher) typeHash(t types.Type) uint64 {
	if leaf, ok := typeLeafHash(t); ok {
		return leaf
	}
	if hash, ok := h.typeHashes[t]; ok {
		return hash
	}
	if hash, ok := h.hashAcyclicType(t); ok {
		return hash
	}
	return h.hashCanonicalTypeGraph(t)
}

// hashAcyclicType 以记忆化递归计算无环类型图的结构哈希。共享节点只计算一次，
// 独立但等价的节点计算出相同的子哈希，因此结果与共享方式无关且为线性复杂度。
// 若可达图中存在环，返回 ok=false，由调用方改用规范图序列化。
func (h *programHasher) hashAcyclicType(t types.Type) (uint64, bool) {
	if leaf, ok := typeLeafHash(t); ok {
		return leaf, true
	}
	if hash, ok := h.typeHashes[t]; ok {
		if !h.typeAcyclic[t] {
			return 0, false
		}
		return hash, true
	}
	if h.typeActive[t] {
		return 0, false
	}
	h.typeActive[t] = true
	sub := h.newSubHasher()
	sub.writeString("<type>")
	sub.writeString(encodeTypeLabel(t, h.tctx))
	children := typeChildren(t)
	sub.writeUint(uint64(len(children)))
	ok := true
	for _, child := range children {
		childHash, childOK := sub.hashAcyclicType(child)
		if !childOK {
			ok = false
			break
		}
		sub.writeUint(childHash)
	}
	delete(h.typeActive, t)
	if !ok {
		return 0, false
	}
	h.typeHashes[t] = sub.hash
	h.typeAcyclic[t] = true
	return sub.hash, true
}

type fingerprintTypeGraph struct {
	nodes []types.GraphNode
	ids   map[types.Type]int
	tctx  *types.Context
}

func (g *fingerprintTypeGraph) node(t types.Type) int {
	if id, ok := g.ids[t]; ok {
		return id
	}
	id := len(g.nodes)
	g.ids[t] = id
	g.nodes = append(g.nodes, types.GraphNode{})
	if leaf, ok := typeLeafHash(t); ok {
		if t == nil {
			g.nodes[id] = types.GraphNode{Label: "<niltype>"}
		} else {
			v := reflect.ValueOf(t)
			g.nodes[id] = types.GraphNode{Label: "<typedniltype>:" + v.Type().PkgPath() + "\x00" + v.Type().String()}
		}
		_ = leaf
		return id
	}
	label := encodeTypeLabel(t, g.tctx)
	children := typeChildren(t)
	edges := make([]int, len(children))
	for i, child := range children {
		edges[i] = g.node(child)
	}
	g.nodes[id] = types.GraphNode{Label: label, Edges: edges}
	return id
}

func writeFPUint(b *strings.Builder, n uint64) {
	b.WriteString(strconv.FormatUint(n, 10))
	b.WriteByte(';')
}

func writeFPBool(b *strings.Builder, v bool) {
	if v {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(';')
}

func canonicalFloatBits(f float64) uint64 {
	if math.IsNaN(f) {
		return 0x7ff8000000000000
	}
	if f == 0 {
		return 0
	}
	return math.Float64bits(f)
}

// encodeTypeLabel 编码类型节点自身的全部语义字段（不含子类型身份，子类型由
// 边或子哈希表示）。它同时服务于无环递归哈希与递归类型图的规范最小化。
func encodeTypeLabel(t types.Type, tctx *types.Context) string {
	if t == nil {
		return "<niltype>"
	}
	var b strings.Builder
	switch v := t.(type) {
	case types.Bool:
		b.WriteString("Bool;")
	case types.Int:
		b.WriteString("Int;")
		writeFPUint(&b, uint64(v.Bits))
		writeFPBool(&b, v.Signed)
		writeFPBool(&b, v.Word)
	case types.Float:
		b.WriteString("Float;")
		writeFPUint(&b, uint64(v.Bits))
	case types.Str:
		b.WriteString("Str;")
	case types.Unit:
		b.WriteString("Unit;")
	case types.Never:
		b.WriteString("Never;")
	case types.MetaType:
		b.WriteString("MetaType;")
	case types.Self:
		b.WriteString("Self;")
	case *types.Nominal:
		b.WriteString("Nominal;")
		writeFPBool(&b, v.IsVariant())
		writeKeyPart(&b, v.PackagePath)
		writeKeyPart(&b, v.Name)
		writeFPUint(&b, uint64(len(v.TypeArgs)))
		var info types.NominalInfo
		if tctx != nil {
			info = tctx.NominalInfo(v)
		}
		writeFPBool(&b, info.MustUse)
		writeFPBool(&b, info.ReprC)
		writeFPBool(&b, info.Opaque)
		writeFPBool(&b, info.Copy)
		writeFPBool(&b, info.CopyIfArgs)
	case *types.Tuple:
		b.WriteString("Tuple;")
		writeFPUint(&b, uint64(len(v.Elems)))
	case *types.Array:
		b.WriteString("Array;")
		writeFPUint(&b, v.Length)
	case *types.ArrayPattern:
		b.WriteString("ArrayPattern;")
		writeKeyPart(&b, v.LengthParam)
	case *types.Struct:
		b.WriteString("Struct;")
		writeKeyPart(&b, v.PackagePath)
		writeFPUint(&b, uint64(len(v.Fields)))
		for _, field := range v.Fields {
			writeKeyPart(&b, field.Name)
			writeFPBool(&b, field.Pub)
			writeFPBool(&b, field.Mutable)
		}
	case *types.Enum:
		b.WriteString("Enum;")
		writeKeyPart(&b, v.PackagePath)
		writeFPUint(&b, uint64(v.TagBits))
		writeFPUint(&b, uint64(len(v.Variants)))
		for _, variant := range v.Variants {
			writeKeyPart(&b, variant.Name)
			writeFPUint(&b, variant.Discriminant)
		}
	case *types.Ref:
		b.WriteString("Ref;")
		writeFPBool(&b, v.Mutable)
	case *types.Ptr:
		b.WriteString("Ptr;")
	case *types.Projection:
		b.WriteString("Projection;")
		writeKeyPart(&b, v.Trait)
		writeKeyPart(&b, v.Name)
	case *types.Function:
		b.WriteString("Function;")
		writeFPUint(&b, uint64(len(v.Params)))
	case *types.ConstArg:
		b.WriteString("ConstArg;")
		writeFPUint(&b, uint64(v.Value.Kind))
		writeFPUint(&b, v.Value.Int)
		writeFPBool(&b, v.Value.Bool)
		writeFPUint(&b, canonicalFloatBits(v.Value.Float))
		writeKeyPart(&b, v.Value.Str)
	default:
		b.WriteString("Unknown;")
		rt := reflect.TypeOf(t)
		writeKeyPart(&b, rt.PkgPath())
		writeKeyPart(&b, rt.String())
	}
	return b.String()
}

// typeChildren 按确定字段顺序返回类型节点的全部子类型槽位，包含 nil/typed-nil
// 槽位，使类型图结构变化也能被摘要检测。
func typeChildren(t types.Type) []types.Type {
	switch v := t.(type) {
	case *types.Nominal:
		if v == nil {
			return nil
		}
		children := make([]types.Type, 0, len(v.TypeArgs)+1)
		children = append(children, v.TypeArgs...)
		children = append(children, v.Underlying)
		return children
	case *types.Tuple:
		if v == nil {
			return nil
		}
		return append([]types.Type(nil), v.Elems...)
	case *types.Array:
		if v == nil {
			return nil
		}
		return []types.Type{v.Elem}
	case *types.ArrayPattern:
		if v == nil {
			return nil
		}
		return []types.Type{v.LengthType, v.Elem}
	case *types.Struct:
		if v == nil {
			return nil
		}
		children := make([]types.Type, len(v.Fields))
		for i, field := range v.Fields {
			children[i] = field.Type
		}
		return children
	case *types.Enum:
		if v == nil {
			return nil
		}
		children := make([]types.Type, len(v.Variants))
		for i, variant := range v.Variants {
			children[i] = variant.Type
		}
		return children
	case *types.Ref:
		if v == nil {
			return nil
		}
		return []types.Type{v.Elem}
	case *types.Ptr:
		if v == nil {
			return nil
		}
		return []types.Type{v.Elem}
	case *types.Function:
		if v == nil {
			return nil
		}
		children := make([]types.Type, 0, len(v.Params)+1)
		children = append(children, v.Params...)
		children = append(children, v.Result)
		return children
	case *types.ConstArg:
		if v == nil {
			return nil
		}
		return []types.Type{v.ValueType}
	default:
		return nil
	}
}

// canonicalTypeGraphKey 复用 types.CanonicalGraphKey 的等价类最小化与线性规范
// 序列化，保证共享 DAG/递归环不会造成重复展开。
func canonicalTypeGraphKey(root int, nodes []types.GraphNode) string {
	return types.CanonicalGraphKey(root, nodes)
}

func (h *programHasher) hashCanonicalTypeGraph(t types.Type) uint64 {
	g := &fingerprintTypeGraph{ids: make(map[types.Type]int), tctx: h.tctx}
	root := g.node(t)
	key := canonicalTypeGraphKey(root, g.nodes)
	sub := h.newSubHasher()
	sub.writeString("<canonicaltype>")
	sub.writeString(key)
	h.typeHashes[t] = sub.hash
	h.typeAcyclic[t] = false
	return sub.hash
}

// asTypesType 在确认动态值确实实现 types.Type 后才调用 Interface()，
// 避免对包含未导出同步字段的结构体（如 Program）做整体拷贝。
func asTypesType(v reflect.Value) (types.Type, bool) {
	if !v.IsValid() || !v.CanInterface() {
		return nil, false
	}
	if v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil, false
		}
		elem := v.Elem()
		if !elem.CanInterface() || !elem.Type().Implements(typesTypeInterface) {
			return nil, false
		}
		t, ok := elem.Interface().(types.Type)
		return t, ok
	}
	if !v.Type().Implements(typesTypeInterface) {
		return nil, false
	}
	t, ok := v.Interface().(types.Type)
	return t, ok
}

func (h *programHasher) hashReflect(v reflect.Value) {
	if !v.IsValid() {
		h.writeString("<invalid>")
		return
	}
	typ := v.Type()
	if typ == readerPositionType || typ == readerSourceType {
		// 源码位置与位置源不属于语义状态；忽略它们可避免同一程序在路径或
		// 格式化后产生伪变化。
		return
	}
	if typ == typesContextType || typ == typesContextPtrType {
		// 类型上下文本身包含大量驻留缓存与指针索引，不直接反射；可达类型的
		// 语义属性（NominalInfo）在类型节点标签中随类型图编码。
		h.writeString("<typescontext>")
		return
	}
	if typeValue, ok := asTypesType(v); ok {
		h.hashType(typeValue)
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			h.writeString("<niliface>")
			return
		}
		h.writeString("<iface>")
		h.hashReflect(v.Elem())
	case reflect.Pointer:
		if v.IsNil() {
			h.writeString("<nilptr>")
			return
		}
		ptr := v.Pointer()
		h.writeString("<ptr>")
		h.writeTypeName(v)
		if depth, active := h.ptrActive[ptr]; active {
			h.writeString("<ptrcycle>")
			h.writeUint(uint64(h.ptrDepth - depth))
			return
		}
		h.ptrActive[ptr] = h.ptrDepth
		h.ptrDepth++
		h.hashReflect(v.Elem())
		h.ptrDepth--
		delete(h.ptrActive, ptr)
	case reflect.Struct:
		h.writeString("<struct>")
		h.writeTypeName(v)
		h.hashReflectFields(v)
	case reflect.Slice:
		if v.IsNil() {
			h.writeString("<nilslice>")
			return
		}
		h.writeString("<slice>")
		h.writeTypeName(v)
		h.writeUint(uint64(v.Len()))
		for i := 0; i < v.Len(); i++ {
			h.hashReflect(v.Index(i))
		}
	case reflect.Array:
		h.writeString("<array>")
		h.writeTypeName(v)
		h.writeUint(uint64(v.Len()))
		for i := 0; i < v.Len(); i++ {
			h.hashReflect(v.Index(i))
		}
	case reflect.Map:
		if v.IsNil() {
			h.writeString("<nilmap>")
			return
		}
		h.writeString("<map>")
		h.writeTypeName(v)
		h.writeUint(uint64(v.Len()))
		type mapEntry struct {
			key       string
			typeName  string
			valueHash uint64
			value     reflect.Value
		}
		entries := make([]mapEntry, 0, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := iter.Key()
			keyText := key.Type().PkgPath() + "\x00" + key.Type().String() + "\x00" + encodeCanonicalMapKey(key)
			value := iter.Value()
			entries = append(entries, mapEntry{
				key:       keyText,
				typeName:  value.Type().PkgPath() + "\x00" + value.Type().String(),
				valueHash: fingerprintValueHash(h.tctx, value),
				value:     value,
			})
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].key != entries[j].key {
				return entries[i].key < entries[j].key
			}
			if entries[i].typeName != entries[j].typeName {
				return entries[i].typeName < entries[j].typeName
			}
			return entries[i].valueHash < entries[j].valueHash
		})
		for _, entry := range entries {
			h.writeString("<mapkey>")
			h.writeString(entry.key)
			h.hashReflect(entry.value)
		}
	case reflect.String:
		h.writeString("<str>")
		h.writeString(v.String())
	case reflect.Bool:
		h.writeString("<bool>")
		h.writeBool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		h.writeString("<int>")
		h.writeUint(uint64(v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		h.writeString("<uint>")
		h.writeUint(v.Uint())
	case reflect.Float32:
		h.writeString("<f32>")
		h.writeUint(uint64(math.Float32bits(float32(v.Float()))))
	case reflect.Float64:
		h.writeString("<f64>")
		h.writeUint(math.Float64bits(v.Float()))
	default:
		h.writeString("<other>")
		h.writeTypeName(v)
	}
}

func fingerprintValueHash(tctx *types.Context, v reflect.Value) uint64 {
	h := newProgramHasher(tctx)
	h.hashReflect(v)
	return h.hash
}

func (h *programHasher) hashReflectFields(v reflect.Value) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.PkgPath != "" {
			continue
		}
		if field.Type == readerPositionType || field.Type == readerSourceType {
			continue
		}
		h.writeString(field.Name)
		h.hashReflect(v.Field(i))
	}
}

// mapKeyEncoder 生成 map 键的规范文本表示，用于稳定排序与写入摘要；
// 不包含指针地址，避免 map 迭代顺序或分配地址影响指纹结果。
type mapKeyEncoder struct {
	active map[uintptr]int
	depth  int
}

func encodeCanonicalMapKey(v reflect.Value) string {
	var b strings.Builder
	enc := &mapKeyEncoder{active: make(map[uintptr]int)}
	enc.encode(&b, v)
	return b.String()
}

func (e *mapKeyEncoder) encode(b *strings.Builder, v reflect.Value) {
	if !v.IsValid() {
		b.WriteString("invalid")
		return
	}
	typ := v.Type()
	if typ == readerPositionType || typ == readerSourceType {
		b.WriteString("<pos>")
		return
	}
	if t, ok := asTypesType(v); ok {
		b.WriteString("typeref:")
		b.WriteString(types.Key(t))
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			b.WriteString("niliface")
			return
		}
		b.WriteString("iface(")
		e.encode(b, v.Elem())
		b.WriteByte(')')
	case reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nilptr")
			return
		}
		ptr := v.Pointer()
		if depth, ok := e.active[ptr]; ok {
			b.WriteString("ptrcycle(")
			b.WriteString(strconv.Itoa(e.depth - depth))
			b.WriteByte(')')
			return
		}
		e.active[ptr] = e.depth
		e.depth++
		b.WriteString("ptr(")
		b.WriteString(typ.PkgPath())
		b.WriteByte(':')
		b.WriteString(typ.String())
		b.WriteByte(':')
		e.encode(b, v.Elem())
		b.WriteByte(')')
		e.depth--
		delete(e.active, ptr)
	case reflect.Struct:
		b.WriteString("struct(")
		writeKeyPart(b, typ.PkgPath())
		writeKeyPart(b, typ.String())
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			writeKeyPart(b, field.Name)
			e.encode(b, v.Field(i))
		}
		b.WriteByte(')')
	case reflect.Array:
		b.WriteString("array(")
		writeKeyPart(b, typ.String())
		for i := 0; i < v.Len(); i++ {
			b.WriteByte(',')
			e.encode(b, v.Index(i))
		}
		b.WriteByte(')')
	case reflect.String:
		b.WriteString("str(")
		writeKeyPart(b, v.String())
		b.WriteByte(')')
	case reflect.Bool:
		if v.Bool() {
			b.WriteString("bool(true)")
		} else {
			b.WriteString("bool(false)")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		b.WriteString("int(")
		b.WriteString(strconv.FormatInt(v.Int(), 10))
		b.WriteByte(')')
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		b.WriteString("uint(")
		b.WriteString(strconv.FormatUint(v.Uint(), 10))
		b.WriteByte(')')
	case reflect.Float32:
		b.WriteString("f32(")
		b.WriteString(strconv.FormatUint(uint64(math.Float32bits(float32(v.Float()))), 16))
		b.WriteByte(')')
	case reflect.Float64:
		b.WriteString("f64(")
		b.WriteString(strconv.FormatUint(math.Float64bits(v.Float()), 16))
		b.WriteByte(')')
	default:
		b.WriteString("other(")
		b.WriteString(typ.String())
		b.WriteByte(')')
	}
}

func writeKeyPart(b *strings.Builder, part string) {
	b.WriteString(strconv.Itoa(len(part)))
	b.WriteByte(':')
	b.WriteString(part)
}
