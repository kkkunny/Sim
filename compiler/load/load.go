package load

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/stdlib"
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
	file  *ast.File
	state packageState
}

type pathRef struct {
	pkgPath   string
	fallbacks []string
	pos       reader.Position
}

// Options 描述包加载时的目录配置：项目根、标准库根与自动导入的 prelude 路径相互独立。
type Options struct {
	ProjectRoot string
	StdRoot     string
	Prelude     []string
}

type loader struct {
	root     string
	stdFS    fs.FS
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
	return ParseProjectWithOptions(Options{ProjectRoot: root}, reporter)
}

// ParseProjectWithOptions 按显式目录配置解析项目与标准库包，按依赖优先顺序返回。
// 标准库包根目录与项目根解耦：StdRoot 为空时使用内嵌标准库，项目根下同名 std 包仅作回退。
func ParseProjectWithOptions(opts Options, reporter *report.Reporter) []PackageInput {
	l := newLoader(opts, reporter)
	for _, prelude := range effectivePrelude(opts.Prelude) {
		l.loadPackage(prelude)
	}
	l.loadPackage("")
	return l.inputs()
}

// ParseSource 将单个内存源文件（作为主包）与它引用的标准库包一起加载为待分析输入。
func ParseSource(file *ast.File, opts Options, reporter *report.Reporter) []PackageInput {
	l := newLoader(opts, reporter)
	for _, prelude := range effectivePrelude(opts.Prelude) {
		l.loadPackage(prelude)
	}
	mainNode := &sourcePackage{path: "", file: file, state: pkgLoading}
	l.nodes[""] = mainNode
	l.loadDependencies(mainNode)
	mainNode.state = pkgLoaded
	l.order = append(l.order, mainNode)
	return l.inputs()
}

func effectivePrelude(prelude []string) []string {
	if len(prelude) == 0 {
		return config.DefaultPreludePaths()
	}
	return prelude
}

func newLoader(opts Options, reporter *report.Reporter) *loader {
	var stdFS fs.FS
	if opts.StdRoot != "" {
		stdFS = os.DirFS(opts.StdRoot)
	} else {
		stdFS = stdlib.FS()
	}
	return &loader{
		root:     opts.ProjectRoot,
		stdFS:    stdFS,
		reporter: reporter,
		nodes:    make(map[string]*sourcePackage),
	}
}

func (l *loader) inputs() []PackageInput {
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
	node := &sourcePackage{path: pkgPath, state: pkgLoading}
	l.nodes[pkgPath] = node
	node.file = l.parsePackage(pkgPath)
	l.loadDependencies(node)
	node.state = pkgLoaded
	l.order = append(l.order, node)
	return node
}

func (l *loader) loadDependencies(node *sourcePackage) {
	refs := collectReferencedPackages(node.file)
	seen := make(map[string]bool)
	for _, ref := range refs {
		for _, pkgPath := range l.resolvePackagePaths(ref) {
			if pkgPath == "" || seen[pkgPath] {
				continue
			}
			seen[pkgPath] = true
			if dep, exists := l.nodes[pkgPath]; exists {
				if dep.state == pkgLoading {
					l.reporter.Report(report.NewError(
						ref.pos, report.DependencyCycle,
						"package dependency cycle involving `%s`", pkgPath,
					).WithHelp("remove one of the `use` edges so package dependencies form a DAG"))
				}
				continue
			}
			l.loadPackage(pkgPath)
		}
	}
}

// resolvePackagePaths 采用最长的已存在包前缀；当较长前缀与较短的 enum 路径前缀
// 都可能是分析器使用的包时（例如 `pkg::Type::item` 可能解析为包 `pkg/Type` 的
// 顶层项，也可能解析为包 `pkg` 的 enum 类型 `Type` 的变体），同时返回两个候选。
// 较短的候选只有在能够完整解析为合法包时才与较长前缀一并加载，避免把无关的
// 损坏目录当作依赖。
func (l *loader) resolvePackagePaths(ref pathRef) []string {
	var result []string
	add := func(pkgPath string) {
		if pkgPath == "" {
			return
		}
		for _, existing := range result {
			if existing == pkgPath {
				return
			}
		}
		result = append(result, pkgPath)
	}
	hasPrimary := false
	if ref.pkgPath != "" && l.hasPackage(ref.pkgPath) {
		add(ref.pkgPath)
		hasPrimary = true
	}
	for _, candidate := range ref.fallbacks {
		if candidate == "" || !l.hasPackage(candidate) {
			continue
		}
		if hasPrimary {
			if prelude.IsStdSubpackage(ref.pkgPath) {
				continue
			}
			if !l.packageProbeValid(candidate) {
				continue
			}
		}
		add(candidate)
	}
	return result
}

func (l *loader) packageProbeValid(pkgPath string) bool {
	if prelude.IsStdSubpackage(pkgPath) {
		return true
	}
	savedReporter := l.reporter
	probeReporter := report.NewReporter()
	l.reporter = probeReporter
	file := l.parsePackage(pkgPath)
	l.reporter = savedReporter
	return file != nil && len(probeReporter.Diagnostics()) == 0
}

func (l *loader) hasPackage(pkgPath string) bool {
	if prelude.IsStdSubpackage(pkgPath) {
		if data, ok := l.readStdPackage(pkgPath); ok && len(data) > 0 {
			return true
		}
	}
	dir := l.root
	if pkgPath != "" {
		dir = filepath.Join(l.root, filepath.FromSlash(pkgPath))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return true
		}
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), config.SourceCodeFileExtName) {
			return true
		}
	}
	return false
}

func (l *loader) readStdPackage(pkgPath string) (map[string][]byte, bool) {
	rel, ok := prelude.StdSubpackagePath(pkgPath)
	if !ok {
		return nil, false
	}
	if rel == "" {
		rel = "."
	}
	entries, err := fs.ReadDir(l.stdFS, rel)
	if err != nil {
		return nil, false
	}
	data := make(map[string][]byte)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), config.SourceCodeFileExtName) {
			continue
		}
		content, err := fs.ReadFile(l.stdFS, path.Join(rel, entry.Name()))
		if err != nil {
			continue
		}
		data[entry.Name()] = content
	}
	return data, true
}

func (l *loader) parsePackage(pkgPath string) *ast.File {
	if prelude.IsStdPath(pkgPath) {
		if data, ok := l.readStdPackage(pkgPath); ok && len(data) > 0 {
			rel, _ := prelude.StdSubpackagePath(pkgPath)
			return l.parseFiles(pkgPath, prelude.PackagePath+"/"+rel, data, false)
		}
	}
	dir := l.root
	if pkgPath != "" {
		dir = filepath.Join(l.root, filepath.FromSlash(pkgPath))
	}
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
	data := make(map[string][]byte, len(names))
	for _, name := range names {
		full := filepath.Join(dir, name)
		content, err := os.ReadFile(full)
		if err != nil {
			src := reader.New(full, nil)
			l.reporter.Report(report.NewError(
				src.Position(0, 0), report.UnknownPath,
				"cannot read source file `%s`", full,
			).WithHelp("check that the file exists and is readable"))
			continue
		}
		data[name] = content
	}
	return l.parseFiles(dir, dir, data, true)
}

func (l *loader) parseFiles(displayDir, sourcePrefix string, data map[string][]byte, osPath bool) *ast.File {
	names := make([]string, 0, len(data))
	for name := range data {
		names = append(names, name)
	}
	sort.Strings(names)
	merged := &ast.File{}
	for _, name := range names {
		var virtual string
		if osPath {
			virtual = filepath.Join(sourcePrefix, name)
		} else {
			virtual = path.Join(sourcePrefix, name)
			if sourcePrefix == "" || sourcePrefix == "." {
				virtual = name
			}
		}
		src := reader.New(virtual, data[name])
		parsed := parse.New(lex.New(src, l.reporter), l.reporter).Parse()
		merged.Decls = append(merged.Decls, parsed.Decls...)
		merged.EOF = parsed.EOF
	}
	if merged.EOF.Pos.Source == nil {
		var emptyPath string
		if osPath {
			emptyPath = filepath.Join(displayDir, "<empty>")
		} else {
			emptyPath = path.Join(filepath.ToSlash(displayDir), "<empty>")
		}
		src := reader.New(emptyPath, nil)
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
			if use, ok := decl.(*ast.UseDecl); ok {
				addSegments(use.Path)
			}
		},
		TraitRef: func(ref *ast.TraitRef) {
			addPath(ref.Segments)
		},
		Expr: func(expr ast.Expr) {
			switch e := expr.(type) {
			case *ast.PathExpr:
				if len(e.Path) >= 3 {
					// 完整路径可能是 `pkg::...::func`，也可能以 enum 值/关联项
					// `pkg::...::Type::item` 结尾；按最长到最短顺序解析候选包路径。
					parts := make([]string, len(e.Path)-1)
					for i := range parts {
						parts[i] = e.Path[i].Text
					}
					fallbackParts := make([]string, len(e.Path)-2)
					for i := range fallbackParts {
						fallbackParts[i] = e.Path[i].Text
					}
					refs = append(refs, pathRef{
						pkgPath:   strings.Join(parts, "/"),
						fallbacks: []string{strings.Join(fallbackParts, "/")},
						pos:       reader.Mix(e.Path[0].Pos, e.Path[len(e.Path)-1].Pos),
					})
					return
				}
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
		Pattern: func(p ast.Pattern) {
			if variant, ok := p.(*ast.VariantPattern); ok && len(variant.Path) >= 3 {
				addSegments(variant.Path[:len(variant.Path)-2])
			}
		},
	})
	return refs
}
