// Package stdlib 内嵌随编译器分发的标准库源码。
package stdlib

import (
	"embed"
	"io/fs"
)

//go:embed all:std
var files embed.FS

// FS 返回标准库根目录（包含 prelude、io、meta 等包目录）。
func FS() fs.FS {
	sub, err := fs.Sub(files, "std")
	if err != nil {
		panic(err)
	}
	return sub
}
