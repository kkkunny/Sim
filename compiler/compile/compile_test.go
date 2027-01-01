package compile_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kkkunny/Sim/compiler/abi"
	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lir"
	"github.com/kkkunny/go-llvm/target"
)

func compileSource(t *testing.T, source string) *lir.Program {
	t.Helper()
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("test.sim", []byte(source))
	if program == nil {
		t.Fatalf("frontend diagnostics: %+v", session.Reporter().Diagnostics())
	}
	lirProgram, err := session.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	return lirProgram
}

func TestCompileOptNoneLoopScratchStress(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	program := compileSource(t, `type E enum { A, B: i32 }
fn main() {
    let mut i: usize = 0
    let mut ok: bool = true
    for i < 2000 {
        let e = E::B(7)
        let same: bool = "aa" == "aa"
        let eok: bool = match e {
            E::A => false,
            E::B(n) => n == 7,
        }
        ok = ok && same && eok
        i = i + 1
    }
    if !ok {
        let bad: i32 = 1 / 0
        bad;
    }
    {}
}`)
	output := filepath.Join(t.TempDir(), "stress.out")
	opts := config.Options{Target: config.Target{OptLevel: config.OptNone}}
	if err := compile.Compile(program, output, opts); err != nil {
		t.Fatalf("Compile(-O0): %v", err)
	}
	if err := exec.Command(output).Run(); err != nil {
		t.Fatalf("run -O0 output: %v", err)
	}
}

func TestCompileExplicitHostTriple(t *testing.T) {
	if _, err := compile.LookupLinker(); err != nil {
		t.Skip(err)
	}
	native := target.NormalizeTriple(target.DefaultTriple())
	if native == "" {
		t.Skip("host default triple unavailable")
	}
	if _, err := abi.ForTriple(native); err != nil {
		t.Skipf("host triple %q is outside supported ABI policy: %v", native, err)
	}
	output := filepath.Join(t.TempDir(), "explicit.out")
	program := compileSource(t, `fn main() { let _ = 1 as i32; {} }`)
	opts := config.Options{Target: config.Target{Triple: native}}
	if err := compile.Compile(program, output, opts); err != nil {
		t.Fatalf("Compile(explicit host triple %q): %v", native, err)
	}
	if err := exec.Command(output).Run(); err != nil {
		t.Fatalf("run explicit triple output: %v", err)
	}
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
