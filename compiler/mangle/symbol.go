// Package mangle 定义 Sim 声明到 LLVM 模块内部符号名的映射
package mangle

import (
	"encoding/hex"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/symbol"
)

// FunctionSymbol 返回 HIR 函数在 LLVM 模块中的内部符号名
// 使用 hex 编码避免与入口或宿主符号冲突
func FunctionSymbol(fn *hir.Function) string {
	if fn.PackagePath == "" {
		return encodeSymbol(fn.Name)
	}
	return encodeSymbol(fn.PackagePath + "::" + fn.Name)
}

// GlobalSymbol 返回 HIR 全局变量在 LLVM 模块中的内部符号名
func GlobalSymbol(global *hir.Global) string {
	if global.PackagePath == "" {
		return encodeGlobalSymbol(global.Name)
	}
	return encodeGlobalSymbol(global.PackagePath + "::" + global.Name)
}

func encodeSymbol(name string) string {
	return "_sim_fn_" + hex.EncodeToString([]byte(name))
}

func encodeGlobalSymbol(name string) string {
	return "_sim_glb_" + hex.EncodeToString([]byte(name))
}

// FunctionSymbolKey 返回 LIR 函数符号对应的 LLVM 内部符号名。
func FunctionSymbolKey(key symbol.Key) string {
	if key.PackagePath == "" {
		return encodeSymbol(key.Name)
	}
	return encodeSymbol(key.PackagePath + "::" + key.Name)
}

// GlobalSymbolKey 返回 LIR 全局符号对应的 LLVM 内部符号名。
func GlobalSymbolKey(key symbol.Key) string {
	if key.PackagePath == "" {
		return encodeGlobalSymbol(key.Name)
	}
	return encodeGlobalSymbol(key.PackagePath + "::" + key.Name)
}
