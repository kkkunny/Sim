//go:build compile

package main

import (
	"fmt"
	"os"
	"path/filepath"

	compiler "github.com/kkkunny/Sim/compiler/compile"
)

func main() {
	pkg := loadPackageOrExit(sourcePath())
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: get working directory: %v\n", err)
		os.Exit(1)
	}
	output := filepath.Join(cwd, "main.out")
	if err := compiler.Compile(pkg, output); err != nil {
		fmt.Fprintf(os.Stderr, "error: compile failed: %v\n", err)
		os.Exit(1)
	}
}
