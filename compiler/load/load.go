package load

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type packageState uint8

const (
	pkgUnloaded packageState = iota
	pkgLoading
	pkgLoaded
)

type sourcePackage struct {
	path  string
	dir   string
	file  *ast.File
	state packageState
}

type pathRef struct {
	pkgPath string
	pos     reader.Position
}

type loader struct {
	root     string
	reporter *report.Reporter
	nodes    map[string]*sourcePackage
	order    []*sourcePackage
}

// LoadProject 从项目根目录 root 加载主包及其依赖包并完成分析与合并。
func LoadProject(root string, reporter *report.Reporter) (*hir.Package, error) {
	l := &loader{
		root:     root,
		reporter: reporter,
		nodes:    make(map[string]*sourcePackage),
	}
	l.loadPackage("")
	if reporter.HasErrors() {
		return nil, nil
	}
	inputs := make([]analyze.PackageInput, 0, len(l.order))
	for _, node := range l.order {
		inputs = append(inputs, analyze.PackageInput{Path: node.path, File: node.file})
	}
	return analyze.AnalyzePackages(inputs, reporter), nil
}

func (l *loader) loadPackage(pkgPath string) *sourcePackage {
	if node, ok := l.nodes[pkgPath]; ok {
		return node
	}
	dir := l.root
	if pkgPath != "" {
		dir = filepath.Join(l.root, filepath.FromSlash(pkgPath))
	}
	node := &sourcePackage{path: pkgPath, dir: dir, state: pkgLoading}
	l.nodes[pkgPath] = node
	node.file = l.parsePackage(dir)
	refs := collectReferencedPackages(node.file)
	seen := make(map[string]bool)
	for _, ref := range refs {
		if ref.pkgPath == "" || ref.pkgPath == pkgPath || seen[ref.pkgPath] {
			continue
		}
		seen[ref.pkgPath] = true
		depDir := filepath.Join(l.root, filepath.FromSlash(ref.pkgPath))
		info, err := os.Stat(depDir)
		if err != nil || !info.IsDir() {
			continue
		}
		if dep, exists := l.nodes[ref.pkgPath]; exists {
			if dep.state == pkgLoading {
				l.reporter.Error(ref.pos, report.DependencyCycle,
					"package dependency cycle involving %q", ref.pkgPath)
			}
			continue
		}
		l.loadPackage(ref.pkgPath)
	}
	node.state = pkgLoaded
	l.order = append(l.order, node)
	return node
}

func (l *loader) parsePackage(dir string) *ast.File {
	entries, err := os.ReadDir(dir)
	if err != nil {
		src := reader.New(filepath.Join(dir, "<unreadable>"), nil)
		l.reporter.Error(src.Position(0, 0), report.UnknownPath,
			"cannot read package directory %s", dir)
		return &ast.File{EOF: token.Token{Kind: token.Eof, Pos: src.Position(0, 0)}}
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), config.SourceCodeFileExtName) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	merged := &ast.File{}
	for _, name := range names {
		full := filepath.Join(dir, name)
		data, err := os.ReadFile(full)
		if err != nil {
			return &ast.File{}
		}
		src := reader.New(full, data)
		parsed := parse.New(lex.New(src, l.reporter), l.reporter).Parse()
		merged.Decls = append(merged.Decls, parsed.Decls...)
		merged.EOF = parsed.EOF
	}
	if merged.EOF.Pos.Source == nil {
		src := reader.New(filepath.Join(dir, "<empty>"), nil)
		merged.EOF = token.Token{Kind: token.Eof, Pos: src.Position(0, 0)}
	}
	return merged
}

func collectReferencedPackages(file *ast.File) []pathRef {
	var refs []pathRef
	addPath := func(segments []token.Token) {
		if len(segments) < 2 {
			return
		}
		parts := make([]string, len(segments)-1)
		for i := range parts {
			parts[i] = segments[i].Text
		}
		pos := reader.Mix(segments[0].Pos, segments[len(segments)-1].Pos)
		refs = append(refs, pathRef{pkgPath: strings.Join(parts, "/"), pos: pos})
	}
	var walkExpr func(ast.Expr)
	var walkType func(ast.TypeExpr)
	var walkBlock func(*ast.Block)
	var walkStmt func(ast.Stmt)
	walkType = func(t ast.TypeExpr) {
		switch typ := t.(type) {
		case *ast.TypePath:
			addPath(typ.Segments)
		case *ast.TupleType:
			for _, elem := range typ.Elems {
				walkType(elem)
			}
		case *ast.ArrayType:
			walkExpr(typ.Length)
			walkType(typ.Elem)
		}
	}
	walkBlock = func(block *ast.Block) {
		if block == nil {
			return
		}
		for _, stmt := range block.Stmts {
			walkStmt(stmt)
		}
	}
	walkStmt = func(stmt ast.Stmt) {
		switch s := stmt.(type) {
		case *ast.BlockStmt:
			walkBlock(s.Block)
		case *ast.LetStmt:
			if s.Type != nil {
				walkType(s.Type)
			}
			if s.Value != nil {
				walkExpr(s.Value)
			}
		case *ast.ExprStmt:
			walkExpr(s.Value)
		case *ast.ReturnStmt:
			if s.Value != nil {
				walkExpr(s.Value)
			}
		case *ast.BreakStmt:
			if s.Value != nil {
				walkExpr(s.Value)
			}
		}
	}
	walkExpr = func(expr ast.Expr) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *ast.PathExpr:
			addPath(e.Path)
		case *ast.CallExpr:
			if len(e.Path) > 0 {
				addPath(e.Path)
			}
			for _, arg := range e.Args {
				walkExpr(arg)
			}
		case *ast.AssignExpr:
			walkExpr(e.Target)
			walkExpr(e.Value)
		case *ast.BinaryExpr:
			walkExpr(e.Left)
			walkExpr(e.Right)
		case *ast.UnaryExpr:
			walkExpr(e.Operand)
		case *ast.CastExpr:
			walkExpr(e.Value)
			walkType(e.Type)
		case *ast.GroupExpr:
			walkExpr(e.Value)
		case *ast.TupleLit:
			for _, elem := range e.Elems {
				walkExpr(elem)
			}
		case *ast.ArrayLit:
			for _, elem := range e.Elems {
				walkExpr(elem)
			}
		case *ast.IndexExpr:
			walkExpr(e.Base)
			walkExpr(e.Index)
		case *ast.BlockExpr:
			walkBlock(e.Block)
		case *ast.IfExpr:
			walkExpr(e.Cond)
			walkBlock(e.Then)
			if e.Else != nil {
				walkExpr(e.Else)
			}
		case *ast.ForExpr:
			if e.Cond != nil {
				walkExpr(e.Cond)
			}
			walkBlock(e.Body)
		}
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FnDecl:
			for _, param := range d.Params {
				walkType(param.Type)
			}
			if d.Result != nil {
				walkType(d.Result)
			}
			walkBlock(d.Body)
		case *ast.ConstDecl:
			walkType(d.Type)
			if d.Value != nil {
				walkExpr(d.Value)
			}
		case *ast.TypeDecl:
			walkType(d.Underlying)
		case *ast.UseDecl:
			parts := make([]string, len(d.Path))
			for i, seg := range d.Path {
				parts[i] = seg.Text
			}
			pos := reader.Mix(d.Path[0].Pos, d.Path[len(d.Path)-1].Pos)
			refs = append(refs, pathRef{pkgPath: strings.Join(parts, "/"), pos: pos})
		}
	}
	return refs
}

var _ = fmt.Sprintf
