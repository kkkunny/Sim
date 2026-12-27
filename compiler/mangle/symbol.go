// Package mangle 定义 Sim 声明到 LLVM 模块内部符号名的映射
package mangle

import (
	"encoding/hex"

	"github.com/kkkunny/Sim/compiler/hir"
)

// FunctionSymbol 返回 HIR 函数在 LLVM 模块中的内部符号名
// 使用 hex 编码避免与入口或宿主符号冲突
func FunctionSymbol(fn *hir.Function) string {
	if fn.PackagePath == "" {
		return encodeSymbol(fn.Name)
	}
	return encodeSymbol(fn.PackagePath + "::" + fn.Name)
}

func encodeSymbol(name string) string {
	return "_sim_fn_" + hex.EncodeToString([]byte(name))
}
