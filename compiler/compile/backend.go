package compile

import (
	"fmt"
	"strings"
	"sync"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"
	"github.com/kkkunny/go-llvm/target"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/codegen"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/runtime"
)

var initX86TargetOnce sync.Once

// Backend 持有目标 LLVM 目标机与 ABI 策略，负责按包生成模块并输出目标文件
type Backend struct {
	tm             *target.TargetMachine
	triple         string
	abiKind        abi.Kind
	codegenOptions codegen.Options
}

func NewBackend(opts config.Options) (*Backend, error) {
	triple := opts.Target.Triple
	if triple == "" {
		triple = target.DefaultTriple()
	} else {
		triple = target.NormalizeTriple(triple)
	}
	abiKind, err := abi.ForTriple(triple)
	if err != nil {
		return nil, err
	}
	// 当前唯一支持的 ABI 策略是 x86-64 System V，显式初始化 X86 目标。
	initX86TargetOnce.Do(func() { target.Init(target.X86) })
	targ, err := target.FromTriple(triple)
	if err != nil {
		return nil, fmt.Errorf("resolve LLVM target for %q: %w", triple, err)
	}
	nativeTriple := target.NormalizeTriple(target.DefaultTriple())
	native := triple == nativeTriple
	cpu := opts.Target.CPU
	features := opts.Target.Features
	if native {
		if cpu == "" {
			cpu = target.HostCPUName()
		}
		if features == "" {
			features = target.HostCPUFeatures()
		}
	}
	optLevel := map[config.OptLevel]target.OptLevel{
		config.OptNone:       target.OptNone,
		config.OptLess:       target.OptLess,
		config.OptDefault:    target.OptDefault,
		config.OptAggressive: target.OptAggressive,
	}[opts.Target.OptLevel]
	tm, err := target.NewTargetMachine(
		targ,
		triple,
		cpu,
		features,
		optLevel,
		target.RelocPIC,
		target.CodeModelDefault,
	)
	if err != nil {
		return nil, fmt.Errorf("create LLVM target machine: %w", err)
	}
	return &Backend{
		tm:      tm,
		triple:  triple,
		abiKind: abiKind,
		codegenOptions: codegen.Options{
			ABI:     abiKind,
			Runtime: runtime.Default(),
		},
	}, nil
}

func (b *Backend) Close() {
	_ = b.tm.Close()
}

func (b *Backend) Triple() string {
	return b.triple
}

func (b *Backend) ABI() abi.Kind {
	return b.abiKind
}

// Generate 将全部 LIR 包合并生成一个已应用目标布局的 LLVM 模块。
// 调用方负责关闭返回的模块。
func (b *Backend) Generate(ctx *llvm.Context, program *lir.Program) (*ir.Module, error) {
	module := ir.NewModule(ctx, "sim")
	// ApplyTo 必须先于任何依赖数据布局的 IR 构造
	b.tm.ApplyTo(module)
	if err := codegen.GenerateWithOptions(ctx, module, program, b.codegenOptions); err != nil {
		module.Close()
		return nil, fmt.Errorf("generate LLVM IR: %w", err)
	}
	return module, nil
}

// GenerateModules 按 LIR 包分别生成 LLVM 模块（每个包一个编译单元）。
func (b *Backend) GenerateModules(ctx *llvm.Context, program *lir.Program) ([]*ir.Module, error) {
	prepared, err := codegen.PrepareVerifiedProgram(program)
	if err != nil {
		return nil, fmt.Errorf("prepare LLVM codegen: %w", err)
	}
	var modules []*ir.Module
	cleanup := func() {
		for _, module := range modules {
			module.Close()
		}
	}
	for _, pkg := range program.Packages {
		if pkg == nil || (len(pkg.Functions) == 0 && len(pkg.Globals) == 0) {
			continue
		}
		moduleName := pkg.Path
		if moduleName == "" {
			moduleName = "main"
		} else {
			moduleName = strings.ReplaceAll(moduleName, "/", "_")
		}
		module := ir.NewModule(ctx, moduleName)
		// ApplyTo 必须先于任何依赖数据布局的 IR 构造
		b.tm.ApplyTo(module)
		if err := prepared.GeneratePackageValidated(ctx, module, pkg, b.codegenOptions); err != nil {
			module.Close()
			cleanup()
			return nil, fmt.Errorf("generate LLVM IR for package %q: %w", pkg.Path, err)
		}
		modules = append(modules, module)
	}
	if len(modules) == 0 {
		return nil, fmt.Errorf("no package produced a codegen module")
	}
	return modules, nil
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
