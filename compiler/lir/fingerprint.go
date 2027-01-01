package lir

import (
	"fmt"
	"math"
	"reflect"
	"sort"

	"github.com/kkkunny/Sim/compiler/types"
)

// Fingerprint 计算 LIR 程序全部语义状态（成员、函数/全局字段、指令与终结子、
// 以及可达类型图）的确定性摘要。用于复用未变化程序的验证结果，并检测
// 准备/验证后的原地修改。同一程序对象状态不变时结果稳定。
func Fingerprint(program *Program) uint64 {
	if program == nil {
		return 0
	}
	h := &programHasher{
		hash:    1469598103934665603,
		typeIDs: make(map[types.Type]uint64),
		ptrSeen: make(map[uintptr]bool),
	}
	h.hashReflect(reflect.ValueOf(program))
	return h.hash
}

const (
	fnvPrime uint64 = 1099511628211
)

type programHasher struct {
	hash       uint64
	nextTypeID uint64
	typeIDs    map[types.Type]uint64
	ptrSeen    map[uintptr]bool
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

func (h *programHasher) typeAddress(t types.Type) uint64 {
	v := reflect.ValueOf(t)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		return uint64(v.Pointer())
	}
	return 0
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
		h.writeUint(h.typeAddress(t))
		return
	}
	id := h.nextTypeID
	h.nextTypeID++
	h.typeIDs[t] = id
	h.writeString("<tdef>")
	h.writeUint(id)
	h.writeUint(h.typeAddress(t))
	h.writeTypeName(v)
	if v.Kind() == reflect.Pointer {
		h.hashReflectFields(v.Elem())
	} else {
		h.hashReflectFields(v)
	}
}

func (h *programHasher) hashReflect(v reflect.Value) {
	if !v.IsValid() {
		h.writeString("<invalid>")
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
		h.writeUint(uint64(ptr))
		if h.ptrSeen[ptr] {
			h.writeString("<ref>")
			return
		}
		h.ptrSeen[ptr] = true
		h.hashReflect(v.Elem())
		delete(h.ptrSeen, ptr)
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
			key := iter.Key()
			var keyText string
			if key.CanInterface() {
				keyText = fmt.Sprintf("%v", key.Interface())
			}
			entries = append(entries, mapEntry{key: keyText, value: iter.Value()})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
		for _, entry := range entries {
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
		h.writeString(field.Name)
		h.hashReflect(v.Field(i))
	}
}
