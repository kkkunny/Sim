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
	const want = `trait Marker { }
trait NeedsMarker where Self: Marker & Generic<i32> & std::Copy { fn use_marker(self: &Self) -> unit where Self: Marker & std::Copy }
fn main() -> unit {
}`
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("where_qualified.sim", []byte(source))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.HIR(&got, userOnlyProgram(program)); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	if got.String() != want {
		t.Fatalf("HIR dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), want)
	}
	if strings.Contains(got.String(), "11:int:") || strings.Contains(got.String(), ";0;") {
		t.Fatalf("HIR dump leaked internal type key encoding:\n%s", got.String())
	}
}

func TestDumpHIRTraitWhereUsesQualifiedTraitKeys(t *testing.T) {
	complexArgs := strings.Join([]string{
		types.Key(&types.Array{Length: 3, Elem: types.I32}),
		types.Key(&types.Ref{Elem: types.StrType, Mutable: true}),
		types.Key(&types.Tuple{Elems: []types.Type{types.I32, types.BoolType}}),
		types.Key(&types.Function{Params: []types.Type{types.I32}, Result: types.BoolType}),
		types.Key(&types.Nominal{PackagePath: "dep", Name: "Box", TypeArgs: []types.Type{types.I32}}),
		types.Key(&types.ConstArg{Value: types.ConstValue{Kind: types.ConstInt, Int: 7}, ValueType: types.I32}),
	}, ",")
	program := &hir.Program{Packages: []*hir.Package{{
		Traits: []*hir.Trait{{
			Name: "Needs",
			Supertraits: []hir.TraitKey{
				{PackagePath: "dep", Name: "Base", TypeArgs: types.Key(types.I32)},
				{PackagePath: "std", Name: "Copy", Builtin: true},
			},
			Where: []hir.TraitConstraint{
				{
					Type: types.I32,
					Bounds: []hir.TraitKey{
						{PackagePath: "dep", Name: "Marker"},
						{PackagePath: "std", Name: "Copy", Builtin: true},
						{PackagePath: "dep", Name: "Generic", TypeArgs: types.Key(types.StrType)},
						{Name: "Local"},
					},
				},
				{Type: nil, Bounds: nil},
				{Type: types.I32, Bounds: []hir.TraitKey{{}}},
				{
					Type: types.BoolType,
					Bounds: []hir.TraitKey{
						{PackagePath: "dep", Name: "Complex", TypeArgs: complexArgs},
					},
				},
			},
		}},
		Impls: []*hir.TraitImpl{{
			Trait:    hir.TraitKey{PackagePath: "std", Name: "Copy", Builtin: true, TypeArgs: types.Key(types.I32)},
			SelfType: types.I32,
		}},
	}}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	want := "trait Needs: dep::Base<i32> & std::Copy where i32: dep::Marker & std::Copy & dep::Generic<str> & Local, <nil>: <none>, i32: <none>, bool: dep::Complex<[3]i32, &mut str, (i32, bool), (i32) -> bool, Box<i32>, 7> { }\n" +
		"impl std::Copy<i32> for i32 { }\n"
	if got.String() != want {
		t.Fatalf("HIR dump mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), want)
	}
}

func TestDumpHIRDecodesAllTypeKeyBranches(t *testing.T) {
	recursive := &types.Nominal{PackagePath: "dep", Name: "Node"}
	recursive.TypeArgs = []types.Type{recursive}
	args := strings.Join([]string{
		types.Key(&types.Struct{PackagePath: "dep", Fields: []types.StructField{{Name: "x", Type: types.I32, Pub: true}}}),
		types.Key(&types.Enum{PackagePath: "dep", TagBits: 8, Variants: []types.EnumVariant{
			{Name: "Red", Discriminant: 0},
			{Name: "Blue", Type: types.I32, Discriminant: 1},
		}}),
		types.Key(&types.Ptr{Elem: types.I32}),
		types.Key(&types.Ptr{}),
		types.Key(&types.ArrayPattern{LengthParam: "N", LengthType: types.Usize, Elem: types.I32}),
		types.Key(&types.Projection{Trait: "dep::Iter", Name: "Item"}),
		types.Key(&types.ConstArg{Value: types.ConstValue{Kind: types.ConstBool, Bool: true}, ValueType: types.BoolType}),
		types.Key(&types.ConstArg{Value: types.ConstValue{Kind: types.ConstFloat, Float: 1.5}, ValueType: types.F64}),
		types.Key(&types.ConstArg{Value: types.ConstValue{Kind: types.ConstStr, Str: "hi"}, ValueType: types.StrType}),
		types.Key(recursive),
	}, ",")
	program := &hir.Program{Packages: []*hir.Package{{
		Traits: []*hir.Trait{{
			Name:  "Cover",
			Where: []hir.TraitConstraint{{Type: types.I32, Bounds: []hir.TraitKey{{PackagePath: "dep", Name: "All", TypeArgs: args}}}},
		}},
	}}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	want := `trait Cover where i32: dep::All<struct { x: i32 }, enum { Red, Blue: i32 }, *i32, ptr, [N]i32, Self::Item, true, 1.5, "hi", Node<...>> { }` + "\n"
	if got.String() != want {
		t.Fatalf("HIR dump type key branches mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), want)
	}
}

func TestDumpHIRRemainingMethodsDecodeGenericTraitKey(t *testing.T) {
	program := &hir.Program{Packages: []*hir.Package{{
		Methods: []*hir.Method{{
			Name:     "run",
			SelfType: types.I32,
			Trait:    hir.TraitKey{PackagePath: "dep", Name: "Generic", TypeArgs: types.Key(types.I32)},
			Fn:       &hir.Function{Name: "run", Result: types.UnitType},
		}},
	}}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	want := "impl dep::Generic<i32> for i32 { fn run() -> unit }\n"
	if got.String() != want {
		t.Fatalf("HIR dump remaining methods mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), want)
	}
}
