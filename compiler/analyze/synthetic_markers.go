package analyze

import "strings"

// 合成探针/占位名义类型的包路径标记集中定义，避免散落的字符串检查不一致。
const (
	copyProbePackagePath      = "$copyprobe"
	implVarPackagePath        = "$implvar"
	implUnboundPackagePath    = "$implunbound"
	implAssocProbePackagePath = "$implprobe"
)

func isSyntheticProbePackage(pkg string) bool {
	switch pkg {
	case copyProbePackagePath, implVarPackagePath, implUnboundPackagePath, implAssocProbePackagePath:
		return true
	default:
		return false
	}
}

// keyReferencesSyntheticProbe 判断规范键中是否残留任何合成标记。
func keyReferencesSyntheticProbe(key string) bool {
	return strings.Contains(key, copyProbePackagePath) ||
		strings.Contains(key, implVarPackagePath) ||
		strings.Contains(key, implUnboundPackagePath) ||
		strings.Contains(key, implAssocProbePackagePath)
}
