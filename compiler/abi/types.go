package abi

import "github.com/kkkunny/Sim/compiler/types"

// IsStrParamType 报告类型是否为 ABI str 只读视图参数类型。
func IsStrParamType(t types.Type) bool {
	_, ok := t.(types.Str)
	return ok
}

// CallerRetainsByValueParam 报告 Sim 调用方在 ABI 边界调用后是否仍保留按值参数的所有权。
// @import C 目标只读取视图，调用方始终释放；@export 目标自己释放非 str 按值参数，
// 而 str 在进入 Sim 侧时深拷贝，调用方仍释放原始值。
func CallerRetainsByValueParam(targetIsExport bool, t types.Type) bool {
	if !targetIsExport {
		return true
	}
	return IsStrParamType(t)
}

// IsScalarType 报告类型是否为 C ABI 标量（bool/整数/浮点）。
func IsScalarType(t types.Type) bool {
	switch t.(type) {
	case types.Bool, types.Int, types.Float:
		return true
	default:
		return false
	}
}

// IsReprCStructType 报告类型是否为 @repr(c) 结构体名义类型。
func IsReprCStructType(ctx *types.Context, t types.Type) bool {
	return ctx.IsReprC(t)
}

// IsOpaqueType 报告类型是否为 @opaque 句柄名义类型。
func IsOpaqueType(ctx *types.Context, t types.Type) bool {
	return ctx.IsOpaque(t)
}

// IsValueType 报告类型是否可作为 ABI 值（标量、@repr(c) struct 或 @opaque 句柄）。
func IsValueType(ctx *types.Context, t types.Type) bool {
	return IsScalarType(t) || IsReprCStructType(ctx, t) || IsOpaqueType(ctx, t)
}

// IsFieldType 报告类型是否合法作为 @repr(c) struct 字段。
func IsFieldType(ctx *types.Context, t types.Type) bool {
	return IsValueType(ctx, t)
}

// IsRefParamType 报告类型是否为引用参数（&T / &mut T）。
func IsRefParamType(t types.Type) bool {
	_, ok := t.(*types.Ref)
	return ok
}

// IsFunctionPointerParamType 报告类型是否可用于跨 ABI 函数指针参数。
func IsFunctionPointerParamType(ctx *types.Context, t types.Type) bool {
	if IsValueType(ctx, t) {
		return true
	}
	if _, ok := t.(types.Str); ok {
		return true
	}
	return IsRefParamType(t)
}

// IsFunctionPointerType 报告函数类型是否具有 ABI 兼容的函数指针签名。
func IsFunctionPointerType(ctx *types.Context, ft *types.Function) bool {
	if ft == nil {
		return false
	}
	for _, param := range ft.Params {
		if !IsFunctionPointerParamType(ctx, param) {
			return false
		}
	}
	return IsValueType(ctx, ft.Result) || types.Equal(ft.Result, types.UnitType)
}

// IsParamType 报告类型是否允许作为 @import/@export 函数参数。
func IsParamType(ctx *types.Context, t types.Type) bool {
	if IsValueType(ctx, t) {
		return true
	}
	if _, ok := t.(types.Str); ok {
		return true
	}
	if IsRefParamType(t) {
		return true
	}
	if ft, ok := t.(*types.Function); ok {
		return IsFunctionPointerType(ctx, ft)
	}
	return false
}

// IsReturnType 报告类型是否允许作为 @import/@export 函数返回值。
func IsReturnType(ctx *types.Context, t types.Type) bool {
	return IsValueType(ctx, t) || types.Equal(t, types.UnitType)
}
