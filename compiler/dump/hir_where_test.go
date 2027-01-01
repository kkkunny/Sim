package dump_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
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

func TestDumpHIRWhereQualifiesBuiltinAndGenericBounds(t *testing.T) {
	const source = `trait Marker {}
trait Generic<T> {}
trait NeedsMarker where Self: Marker & Generic::<i32> & Copy {
    fn use_marker(self: &Self) where Self: Marker & Copy
}
fn main() {}
`
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("where_qualified.sim", []byte(source))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.HIR(&got, userOnlyProgram(program)); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	output := got.String()
	for _, want := range []string{
		"trait NeedsMarker where Self: Marker & Generic<",
		"& std::Copy {",
		"fn use_marker(self: &Self) -> unit where Self: Marker & std::Copy }",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("HIR dump missing %q:\n%s", want, output)
		}
	}
	for _, stale := range []string{
		"where Self: Copy",
		"where Self: Marker & Copy",
	} {
		if strings.Contains(output, stale) {
			t.Errorf("HIR dump still renders unqualified bound %q:\n%s", stale, output)
		}
	}
}

func TestDumpHIRTraitWhereUsesQualifiedTraitKeys(t *testing.T) {
	program := &hir.Program{Packages: []*hir.Package{{
		Traits: []*hir.Trait{{
			Name: "Needs",
			Supertraits: []hir.TraitKey{
				{PackagePath: "dep", Name: "Base", TypeArgs: "i32"},
				{PackagePath: "std", Name: "Copy", Builtin: true},
			},
			Where: []hir.TraitConstraint{
				{
					Type: types.I32,
					Bounds: []hir.TraitKey{
						{PackagePath: "dep", Name: "Marker"},
						{PackagePath: "std", Name: "Copy", Builtin: true},
						{PackagePath: "dep", Name: "Generic", TypeArgs: "i32"},
						{Name: "Local"},
					},
				},
				{Type: nil, Bounds: nil},
				{Type: types.I32, Bounds: []hir.TraitKey{{}}},
			},
		}},
		Impls: []*hir.TraitImpl{{
			Trait:    hir.TraitKey{PackagePath: "std", Name: "Copy", Builtin: true, TypeArgs: "i32"},
			SelfType: types.I32,
		}},
	}}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	want := "trait Needs: dep::Base<i32> & std::Copy where i32: dep::Marker & std::Copy & dep::Generic<i32> & Local, <nil>: <none>, i32: <none> { }\n" +
		"impl std::Copy<i32> for i32 { }\n"
	if got.String() != want {
		t.Fatalf("HIR dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), want)
	}
}
