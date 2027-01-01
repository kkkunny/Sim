package codegen

import "reflect"

// isNilLIRValue 判断接口承载的 LIR 节点是否为 nil 或 typed-nil 指针。
func isNilLIRValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
