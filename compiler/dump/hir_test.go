package dump_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/hir"
)

const dumpHIRSource = `type Point struct { x: i32, y: i32 }
type Color enum { Red, Green, Blue: i32 }
type Alias = Point
trait Named {
    fn name(self: &Self) -> i32
}
impl Named for Point {
    fn name(self: &Self) -> i32 { return self.x }
}
@import(c_ext)
let EXT: i32
let mut COUNTER: i32 = 3
const LIMIT: i32 = 4
fn main() {
    let p: Point = Point { x: LIMIT, y: 2 }
    let n: i32 = p.name()
    let choice: Color = Color::Blue(7)
    match choice {
        Color::Red => { COUNTER = 1 },
        Color::Green => { COUNTER = 2 },
        Color::Blue(v) => { COUNTER = v },
    }
    let mut i: i32 = 0
    for i < 3 {
        i = i + 1
        if i == 2 {
            continue
        }
        match (n, i) {
            (0, _) => { break },
            (x, 2) => { COUNTER = x + i },
            (x, _) => { if x > 0 { COUNTER = x } else { return } },
        }
    }
    let s: str = "hi"
    let ok: bool = match s {
        "hi" => true,
        _ => false,
    }
    match ok {
        true => { COUNTER = COUNTER + 1 },
        false => {},
    }
    let _ = n
}
`

const dumpHIRGoldenWant = `type Point struct { x: i32, y: i32 }
type Color enum { Red, Green, Blue: i32 }
type Alias = Point
trait Named { fn name(self: &Self) -> i32 }
impl Named for Point { fn name(self: &Point) -> i32 {
    return self.x
} }
const LIMIT: i32 = {Kind:1 Int:4 Bool:false Float:0 Str: Elems:[] VariantIndex:0 Type:<nil>}
let EXT: i32 @import(c_ext)
let mut COUNTER: i32 = {Kind:1 Int:3 Bool:false Float:0 Str: Elems:[] VariantIndex:0 Type:<nil>}
fn main() -> unit {
    let p: Point = Point { x: LIMIT, y: 2 } @eval[0,1]
    let n: i32 = $method$0(&p)
    let choice: Color = Color::Blue(7)
    match choice { Color::Red => {
        COUNTER = 1
    }, Color::Green => {
        COUNTER = 2
    }, Color::Blue(v) => {
        COUNTER = v
    } }
    let mut i: i32 = 0
    for (i < 3) {
        i = (i + 1)
        if (i == 2) {
        continue
    }
        match (n, i) { (0, _) => {
        break
    }, (x, 2) => {
        COUNTER = (x + i)
    }, (x, _) => {
        if (x > 0) {
        COUNTER = x
    } else {
        return
    }
    } }
    }
    let s: str = "hi"
    let ok: bool = match s { "hi" => true, _ => false }
    match ok { true => {
        COUNTER = (COUNTER + 1)
    }, false => {
    } }
    let _ = n
}`

// userOnlyProgram keeps the main package so the golden dump does not depend on
// the embedded standard library prelude.
func userOnlyProgram(program *hir.Program) *hir.Program {
	filtered := &hir.Program{Main: program.Main, Types: program.Types, Symbols: program.Symbols}
	for _, pkg := range program.Packages {
		if pkg.Path == "" {
			filtered.Packages = append(filtered.Packages, pkg)
		}
	}
	return filtered
}

func TestDumpHIRGolden(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("main.sim", []byte(dumpHIRSource))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.HIR(&got, userOnlyProgram(program)); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	if got.String() != dumpHIRGoldenWant {
		t.Fatalf("HIR dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), dumpHIRGoldenWant)
	}
	for _, want := range []string{
		"type Point struct", "type Color enum", "type Alias = Point",
		"trait Named", "impl Named for Point", "const LIMIT", "let EXT: i32 @import(c_ext)",
		"let mut COUNTER", "match choice { Color::Red", "match (n, i) { (0, _)",
		"Color::Blue(v)", "for (i < 3)", "continue", "break", "return", "let _ = n",
		"fn main() -> unit {",
	} {
		if !strings.Contains(got.String(), want) {
			t.Errorf("HIR dump output missing %q", want)
		}
	}
	if strings.Contains(got.String(), "// package std/prelude") {
		t.Errorf("HIR dump golden should not include the embedded prelude:\n%s", got.String())
	}
}

func TestDumpHIRPackageHeader(t *testing.T) {
	program := &hir.Program{Packages: []*hir.Package{{Path: "demo"}}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	if got.String() != "// package demo\n" {
		t.Fatalf("HIR package header = %q, want %q", got.String(), "// package demo\n")
	}
}

func TestDumpHIRMultiPackageSeparators(t *testing.T) {
	program := &hir.Program{Packages: []*hir.Package{
		{Path: "", Types: []*hir.TypeDecl{{Name: "MainOnly"}}},
		{Path: "dep", Types: []*hir.TypeDecl{{Name: "DepOnly"}}},
	}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	want := "type MainOnly\n\n// package dep\ntype DepOnly\n"
	if got.String() != want {
		t.Fatalf("HIR multi-package dump = %q, want %q", got.String(), want)
	}
}

func TestDumpHIRNilProgram(t *testing.T) {
	var got bytes.Buffer
	if err := dump.HIR(&got, nil); err != nil {
		t.Fatalf("dump.HIR(nil): %v", err)
	}
	if got.Len() != 0 {
		t.Fatalf("nil program dump = %q, want empty", got.String())
	}
}

func TestDumpHIRReturnsWriterError(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("main.sim", []byte(dumpHIRSource))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	if err := dump.HIR(failingWriter{}, program); err == nil {
		t.Fatal("dump.HIR should return writer errors")
	}
	if err := dump.HIR(failingWriter{}, nil); err != nil {
		t.Fatalf("dump.HIR(nil) should not write or fail: %v", err)
	}
}
