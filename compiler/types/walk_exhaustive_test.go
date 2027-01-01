package types

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

type walkTestSentinel struct {
	name string
}

func (*walkTestSentinel) typeNode()        {}
func (s *walkTestSentinel) String() string { return s.name }

func newWalkSentinel(name string) *walkTestSentinel {
	return &walkTestSentinel{name: name}
}

var walkTypeIface = reflect.TypeOf((*Type)(nil)).Elem()

var walkFieldEdges = map[string]map[string]TypeEdge{
	"Nominal": {
		"TypeArgs":   EdgeNominalArg,
		"Underlying": EdgeNominalUnderlying,
	},
	"Tuple":        {"Elems": EdgeTupleElem},
	"Array":        {"Elem": EdgeArrayElem},
	"ArrayPattern": {"LengthType": EdgeArrayPatternLengthType, "Elem": EdgeArrayPatternElem},
	"Struct":       {"Fields": EdgeStructField},
	"Enum":         {"Variants": EdgeEnumVariant},
	"Ref":          {"Elem": EdgeRefElem},
	"Ptr":          {"Elem": EdgePtrElem},
	"Function":     {"Params": EdgeFunctionParam, "Result": EdgeFunctionResult},
	"ConstArg":     {"ValueType": EdgeConstArgValueType},
}

func allTypeSamples() map[string]Type {
	return map[string]Type{
		"Bool":     Bool{},
		"Int":      Int{Bits: 32, Signed: true},
		"Float":    Float{Bits: 64},
		"Str":      Str{},
		"Unit":     Unit{},
		"Never":    Never{},
		"MetaType": MetaType{},
		"Self":     Self{},
		"Nominal": &Nominal{
			PackagePath: "pkg",
			Name:        "N",
			TypeArgs:    []Type{newWalkSentinel("nominal-arg-0"), newWalkSentinel("nominal-arg-1")},
			Underlying:  newWalkSentinel("nominal-underlying"),
		},
		"Tuple": &Tuple{
			Elems: []Type{newWalkSentinel("tuple-elem-0"), newWalkSentinel("tuple-elem-1")},
		},
		"Array": &Array{
			Length: 7,
			Elem:   newWalkSentinel("array-elem"),
		},
		"ArrayPattern": &ArrayPattern{
			LengthParam: "N",
			LengthType:  newWalkSentinel("array-pattern-length-type"),
			Elem:        newWalkSentinel("array-pattern-elem"),
		},
		"Struct": &Struct{
			PackagePath: "pkg",
			Fields: []StructField{
				{Name: "a", Type: newWalkSentinel("struct-field-a"), Pub: true},
				{Name: "b", Type: newWalkSentinel("struct-field-b"), Mutable: true},
			},
		},
		"Enum": &Enum{
			PackagePath: "pkg",
			Variants: []EnumVariant{
				{Name: "A", Type: newWalkSentinel("enum-variant-a"), Discriminant: 2},
				{Name: "B", Discriminant: 3},
				{Name: "C", Type: newWalkSentinel("enum-variant-c"), Discriminant: 9},
			},
			TagBits: 16,
		},
		"Ref":        &Ref{Elem: newWalkSentinel("ref-elem"), Mutable: true},
		"Ptr":        &Ptr{Elem: newWalkSentinel("ptr-elem")},
		"Projection": &Projection{Trait: "T", Name: "Item"},
		"Function": &Function{
			Params: []Type{newWalkSentinel("function-param-0"), newWalkSentinel("function-param-1")},
			Result: newWalkSentinel("function-result"),
		},
		"ConstArg": &ConstArg{
			Value:     ConstValue{Kind: ConstInt, Int: 42},
			ValueType: newWalkSentinel("const-arg-value-type"),
		},
	}
}

func expectedTypeChildren(t *testing.T, root Type) []TypeChild {
	t.Helper()
	var out []TypeChild
	value := reflect.ValueOf(root)
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return nil
	}
	typeName := value.Type().Name()
	edgeFor := func(field string) TypeEdge {
		edge, ok := walkFieldEdges[typeName][field]
		if !ok {
			t.Fatalf("type %s field %s has no expected edge mapping", typeName, field)
		}
		return edge
	}
	add := func(fieldValue reflect.Value, edge TypeEdge, index int) {
		if !fieldValue.IsValid() {
			return
		}
		if fieldValue.Kind() == reflect.Interface && fieldValue.IsNil() {
			return
		}
		child, ok := fieldValue.Interface().(Type)
		if !ok || isNilType(child) {
			return
		}
		out = append(out, TypeChild{Edge: edge, Index: index, Type: child})
	}
	for i := 0; i < value.NumField(); i++ {
		fieldInfo := value.Type().Field(i)
		if fieldInfo.PkgPath != "" {
			continue
		}
		fieldValue := value.Field(i)
		switch {
		case typeName == "Struct" && fieldInfo.Name == "Fields":
			edge := edgeFor("Fields")
			for j := 0; j < fieldValue.Len(); j++ {
				add(fieldValue.Index(j).FieldByName("Type"), edge, j)
			}
		case typeName == "Enum" && fieldInfo.Name == "Variants":
			edge := edgeFor("Variants")
			for j := 0; j < fieldValue.Len(); j++ {
				add(fieldValue.Index(j).FieldByName("Type"), edge, j)
			}
		case fieldValue.Kind() == reflect.Slice && fieldValue.Type().Elem().Implements(walkTypeIface):
			edge := edgeFor(fieldInfo.Name)
			for j := 0; j < fieldValue.Len(); j++ {
				add(fieldValue.Index(j), edge, j)
			}
		case fieldValue.Type().Implements(walkTypeIface):
			edge := edgeFor(fieldInfo.Name)
			add(fieldValue, edge, 0)
		}
	}
	return out
}

func TestVisitChildrenCoversEveryTypeField(t *testing.T) {
	samples := allTypeSamples()
	names := allTypeNames(t)
	for _, name := range names {
		if _, ok := samples[name]; !ok {
			t.Errorf("missing walk sample for concrete Type %s", name)
		}
	}
	for name := range samples {
		if !containsString(names, name) {
			t.Errorf("sample %s is not a concrete Type implementing typeNode", name)
		}
	}
	for _, name := range names {
		sample := samples[name]
		expected := expectedTypeChildren(t, sample)
		var got []TypeChild
		VisitChildren(sample, func(child TypeChild) bool {
			got = append(got, child)
			return true
		})
		if !reflect.DeepEqual(got, expected) {
			t.Errorf("%s children = %#v, want %#v", name, got, expected)
		}
	}
}

func TestWalkVisitsEveryReachableTypeInFieldOrder(t *testing.T) {
	samples := allTypeSamples()
	names := make([]string, 0, len(samples))
	for name := range samples {
		names = append(names, name)
	}
	sort.Strings(names)
	elems := make([]Type, len(names))
	for i, name := range names {
		elems[i] = samples[name]
	}
	root := &Tuple{Elems: elems}
	var got []Type
	Walk(root, WalkVisitor{
		Visit: func(node WalkNode) WalkAction {
			got = append(got, node.Type)
			return WalkContinue
		},
	})
	var want []Type
	var collect func(Type)
	collect = func(typ Type) {
		if isNilType(typ) {
			return
		}
		want = append(want, typ)
		for _, child := range expectedTypeChildren(t, typ) {
			collect(child.Type)
		}
	}
	collect(root)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Walk pre-order visited %d node(s), want %d in declaration field order", len(got), len(want))
	}
}

func TestWalkCycleSafetyAndHooks(t *testing.T) {
	ctx := NewContext()
	fn := ctx.NewFunctionPlaceholder()
	ctx.FillFunctionPlaceholder(fn, []Type{I32}, fn)
	var visited []Type
	var cycles []Type
	completed := Walk(fn, WalkVisitor{
		Visit: func(node WalkNode) WalkAction {
			visited = append(visited, node.Type)
			return WalkContinue
		},
		OnCycle: func(node WalkNode) WalkAction {
			cycles = append(cycles, node.Type)
			return WalkContinue
		},
	})
	if !completed {
		t.Fatal("Walk on recursive function type stopped unexpectedly")
	}
	if len(visited) != 2 || visited[0] != fn || visited[1] != I32 {
		t.Fatalf("Walk visited %v, want recursive function and its param", visited)
	}
	if len(cycles) != 1 || cycles[0] != fn {
		t.Fatalf("OnCycle calls = %d, want one self cycle", len(cycles))
	}

	nominal := &Nominal{PackagePath: "pkg", Name: "Rec", TypeArgs: []Type{newWalkSentinel("arg")}}
	nominal.Underlying = &Tuple{Elems: []Type{nominal, newWalkSentinel("sibling")}}
	visited = visited[:0]
	cycles = cycles[:0]
	Walk(nominal, WalkVisitor{
		Visit: func(node WalkNode) WalkAction {
			visited = append(visited, node.Type)
			return WalkContinue
		},
		OnCycle: func(node WalkNode) WalkAction {
			cycles = append(cycles, node.Type)
			return WalkContinue
		},
	})
	if len(cycles) != 1 || cycles[0] != nominal {
		t.Fatalf("nominal recursive cycle calls = %d, want one", len(cycles))
	}
	if len(visited) != 4 { // nominal, arg, tuple (cycle skipped), sibling
		t.Fatalf("nominal Walk visited %d node(s), want 4", len(visited))
	}

	// StructuralEdges stops at nominal type args and never descends into underlying.
	seen := make(map[Type]bool)
	Walk(nominal, WalkVisitor{
		Edges: StructuralEdges,
		Visit: func(node WalkNode) WalkAction {
			seen[node.Type] = true
			return WalkContinue
		},
	})
	if !seen[nominal] || !seen[nominal.TypeArgs[0]] || seen[nominal.Underlying] {
		t.Fatalf("StructuralEdges walk = %v, want only nominal and its type arg", seen)
	}

	// SkipChildren and Stop control traversal.
	var skipped []Type
	if completed := Walk(nominal, WalkVisitor{
		Edges: StructuralEdges,
		Visit: func(node WalkNode) WalkAction {
			if node.Type == nominal {
				return WalkSkipChildren
			}
			skipped = append(skipped, node.Type)
			return WalkContinue
		},
	}); !completed {
		t.Fatal("SkipChildren should not stop Walk")
	}
	if len(skipped) != 0 {
		t.Fatalf("SkipChildren visited %v, want none", skipped)
	}
	if completed := Walk(nominal, WalkVisitor{
		Visit: func(node WalkNode) WalkAction {
			return WalkStop
		},
	}); completed {
		t.Fatal("WalkStop should report incomplete traversal")
	}
}

func TestSubstituteCoversEveryTypeFieldAndPreservesMetadata(t *testing.T) {
	ctx := NewContext()
	for name, sample := range allTypeSamples() {
		replacement := newWalkSentinel("replaced-" + name)
		replaced := false
		got := Substitute(ctx, sample, func(current Type) Type {
			if _, ok := current.(*walkTestSentinel); ok {
				replaced = true
				return replacement
			}
			return nil
		}, SubstituteOptions{})
		if !replaced {
			if got != sample {
				t.Errorf("%s: unchanged sample was rewritten", name)
			}
			continue
		}
		expected := expectedTypeChildren(t, sample)
		for i := range expected {
			if _, ok := expected[i].Type.(*walkTestSentinel); ok {
				expected[i].Type = replacement
			}
		}
		var children []TypeChild
		VisitChildren(got, func(child TypeChild) bool {
			children = append(children, child)
			return true
		})
		if !reflect.DeepEqual(children, expected) {
			t.Errorf("%s: substituted children = %#v, want %#v", name, children, expected)
		}
		switch original := sample.(type) {
		case *Nominal:
			result := got.(*Nominal)
			if result.PackagePath != original.PackagePath || result.Name != original.Name {
				t.Errorf("nominal identity changed: %+v", result)
			}
		case *Array:
			if got.(*Array).Length != original.Length {
				t.Errorf("array length = %d, want %d", got.(*Array).Length, original.Length)
			}
		case *ArrayPattern:
			if got.(*ArrayPattern).LengthParam != original.LengthParam {
				t.Errorf("array pattern length param = %q, want %q", got.(*ArrayPattern).LengthParam, original.LengthParam)
			}
		case *Struct:
			result := got.(*Struct)
			if result.PackagePath != original.PackagePath || len(result.Fields) != len(original.Fields) {
				t.Fatalf("struct metadata changed: %+v", result)
			}
			for i := range original.Fields {
				if result.Fields[i].Name != original.Fields[i].Name ||
					result.Fields[i].Pub != original.Fields[i].Pub ||
					result.Fields[i].Mutable != original.Fields[i].Mutable {
					t.Errorf("struct field metadata changed at %d: %+v", i, result.Fields[i])
				}
			}
		case *Enum:
			result := got.(*Enum)
			if result.PackagePath != original.PackagePath || result.TagBits != original.TagBits ||
				len(result.Variants) != len(original.Variants) {
				t.Fatalf("enum metadata changed: %+v", result)
			}
			for i := range original.Variants {
				if result.Variants[i].Name != original.Variants[i].Name ||
					result.Variants[i].Discriminant != original.Variants[i].Discriminant {
					t.Errorf("enum variant metadata changed at %d: %+v", i, result.Variants[i])
				}
			}
			if result.Variants[1].Type != nil {
				t.Errorf("nil enum variant payload became %v", result.Variants[1].Type)
			}
		case *Ref:
			if got.(*Ref).Mutable != original.Mutable {
				t.Errorf("ref mutability changed")
			}
		case *Function:
			result := got.(*Function)
			if len(result.Params) != len(original.Params) {
				t.Errorf("function param count changed")
			}
		case *ConstArg:
			result := got.(*ConstArg)
			if result.Value != original.Value {
				t.Errorf("const arg value = %+v, want %+v", result.Value, original.Value)
			}
			if result.ValueType != replacement {
				t.Errorf("const arg value type = %v, want replacement", result.ValueType)
			}
		}
	}
}

func TestSubstitutePreservesNominalUnderlyingAndInfo(t *testing.T) {
	ctx := NewContext()
	key := NominalKey{PackagePath: "pkg", Name: "Box"}
	info := NominalInfo{MustUse: true, ReprC: true}
	arg := newWalkSentinel("arg")
	underlying := newWalkSentinel("underlying")

	// Changed type arguments produce a new canonical instance that keeps metadata.
	original := ctx.GenericNominal(key, []Type{arg})
	ctx.SetNominalInfo(original, info)
	ctx.SetNominalUnderlying(original, underlying)
	result, ok := Substitute(ctx, original, func(current Type) Type {
		if current == arg || current == underlying {
			return I32
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if !ok {
		t.Fatal("substituted nominal did not return *Nominal")
	}
	if len(result.TypeArgs) != 1 || result.TypeArgs[0] != I32 {
		t.Fatalf("nominal type args = %v, want [i32]", result.TypeArgs)
	}
	if result.Underlying != I32 {
		t.Fatalf("nominal underlying = %v, want i32", result.Underlying)
	}
	if got := ctx.NominalInfo(result); got != info {
		t.Fatalf("nominal info = %+v, want %+v", got, info)
	}

	// Same identity with a rewritten underlying returns a metadata-preserving copy.
	sameKey := ctx.Nominal(NominalKey{PackagePath: "pkg", Name: "Alias"})
	ctx.SetNominalInfo(sameKey, info)
	ctx.SetNominalUnderlying(sameKey, underlying)
	got := Substitute(ctx, sameKey, func(current Type) Type {
		if current == underlying {
			return StrType
		}
		return nil
	}, SubstituteOptions{}).(*Nominal)
	if got.Underlying != StrType {
		t.Fatalf("same-key nominal underlying = %v, want str", got.Underlying)
	}
	if got.PackagePath != sameKey.PackagePath || got.Name != sameKey.Name {
		t.Fatalf("same-key nominal identity changed: %+v", got)
	}
	if info := ctx.NominalInfo(got); info != (NominalInfo{MustUse: true, ReprC: true}) {
		t.Fatalf("same-key nominal info = %+v", info)
	}
}

func allTypeNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	fset := token.NewFileSet()
	methods := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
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
				methods[ident.Name] = true
			}
		}
	}
	names := make([]string, 0, len(methods))
	for name := range methods {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
