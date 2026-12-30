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

// ForTriple 根据目标三元组选择 ABI 策略。
// 仅接受结构完整的 x86-64（或 amd64）System V 三元组：Linux 与 BSD/Solaris 系；
// Windows、macOS/Darwin 以及畸形架构前缀会被拒绝。
func ForTriple(triple string) (Kind, error) {
	normalized := strings.ToLower(strings.TrimSpace(triple))
	if normalized == "" {
		return "", fmt.Errorf("target triple is empty (only x86-64 System V is implemented)")
	}
	parts := strings.Split(normalized, "-")
	if len(parts) < 2 {
		return "", fmt.Errorf("target triple %q uses unsupported ABI (only x86-64 System V is implemented)", triple)
	}
	arch := parts[0]
	if arch != "x86_64" && arch != "amd64" {
		return "", fmt.Errorf("target triple %q uses unsupported ABI (only x86-64 System V is implemented)", triple)
	}
	var osPart string
	var abiParts []string
	if len(parts) >= 2 && supportedOSBase(parts[1]) != "" {
		osPart = parts[1]
		abiParts = parts[2:]
	} else if len(parts) >= 3 && parts[1] != "" {
		osPart = parts[2]
		abiParts = parts[3:]
	} else {
		return "", fmt.Errorf("target triple %q uses unsupported ABI (only x86-64 System V is implemented)", triple)
	}
	osBase := supportedOSBase(osPart)
	if osBase == "" {
		return "", fmt.Errorf("target triple %q uses unsupported ABI (only x86-64 System V is implemented)", triple)
	}
	if len(abiParts) > 1 {
		return "", fmt.Errorf("target triple %q uses unsupported ABI environment %q", triple, strings.Join(abiParts, "-"))
	}
	env := ""
	if len(abiParts) == 1 {
		env = abiParts[0]
	}
	if env != "" && env != "gnu" && env != "musl" {
		return "", fmt.Errorf("target triple %q uses unsupported ABI environment %q", triple, env)
	}
	if env != "" && osBase != "linux" {
		return "", fmt.Errorf("target triple %q uses unsupported ABI environment %q", triple, env)
	}
	return SysVAMD64, nil
}

func supportedOSBase(osPart string) string {
	if osPart == "" {
		return ""
	}
	i := 0
	for i < len(osPart) && osPart[i] >= 'a' && osPart[i] <= 'z' {
		i++
	}
	base := osPart[:i]
	rest := osPart[i:]
	for _, r := range rest {
		if (r < '0' || r > '9') && r != '.' {
			return ""
		}
	}
	switch base {
	case "linux", "freebsd", "openbsd", "netbsd", "dragonfly", "solaris", "illumos":
		return base
	default:
		return ""
	}
}
