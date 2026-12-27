package analyze

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type PackageInput struct {
	Path string
	File *ast.File
}

type exportedType struct {
	Type types.Type
	Pub  bool
}

type packageExports struct {
	Path      string
	Functions map[string]*hir.Function
	Consts    map[string]*hir.Const
	Types     map[string]exportedType
}

func (a *Analyzer) buildPackageExports(pkg *hir.Package) *packageExports {
	exp := &packageExports{
		Path:      pkg.Path,
		Functions: make(map[string]*hir.Function),
		Consts:    make(map[string]*hir.Const),
		Types:     make(map[string]exportedType),
	}
	for _, fn := range pkg.Functions {
		exp.Functions[fn.Name] = fn
	}
	for _, sym := range a.constsOrder {
		if sym.hir.Type != nil && sym.state == constDone {
			exp.Consts[sym.hir.Name] = sym.hir
		}
	}
	for _, sym := range a.typeOrder {
		if sym.resolved != nil && sym.hir != nil {
			exp.Types[sym.hir.Name] = exportedType{Type: sym.resolved, Pub: sym.hir.Pub}
		}
	}
	return exp
}

// AnalyzePackages 按依赖优先顺序分析多个包并合并为可供后端的程序包。
func AnalyzePackages(inputs []PackageInput, reporter *report.Reporter) *hir.Package {
	exports := make(map[string]*packageExports)
	combined := &hir.Package{}
	for _, input := range inputs {
		a := New(reporter)
		a.packagePath = input.Path
		a.projectPackages = exports
		pkg := a.Analyze(input.File)
		pkg.Path = input.Path
		for _, fn := range pkg.Functions {
			fn.PackagePath = input.Path
			if input.Path == "" && fn.Name == "main" {
				combined.Main = fn
			}
		}
		exports[input.Path] = a.buildPackageExports(pkg)
		combined.Functions = append(combined.Functions, pkg.Functions...)
		combined.Consts = append(combined.Consts, pkg.Consts...)
		combined.Types = append(combined.Types, pkg.Types...)
	}
	return combined
}

func pathPosition(segments []token.Token) reader.Position {
	return reader.Mix(segments[0].Pos, segments[len(segments)-1].Pos)
}

func (a *Analyzer) resolveExternalPackage(segments []token.Token) (*packageExports, token.Token, bool) {
	if len(segments) < 2 {
		return nil, token.Token{}, false
	}
	if exp, ok := a.imports[segments[0].Text]; ok && len(segments) == 2 {
		return exp, segments[1], true
	}
	names := make([]string, len(segments)-1)
	for i := range names {
		names[i] = segments[i].Text
	}
	pkgPath := strings.Join(names, "/")
	exp, ok := a.projectPackages[pkgPath]
	if !ok {
		return nil, token.Token{}, false
	}
	return exp, segments[len(segments)-1], true
}

func (a *Analyzer) analyzeExternalValue(segments []token.Token, pos reader.Position) (hir.Expr, types.Type) {
	exp, nameTok, ok := a.resolveExternalPackage(segments)
	if !ok {
		a.reporter.Error(pathPosition(segments), report.UnknownPath,
			"unknown package path %q", strings.Join(tokenTexts(segments[:len(segments)-1]), "::"))
		return nil, nil
	}
	if c, ok := exp.Consts[nameTok.Text]; ok {
		return &hir.ConstRef{Pos: pos, Const: c}, c.Type
	}
	if _, ok := exp.Functions[nameTok.Text]; ok {
		a.reporter.Error(pos, report.UnknownIdentifier,
			"function %q must be called", nameTok.Text)
		return nil, nil
	}
	a.reporter.Error(pathPosition(segments), report.UnknownPath,
		"package %q has no declaration %q", exp.Path, nameTok.Text)
	return nil, nil
}

func tokenTexts(segments []token.Token) []string {
	result := make([]string, len(segments))
	for i, seg := range segments {
		result[i] = seg.Text
	}
	return result
}
