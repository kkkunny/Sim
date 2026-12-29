// Package abi 选择并校验目标平台使用的 C ABI lowering 策略。
package abi

import (
	"fmt"
	"strings"
)

// Kind 是代码生成器支持的 ABI lowering 策略。
type Kind string

const (
	// SysVAMD64 是 x86-64 System V ABI（当前唯一实现的策略）。
	SysVAMD64 Kind = "sysv-amd64"
)

// ForTriple 根据规范化后的目标三元组选择 ABI 策略。
func ForTriple(triple string) (Kind, error) {
	arch := triple
	if i := strings.IndexByte(arch, '-'); i >= 0 {
		arch = arch[:i]
	}
	switch {
	case arch == "x86_64" || arch == "amd64" || strings.HasPrefix(arch, "x86_64"):
		return SysVAMD64, nil
	default:
		return "", fmt.Errorf("target triple %q uses unsupported ABI (only x86-64 System V is implemented)", triple)
	}
}
