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

func TestCompileCLinkABIBoundaryRefStrUnit(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `@import(c_read_str)
fn c_read_str(s: str) -> i32

@import(c_inc_ref)
fn c_inc_ref(p: &mut i32) -> i32

@import(c_write_ref)
fn c_write_ref(out: &mut i32) -> unit

@import(c_call_export_ref)
fn c_call_export_ref(p: &mut i32) -> i32

@import(c_call_export_str)
fn c_call_export_str() -> i32

@import(c_call_export_unit)
fn c_call_export_unit() -> i32

@export(c_export_ref)
fn export_ref(p: &mut i32) -> i32 {
    *p = *p + 2
    return *p
}

@export(c_export_take_str)
fn export_take_str(s: str) -> i32 {
    return c_read_str(s)
}

@export(c_export_unit)
fn export_unit() -> unit {
    return;
}

fn main() {
    let r1: i32 = c_read_str("hello")
    let mut x: i32 = 5
    let r2: i32 = c_inc_ref(&mut x)
    c_write_ref(&mut x)
    let r3: i32 = c_call_export_ref(&mut x)
    let r4: i32 = c_call_export_str()
    let r5: i32 = c_call_export_unit()
    if x == 101 && r1 == 1 && r2 == 6 && r3 == 101 && r4 == 1 && r5 == 1 {
    } else {
        let boom: i32 = 1 / 0
        boom;
        {}
    }
    x; r1; r2; r3; r4; r5;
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
	cPath := filepath.Join(dir, "boundary.c")
	cSource := `#include <stddef.h>
extern int c_export_ref(int*);
extern int c_export_take_str(const char*, size_t);
extern void c_export_unit(void);
int c_read_str(const char* s, size_t n) { return s && n == 5 && s[0] == 'h' && s[4] == 'o'; }
int c_inc_ref(int* p) { return ++*p; }
void c_write_ref(int* out) { *out = 99; }
int c_call_export_ref(int* p) { return c_export_ref(p); }
int c_call_export_str(void) { return c_export_take_str("hello", 5); }
int c_call_export_unit(void) { c_export_unit(); return 1; }
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "boundary.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "boundary.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link boundary executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run boundary executable: %v\n%s", err, out)
	}
}
