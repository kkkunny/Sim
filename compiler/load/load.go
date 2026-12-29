package load

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/config"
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

// PackageInput 是一个待分析的包：包路径与合并后的语法文件
type PackageInput struct {
	Path string
	File *ast.File
}

// ParseProject 从项目根目录 root 开始解析主包及其依赖包，按依赖优先顺序返回
func ParseProject(root string, reporter *report.Reporter) []PackageInput {
	l := &loader{
		root:     root,
		reporter: reporter,
		nodes:    make(map[string]*sourcePackage),
	}
	l.loadPackage("")
	inputs := make([]PackageInput, 0, len(l.order))
	for _, node := range l.order {
		inputs = append(inputs, PackageInput{Path: node.path, File: node.file})
	}
	return inputs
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
		if ref.pkgPath == "" || seen[ref.pkgPath] {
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
				l.reporter.Report(report.NewError(
					ref.pos, report.DependencyCycle,
					"package dependency cycle involving `%s`", ref.pkgPath,
				).WithHelp("remove one of the `use` edges so package dependencies form a DAG"))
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
		l.reporter.Report(report.NewError(
			src.Position(0, 0), report.UnknownPath,
			"cannot read package directory `%s`", dir,
		).WithHelp("check that the package directory exists and is readable"))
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
			src := reader.New(full, nil)
			l.reporter.Report(report.NewError(
				src.Position(0, 0), report.UnknownPath,
				"cannot read source file `%s`", full,
			).WithHelp("check that the file exists and is readable"))
			continue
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
	addSegments := func(segments []token.Token) {
		parts := make([]string, len(segments))
		for i, seg := range segments {
			parts[i] = seg.Text
		}
		pos := reader.Mix(segments[0].Pos, segments[len(segments)-1].Pos)
		refs = append(refs, pathRef{pkgPath: strings.Join(parts, "/"), pos: pos})
	}
	ast.Walk(file, ast.Visitor{
		Decl: func(decl ast.Decl) {
			switch d := decl.(type) {
			case *ast.UseDecl:
				addSegments(d.Path)
			case *ast.ImplDecl:
				if d.Trait != nil {
					addPath(d.Trait.Segments)
				}
			case *ast.TraitDecl:
				for _, bound := range d.Supertraits {
					addPath(bound.Segments)
				}
				for _, item := range d.Items {
					if assoc, ok := item.(*ast.TraitAssocType); ok {
						for _, bound := range assoc.Bounds {
							addPath(bound.Segments)
						}
					}
				}
			}
		},
		Expr: func(expr ast.Expr) {
			switch e := expr.(type) {
			case *ast.PathExpr:
				addPath(e.Path)
			case *ast.StructLit:
				addPath(e.Path)
			}
		},
		TypeExpr: func(t ast.TypeExpr) {
			if path, ok := t.(*ast.TypePath); ok {
				addPath(path.Segments)
			}
		},
	})
	return refs
}
