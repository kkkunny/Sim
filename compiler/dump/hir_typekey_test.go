package dump_test

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/types"
)

func renderTraitTypeArgs(t *testing.T, raw string) string {
	t.Helper()
	program := &hir.Program{Packages: []*hir.Package{{
		Traits: []*hir.Trait{{
			Name:        "Outer",
			Supertraits: []hir.TraitKey{{Name: "T", TypeArgs: raw}},
		}},
	}}}
	var got bytes.Buffer
	if err := dump.HIR(&got, program); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	const prefix = "trait Outer: T<"
	const suffix = "> { }\n"
	out := got.String()
	if !strings.HasPrefix(out, prefix) || !strings.HasSuffix(out, suffix) {
		t.Fatalf("unexpected HIR dump for TypeArgs %q: %q", raw, out)
	}
	return out[len(prefix) : len(out)-len(suffix)]
}

func encodeTypeKeyNode(label string, children ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d:%s%d;", len(label), label, len(children))
	for _, child := range children {
		b.WriteString(child)
	}
	return b.String()
}

func TestDumpHIRDecodesValidTypeKeyEncodings(t *testing.T) {
	ctx := types.NewContext()
	variantNominal := ctx.GenericNominal(types.NominalKey{PackagePath: "dep", Name: "Box"}, []types.Type{types.I32})
	ctx.SetNominalUnderlying(variantNominal, ctx.Tuple([]types.Type{types.SelfType, types.I32}))
	variant := types.Substitute(ctx, variantNominal, func(current types.Type) types.Type {
		if _, ok := current.(types.Self); ok {
			return types.I32
		}
		return current
	}, types.SubstituteOptions{})
	if nominal, ok := variant.(*types.Nominal); !ok || !nominal.IsVariant() {
		t.Fatalf("substituted type = %#v, want NominalVariant", variant)
	}

	recursiveFn := &types.Function{Params: []types.Type{types.I32}}
	recursiveFn.Result = recursiveFn
	nilResultFn := &types.Function{Params: []types.Type{types.I32}}

	cases := []struct {
		name string
		typ  types.Type
		want string
	}{
		{"signed ConstInt negative", &types.ConstArg{Value: types.ConstValue{Kind: types.ConstInt, Int: math.MaxUint64}, ValueType: types.I64}, "-1"},
		{"unsigned ConstInt max", &types.ConstArg{Value: types.ConstValue{Kind: types.ConstInt, Int: math.MaxUint64}, ValueType: types.U64}, "18446744073709551615"},
		{"unknown ConstKind", &types.ConstArg{Value: types.ConstValue{Kind: types.ConstKind(99), Int: 42, Bool: true, Float: 1.5, Str: "hi"}, ValueType: types.I32}, "42"},
		{"nominal variant", variant, "Box<i32>"},
		{"recursive Function", recursiveFn, "(i32) -> ..."},
		{"nil-result Function", nilResultFn, "(i32) -> unit"},
		{"isize", types.Isize, "isize"},
		{"usize", types.Usize, "usize"},
		{"f32", types.F32, "f32"},
		{"unit", types.UnitType, "unit"},
		{"never", types.NeverType, "never"},
		{"meta", types.MetaType{}, "type"},
		{"self", types.SelfType, "Self"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := renderTraitTypeArgs(t, types.Key(tc.typ))
			if got != tc.want {
				t.Fatalf("decoded %s key %q = %q, want %q", tc.name, types.Key(tc.typ), got, tc.want)
			}
		})
	}
}

func TestDumpHIRSanitizesNilPointerAndUnknownTypeKeyLabels(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"nilptr Ptr", types.Key((*types.Ptr)(nil)), "ptr"},
		{"nilptr ConstArg", types.Key((*types.ConstArg)(nil)), "<const>"},
		{"nilptr Nominal", types.Key((*types.Nominal)(nil)), "<nil>"},
		{"nilptr Function", types.Key((*types.Function)(nil)), "<nil>"},
		{"nilptr Tuple", types.Key((*types.Tuple)(nil)), "<nil>"},
		{"unknown type label", encodeTypeKeyNode("unknown:*types.secret"), "<unknown>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := renderTraitTypeArgs(t, tc.raw)
			if got != tc.want {
				t.Fatalf("decoded %s key %q = %q, want %q", tc.name, tc.raw, got, tc.want)
			}
			for _, leak := range []string{"nilptr:", "unknown:"} {
				if strings.Contains(got, leak) {
					t.Fatalf("decoded %s leaked internal label prefix %q: %q", tc.name, leak, got)
				}
			}
		})
	}
}

func TestDumpHIRMalformedTypeKeysFallbackWithoutPanic(t *testing.T) {
	const maxUint = "18446744073709551615"
	nominalLabel := "Nominal3:dep3:Box" + maxUint + ";"
	functionLabel := "Function" + maxUint + ";"
	nominalVariantLabel := "NominalVariant3:dep3:Box1;"
	i32Key := types.Key(types.I32)
	tupleLabel := "Tuple" + maxUint + ";"
	structLabel := "Struct3:dep" + maxUint + ";"
	enumLabel := "Enum3:dep8;0;" + maxUint + ";"
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "Nominal overflow argCount",
			raw:  encodeTypeKeyNode(nominalLabel),
			want: nominalLabel,
		},
		{
			name: "Function overflow paramCount",
			raw:  encodeTypeKeyNode(functionLabel),
			want: functionLabel,
		},
		{
			name: "NominalVariant missing underlying edge",
			raw:  encodeTypeKeyNode(nominalVariantLabel, i32Key),
			want: nominalVariantLabel,
		},
		{
			name: "Tuple overflow count",
			raw:  encodeTypeKeyNode(tupleLabel, i32Key),
			want: tupleLabel,
		},
		{
			name: "Struct overflow field count",
			raw:  encodeTypeKeyNode(structLabel, i32Key),
			want: structLabel,
		},
		{
			name: "Enum overflow variant count",
			raw:  encodeTypeKeyNode(enumLabel, i32Key),
			want: enumLabel,
		},
		{
			name: "malformed truncated key",
			raw:  "999:Nominal",
			want: "<invalid type key>",
		},
		{
			name: "malformed internal-looking key",
			raw:  "1:x",
			want: "<invalid type key>",
		},
		{
			name: "malformed compact out-of-range edge",
			raw:  "1:x1;5;",
			want: "<invalid type key>",
		},
		{
			name: "malformed compact truncated edges",
			raw:  "9:Tuple600;600;0;",
			want: "<invalid type key>",
		},
		{
			name: "malformed compact unreachable node",
			raw:  "1:x0;1:y0;",
			want: "<invalid type key>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := renderTraitTypeArgs(t, tc.raw)
			if got != tc.want {
				t.Fatalf("decoded malformed key = %q, want raw fallback %q", got, tc.want)
			}
			if strings.HasPrefix(tc.name, "malformed ") {
				if got == tc.raw || strings.Contains(got, ":") || strings.Contains(got, ";") {
					t.Fatalf("malformed key fallback leaked raw encoding: %q", got)
				}
				return
			}
			if strings.ContainsAny(got, "<>") {
				t.Fatalf("malformed key fallback unexpectedly decoded to %q", got)
			}
		})
	}
}

func TestDumpHIRDecodesCompactTypeKeys(t *testing.T) {
	ctx := types.NewContext()

	// 600 元素元组超过历史嵌套编码预算，types.Key 使用紧凑邻接表编码。
	elems := make([]types.Type, 600)
	for i := range elems {
		elems[i] = types.I32
	}
	largeTuple := ctx.Tuple(elems)
	largeKey := types.Key(largeTuple)
	if strings.Contains(largeKey, "@") {
		t.Fatalf("large tuple key unexpectedly uses legacy backreferences: %q", largeKey)
	}
	wantTuple := "(" + strings.TrimSuffix(strings.Repeat("i32, ", len(elems)), ", ") + ")"
	if got := renderTraitTypeArgs(t, largeKey); got != wantTuple {
		t.Fatalf("decoded compact large tuple = %q, want %d-element tuple", got, len(elems))
	}

	// 共享 DAG 在紧凑编码中只序列化一次，但渲染应还原嵌套类型。
	shared := types.Type(types.I32)
	for i := 0; i < 9; i++ {
		shared = ctx.Tuple([]types.Type{shared, shared})
	}
	sharedKey := types.Key(shared)
	if strings.Contains(sharedKey, "@") {
		t.Fatalf("shared DAG key unexpectedly uses legacy backreferences: %q", sharedKey)
	}
	var buildWant func(depth int) string
	buildWant = func(depth int) string {
		if depth == 0 {
			return "i32"
		}
		child := buildWant(depth - 1)
		return "(" + child + ", " + child + ")"
	}
	if got, want := renderTraitTypeArgs(t, sharedKey), buildWant(9); got != want {
		t.Fatalf("decoded compact shared DAG = %q, want %q", got, want)
	}

	// 环与共享 DAG 混合的紧凑键必须安全渲染，不因环或共享重复展开而失控。
	rec := &types.Nominal{PackagePath: "pkg", Name: "Rec"}
	rec.TypeArgs = []types.Type{rec, shared}
	cycleKey := types.Key(rec)
	cycleText := renderTraitTypeArgs(t, cycleKey)
	if cycleText == "<invalid type key>" || !strings.Contains(cycleText, "Rec<...") {
		t.Fatalf("decoded compact cyclic shared key = %q", cycleText)
	}
	if strings.Contains(cycleText, "<invalid type key>") {
		t.Fatalf("valid compact cyclic key rendered invalid: %q", cycleText)
	}

	// 真实 trait 约束中的大型嵌套元组类型键（P9 别名）也必须可解码。
	source := `trait Wrap<T> {}
type P0 = i32
type P1 = (P0, P0)
type P2 = (P1, P1)
type P3 = (P2, P2)
type P4 = (P3, P3)
type P5 = (P4, P4)
type P6 = (P5, P5)
type P7 = (P6, P6)
type P8 = (P7, P7)
type P9 = (P8, P8)
trait Big: Wrap::<P9> {}
fn main() {}
`
	session := driver.New(config.Options{})
	program := session.AnalyzeSource("bigkey.sim", []byte(source))
	if program == nil || session.Reporter().HasErrors() {
		t.Fatalf("analyze failed: %+v", session.Reporter().Diagnostics())
	}
	var got bytes.Buffer
	if err := dump.HIR(&got, userOnlyProgram(program)); err != nil {
		t.Fatalf("dump.HIR: %v", err)
	}
	text := got.String()
	if strings.Contains(text, "<invalid type key>") {
		t.Fatalf("HIR dump rendered valid compact trait type key invalid:\n%s", text)
	}
	if !strings.Contains(text, "trait Big: Wrap<((") {
		t.Fatalf("HIR dump missing decoded Big supertrait type args:\n%s", text)
	}
}
