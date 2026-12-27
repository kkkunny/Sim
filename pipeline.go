package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/load"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func sourcePath() string {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sim <source.sim>")
		os.Exit(2)
	}
	path := os.Args[1]
	if filepath.Ext(path) != config.SourceCodeFileExtName {
		fmt.Fprintf(os.Stderr, "error: source file must have %s extension: %s\n", config.SourceCodeFileExtName, path)
		os.Exit(2)
	}
	return path
}

func readSource(path string) *reader.Source {
	src, err := reader.Load(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: read %s: %v\n", path, err)
		os.Exit(1)
	}
	return src
}

func parseSource(path string) (*ast.File, *report.Reporter) {
	src := readSource(path)
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	return file, reporter
}

func loadPackage(path string) (*hir.Package, *report.Reporter) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: resolve source path %s: %v\n", path, err)
		os.Exit(1)
	}
	reporter := report.NewReporter()
	pkg, err := load.LoadProject(filepath.Dir(absPath), reporter)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: load project: %v\n", err)
		os.Exit(1)
	}
	return pkg, reporter
}

func loadPackageOrExit(path string) *hir.Package {
	pkg, reporter := loadPackage(path)
	if reporter.HasErrors() {
		reporter.Print(os.Stderr)
		os.Exit(1)
	}
	return pkg
}

func printDiagnosticsOrExit(reporter *report.Reporter) {
	if reporter.HasErrors() {
		reporter.Print(os.Stderr)
		os.Exit(1)
	}
}
