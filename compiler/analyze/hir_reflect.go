package analyze

import (
	"reflect"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

const hirPackagePath = "github.com/kkkunny/Sim/compiler/hir"

var (
	hirFunctionReflectType  = reflect.TypeOf(hir.Function{})
	hirSymbolKeyReflectType = reflect.TypeOf(hir.SymbolKey{})
)

type hirFunctionReflectHooks struct {
	onType           func(types.Type)
	onSymbol         func(hir.SymbolKey)
	onNestedFunction func(*hir.Function)
}

// walkHIRFunctionFields 通过反射遍历 HIR 函数节点的全部导出字段，避免手工列举
// HIR 节点类型时遗漏新字段；遇到 types.Type 字段与嵌套函数时回调并停止深入。
func walkHIRFunctionFields(fn *hir.Function, hooks hirFunctionReflectHooks) {
	if fn == nil {
		return
	}
	type visitKey struct {
		ptr uintptr
		typ reflect.Type
	}
	seen := make(map[visitKey]bool)
	var walk func(reflect.Value, bool)
	walk = func(v reflect.Value, root bool) {
		if !v.IsValid() {
			return
		}
		if v.Kind() == reflect.Interface {
			if v.IsNil() {
				return
			}
			walk(v.Elem(), root)
			return
		}
		switch v.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
			if v.IsNil() {
				return
			}
		}
		if v.CanInterface() {
			if t, ok := v.Interface().(types.Type); ok {
				if hooks.onType != nil {
					hooks.onType(t)
				}
				return
			}
			if ref, ok := v.Interface().(interface{ FunctionSymbol() hir.SymbolKey }); ok {
				if hooks.onSymbol != nil {
					hooks.onSymbol(ref.FunctionSymbol())
				}
			}
		}
		switch v.Kind() {
		case reflect.Pointer:
			elemType := v.Type().Elem()
			if elemType == hirFunctionReflectType {
				nested := v.Interface().(*hir.Function)
				if !root {
					if hooks.onNestedFunction != nil {
						hooks.onNestedFunction(nested)
					}
					return
				}
			}
			if elemType.PkgPath() != hirPackagePath {
				return
			}
			key := visitKey{ptr: v.Pointer(), typ: v.Type()}
			if seen[key] {
				return
			}
			seen[key] = true
			walk(v.Elem(), false)
		case reflect.Struct:
			if v.Type() == hirSymbolKeyReflectType {
				// 符号字段按 HIR 节点的显式 FunctionSymbol 标记处理，ConstRef/GlobalRef
				// 的常量/全局目标不属于函数依赖。
				return
			}
			if v.Type().PkgPath() != hirPackagePath {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				field := v.Type().Field(i)
				if field.PkgPath != "" {
					continue
				}
				walk(v.Field(i), false)
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i), false)
			}
		case reflect.Map:
			iter := v.MapRange()
			for iter.Next() {
				walk(iter.Value(), false)
			}
		}
	}
	walk(reflect.ValueOf(fn), true)
}
