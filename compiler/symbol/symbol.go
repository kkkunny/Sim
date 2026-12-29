// Package symbol 定义跨越编译阶段共享的稳定符号身份。
package symbol

// Key 是跨包/跨阶段的稳定符号名：包路径 + 包内名字。
type Key struct {
	PackagePath string
	Name        string
}

func (k Key) String() string {
	if k.PackagePath == "" {
		return k.Name
	}
	return k.PackagePath + "::" + k.Name
}

func (k Key) IsZero() bool {
	return k.PackagePath == "" && k.Name == ""
}
