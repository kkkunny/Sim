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

// LoadProject 加载 dir 包目录下的全部 .sim 文件并分析（当前先覆盖单包项目）。
func LoadProject(dir string, reporter *report.Reporter) (*hir.Package, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read package directory %s: %w", dir, err)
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
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		full := filepath.Join(dir, name)
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("read source %s: %w", full, err)
		}
		src := reader.New(full, data)
		parsed := parse.New(lex.New(src, reporter), reporter).Parse()
		if reporter.HasErrors() {
			return nil, nil
		}
		files = append(files, parsed)
	}
	merged := &ast.File{}
	for _, f := range files {
		merged.Decls = append(merged.Decls, f.Decls...)
		merged.EOF = f.EOF
	}
	if merged.EOF.Pos.Source == nil && len(files) == 0 {
		src := reader.New(filepath.Join(dir, "<empty>"), nil)
		merged.EOF = token.Token{Kind: token.Eof, Pos: src.Position(0, 0)}
	}
	pkg := analyze.New(reporter).Analyze(merged)
	return pkg, nil
}
