package compile_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kkkunny/go-llvm"

	"github.com/kkkunny/Sim/compiler/compile"
	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/lower"
)

func TestCompileCLinkReprCStructWholeArgSpill(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `@repr(c)
type P struct {
    pub a: i64,
    pub b: i64,
}

impl Copy for P {}

@import(c_check_pressure)
fn check_pressure(x0: i64, x1: i64, x2: i64, x3: i64, x4: i64, p: P) -> i64

@import(c_call_export_pressure)
fn call_export_pressure() -> i64

@import(c_call_pressure_cb)
fn call_pressure_cb(cb: (i64, i64, i64, i64, i64, P) -> i64) -> i64

@export(sim_export_pressure)
fn export_pressure(x0: i64, x1: i64, x2: i64, x3: i64, x4: i64, p: P) -> i64 {
    return x0 + x1 * 2 + x2 * 3 + x3 * 4 + x4 * 5 + p.a * 10 + p.b * 100
}

fn local_pressure(x0: i64, x1: i64, x2: i64, x3: i64, x4: i64, p: P) -> i64 {
    return x0 + x1 * 2 + x2 * 3 + x3 * 4 + x4 * 5 + p.a * 10 + p.b * 100
}

fn check(ok: bool) {
    if ok {
    } else {
        let bad: i32 = 1 / 0
        bad;
        {}
    }
}

fn main() {
    let p = P { a: 6, b: 7 }
    let r1: i64 = check_pressure(1, 2, 3, 4, 5, p)
    let r2: i64 = call_export_pressure()
    let r3: i64 = call_pressure_cb(local_pressure)
    check(r1 == 815 && r2 == 815 && r3 == 815)
    {}
}`)
	backend, err := compile.NewBackend(config.Options{})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	defer backend.Close()
	ctx := llvm.NewContext()
	defer ctx.Close()
	lirProgram, err := lower.Lower(program)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	module, err := backend.Generate(ctx, lirProgram)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	defer module.Close()
	simObj := filepath.Join(dir, "sim.o")
	if err := backend.EmitObject(ctx, module, simObj); err != nil {
		t.Fatalf("EmitObject: %v", err)
	}
	cPath := filepath.Join(dir, "pressure.c")
	cSource := `struct P { long a; long b; };
extern long sim_export_pressure(long, long, long, long, long, struct P);
long c_check_pressure(long x0, long x1, long x2, long x3, long x4, struct P p) {
    return x0 + x1 * 2 + x2 * 3 + x3 * 4 + x4 * 5 + p.a * 10 + p.b * 100;
}
long c_call_export_pressure(void) {
    struct P p = {6, 7};
    return sim_export_pressure(1, 2, 3, 4, 5, p);
}
long c_call_pressure_cb(long (*cb)(long, long, long, long, long, struct P)) {
    struct P p = {6, 7};
    return cb(1, 2, 3, 4, 5, p);
}
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "pressure.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "pressure.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link pressure executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run pressure executable: %v\n%s", err, out)
	}
}
