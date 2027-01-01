// Package compile 负责把已 lower 的 LIR 程序生成为原生目标文件并链接为可执行文件
package compile

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kkkunny/go-llvm"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/lir"
)

// Compile 将 LIR 程序按包生成目标文件并链接为原生可执行文件 output
func Compile(program *lir.Program, output string, opts config.Options) error {
	backend, err := NewBackend(opts)
	if err != nil {
		return err
	}
	defer backend.Close()

	ctx := llvm.NewContext()
	defer ctx.Close()

	modules, err := backend.GenerateModules(ctx, program)
	if err != nil {
		return err
	}
	defer func() {
		for _, module := range modules {
			module.Close()
		}
	}()

	workDir, err := os.MkdirTemp("", "sim-compile-*")
	if err != nil {
		return fmt.Errorf("create compiler temp directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	objects := make([]string, 0, len(modules))
	for i, module := range modules {
		objPath := filepath.Join(workDir, fmt.Sprintf("module_%d.o", i))
		if err := backend.EmitObject(ctx, module, objPath); err != nil {
			return fmt.Errorf("emit native object: %w", err)
		}
		objects = append(objects, objPath)
	}
	if err := link(objects, output, backend.Triple()); err != nil {
		return err
	}
	return nil
}
