package dump_test

import (
	"bytes"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
)

const dumpHIRWhereSource = `trait Marker {}
trait NeedsMarker where Self: Marker {
    fn use_marker(self: &Self) where Self: Marker
}
fn main() {}
`

const dumpHIRWhereGoldenWant = `trait Marker { }
trait NeedsMarker where Self: Marker { fn use_marker(self: &Self) -> unit where Self: Marker }
fn main() -> unit {
}`

func TestDumpHIRGoldenTraitAndMethodWhere(t *testing.T) {
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("where.sim", []byte(dumpHIRWhereSource))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.HIR(&got, userOnlyProgram(program)); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	if got.String() != dumpHIRWhereGoldenWant {
		t.Fatalf("HIR dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), dumpHIRWhereGoldenWant)
	}
}
