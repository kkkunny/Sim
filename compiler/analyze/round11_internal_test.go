package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound11ValidationAssumptionSignatureIncludesProbeAndOwnerState(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	a := newAnalyzer(report.NewReporter(), ctx, symbols)
	a.genericImplStore = &genericImplStore{}

	base := validationAssumptionSignature(a)
	a.inGenericCopyValidation = true
	if got := validationAssumptionSignature(a); got == base {
		t.Fatalf("signature %q did not change with inGenericCopyValidation", got)
	}
	a.inGenericCopyValidation = false

	a.validationOnlyDepth = 1
	if got := validationAssumptionSignature(a); got == base {
		t.Fatalf("signature %q did not change with validationOnlyDepth", got)
	}
	a.validationOnlyDepth = 0

	a.genericImplStore.probeMode = true
	if got := validationAssumptionSignature(a); got == base {
		t.Fatalf("signature %q did not change with probeMode", got)
	}
	a.genericImplStore.probeMode = false

	a.genericImplStore.copyProbeTraits = map[string]map[hir.TraitKey]bool{}
	a.genericImplStore.copyProbeScope = a.genericImplStore.newProbeScope()
	copySig := validationAssumptionSignature(a)
	if copySig == base {
		t.Fatalf("signature %q did not change with copy probe scope", copySig)
	}
	a.genericImplStore.copyProbeScope = a.genericImplStore.newProbeScope()
	if got := validationAssumptionSignature(a); got == copySig {
		t.Fatalf("signature %q did not change with new copy probe scope identity", got)
	}
	a.genericImplStore.copyProbeTraits = nil
	a.genericImplStore.copyProbeScope = 0

	a.genericImplStore.probeTraits = map[hir.TraitKey]*hir.Trait{}
	a.genericImplStore.probeTraitsScope = a.genericImplStore.newProbeScope()
	if got := validationAssumptionSignature(a); got == base {
		t.Fatalf("signature %q did not change with probeTrait scope", got)
	}
	a.genericImplStore.probeTraits = nil
	a.genericImplStore.probeTraitsScope = 0

	owner := newAnalyzer(report.NewReporter(), ctx, symbols)
	requester := newAnalyzer(report.NewReporter(), ctx, symbols)
	ownerSig := validationAssumptionSignatureFor(owner, requester)
	owner.inGenericCopyValidation = true
	if got := validationAssumptionSignatureFor(owner, requester); got == ownerSig {
		t.Fatalf("signature %q did not include owner.inGenericCopyValidation", got)
	}
}

func TestRound11AssumptionSignatureSetPreventsThrash(t *testing.T) {
	keys := make(map[int]map[string]string)
	setGenericAssumptionKey(keys, 1, "k", "real")
	if !hasGenericAssumptionSignature(keys, 1, "k", "real") {
		t.Fatal("real signature not recorded")
	}
	if hasGenericAssumptionSignature(keys, 1, "k", "validation") {
		t.Fatal("unexpected validation signature recorded")
	}
	setGenericAssumptionKey(keys, 1, "k", "validation")
	setGenericAssumptionKey(keys, 1, "k", "real")
	if !hasGenericAssumptionSignature(keys, 1, "k", "real") ||
		!hasGenericAssumptionSignature(keys, 1, "k", "validation") {
		t.Fatal("both validated signatures must remain recorded")
	}
	recorded := getGenericAssumptionKey(keys, 1, "k")
	if recorded != "real" || strings.Count(recorded, "real") != 1 {
		t.Fatalf("last validated signature after re-set = %q, want real without duplication", recorded)
	}
}

func TestRound11PruneCopyProbeStatePrunesAssumptionKeys(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	a := newAnalyzer(report.NewReporter(), ctx, symbols)
	a.genericImplStore = &genericImplStore{}
	probeNom := ctx.Nominal(types.NominalKey{PackagePath: copyProbePackagePath, Name: "p"})

	typeTmpl := &genericType{name: "T"}
	a.genericTypeInstances[typeTmpl] = map[string]types.Type{"$copyprobe:p": probeNom}
	a.genericTypeAssumptionKeys[typeTmpl] = map[string]string{"$copyprobe:p": "\x00v"}

	traitTmpl := &genericTrait{name: "Tr"}
	probeTrait := &hir.Trait{Name: "Tr", GenericArgs: []types.Type{probeNom}}
	a.genericTraitInstances[traitTmpl] = map[string]*hir.Trait{"$copyprobe:tr": probeTrait}
	a.genericTraitAssumptionKeys[traitTmpl] = map[string]string{"$copyprobe:tr": "\x00v"}

	gi := &genericImpl{}
	probeImpl := &hir.TraitImpl{SelfType: probeNom}
	a.genericImplInstances[gi] = map[string]*hir.TraitImpl{"$implvar:0": probeImpl}
	a.genericImplAssumptionKeys[gi] = map[string]string{"$implvar:0": "\x00v"}

	gm := &genericMethod{}
	probeMethod := &hir.Method{SelfType: probeNom}
	a.genericMethodInstances[gm] = map[string]*hir.Method{"$copyprobe:m": probeMethod}
	a.genericMethodAssumptionKeys[gm] = map[string]string{"$copyprobe:m": "\x00v"}

	fnTmpl := &genericFn{name: "f"}
	a.genericFnAssumptionKeys[fnTmpl] = map[string]string{"$copyprobe:f": "\x00v"}

	pruneCopyProbeState(a)

	if len(a.genericTypeInstances) != 0 || len(a.genericTypeAssumptionKeys) != 0 {
		t.Fatalf("generic type probe maps leaked: instances=%v keys=%v", a.genericTypeInstances, a.genericTypeAssumptionKeys)
	}
	if len(a.genericTraitInstances) != 0 || len(a.genericTraitAssumptionKeys) != 0 {
		t.Fatalf("generic trait probe maps leaked: instances=%v keys=%v", a.genericTraitInstances, a.genericTraitAssumptionKeys)
	}
	if len(a.genericImplInstances) != 0 || len(a.genericImplAssumptionKeys) != 0 {
		t.Fatalf("generic impl probe maps leaked: instances=%v keys=%v", a.genericImplInstances, a.genericImplAssumptionKeys)
	}
	if len(a.genericMethodInstances) != 0 || len(a.genericMethodAssumptionKeys) != 0 {
		t.Fatalf("generic method probe maps leaked: instances=%v keys=%v", a.genericMethodInstances, a.genericMethodAssumptionKeys)
	}
	if len(a.genericFnAssumptionKeys) != 0 {
		t.Fatalf("generic fn assumption keys leaked: %v", a.genericFnAssumptionKeys)
	}
}

func TestRound11BuiltinTraitFallbackMatchesPreludeAndTypeArgs(t *testing.T) {
	badKey := hir.TraitKey{PackagePath: "std/prelude", Name: "Copy", Builtin: true, TypeArgs: types.Key(types.I32)}
	if builtinTraitFallback(badKey) != nil {
		t.Fatal("builtinTraitFallback must not ignore builtin trait TypeArgs")
	}
	ordKey := hir.TraitKey{PackagePath: "std/prelude", Name: "Ord", Builtin: true}
	ord := builtinTraitFallback(ordKey)
	if ord == nil || ord.Key() != ordKey || len(ord.Supertraits) != 2 || len(ord.Methods) == 0 {
		t.Fatalf("builtinTraitFallback(Ord) = %+v", ord)
	}
	for _, parent := range ord.Supertraits {
		if parent.PackagePath != ordKey.PackagePath {
			t.Fatalf("supertrait key %+v lost package path", parent)
		}
	}
	eqKey := hir.TraitKey{PackagePath: "std/prelude", Name: "Eq", Builtin: true}
	copyKey := hir.TraitKey{PackagePath: "std/prelude", Name: "Copy", Builtin: true}

	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	a := newAnalyzer(report.NewReporter(), ctx, symbols)
	a.genericImplStore = &genericImplStore{}
	ass := newValidationAssumptions()
	a.addTraitKeyToAssumptions(ass, types.I32, copyKey)
	a.addTraitKeyToAssumptions(ass, types.I32, ordKey)
	if !a.assumptionsImplyTraitKey(ass, types.I32, eqKey) {
		t.Fatal("Ord assumption did not imply Eq through builtin fallback supertraits")
	}
	traits := a.assumedTraitsForType(ass, types.I32)
	if len(traits) < 2 {
		t.Fatalf("assumedTraitsForType returned %d traits, want at least 2", len(traits))
	}
	foundCopy := false
	foundOrd := false
	for _, tr := range traits {
		if tr == nil {
			continue
		}
		if tr.Key() == copyKey {
			foundCopy = true
		}
		if tr.Key() == ordKey {
			foundOrd = true
		}
	}
	if !foundCopy || !foundOrd {
		t.Fatalf("assumedTraitsForType did not fall back for builtin keys: %+v", traits)
	}
	if prelude.PackagePath == "" {
		t.Fatal("unreachable")
	}
}

func TestRound11TakeDirtyDeterministicTieBreak(t *testing.T) {
	reg := newValidationRegistry()
	a1 := &Analyzer{packagePath: "same"}
	a2 := &Analyzer{packagePath: "same"}
	reg.registerAnalyzer(a1)
	reg.registerAnalyzer(a2)
	reg.markDirty(a2)
	reg.markDirty(a1)
	dirty := reg.takeDirty()
	if len(dirty) != 2 || dirty[0] != a1 || dirty[1] != a2 {
		t.Fatalf("takeDirty order = %v, want registration order [a1 a2]", dirty)
	}
}

func TestRound11SyncValidationHiddenFunctionsReturnsOnBound(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	rep := report.NewReporter()
	a := newAnalyzer(rep, ctx, symbols)
	a.packagePath = "a"
	a.pkg = &hir.Package{Path: "a"}
	reg := newValidationRegistry()
	a.validationRegistry = reg
	reg.registerAnalyzer(a)
	if !syncValidationHiddenFunctions([]*Analyzer{a}, reg) {
		t.Fatal("normal sync unexpectedly failed")
	}
}

func TestRound11FilterValidationMetadataPrunesGenericMethods(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	a := newAnalyzer(report.NewReporter(), ctx, symbols)
	a.genericImplStore = &genericImplStore{}
	a.genericMethodStore = &genericMethodStore{}
	validationGM := &genericMethod{name: "validation"}
	realGM := &genericMethod{name: "real"}
	a.genericMethodStore.methods = []*genericMethod{validationGM, realGM}
	a.genericImplStore.validationGenericMethods = map[*genericMethod]bool{validationGM: true}
	a.genericMethodAssumptionKeys = map[*genericMethod]map[string]string{validationGM: {"k": "\x00v"}}

	a.filterValidationMetadata()

	if len(a.genericMethodStore.methods) != 1 || a.genericMethodStore.methods[0] != realGM {
		t.Fatalf("generic method store after filter = %+v, want only real method", a.genericMethodStore.methods)
	}
	if len(a.genericMethodAssumptionKeys) != 0 {
		t.Fatalf("validation generic method assumption keys leaked: %v", a.genericMethodAssumptionKeys)
	}
	if len(a.genericImplStore.validationGenericMethods) != 0 {
		t.Fatalf("validation generic method markers leaked: %v", a.genericImplStore.validationGenericMethods)
	}
}
