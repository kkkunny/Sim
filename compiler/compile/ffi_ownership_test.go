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

func TestCompileCLinkABINestedDropCallbackOwnership(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `let mut DROPS: i32 = 0

@repr(c)
type Inner struct {
    pub x: i64,
}

impl Drop for Inner {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}

@repr(c)
type Outer struct {
    pub inner: Inner,
}

@export(sim_apply_outer)
fn apply_outer(cb: (Outer) -> i64, o: Outer) -> i64 {
    return cb(o)
}

@import(c_call_apply_outer)
fn c_call_apply_outer() -> i64

fn check(ok: bool) {
    if ok {
    } else {
        let bad: i32 = 1 / 0
        bad;
        {}
    }
}

fn main() {
    let r: i64 = c_call_apply_outer()
    check(r == 9 && DROPS == 1)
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
	cPath := filepath.Join(dir, "nested.c")
	cSource := `struct Inner { long x; };
struct Outer { struct Inner inner; };
extern long sim_apply_outer(long (*cb)(struct Outer), struct Outer o);
static long c_outer_cb(struct Outer o) { return o.inner.x; }
long c_call_apply_outer(void) {
    struct Outer o = {{9}};
    return sim_apply_outer(c_outer_cb, o);
}
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "nested.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "nested.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link nested executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run nested executable: %v\n%s", err, out)
	}
}

func TestCompileCLinkABIReprCStructDropOwnership(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `let mut DROPS: i32 = 0

@repr(c)
type Payload struct {
    pub x: i64,
}

impl Drop for Payload {
    fn drop(self: &mut Self) {
        DROPS = DROPS + 1
    }
}

@export(c_export_take_payload)
fn export_take_payload(p: Payload) -> i64 {
    return p.x
}

@import(c_import_view_payload)
fn import_view_payload(p: Payload) -> i64

@import(c_call_export_take_payload)
fn c_call_export_take_payload() -> i64

@export(sim_apply_payload)
fn apply_payload(cb: (Payload) -> i64, p: Payload) -> i64 {
    return cb(p)
}

@import(c_call_apply_payload)
fn c_call_apply_payload() -> i64

fn check(ok: bool) {
    if ok {
    } else {
        let bad: i32 = 1 / 0
        bad;
        {}
    }
}

fn main() {
    let r1: i64 = export_take_payload(Payload { x: 1 })
    check(r1 == 1 && DROPS == 1)

    {
        let p = Payload { x: 2 }
        let r2: i64 = export_take_payload(p)
        check(r2 == 2 && DROPS == 2)
    }
    check(DROPS == 2)

    let f: (Payload) -> i64 = export_take_payload
    let r3: i64 = f(Payload { x: 3 })
    check(r3 == 3 && DROPS == 3)

    let r4: i64 = import_view_payload(Payload { x: 4 })
    check(r4 == 4 && DROPS == 4)

    let g: (Payload) -> i64 = import_view_payload
    let r5: i64 = g(Payload { x: 5 })
    check(r5 == 5 && DROPS == 5)

    let r6: i64 = c_call_export_take_payload()
    check(r6 == 6 && DROPS == 6)

    let r7: i64 = c_call_apply_payload()
    check(r7 == 7 && DROPS == 7)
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
	cPath := filepath.Join(dir, "ownership.c")
	cSource := `struct Payload { long x; };
extern long c_export_take_payload(struct Payload);
extern long sim_apply_payload(long (*cb)(struct Payload), struct Payload);
static long c_cb(struct Payload p) { return p.x; }
long c_import_view_payload(struct Payload p) { return p.x; }
long c_call_export_take_payload(void) { struct Payload p = {6}; return c_export_take_payload(p); }
long c_call_apply_payload(void) { struct Payload p = {7}; return sim_apply_payload(c_cb, p); }
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "ownership.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "ownership.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link ownership executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run ownership executable: %v\n%s", err, out)
	}
}
