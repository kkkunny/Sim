//go:build parse

package main

import (
	"os"

	"github.com/kkkunny/Sim/compiler/ast"
)

func main() {
	file, reporter := parseSource(sourcePath())
	printDiagnosticsOrExit(reporter)
	ast.Print(os.Stdout, file)
}
