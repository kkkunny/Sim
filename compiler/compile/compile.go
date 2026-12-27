package compile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
	"github.com/kkkunny/go-llvm/target"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/util"
)

// Compile 将 HIR 编译为原生可执行文件 output。
func Compile(pkg *hir.Package, output string) error {
	if err := target.InitNative(); err != nil {
		return fmt.Errorf("initialize native LLVM target: %w", err)
	}
	native, err := target.NativeTarget()
	if err != nil {
		return fmt.Errorf("resolve native LLVM target: %w", err)
	}
	tm, err := target.NewTargetMachine(
		native,
		target.DefaultTriple(),
		target.HostCPUName(),
		target.HostCPUFeatures(),
		target.OptDefault,
		target.RelocPIC,
		target.CodeModelDefault,
	)
	if err != nil {
		return fmt.Errorf("create LLVM target machine: %w", err)
	}
	defer tm.Close()

	ctx := llvm.NewContext()
	defer ctx.Close()

	module := ir.NewModule(ctx, "sim")
	defer module.Close()

	// ApplyTo 必须先于任何依赖数据布局的 IR 构造。
	tm.ApplyTo(module)
	if err := codegen.Generate(ctx, module, pkg); err != nil {
		return fmt.Errorf("generate LLVM IR: %w", err)
	}

	// 重新解析模块，规范化构建器直接生成的内存模块后再交给后端代码生成。
	bitcode := module.Bitcode()
	defer bitcode.Close()
	emissionModule, err := ir.ParseBitcode(ctx, bitcode)
	if err != nil {
		return fmt.Errorf("canonicalize LLVM module: %w", err)
	}
	defer emissionModule.Close()

	workDir, err := os.MkdirTemp("", "sim-compile-*")
	if err != nil {
		return fmt.Errorf("create compiler temp directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	objPath := filepath.Join(workDir, "module.o")
	if err := tm.EmitToFile(emissionModule, objPath, target.ObjectFile); err != nil {
		return fmt.Errorf("emit native object: %w", err)
	}

	if err := link(objPath, output); err != nil {
		return err
	}
	return nil
}

func link(objPath, output string) error {
	linker, err := util.LookupLinker()
	if err != nil {
		return err
	}

	// 先在输出目录内生成临时可执行文件，成功后再原子替换目标。
	outputDir := filepath.Dir(output)
	linkDir, err := os.MkdirTemp(outputDir, ".sim-link-*")
	if err != nil {
		return fmt.Errorf("create link temp directory: %w", err)
	}
	defer os.RemoveAll(linkDir)

	tmpOutput := filepath.Join(linkDir, filepath.Base(output))
	cmd := exec.Command(linker, objPath, "-o", tmpOutput)
	stderr, err := cmd.CombinedOutput()
	if err != nil {
		msg := string(stderr)
		if msg == "" {
			return fmt.Errorf("link executable with %s: %w", linker, err)
		}
		return fmt.Errorf("link executable with %s: %w\n%s", linker, err, msg)
	}
	if err := os.Rename(tmpOutput, output); err != nil {
		return fmt.Errorf("write executable %s: %w", output, err)
	}
	return nil
}
