package lir

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/symbol"
	"github.com/kkkunny/Sim/compiler/types"
)

func fingerprintTestProgram(tctx *types.Context, localType types.Type) (*Program, *Function) {
	mainFn := &Function{
		Symbol: symbol.Key{Name: "main"},
		Result: types.UnitType,
		Locals: []Local{{ID: 0, Name: "x", Type: localType}},
		Blocks: []*Block{{ID: 0, Name: "entry", Term: &Return{}}},
	}
	return &Program{
		Types:    tctx,
		Packages: []*Package{{Path: "", Functions: []*Function{mainFn}}},
		Main:     mainFn,
	}, mainFn
}

func TestFingerprintTypeEncodingExhaustive(t *testing.T) {
	samples := map[string]types.Type{
		"Bool":     types.Bool{},
		"Int":      types.Int{Bits: 32, Signed: true},
		"Float":    types.Float{Bits: 64},
		"Str":      types.Str{},
		"Unit":     types.Unit{},
		"Never":    types.Never{},
		"MetaType": types.MetaType{},
		"Self":     types.Self{},
		"Nominal": &types.Nominal{
			PackagePath: "pkg",
			Name:        "N",
			TypeArgs:    []types.Type{types.I32},
			Underlying:  types.I32,
		},
		"Tuple":        &types.Tuple{Elems: []types.Type{types.I32, types.BoolType}},
		"Array":        &types.Array{Length: 2, Elem: types.I32},
		"ArrayPattern": &types.ArrayPattern{LengthParam: "N", LengthType: types.Usize, Elem: types.I32},
		"Struct": &types.Struct{PackagePath: "pkg", Fields: []types.StructField{
			{Name: "a", Type: types.I32, Pub: true, Mutable: true},
		}},
		"Enum": &types.Enum{PackagePath: "pkg", TagBits: 8, Variants: []types.EnumVariant{
			{Name: "A", Discriminant: 0},
			{Name: "B", Type: types.I32, Discriminant: 1},
		}},
		"Ref":        &types.Ref{Elem: types.I32, Mutable: true},
		"Ptr":        &types.Ptr{Elem: types.I32},
		"Projection": &types.Projection{Trait: "pkg::T", Name: "Item"},
		"Function": &types.Function{
			Params: []types.Type{types.I32},
			Result: types.BoolType,
		},
		"ConstArg": &types.ConstArg{
			Value:     types.ConstValue{Kind: types.ConstInt, Int: 7},
			ValueType: types.I32,
		},
	}
	concrete := concreteTypeNames(t)
	if len(concrete) == 0 {
		t.Fatal("no concrete types.Type implementations found")
	}
	for _, name := range concrete {
		sample, ok := samples[name]
		if !ok {
			t.Errorf("missing LIR fingerprint sample for concrete types.Type %s; update encodeTypeLabel/typeChildren and this test", name)
			continue
		}
		label := encodeTypeLabel(sample, nil)
		if strings.HasPrefix(label, "Unknown;") {
			t.Errorf("encodeTypeLabel(%s) fell into Unknown default branch", name)
		}
		_ = typeChildren(sample)
	}
	for name := range samples {
		found := false
		for _, concreteName := range concrete {
			if concreteName == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("stale LIR fingerprint sample %s not present in types.Type implementations", name)
		}
	}
}

func concreteTypeNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("../types")
	if err != nil {
		t.Fatalf("read types package: %v", err)
	}
	fset := token.NewFileSet()
	names := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, "../types/"+name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 || fn.Name.Name != "typeNode" {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if ident, ok := recv.(*ast.Ident); ok {
				names[ident.Name] = true
			}
		}
	}
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func TestProgramFingerprintCyclicSharedDAGLinear(t *testing.T) {
	rec := &types.Nominal{PackagePath: "pkg", Name: "Rec"}
	rec.Underlying = &types.Tuple{Elems: []types.Type{rec, types.I32}}
	shared := types.Type(rec)
	for i := 0; i < 40; i++ {
		shared = &types.Tuple{Elems: []types.Type{shared, shared}}
	}
	program, _ := fingerprintTestProgram(types.NewContext(), shared)
	done := make(chan uint64, 1)
	go func() {
		done <- Fingerprint(program)
	}()
	select {
	case fp := <-done:
		if fp == 0 {
			t.Fatal("Fingerprint returned zero for cyclic shared DAG")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Fingerprint did not finish on cyclic shared DAG within deadline")
	}
}

func TestProgramFingerprintNilAndEmptySlicesEquivalent(t *testing.T) {
	cases := []struct {
		name string
		a, b types.Type
	}{
		{"tuple", &types.Tuple{}, &types.Tuple{Elems: []types.Type{}}},
		{"nominal type args", &types.Nominal{PackagePath: "pkg", Name: "N"}, &types.Nominal{PackagePath: "pkg", Name: "N", TypeArgs: []types.Type{}}},
		{"struct fields", &types.Struct{PackagePath: "pkg"}, &types.Struct{PackagePath: "pkg", Fields: []types.StructField{}}},
		{"enum variants", &types.Enum{PackagePath: "pkg", TagBits: 8}, &types.Enum{PackagePath: "pkg", TagBits: 8, Variants: []types.EnumVariant{}}},
		{"function params", &types.Function{Result: types.UnitType}, &types.Function{Params: []types.Type{}, Result: types.UnitType}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pa, _ := fingerprintTestProgram(types.NewContext(), tc.a)
			pb, _ := fingerprintTestProgram(types.NewContext(), tc.b)
			if fa, fb := Fingerprint(pa), Fingerprint(pb); fa != fb {
				t.Fatalf("Fingerprint differs for nil vs empty slices: %d != %d", fa, fb)
			}
			if types.Key(tc.a) != types.Key(tc.b) {
				t.Fatalf("types.Key differs for nil vs empty slices")
			}
		})
	}
}

func TestVerifyWithFingerprintExposesVerifiedFingerprintAndFunctionDigests(t *testing.T) {
	tctx := types.NewContext()
	structType := tctx.NewStruct("main", []types.StructField{{Name: "x", Type: types.I32}})
	program, mainFn := fingerprintTestProgram(tctx, structType)
	fp, err := VerifyWithFingerprint(program)
	if err != nil {
		t.Fatalf("VerifyWithFingerprint: %v", err)
	}
	if want := Fingerprint(program); fp != want {
		t.Fatalf("VerifyWithFingerprint returned %d, want Fingerprint %d", fp, want)
	}
	stored, ok := VerifiedFingerprint(program)
	if !ok || stored != fp {
		t.Fatalf("VerifiedFingerprint = (%d, %v), want (%d, true)", stored, ok, fp)
	}
	fnFP := FunctionFingerprint(program, mainFn)
	mainFn.Blocks[0].Insts = append(mainFn.Blocks[0].Insts, &Assign{
		Dest:  LocalPlace(0),
		Value: &Use{Value: ConstOperand(ConstValue{Kind: ConstInt, Int: 1}, types.I32)},
	})
	if got := FunctionFingerprint(program, mainFn); got == fnFP {
		t.Fatal("FunctionFingerprint did not detect body mutation")
	}
	if fp2 := Fingerprint(program); fp2 == fp {
		t.Fatal("Fingerprint did not detect body mutation after Verify")
	}
	mainFn.Blocks[0].Insts = nil
	structType.Fields[0].Type = types.BoolType
	if got := FunctionFingerprint(program, mainFn); got == fnFP {
		t.Fatal("FunctionFingerprint did not detect nested type mutation")
	}
}
