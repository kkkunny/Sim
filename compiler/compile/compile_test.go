package compile_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/util"
)

func TestCompileExecutable(t *testing.T) {
	if _, err := util.LookupLinker(); err != nil {
		t.Skip(err)
	}

	dir := t.TempDir()
	output := filepath.Join(dir, "main.out")
	pkg := &hir.Package{Functions: []*hir.Function{{Name: "main", Body: &hir.Block{}}}}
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
