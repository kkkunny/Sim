package dump_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
)

const dumpHIRSource = `fn main() {
    let x: i32 = 1
    x;
    {}
}
`

const dumpHIRGoldenWant = `// package std/prelude
type File
trait Clone { fn clone(self: &Self) -> Self }
trait Show { fn show(self: &Self) -> str }
trait Debug { fn debug(self: &Self) -> str }
trait Iterator { fn next(self: &mut Self) -> Option<Self::Item> type Item }
trait IntoIterator { fn into_iter(self: Self) -> Self::Iter type Iter }
let STDERR: File @import(stderr)
fn __panic_write(s: str, nmemb: usize, stream: File) {
}
fn __panic_abort() {
}
fn panic(msg: str) {
    let _ = __panic_write(msg, 1, STDERR)
    let _ = __panic_write("\n", 1, STDERR)
    __panic_abort()
}
fn main() {
    let x: i32 = 1
    x
    {
    }
}`

func TestDumpHIRGolden(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("main.sim", []byte(dumpHIRSource))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	if got.String() != dumpHIRGoldenWant {
		t.Fatalf("HIR dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), dumpHIRGoldenWant)
	}
	for _, want := range []string{"fn main()", "let x: i32 = 1", "// package std/prelude"} {
		if !strings.Contains(got.String(), want) {
			t.Errorf("HIR dump output missing %q", want)
		}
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
