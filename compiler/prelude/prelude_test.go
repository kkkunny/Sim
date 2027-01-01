package prelude_test

import (
	"slices"
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestPreludeTypesAreContextOwned(t *testing.T) {
	ctx := types.NewContext()
	opt := prelude.Ordering(ctx)
	if !ctx.IsCopy(opt) {
		t.Fatal("Ordering should be Copy")
	}
	if prelude.Ordering(ctx) != opt {
		t.Fatal("Ordering must be canonical within a type context")
	}
	option, ok := prelude.Instantiate(ctx, "Option", []types.Type{types.I32})
	if !ok || !ctx.IsMustUse(option) || !ctx.IsCopy(option) {
		t.Fatal("Option::<i32> should be MustUse and Copy")
	}
	again, _ := prelude.Instantiate(ctx, "Option", []types.Type{types.I32})
	if option != again {
		t.Fatal("Option::<i32> must be interned")
	}
	moveOption, _ := prelude.Instantiate(ctx, "Option", []types.Type{types.StrType})
	if ctx.IsCopy(moveOption) {
		t.Fatal("Option::<str> must not be Copy")
	}
	if _, _, ok := prelude.GenericInstance(option, "Option"); !ok {
		t.Fatal("Option::<i32> must be recognized as a prelude generic instance")
	}
	if _, ok := prelude.Instantiate(ctx, "Option", []types.Type{types.I32, types.I32}); ok {
		t.Fatal("wrong arity must be rejected")
	}
}

func TestBuiltinGenericTraits(t *testing.T) {
	if arity, ok := prelude.BuiltinGenericTraitArity("From"); !ok || arity != 1 {
		t.Fatalf("From arity = %d, %v", arity, ok)
	}
	from := prelude.BuiltinGenericTrait("From", []types.Type{types.I32})
	if from == nil || !from.Key().Builtin || from.PackagePath != prelude.PackagePath ||
		from.Key().TypeArgs != types.Key(types.I32) || len(from.Methods) != 1 {
		t.Fatalf("From<i32> trait = %+v", from)
	}
	if got := from.Methods[0].Fn.Params[0].Local.Type; !types.Equal(got, types.I32) {
		t.Fatalf("From::from parameter type = %s", got)
	}
	into := prelude.BuiltinGenericTrait("Into", []types.Type{types.I32})
	if into == nil || into.Methods[0].Fn.Name != "into" || !types.Equal(into.Methods[0].Fn.Result, types.I32) {
		t.Fatalf("Into<i32> trait = %+v", into)
	}
	if prelude.BuiltinGenericTrait("From", nil) != nil {
		t.Fatal("wrong arity must be rejected")
	}
}

func TestBuiltinTryTrait(t *testing.T) {
	ctx := types.NewContext()
	try := prelude.BuiltinTrait(ctx, "Try")
	if try == nil || try.Name != "Try" || len(try.AssocTypes) != 2 || len(try.Methods) != 2 {
		t.Fatalf("Try trait = %+v", try)
	}
	if try.AssocTypes[0].Name != "Output" || try.AssocTypes[1].Name != "Residual" {
		t.Fatalf("Try associated types = %+v", try.AssocTypes)
	}
	branch := try.Methods[0]
	if branch.Fn == nil || branch.Fn.Name != "branch" || branch.Receiver != hir.ReceiverValue {
		t.Fatalf("Try::branch = %+v", branch)
	}
	fromResidual := try.Methods[1]
	if fromResidual.Fn == nil || fromResidual.Fn.Name != "from_residual" || fromResidual.Receiver != hir.ReceiverNone {
		t.Fatalf("Try::from_residual = %+v", fromResidual)
	}
}

func TestBuiltinTraitKeysAreStable(t *testing.T) {
	ctx := types.NewContext()
	drop := prelude.BuiltinTrait(ctx, "Drop")
	if drop == nil || drop.Key().PackagePath != prelude.PackagePath || !drop.Key().Builtin || drop.Key().Name != "Drop" {
		t.Fatalf("Drop trait key = %+v", drop)
	}
	ord := prelude.BuiltinTrait(ctx, "Ord")
	if len(ord.Supertraits) != 2 || !ord.Supertraits[0].Builtin {
		t.Fatalf("Ord supertraits = %+v", ord.Supertraits)
	}
}

func TestBuiltinEnumDescriptorsAreConsistent(t *testing.T) {
	wantNames := []string{"Ordering", "Option", "Result"}
	if got := prelude.BuiltinTypeNames(); !slices.Equal(got, wantNames) {
		t.Fatalf("BuiltinTypeNames = %v, want %v", got, wantNames)
	}
	wantVariants := map[string][]string{
		"Ordering": {"Less", "Equal", "Greater"},
		"Option":   {"None", "Some"},
		"Result":   {"Ok", "Err"},
	}
	wantPayloads := map[string]map[string]int{
		"Ordering": {"Less": -1, "Equal": -1, "Greater": -1},
		"Option":   {"None": -1, "Some": 0},
		"Result":   {"Ok": 0, "Err": 1},
	}
	descs := prelude.BuiltinEnumDescriptors()
	if len(descs) != len(wantNames) {
		t.Fatalf("BuiltinEnumDescriptors = %d, want %d", len(descs), len(wantNames))
	}
	ctx := types.NewContext()
	for i, desc := range descs {
		if desc.Name != wantNames[i] {
			t.Fatalf("descriptor %d name = %q, want %q", i, desc.Name, wantNames[i])
		}
		want := wantVariants[desc.Name]
		if got := desc.VariantNames(); !slices.Equal(got, want) {
			t.Fatalf("%s variants = %v, want %v", desc.Name, got, want)
		}
		if desc.IsGeneric() {
			if got := prelude.VariantNames(desc.Name); !slices.Equal(got, want) {
				t.Fatalf("VariantNames(%s) = %v, want %v", desc.Name, got, want)
			}
		} else if got := prelude.VariantNames(desc.Name); got != nil {
			t.Fatalf("VariantNames(%s) = %v, want nil for non-generic type", desc.Name, got)
		}
		if len(desc.Variants) != len(want) {
			t.Fatalf("%s variant descriptors = %d, want %d", desc.Name, len(desc.Variants), len(want))
		}
		seen := make(map[string]bool, len(desc.Variants))
		for j, variant := range desc.Variants {
			if variant.Name != want[j] {
				t.Fatalf("%s variant %d = %q, want %q", desc.Name, j, variant.Name, want[j])
			}
			if seen[variant.Name] {
				t.Fatalf("%s has duplicate variant %q", desc.Name, variant.Name)
			}
			seen[variant.Name] = true
			if variant.PayloadArg < -1 || variant.PayloadArg >= desc.Arity() {
				t.Fatalf("%s::%s payload arg = %d, arity = %d", desc.Name, variant.Name, variant.PayloadArg, desc.Arity())
			}
			if got := wantPayloads[desc.Name][variant.Name]; variant.PayloadArg != got {
				t.Fatalf("%s::%s payload arg = %d, want %d", desc.Name, variant.Name, variant.PayloadArg, got)
			}
			idx, ok := desc.VariantIndex(variant.Name)
			if !ok || idx != j {
				t.Fatalf("%s::%s index = %d, %v; want %d", desc.Name, variant.Name, idx, ok, j)
			}
		}
		if desc.IsGeneric() {
			if !prelude.IsGenericName(desc.Name) || prelude.IsBuiltinTypeName(desc.Name) {
				t.Fatalf("%s generic name predicates disagree with descriptor", desc.Name)
			}
			arity, ok := prelude.GenericArity(desc.Name)
			if !ok || arity != desc.Arity() {
				t.Fatalf("GenericArity(%s) = %d, %v; want %d", desc.Name, arity, ok, desc.Arity())
			}
			args := make([]types.Type, desc.Arity())
			for k := range args {
				if k == 0 {
					args[k] = types.I32
				} else {
					args[k] = types.StrType
				}
			}
			n, ok := prelude.Instantiate(ctx, desc.Name, args)
			if !ok {
				t.Fatalf("Instantiate(%s) failed", desc.Name)
			}
			if _, _, ok := prelude.GenericInstance(n, desc.Name); !ok {
				t.Fatalf("GenericInstance(%s) failed", desc.Name)
			}
			en, ok := n.Underlying.(*types.Enum)
			if !ok {
				t.Fatalf("%s underlying = %T, want enum", desc.Name, n.Underlying)
			}
			if len(en.Variants) != len(desc.Variants) {
				t.Fatalf("%s enum variants = %d, want %d", desc.Name, len(en.Variants), len(desc.Variants))
			}
			for j, variant := range desc.Variants {
				got := en.Variants[j]
				if got.Name != variant.Name || got.Discriminant != uint64(j) {
					t.Fatalf("%s enum variant %d = %s/%d, want %s/%d", desc.Name, j, got.Name, got.Discriminant, variant.Name, j)
				}
				if variant.HasPayload() {
					if !types.Equal(got.Type, args[variant.PayloadArg]) {
						t.Fatalf("%s::%s payload type = %s, want %s", desc.Name, variant.Name, got.Type, args[variant.PayloadArg])
					}
				} else if got.Type != nil {
					t.Fatalf("%s::%s unit variant payload type = %s, want nil", desc.Name, variant.Name, got.Type)
				}
				idx, ok := prelude.VariantTemplate(desc.Name, variant.Name)
				if !ok || idx != j {
					t.Fatalf("VariantTemplate(%s, %s) = %d, %v; want %d", desc.Name, variant.Name, idx, ok, j)
				}
			}
			info := ctx.NominalInfo(n)
			if info.MustUse != desc.MustUse || info.Copy != desc.Copy || info.CopyIfArgs != desc.CopyIfArgs {
				t.Fatalf("%s nominal info = %+v, descriptor = %+v", desc.Name, info, desc)
			}
			if _, ok := prelude.Instantiate(ctx, desc.Name, args[:len(args)-1]); ok {
				t.Fatalf("Instantiate(%s) accepted wrong arity", desc.Name)
			}
		} else {
			if prelude.IsGenericName(desc.Name) || !prelude.IsBuiltinTypeName(desc.Name) {
				t.Fatalf("%s builtin name predicates disagree with descriptor", desc.Name)
			}
			n, ok := prelude.BuiltinType(ctx, desc.Name)
			if !ok {
				t.Fatalf("BuiltinType(%s) failed", desc.Name)
			}
			en, ok := n.Underlying.(*types.Enum)
			if !ok {
				t.Fatalf("%s underlying = %T, want enum", desc.Name, n.Underlying)
			}
			if len(en.Variants) != len(desc.Variants) {
				t.Fatalf("%s enum variants = %d, want %d", desc.Name, len(en.Variants), len(desc.Variants))
			}
			for j, variant := range desc.Variants {
				got := en.Variants[j]
				if got.Name != variant.Name || got.Discriminant != uint64(j) || got.Type != nil {
					t.Fatalf("%s enum variant %d = %+v, want unit %s/%d", desc.Name, j, got, variant.Name, j)
				}
			}
			info := ctx.NominalInfo(n)
			if info.MustUse != desc.MustUse || info.Copy != desc.Copy || info.CopyIfArgs != desc.CopyIfArgs {
				t.Fatalf("%s nominal info = %+v, descriptor = %+v", desc.Name, info, desc)
			}
		}
	}
	for _, desc := range prelude.GenericEnumDescriptors() {
		if !desc.IsGeneric() {
			t.Fatalf("GenericEnumDescriptors included non-generic %s", desc.Name)
		}
	}
	for _, desc := range prelude.BuiltinTypeDescriptors() {
		if desc.IsGeneric() {
			t.Fatalf("BuiltinTypeDescriptors included generic %s", desc.Name)
		}
	}
	if _, ok := prelude.BuiltinType(ctx, "Missing"); ok {
		t.Fatal("BuiltinType accepted unknown type")
	}
	if got := prelude.VariantNames("Missing"); got != nil {
		t.Fatalf("VariantNames(Missing) = %v, want nil", got)
	}
	if _, ok := prelude.VariantTemplate("Missing", "V"); ok {
		t.Fatal("VariantTemplate accepted unknown enum")
	}
}

func TestBuiltinTraitDescriptorsAreConsistent(t *testing.T) {
	wantBuiltin := []string{
		"Copy", "Drop", "Add", "Sub", "Mul", "Div", "Rem",
		"BitAnd", "BitOr", "BitXor", "Shl", "Shr", "Neg", "Not",
		"PartialEq", "Eq", "PartialOrd", "Ord", "Index", "Try",
	}
	if got := prelude.BuiltinTraitNames(); !slices.Equal(got, wantBuiltin) {
		t.Fatalf("BuiltinTraitNames = %v, want %v", got, wantBuiltin)
	}
	ctx := types.NewContext()
	for _, name := range wantBuiltin {
		desc, ok := prelude.LookupBuiltinTrait(name)
		if !ok || desc.Name != name || desc.Arity() != 0 || desc.IsGeneric() {
			t.Fatalf("builtin trait descriptor %s = %+v, %v", name, desc, ok)
		}
		trait := prelude.BuiltinTrait(ctx, name)
		if trait == nil || trait.Name != name || trait.PackagePath != prelude.PackagePath || !trait.Builtin {
			t.Fatalf("BuiltinTrait(%s) = %+v", name, trait)
		}
		if len(trait.Supertraits) != len(desc.Supertraits) {
			t.Fatalf("%s supertraits = %d, want %d", name, len(trait.Supertraits), len(desc.Supertraits))
		}
		if len(trait.AssocTypes) != len(desc.AssocTypes) {
			t.Fatalf("%s assoc types = %d, want %d", name, len(trait.AssocTypes), len(desc.AssocTypes))
		}
		for i, assoc := range trait.AssocTypes {
			if assoc.Name != desc.AssocTypes[i] {
				t.Fatalf("%s assoc type %d = %s, want %s", name, i, assoc.Name, desc.AssocTypes[i])
			}
		}
	}
	if _, ok := prelude.LookupBuiltinTrait(prelude.FromTraitName); ok {
		t.Fatal("From must not be a non-generic builtin trait")
	}
	if _, ok := prelude.LookupGenericTrait("Copy"); ok {
		t.Fatal("Copy must not be a generic builtin trait")
	}
	wantGeneric := []string{"From", "Into"}
	if got := prelude.BuiltinGenericTraitNames(); !slices.Equal(got, wantGeneric) {
		t.Fatalf("BuiltinGenericTraitNames = %v, want %v", got, wantGeneric)
	}
	for _, name := range wantGeneric {
		desc, ok := prelude.LookupGenericTrait(name)
		if !ok || desc.Name != name || desc.Arity() != 1 || !desc.IsGeneric() {
			t.Fatalf("generic trait descriptor %s = %+v, %v", name, desc, ok)
		}
		if desc.Method == nil || desc.Conversion == nil {
			t.Fatalf("generic trait descriptor %s missing method/conversion: %+v", name, desc)
		}
		trait := prelude.BuiltinGenericTrait(name, []types.Type{types.I32})
		if trait == nil || len(trait.Methods) != 1 {
			t.Fatalf("BuiltinGenericTrait(%s) = %+v", name, trait)
		}
		method := trait.Methods[0]
		if method.Fn.Name != desc.Method.Name || method.Receiver != desc.Method.Receiver ||
			method.Fn.DisplayName != desc.MethodDisplayName() {
			t.Fatalf("%s method = %+v, descriptor = %+v", name, method, desc.Method)
		}
	}
	from, _ := prelude.LookupGenericTrait(prelude.FromTraitName)
	if !from.Conversion.FromIdentity || from.Conversion.Conflict != prelude.ConversionConflictTargetMatchesArg ||
		!from.Conversion.InferFromExpectedLit || from.Conversion.ViaTrait != "" {
		t.Fatalf("From conversion capability = %+v", from.Conversion)
	}
	into, _ := prelude.LookupGenericTrait(prelude.IntoTraitName)
	if into.Conversion.ViaTrait != prelude.FromTraitName || into.Conversion.ViaMethod != "from" ||
		into.Conversion.Conflict != prelude.ConversionConflictAny || into.Conversion.FromIdentity {
		t.Fatalf("Into conversion capability = %+v", into.Conversion)
	}
	if desc, ok := prelude.GenericTraitByMethod("from"); !ok || desc.Name != prelude.FromTraitName {
		t.Fatalf("GenericTraitByMethod(from) = %+v, %v", desc, ok)
	}
	if desc, ok := prelude.GenericTraitByMethod("into"); !ok || desc.Name != prelude.IntoTraitName {
		t.Fatalf("GenericTraitByMethod(into) = %+v, %v", desc, ok)
	}
	if _, ok := prelude.GenericTraitByMethod("missing"); ok {
		t.Fatal("GenericTraitByMethod accepted unknown method")
	}
	tryDesc, ok := prelude.LookupBuiltinTrait(prelude.TryTraitName)
	if !ok || !tryDesc.IsTry() || !slices.Equal(tryDesc.AssocTypes, []string{"Output", "Residual"}) {
		t.Fatalf("Try descriptor = %+v, %v", tryDesc, ok)
	}
	tryTrait := prelude.BuiltinTrait(ctx, prelude.TryTraitName)
	if len(tryTrait.Methods) != 2 || tryTrait.Methods[0].Fn.Name != prelude.TryBranchMethodName ||
		tryTrait.Methods[1].Fn.Name != prelude.TryFromResidualMethodName {
		t.Fatalf("Try methods = %+v", tryTrait.Methods)
	}
}

func TestBuiltinTryDescriptorsAreConsistent(t *testing.T) {
	tryCount := 0
	for _, desc := range prelude.GenericEnumDescriptors() {
		if desc.Try == nil {
			continue
		}
		tryCount++
		try := desc.Try
		if try.OutputArg < 0 || try.OutputArg >= desc.Arity() {
			t.Fatalf("%s Try output arg = %d, arity = %d", desc.Name, try.OutputArg, desc.Arity())
		}
		if try.ResidualArg < -1 || try.ResidualArg >= desc.Arity() {
			t.Fatalf("%s Try residual arg = %d, arity = %d", desc.Name, try.ResidualArg, desc.Arity())
		}
		if _, ok := desc.VariantIndex(try.FromResidualVariant); !ok {
			t.Fatalf("%s Try from_residual variant %q missing", desc.Name, try.FromResidualVariant)
		}
		control, ok := prelude.LookupGenericEnum(try.ControlEnum)
		if !ok {
			t.Fatalf("%s Try control enum %q missing", desc.Name, try.ControlEnum)
		}
		if _, ok := control.VariantIndex(try.ControlOkVariant); !ok {
			t.Fatalf("%s Try control ok variant %q missing", desc.Name, try.ControlOkVariant)
		}
		if _, ok := control.VariantIndex(try.ControlFailVariant); !ok {
			t.Fatalf("%s Try control fail variant %q missing", desc.Name, try.ControlFailVariant)
		}
		if !try.BranchIdentity {
			if _, ok := desc.VariantIndex(try.BranchOkVariant); !ok {
				t.Fatalf("%s Try branch ok variant %q missing", desc.Name, try.BranchOkVariant)
			}
			if _, ok := desc.VariantIndex(try.BranchFailVariant); !ok {
				t.Fatalf("%s Try branch fail variant %q missing", desc.Name, try.BranchFailVariant)
			}
		}
	}
	if tryCount != 2 {
		t.Fatalf("Try-capable generic enums = %d, want 2", tryCount)
	}
}

func TestStdPathHelpers(t *testing.T) {
	if prelude.PackagePath != "std" || prelude.PreludePackagePath != "std/prelude" || prelude.MetaPackagePath != "std/meta" {
		t.Fatalf("std path constants changed: %q %q %q", prelude.PackagePath, prelude.PreludePackagePath, prelude.MetaPackagePath)
	}
	for _, path := range []string{"std", "std/", "std/prelude", "std/io", "std/io/net"} {
		if !prelude.IsStdPath(path) {
			t.Fatalf("IsStdPath(%q) = false", path)
		}
	}
	for _, path := range []string{"", "stdlib", "stdx", "/std", "stdx/io"} {
		if prelude.IsStdPath(path) {
			t.Fatalf("IsStdPath(%q) = true", path)
		}
	}
	if !prelude.IsStdSubpackage("std/io") || prelude.IsStdSubpackage("std") || prelude.IsStdSubpackage("stdx/io") {
		t.Fatal("IsStdSubpackage predicate mismatch")
	}
	if rel, ok := prelude.StdSubpackagePath("std/io/net"); !ok || rel != "io/net" {
		t.Fatalf("StdSubpackagePath(std/io/net) = %q, %v", rel, ok)
	}
	if _, ok := prelude.StdSubpackagePath("std"); ok {
		t.Fatal("StdSubpackagePath accepted std root")
	}
	if !prelude.IsPreludePath("std/prelude") || prelude.IsPreludePath("std") || prelude.IsPreludePath("std/prelude/x") {
		t.Fatal("IsPreludePath predicate mismatch")
	}
	if !prelude.IsMetaPath("std/meta") || prelude.IsMetaPath("std") || prelude.IsMetaPath("std/meta/x") {
		t.Fatal("IsMetaPath predicate mismatch")
	}
}
