package util

import (
	"fmt"
	"os/exec"
)

// LookupLinker 查找用于把目标文件链接为可执行文件的系统链接驱动。
func LookupLinker() (string, error) {
	for _, name := range []string{"clang", "cc", "gcc"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("no linker driver found (tried clang, cc, gcc)")
}
