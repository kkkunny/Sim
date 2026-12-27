//go:build codegen

package main

import (
	"fmt"
	"os"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/codegen"
)

func main() {
	pkg := loadPackageOrExit(sourcePath())

	ctx := llvm.NewContext()
	defer ctx.Close()
	module := ir.NewModule(ctx, "sim")
	defer module.Close()

	if err := codegen.Generate(ctx, module, pkg); err != nil {
		fmt.Fprintf(os.Stderr, "error: LLVM code generation failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(module.String())
}
