//go:build analyze

package main

import (
	"os"

	"github.com/kkkunny/Sim/compiler/hir"
)

func main() {
	pkg := loadPackageOrExit(sourcePath())
	hir.Print(os.Stdout, pkg)
}
