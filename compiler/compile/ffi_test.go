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

func TestCompileCLinkScalarAndFunctionPointerABI(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `@import(c_call_export)
fn c_call_export() -> i32

@import(c_call_cb)
fn c_call_cb(f: (i32, i32) -> i32, a: i32, b: i32) -> i32

@import(c_call_apply)
fn c_call_apply(a: i32, b: i32) -> i32

@import(c_take_bool)
fn c_take_bool(b: bool) -> i32

@import(c_return_bool)
fn c_return_bool(x: i32) -> bool

@import(c_double)
fn c_double(x: f64) -> f64

@import(c_noop)
fn c_noop() -> unit

@export(sim_add)
fn add(a: i32, b: i32) -> i32 {
    return a + b
}

@export(sim_apply)
fn apply(f: (i32, i32) -> i32, a: i32, b: i32) -> i32 {
    return f(a, b)
}

fn main() {
    let a: i32 = c_call_export()
    let b: i32 = c_call_cb(add, 4, 5)
    let c: i32 = c_call_apply(6, 7)
    let d: i32 = c_take_bool(true)
    let e: bool = c_return_bool(3)
    let f: f64 = c_double(2.5)
    c_noop()
    if a == 5 && b == 9 && c == 13 && d == 1 && e && f == 4.0 {
    } else {
        let boom: i32 = 1 / 0
        boom;
        {}
    }
    a; b; c; d; e; f;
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
	cPath := filepath.Join(dir, "helper.c")
	cSource := `extern int sim_add(int, int);
extern int sim_apply(int (*)(int, int), int, int);
int c_add(int a, int b) { return a + b; }
int c_call_export(void) { return sim_add(2, 3); }
int c_call_cb(int (*cb)(int, int), int a, int b) { return cb(a, b); }
int c_call_apply(int a, int b) { return sim_apply(c_add, a, b); }
int c_take_bool(_Bool b) { return b ? 1 : 0; }
_Bool c_return_bool(int x) { return x != 0; }
double c_double(double x) { return x + 1.5; }
void c_noop(void) {}
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "helper.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "abi.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link ABI executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run ABI executable: %v\n%s", err, out)
	}
}
