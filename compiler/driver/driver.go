// Package driver 编排编译各阶段：解析源文件、分析程序与生成可执行文件
package driver

import (
	"slices"

	"github.com/kkkunny/go-llvm"
	"github.com/kkkunny/go-llvm/ir"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/ast"
	compiler "github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/Sim/compiler/load"
	"github.com/kkkunny/Sim/compiler/lower"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

// Session 是一次编译会话，持有配置与诊断
type Session struct {
	opts     config.Options
	reporter *report.Reporter
}

func New(opts config.Options) *Session {
	return &Session{opts: cloneOptions(opts), reporter: report.NewReporter()}
}

// Reporter 返回本次会话的诊断收集器
func (s *Session) Reporter() *report.Reporter { return s.reporter }

// Options 返回本次编译会话的配置副本；修改返回值的切片字段不会影响会话。
func (s *Session) Options() config.Options { return cloneOptions(s.opts) }

func cloneOptions(opts config.Options) config.Options {
	opts.Prelude = slices.Clone(opts.Prelude)
	return opts
}

// ParseSource 解析内存中的单个源文件，诊断写入会话 reporter
func (s *Session) ParseSource(path string, data []byte) *ast.File {
	src := reader.New(path, data)
	return parse.New(lex.New(src, s.reporter), s.reporter).Parse()
}

// AnalyzeSource 将单个内存源文件作为独立主包分析为程序
func (s *Session) AnalyzeSource(path string, data []byte) *hir.Program {
	file := s.ParseSource(path, data)
	if s.reporter.HasErrors() {
		return nil
	}
	inputs := load.ParseSource(file, s.loadOptions(), s.reporter)
	if s.reporter.HasErrors() {
		return nil
	}
	program := analyze.AnalyzePackagesWithPrelude(toAnalyzeInputs(inputs), s.opts.EffectivePreludePaths(), s.reporter)
	if s.reporter.HasErrors() {
		return nil
	}
	return program
}

// LoadProgram 加载并分析会话 ProjectRoot 下的主包及其依赖包
func (s *Session) LoadProgram() *hir.Program {
	inputs := load.ParseProjectWithOptions(s.loadOptions(), s.reporter)
	if s.reporter.HasErrors() {
		return nil
	}
	program := analyze.AnalyzePackagesWithPrelude(toAnalyzeInputs(inputs), s.opts.EffectivePreludePaths(), s.reporter)
	if s.reporter.HasErrors() {
		return nil
	}
	return program
}

func (s *Session) loadOptions() load.Options {
	return load.Options{
		ProjectRoot: s.opts.ProjectRoot,
		StdRoot:     s.opts.StdRoot,
		Prelude:     s.opts.EffectivePreludePaths(),
	}
}

func toAnalyzeInputs(inputs []load.PackageInput) []analyze.PackageInput {
	out := make([]analyze.PackageInput, len(inputs))
	for i, input := range inputs {
		out[i] = analyze.PackageInput{Path: input.Path, File: input.File}
	}
	return out
}

// Lower 将已分析的 HIR 程序 lowering 为目标无关的 LIR 程序
func (s *Session) Lower(program *hir.Program) (*lir.Program, error) {
	return lower.Lower(program)
}

// Codegen 持有一次 LLVM 代码生成的上下文与按包拆分的模块；调用方负责调用 Close
type Codegen struct {
	ctx     *llvm.Context
	modules []*ir.Module
}

// Modules 返回已生成的 LLVM 模块列表
func (c *Codegen) Modules() []*ir.Module {
	if c == nil {
		return nil
	}
	return c.modules
}

// Close 释放 LLVM 上下文与所有已生成的模块
func (c *Codegen) Close() {
	if c == nil {
		return
	}
	for _, module := range c.modules {
		module.Close()
	}
	c.modules = nil
	if c.ctx != nil {
		c.ctx.Close()
		c.ctx = nil
	}
}

// GenerateModules 将已 lower 的 LIR 程序生成为按包拆分的 LLVM 模块
func (s *Session) GenerateModules(program *lir.Program) (*Codegen, error) {
	backend, err := compiler.NewBackend(s.opts)
	if err != nil {
		return nil, err
	}
	defer backend.Close()
	ctx := llvm.NewContext()
	modules, err := backend.GenerateModules(ctx, program)
	if err != nil {
		ctx.Close()
		return nil, err
	}
	return &Codegen{ctx: ctx, modules: modules}, nil
}

// Compile 将程序按会话配置编译为原生可执行文件 output
func (s *Session) Compile(program *hir.Program, output string) error {
	lirProgram, err := s.Lower(program)
	if err != nil {
		return err
	}
	return compiler.Compile(lirProgram, output, s.opts)
}
