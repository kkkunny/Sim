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

func TestCompileCLinkOpaqueHandle(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `@opaque
type Handle

@import(c_make_handle)
fn make_handle() -> Handle

@import(c_read_handle)
fn read_handle(h: Handle) -> i32

@import(c_roundtrip_handle)
fn roundtrip_handle(h: Handle) -> Handle

@import(c_call_export_read)
fn call_export_read() -> i32

@export(c_export_read)
fn export_read(h: Handle) -> i32 {
    return read_handle(h)
}

@repr(c)
type Holder struct {
    pub handle: Handle,
    pub n: i32,
}

impl Copy for Holder {}

@import(c_check_holder)
fn check_holder(h: Holder) -> i32

fn main() {
    let h: Handle = make_handle()
    let r1: i32 = read_handle(h)
    let r2: i32 = read_handle(roundtrip_handle(h))
    let r3: i32 = read_handle(h)
    let r4: i32 = call_export_read()
    let holder = Holder { handle: make_handle(), n: 7 }
    let r5: i32 = check_holder(holder)
    if r1 == 42 && r2 == 42 && r3 == 42 && r4 == 42 && r5 == 1 {
    } else {
        let boom: i32 = 1 / 0
        boom;
        {}
    }
    r1; r2; r3; r4; r5;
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
	cPath := filepath.Join(dir, "opaque.c")
	cSource := `struct Opaque { int value; };
static struct Opaque obj = {42};
void* c_make_handle(void) { return &obj; }
int c_read_handle(void* h) { return ((struct Opaque*)h)->value; }
void* c_roundtrip_handle(void* h) { return h; }
extern int c_export_read(void*);
int c_call_export_read(void) { return c_export_read(&obj); }
struct Holder { void* handle; int n; };
int c_check_holder(struct Holder h) { return ((struct Opaque*)h.handle)->value == 42 && h.n == 7; }
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "opaque.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "opaque.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link opaque executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run opaque executable: %v\n%s", err, out)
	}
}
