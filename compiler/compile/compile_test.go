package compile_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/hir"
)

func compileSource(t *testing.T, source string) *hir.Program {
	t.Helper()
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte(source))
	if program == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	return program
}

func TestCompileExecutable(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}

	dir := t.TempDir()
	output := filepath.Join(dir, "main.out")
	program := compileSource(t, `fn main() {
    let x: i8 = 127
    let mut y: u64 = 18446744073709551615
    let mut flag: bool
    y = 0
    flag = true
    x; y; flag;

{}}`)
	if err := compile.Compile(program, output, config.Options{}); err != nil {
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
