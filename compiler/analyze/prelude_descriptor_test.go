package analyze

import (
	"slices"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestSyntheticPreludeGenericTypeMatchesDescriptors(t *testing.T) {
	a := New(report.NewReporter())
	pkg := &hir.Package{Path: prelude.PreludePackagePath}
	for _, desc := range prelude.GenericEnumDescriptors() {
		tmpl := syntheticPreludeGenericType(a, pkg, desc)
		if tmpl == nil || tmpl.name != desc.Name || !tmpl.builtin {
			t.Fatalf("synthetic type %s = %+v", desc.Name, tmpl)
		}
		if len(tmpl.params) != desc.Arity() {
			t.Fatalf("%s synthetic params = %d, want %d", desc.Name, len(tmpl.params), desc.Arity())
		}
		for i, param := range tmpl.params {
			if param.Name.Text != desc.TypeParams[i] {
				t.Fatalf("%s synthetic param %d = %q, want %q", desc.Name, i, param.Name.Text, desc.TypeParams[i])
			}
		}
		if tmpl.decl == nil || tmpl.decl.Enum == nil || len(tmpl.decl.Enum.Variants) != len(desc.Variants) {
			t.Fatalf("%s synthetic enum = %+v", desc.Name, tmpl.decl)
		}
		for i, variant := range desc.Variants {
			got := tmpl.decl.Enum.Variants[i]
			if got.Name.Text != variant.Name {
				t.Fatalf("%s synthetic variant %d = %q, want %q", desc.Name, i, got.Name.Text, variant.Name)
			}
			if variant.HasPayload() {
				typeName, ok := got.Type.(*ast.TypeName)
				if !ok || typeName.Name.Text != desc.TypeParams[variant.PayloadArg] {
					t.Fatalf("%s::%s synthetic payload = %#v, want %s", desc.Name, variant.Name, got.Type, desc.TypeParams[variant.PayloadArg])
				}
			} else if got.Type != nil {
				t.Fatalf("%s::%s synthetic unit variant payload = %#v, want nil", desc.Name, variant.Name, got.Type)
			}
		}
	}
	for _, name := range prelude.BuiltinGenericTraitNames() {
		desc, ok := prelude.LookupGenericTrait(name)
		if !ok {
			t.Fatalf("LookupGenericTrait(%s) failed", name)
		}
		tmpl := syntheticPreludeGenericTrait(a, desc)
		if tmpl == nil || tmpl.name != desc.Name || !tmpl.builtin || len(tmpl.params) != desc.Arity() {
			t.Fatalf("synthetic generic trait %s = %+v", name, tmpl)
		}
		for i, param := range tmpl.params {
			if param.Name.Text != desc.TypeParams[i] {
				t.Fatalf("%s synthetic param %d = %q, want %q", name, i, param.Name.Text, desc.TypeParams[i])
			}
		}
		if tmpl.decl == nil || tmpl.decl.Name.Text != desc.Name || !tmpl.decl.Pub {
			t.Fatalf("%s synthetic trait decl = %+v", name, tmpl.decl)
		}
	}
}

func TestPopulatePreludeBuiltinExportsMatchesDescriptors(t *testing.T) {
	a := New(report.NewReporter())
	pkg := &hir.Package{Path: prelude.PreludePackagePath}
	newExports := func(path string) *packageExports {
		return &packageExports{
			Path:             path,
			Functions:        make(map[string]*hir.Function),
			GenericFunctions: make(map[string]*genericFn),
			Consts:           make(map[string]*hir.Const),
			Globals:          make(map[string]*hir.Global),
			Types:            make(map[string]exportedType),
			GenericTypes:     make(map[string]*genericType),
			Traits:           make(map[string]*hir.Trait),
			GenericTraits:    make(map[string]*genericTrait),
		}
	}
	exp := newExports(prelude.PreludePackagePath)
	a.populatePreludeBuiltinExports(exp, pkg)
	for _, desc := range prelude.BuiltinTypeDescriptors() {
		exported, ok := exp.Types[desc.Name]
		if !ok || !exported.Pub || exported.Type == nil {
			t.Fatalf("prelude export type %s = %+v, %v", desc.Name, exported, ok)
		}
	}
	for _, desc := range prelude.GenericEnumDescriptors() {
		tmpl, ok := exp.GenericTypes[desc.Name]
		if !ok || tmpl == nil || !tmpl.builtin || tmpl.name != desc.Name {
			t.Fatalf("prelude export generic type %s = %+v, %v", desc.Name, tmpl, ok)
		}
		if tmpl.decl == nil || tmpl.decl.Enum == nil {
			t.Fatalf("prelude export generic type %s decl = %+v", desc.Name, tmpl.decl)
		}
		var variantNames []string
		for _, variant := range tmpl.decl.Enum.Variants {
			variantNames = append(variantNames, variant.Name.Text)
		}
		if !slices.Equal(variantNames, desc.VariantNames()) {
			t.Fatalf("prelude export generic type %s variants = %v, want %v", desc.Name, variantNames, desc.VariantNames())
		}
	}
	for _, name := range prelude.BuiltinTraitNames() {
		trait, ok := exp.Traits[name]
		if !ok || trait == nil || !trait.Pub || !trait.Builtin || trait.Name != name {
			t.Fatalf("prelude export trait %s = %+v, %v", name, trait, ok)
		}
	}
	for _, name := range prelude.BuiltinGenericTraitNames() {
		tmpl, ok := exp.GenericTraits[name]
		if !ok || tmpl == nil || !tmpl.builtin || tmpl.name != name {
			t.Fatalf("prelude export generic trait %s = %+v, %v", name, tmpl, ok)
		}
	}

	other := newExports("std/io")
	a.populatePreludeBuiltinExports(other, pkg)
	if len(other.Types) != 0 || len(other.GenericTypes) != 0 || len(other.Traits) != 0 || len(other.GenericTraits) != 0 {
		t.Fatalf("non-prelude package received synthetic prelude exports: %+v", other)
	}
}

func preludeTestReturnExpr(t *testing.T, fn *hir.Function) hir.Expr {
	t.Helper()
	if fn == nil || fn.Body == nil || len(fn.Body.Stmts) != 1 {
		t.Fatalf("function %+v does not have a single return statement", fn)
	}
	ret, ok := fn.Body.Stmts[0].(*hir.ReturnStmt)
	if !ok || ret.Value == nil {
		t.Fatalf("function %s statement = %#v, want return", fn.Name, fn.Body.Stmts[0])
	}
	return ret.Value
}

func preludeTestReturnEnumLit(t *testing.T, fn *hir.Function) *hir.EnumLit {
	t.Helper()
	lit, ok := preludeTestReturnExpr(t, fn).(*hir.EnumLit)
	if !ok {
		t.Fatalf("function %s return value = %#v, want enum literal", fn.Name, preludeTestReturnExpr(t, fn))
	}
	return lit
}

func TestBuiltinTryImplUsesDescriptorVariantOrder(t *testing.T) {
	a := New(report.NewReporter())
	a.packagePath = prelude.PreludePackagePath
	trait := prelude.BuiltinTrait(a.typeCtx, prelude.TryTraitName)
	if trait == nil {
		t.Fatal("BuiltinTrait(Try) returned nil")
	}
	tryTrait, ok := prelude.LookupBuiltinTrait(prelude.TryTraitName)
	if !ok {
		t.Fatal("Try descriptor missing")
	}
	for _, desc := range prelude.GenericEnumDescriptors() {
		if desc.Try == nil {
			continue
		}
		args := make([]types.Type, desc.Arity())
		for i := range args {
			args[i] = types.I32
		}
		selfType, ok := prelude.Instantiate(a.typeCtx, desc.Name, args)
		if !ok {
			t.Fatalf("Instantiate(%s) failed", desc.Name)
		}
		impl := a.findBuiltinTryImpl(trait, selfType)
		if impl == nil {
			t.Fatalf("findBuiltinTryImpl(%s) returned nil", desc.Name)
		}
		try := desc.Try
		if len(impl.AssocTypes) != len(tryTrait.AssocTypes) {
			t.Fatalf("%s Try assoc types = %v, want %v", desc.Name, impl.AssocTypes, tryTrait.AssocTypes)
		}
		for _, name := range tryTrait.AssocTypes {
			if impl.AssocTypes[name] == nil {
				t.Fatalf("%s Try missing assoc type %s", desc.Name, name)
			}
		}
		branchMethod := impl.Methods[prelude.TryBranchMethodName]
		fromMethod := impl.Methods[prelude.TryFromResidualMethodName]
		if branchMethod == nil || branchMethod.Fn == nil || fromMethod == nil || fromMethod.Fn == nil {
			t.Fatalf("%s Try methods = %+v", desc.Name, impl.Methods)
		}
		fromLit := preludeTestReturnEnumLit(t, fromMethod.Fn)
		fromResidualIdx, _ := desc.VariantIndex(try.FromResidualVariant)
		if fromLit.VariantIndex != fromResidualIdx {
			t.Fatalf("%s Try::from_residual variant = %d, want %d", desc.Name, fromLit.VariantIndex, fromResidualIdx)
		}
		if try.BranchIdentity {
			if _, ok := preludeTestReturnExpr(t, branchMethod.Fn).(*hir.LocalRef); !ok {
				t.Fatalf("%s Try::branch = %#v, want self local ref", desc.Name, preludeTestReturnExpr(t, branchMethod.Fn))
			}
			continue
		}
		match, ok := preludeTestReturnExpr(t, branchMethod.Fn).(*hir.MatchExpr)
		if !ok || len(match.Arms) != 2 {
			t.Fatalf("%s Try::branch = %#v, want two-arm match", desc.Name, preludeTestReturnExpr(t, branchMethod.Fn))
		}
		failIdx, _ := desc.VariantIndex(try.BranchFailVariant)
		okIdx, _ := desc.VariantIndex(try.BranchOkVariant)
		failPat, ok := match.Arms[0].Pattern.(*hir.VariantPattern)
		if !ok || failPat.VariantIndex != failIdx {
			t.Fatalf("%s Try::branch fail pattern = %#v, want variant %d", desc.Name, match.Arms[0].Pattern, failIdx)
		}
		okPat, ok := match.Arms[1].Pattern.(*hir.VariantPattern)
		if !ok || okPat.VariantIndex != okIdx {
			t.Fatalf("%s Try::branch ok pattern = %#v, want variant %d", desc.Name, match.Arms[1].Pattern, okIdx)
		}
		failLit, ok := match.Arms[0].Value.(*hir.EnumLit)
		if !ok {
			t.Fatalf("%s Try::branch fail value = %#v, want enum literal", desc.Name, match.Arms[0].Value)
		}
		okLit, ok := match.Arms[1].Value.(*hir.EnumLit)
		if !ok {
			t.Fatalf("%s Try::branch ok value = %#v, want enum literal", desc.Name, match.Arms[1].Value)
		}
		control, ok := prelude.LookupGenericEnum(try.ControlEnum)
		if !ok {
			t.Fatalf("%s Try control enum %s missing", desc.Name, try.ControlEnum)
		}
		controlFailIdx, _ := control.VariantIndex(try.ControlFailVariant)
		controlOkIdx, _ := control.VariantIndex(try.ControlOkVariant)
		if failLit.VariantIndex != controlFailIdx || okLit.VariantIndex != controlOkIdx {
			t.Fatalf("%s Try::branch control variants = %d/%d, want %d/%d",
				desc.Name, failLit.VariantIndex, okLit.VariantIndex, controlFailIdx, controlOkIdx)
		}
	}
}
