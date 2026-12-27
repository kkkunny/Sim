//go:build debug

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	compiler "github.com/kkkunny/Sim/compiler/compile"
)

func main() {
	path := "examples/main.sim"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	pkg := loadPackageOrExit(path)

	dir, err := os.MkdirTemp("", "sim-debug-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: create debug directory: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	output := filepath.Join(dir, "main.out")
	if err := compiler.Compile(pkg, output); err != nil {
		fmt.Fprintf(os.Stderr, "error: compile failed: %v\n", err)
		os.Exit(1)
	}

	cmd := exec.Command(output)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "error: run %s: %v\n", output, err)
		os.Exit(1)
	}
}
