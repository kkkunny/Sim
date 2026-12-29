package prelude_test

import (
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
