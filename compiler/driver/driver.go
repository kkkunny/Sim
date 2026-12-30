// Package driver 编排编译各阶段：解析源文件、分析程序与生成可执行文件
package driver

import (
	"slices"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/ast"
	compiler "github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/load"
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

// Compile 将程序按会话配置编译为原生可执行文件 output
func (s *Session) Compile(program *hir.Program, output string) error {
	return compiler.Compile(program, output, s.opts)
}
