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

func TestCompileCLinkReprCStructLayout(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `@repr(c)
type Point struct {
    pub x: i32,
    pub y: i32,
    pub d: f64,
    pub flag: bool,
}

impl Copy for Point {}

@repr(c)
type Nested struct {
    pub p: Point,
    pub s: i16,
}

impl Copy for Nested {}

@import(c_check_point)
fn check_point(p: Point) -> i32

@import(c_make_point)
fn make_point(x: i32, y: i32) -> Point

@import(c_check_nested)
fn check_nested(n: Nested) -> i32

@import(c_make_nested)
fn make_nested() -> Nested

@import(c_call_export_point)
fn call_export_point() -> i32

@export(c_export_point)
fn export_point(p: Point) -> i32 {
    if p.x == 7 && p.y == 8 && p.d == 9.5 && p.flag {
        return 1
    }
    return 0
}

fn main() {
    let p = Point { x: 1, y: 2, d: 3.5, flag: true }
    let r1: i32 = check_point(p)
    let q: Point = make_point(3, 4)
    let r2: i32 = q.x + q.y
    let f: f64 = q.d
    let fl: bool = q.flag
    let n = Nested { p: p, s: 5 }
    let r3: i32 = check_nested(n)
    let m: Nested = make_nested()
    let r4: i32 = m.p.x + m.s as i32
    let r5: i32 = call_export_point()
    if r1 == 1 && r2 == 7 && f == 4.25 && fl && r3 == 1 && r4 == 10 && r5 == 1 {
    } else {
        let boom: i32 = 1 / 0
        boom;
        {}
    }
    r1; r2; f; fl; r3; r4; r5;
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
	cPath := filepath.Join(dir, "reprc.c")
	cSource := `struct Point { int x; int y; double d; _Bool flag; };
struct Nested { struct Point p; short s; };
extern int c_export_point(struct Point p);
int c_check_point(struct Point p) { return p.x == 1 && p.y == 2 && p.d == 3.5 && p.flag; }
struct Point c_make_point(int x, int y) { struct Point p = {x, y, 4.25, 1}; return p; }
int c_check_nested(struct Nested n) { return n.p.x == 1 && n.p.y == 2 && n.p.d == 3.5 && n.p.flag && n.s == 5; }
struct Nested c_make_nested(void) { struct Nested n = {{7, 8, 9.5, 1}, 3}; return n; }
int c_call_export_point(void) { struct Point p = {7, 8, 9.5, 1}; return c_export_point(p); }
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "reprc.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "reprc.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link repr(c) executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run repr(c) executable: %v\n%s", err, out)
	}
}

func TestCompileCLinkReprCSmallStructABI(t *testing.T) {
	linker, err := compile.LookupLinker()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	program := compileSource(t, `@repr(c)
type Pair struct {
    pub a: i32,
    pub b: i32,
}

@repr(c)
type Floats struct {
    pub a: f32,
    pub b: f32,
}

@repr(c)
type Mixed struct {
    pub a: i32,
    pub d: f64,
}

@repr(c)
type Small struct {
    pub c: u8,
}

impl Copy for Pair {}
impl Copy for Floats {}
impl Copy for Mixed {}
impl Copy for Small {}

@import(c_roundtrip_pair)
fn roundtrip_pair(p: Pair) -> Pair

@import(c_roundtrip_floats)
fn roundtrip_floats(f: Floats) -> Floats

@import(c_roundtrip_mixed)
fn roundtrip_mixed(m: Mixed) -> Mixed

@import(c_check_pair)
fn check_pair(p: Pair) -> i32

@import(c_check_floats)
fn check_floats(f: Floats) -> i32

@import(c_check_mixed)
fn check_mixed(m: Mixed) -> i32

@export(sim_make_pair)
fn make_pair(a: i32, b: i32) -> Pair {
    return Pair { a: a, b: b }
}

@export(sim_mixed_sum)
fn mixed_sum(m: Mixed) -> f64 {
    return m.a as f64 + m.d
}

@export(sim_small_value)
fn small_value(s: Small) -> i32 {
    return s.c as i32
}

@import(c_call_sim_make_pair)
fn call_sim_make_pair() -> i32

@import(c_call_sim_mixed_sum)
fn call_sim_mixed_sum() -> i32

@import(c_call_pair_cb)
fn call_pair_cb(cb: (Pair) -> Pair, p: Pair) -> Pair

@import(c_call_apply_pair)
fn call_apply_pair() -> i32

fn local_inc_pair(p: Pair) -> Pair {
    return Pair { a: p.a + 4, b: p.b + 5 }
}

@export(sim_inc_pair)
fn inc_pair(p: Pair) -> Pair {
    return Pair { a: p.a + 2, b: p.b + 3 }
}

@export(sim_apply_pair)
fn apply_pair(cb: (Pair) -> Pair, p: Pair) -> Pair {
    return cb(p)
}

fn main() {
    let p = roundtrip_pair(Pair { a: 1, b: 2 })
    let f = roundtrip_floats(Floats { a: 1.5, b: 2.5 })
    let m = roundtrip_mixed(Mixed { a: 4, d: 6.0 })
    let r1: i32 = check_pair(p)
    let r2: i32 = check_floats(f)
    let r3: i32 = check_mixed(m)
    let r4: i32 = call_sim_make_pair()
    let r5: i32 = call_sim_mixed_sum()
    let r6: i32 = small_value(Small { c: 7 })
    let cb1 = call_pair_cb(inc_pair, Pair { a: 1, b: 2 })
    let cb2 = call_pair_cb(local_inc_pair, Pair { a: 1, b: 2 })
    let r7: i32 = call_apply_pair()
    if r1 == 1 && r2 == 1 && r3 == 1 && r4 == 1 && r5 == 1 && r6 == 7 && cb1.a == 3 && cb1.b == 5 && cb2.a == 5 && cb2.b == 7 && r7 == 1 {
    } else {
        let boom: i32 = 1 / 0
        boom;
        {}
    }
    r1; r2; r3; r4; r5; r6; r7; cb1; cb2;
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
	cPath := filepath.Join(dir, "small.c")
	cSource := `struct Pair { int a; int b; };
struct Floats { float a; float b; };
struct Mixed { int a; double d; };
struct Small { unsigned char c; };
extern struct Pair sim_make_pair(int, int);
extern double sim_mixed_sum(struct Mixed);
extern int sim_small_value(struct Small);
struct Pair c_roundtrip_pair(struct Pair p) { p.a += 10; p.b += 20; return p; }
struct Floats c_roundtrip_floats(struct Floats f) { f.a += 1.0f; f.b += 2.0f; return f; }
struct Mixed c_roundtrip_mixed(struct Mixed m) { m.a += 1; m.d += 0.5; return m; }
int c_check_pair(struct Pair p) { return p.a == 11 && p.b == 22; }
int c_check_floats(struct Floats f) { return f.a == 2.5f && f.b == 4.5f; }
int c_check_mixed(struct Mixed m) { return m.a == 5 && m.d == 6.5; }
int c_call_sim_make_pair(void) { struct Pair p = sim_make_pair(3, 4); return p.a == 3 && p.b == 4; }
int c_call_sim_mixed_sum(void) { struct Mixed m = {2, 3.5}; return sim_mixed_sum(m) == 5.5; }
extern struct Pair sim_inc_pair(struct Pair);
extern struct Pair sim_apply_pair(struct Pair (*)(struct Pair), struct Pair);
struct Pair c_call_pair_cb(struct Pair (*cb)(struct Pair), struct Pair p) { return cb(p); }
struct Pair c_inc_pair(struct Pair p) { p.a += 2; p.b += 3; return p; }
int c_call_apply_pair(void) { struct Pair p = sim_apply_pair(c_inc_pair, (struct Pair){1, 2}); return p.a == 3 && p.b == 5; }
`
	if err := os.WriteFile(cPath, []byte(cSource), 0o644); err != nil {
		t.Fatalf("write C helper: %v", err)
	}
	cObj := filepath.Join(dir, "small.o")
	if out, err := exec.Command(linker, "-c", cPath, "-o", cObj).CombinedOutput(); err != nil {
		t.Fatalf("compile C helper: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "small.out")
	if out, err := exec.Command(linker, simObj, cObj, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("link small repr(c) executable: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("run small repr(c) executable: %v\n%s", err, out)
	}
}
