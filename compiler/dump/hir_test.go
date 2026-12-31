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

const dumpHIRSource = `fn main() {
    let x: i32 = 1
    x;
    {}
}
`

const dumpHIRGoldenWant = `fn main() {
    let x: i32 = 1
    x
    {
    }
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
	for _, want := range []string{"fn main()", "let x: i32 = 1"} {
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
