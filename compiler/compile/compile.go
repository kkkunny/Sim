// Package compile 把 HIR 程序经 LLVM 后端生成为原生可执行文件
package compile

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kkkunny/go-llvm"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lower"
)

// Compile 将程序编译为原生可执行文件 output
func Compile(program *hir.Program, output string) error {
	backend, err := NewBackend()
	if err != nil {
		return err
	}
	defer backend.Close()

	ctx := llvm.NewContext()
	defer ctx.Close()

	lirProgram, err := lower.Lower(program)
	if err != nil {
		return err
	}
	module, err := backend.Generate(ctx, lirProgram)
	if err != nil {
		return err
	}
	defer module.Close()

	workDir, err := os.MkdirTemp("", "sim-compile-*")
	if err != nil {
		return fmt.Errorf("create compiler temp directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	objPath := filepath.Join(workDir, "module.o")
	if err := backend.EmitObject(ctx, module, objPath); err != nil {
		return fmt.Errorf("emit native object: %w", err)
	}
	if err := link(objPath, output); err != nil {
		return err
	}
	return nil
}
