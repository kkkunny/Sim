package compile_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/util"
)

func compileSource(t *testing.T, source string) *hir.Package {
	t.Helper()
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		t.Fatalf("parse diagnostics: %+v", reporter.Diagnostics())
	}
	pkg := analyze.New(reporter).Analyze(file)
	if reporter.HasErrors() {
		t.Fatalf("analyze diagnostics: %+v", reporter.Diagnostics())
	}
	return pkg
}

func TestCompileExecutable(t *testing.T) {
	if _, err := util.LookupLinker(); err != nil {
		t.Skip(err)
	}

	dir := t.TempDir()
	output := filepath.Join(dir, "main.out")
	pkg := compileSource(t, `fn main() {
    let x: i8 = 127
    let mut y: u64 = 18446744073709551615
    let mut flag: bool
    y = 0
    flag = true
    x; y; flag;

{}}`)
	if err := compile.Compile(pkg, output); err != nil {
		t.Fatalf("Compile: %v", err)
	}

	info, err := os.Stat(output)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("output is not executable: mode %v", info.Mode())
	}
	if err := exec.Command(output).Run(); err != nil {
		t.Fatalf("run output: %v", err)
	}
}
