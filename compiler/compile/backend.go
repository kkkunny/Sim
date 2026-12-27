package compile

import (
	"fmt"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
	"github.com/kkkunny/go-llvm/target"

	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/hir"
)

// Backend 持有本机 LLVM 目标，负责生成带目标布局的模块并输出目标文件
type Backend struct {
	tm *target.TargetMachine
}

func NewBackend() (*Backend, error) {
	if err := target.InitNative(); err != nil {
		return nil, fmt.Errorf("initialize native LLVM target: %w", err)
	}
	native, err := target.NativeTarget()
	if err != nil {
		return nil, fmt.Errorf("resolve native LLVM target: %w", err)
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
		return nil, fmt.Errorf("create LLVM target machine: %w", err)
	}
	return &Backend{tm: tm}, nil
}

func (b *Backend) Close() {
	_ = b.tm.Close()
}

// Generate 将程序降低为已应用目标布局的 LLVM 模块；调用方负责关闭返回的模块
func (b *Backend) Generate(ctx *llvm.Context, program *hir.Program) (*ir.Module, error) {
	module := ir.NewModule(ctx, "sim")
	// ApplyTo 必须先于任何依赖数据布局的 IR 构造
	b.tm.ApplyTo(module)
	if err := codegen.Generate(ctx, module, program); err != nil {
		module.Close()
		return nil, fmt.Errorf("generate LLVM IR: %w", err)
	}
	return module, nil
}

// EmitObject 将模块输出为原生目标文件 path
func (b *Backend) EmitObject(ctx *llvm.Context, module *ir.Module, path string) error {
	// 构建器直接生成的内存模块先经 bitcode 往返重新解析，规范化后再交给后端
	bitcode := module.Bitcode()
	defer bitcode.Close()
	emissionModule, err := ir.ParseBitcode(ctx, bitcode)
	if err != nil {
		return fmt.Errorf("canonicalize LLVM module: %w", err)
	}
	defer emissionModule.Close()
	if err := b.tm.EmitToFile(emissionModule, path, target.ObjectFile); err != nil {
		return fmt.Errorf("emit native object: %w", err)
	}
	return nil
}
