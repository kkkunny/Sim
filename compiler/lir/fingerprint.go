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
)

// Fingerprint 计算 LIR 程序全部语义状态（成员、函数/全局字段、指令与终结子、
// 以及可达类型图及其名义类型属性）的确定性摘要。用于复用未变化程序的验证结果，
// 并检测准备/验证后的原地修改。
//
// 摘要忽略源码位置（reader.Position/Source）、指针地址与 map 插入顺序；类型图
// 按首次遍历顺序编号并记录共享/环回引（不写入指针地址），因此对象图结构与
// 字段值相同的程序在不同进程/分配顺序下得到相同结果，并保持对共享类型 DAG
// 的线性复杂度。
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
	fnvOffset uint64 = 1469598103934665603
	fnvPrime  uint64 = 1099511628211
)

func newProgramHasher(tctx *types.Context) *programHasher {
	return &programHasher{
		hash:      fnvOffset,
		tctx:      tctx,
		typeIDs:   make(map[types.Type]uint64),
		ptrActive: make(map[uintptr]int),
	}
}

type programHasher struct {
	hash       uint64
	tctx       *types.Context
	nextTypeID uint64
	typeIDs    map[types.Type]uint64
	ptrActive  map[uintptr]int
	ptrDepth   int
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

func (h *programHasher) hashType(t types.Type) {
	if t == nil {
		h.writeString("<niltype>")
		return
	}
	v := reflect.ValueOf(t)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		h.writeString("<typedniltype>")
		h.writeTypeName(v)
		return
	}
	if id, ok := h.typeIDs[t]; ok {
		h.writeString("<tref>")
		h.writeUint(id)
		return
	}
	id := h.nextTypeID
	h.nextTypeID++
	h.typeIDs[t] = id
	h.writeString("<tdef>")
	h.writeUint(id)
	h.writeTypeName(v)
	if v.Kind() == reflect.Pointer {
		h.hashReflectFields(v.Elem())
		h.hashNominalMetadata(t)
	} else {
		h.hashReflectFields(v)
	}
}

func (h *programHasher) hashNominalMetadata(t types.Type) {
	n, ok := t.(*types.Nominal)
	if !ok || n == nil {
		return
	}
	h.writeString("<nominal>")
	variant := false
	if v := reflect.ValueOf(n); v.Kind() == reflect.Pointer && !v.IsNil() {
		if field := v.Elem().FieldByName("variant"); field.IsValid() && field.Kind() == reflect.Bool {
			variant = field.Bool()
		}
	}
	h.writeString("variant")
	h.writeBool(variant)
	var info types.NominalInfo
	if h.tctx != nil {
		info = h.tctx.NominalInfo(n)
	}
	h.writeString("MustUse")
	h.writeBool(info.MustUse)
	h.writeString("ReprC")
	h.writeBool(info.ReprC)
	h.writeString("Opaque")
	h.writeBool(info.Opaque)
	h.writeString("Copy")
	h.writeBool(info.Copy)
	h.writeString("CopyIfArgs")
	h.writeBool(info.CopyIfArgs)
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
		// 语义属性（NominalInfo）在 hashNominalMetadata 中随类型图编码。
		h.writeString("<typescontext>")
		return
	}
	if v.CanInterface() {
		if t, ok := v.Interface().(types.Type); ok {
			h.hashType(t)
			return
		}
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
			key   string
			value reflect.Value
		}
		entries := make([]mapEntry, 0, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := encodeCanonicalMapKey(iter.Key())
			entries = append(entries, mapEntry{key: key, value: iter.Value()})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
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
	if v.CanInterface() {
		if t, ok := v.Interface().(types.Type); ok {
			b.WriteString("typeref:")
			b.WriteString(types.Key(t))
			return
		}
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
