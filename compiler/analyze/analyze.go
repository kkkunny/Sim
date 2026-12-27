package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
)

type Analyzer struct {
	reporter *report.Reporter
}

func New(reporter *report.Reporter) *Analyzer {
	return &Analyzer{reporter: reporter}
}

func (a *Analyzer) Analyze(file *ast.File) *hir.Package {
	pkg := &hir.Package{}
	defined := make(map[string]bool)
	hasMain := false

	for _, decl := range file.Decls {
		name := decl.Name.Text
		if defined[name] {
			a.reporter.Error(decl.Name.Pos, report.DuplicateFunction,
				"function %q is already defined", name)
			continue
		}
		defined[name] = true
		if name == "main" {
			hasMain = true
		}
		pkg.Functions = append(pkg.Functions, &hir.Function{
			Name:    name,
			NamePos: decl.Name.Pos,
			Pos:     decl.Position(),
			Body:    a.analyzeBlock(decl.Body),
		})
	}

	if !hasMain {
		a.reporter.Error(file.EOF.Pos, report.MissingMain, "program has no 'main' function")
	}
	return pkg
}

func (a *Analyzer) analyzeBlock(block *ast.Block) *hir.Block {
	result := &hir.Block{Pos: block.Position()}
	for _, stmt := range block.Stmts {
		switch s := stmt.(type) {
		case *ast.BlockStmt:
			result.Stmts = append(result.Stmts, &hir.BlockStmt{Block: a.analyzeBlock(s.Block)})
		}
	}
	return result
}
