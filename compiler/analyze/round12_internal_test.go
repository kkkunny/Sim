package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/prelude"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound12ValidationScopesIsolateMarkers(t *testing.T) {
	rep := report.NewReporter()
	a := New(rep)
	a.genericImplStore = &genericImplStore{}
	impl := &hir.TraitImpl{PackagePath: "p", SelfType: types.I32}

	restoreOuter := a.enterValidationOnlyContext()
	a.markValidationImpl(impl)
	if a.isValidationOnlyImplHidden(impl) {
		t.Fatal("marker created in current validation scope must be visible")
	}
	restoreNested := a.enterValidationOnlyContext()
	if a.isValidationOnlyImplHidden(impl) {
		t.Fatal("nested validation scope must see parent marker")
	}
	nestedImpl := &hir.TraitImpl{PackagePath: "p", SelfType: types.I64}
	a.markValidationImpl(nestedImpl)
	if a.isValidationOnlyImplHidden(nestedImpl) {
		t.Fatal("nested marker must be visible in nested scope")
	}
	restoreNested()
	if a.isValidationOnlyImplHidden(impl) {
		t.Fatal("parent must still see its marker after nested scope exits")
	}
	if !a.isValidationOnlyImplHidden(nestedImpl) {
		t.Fatal("nested marker must remain isolated after nested scope exits")
	}
	restoreOuter()
	if !a.isValidationOnlyImplHidden(impl) {
		t.Fatal("marker must be hidden outside validation context")
	}

	restoreOther := a.enterValidationOnlyContext()
	if !a.isValidationOnlyImplHidden(impl) {
		t.Fatal("independent validation scope must not see previous scope marker")
	}
	restoreOther()
}

func TestRound12ValidationScopeIsolationOrderIndependent(t *testing.T) {
	source := func(wFirst bool) string {
		wtrait := `trait W where Foo: Copy {
    fn run(self: &Self) -> i32 {
        let b: Box::<Foo> = Box { v: Foo { s: "x" } }
        return need(&b)
    }
}`
		vtrait := `trait V {
    fn run(self: &Self) -> i32 {
        let b: Box::<Foo> = Box { v: Foo { s: "x" } }
        return need(&b)
    }
}`
		traits := wtrait + "\n" + vtrait
		if !wFirst {
			traits = vtrait + "\n" + wtrait
		}
		return `trait Show { fn show(self: &Self) -> i32 }
type Foo struct { pub s: str }
type Box<T> struct { pub v: T }
impl<T: Copy> Show for Box::<T> { fn show(self: &Self) -> i32 { return 1 } }
fn need<U: Show>(x: &U) -> i32 { return x.show() }
` + traits + `
fn requireW<U: W>() {}
fn requireV<U: V>() {}
fn main() {}
`
	}
	for _, wFirst := range []bool{true, false} {
		rep := report.NewReporter()
		New(rep).Analyze(parseArchitectureTestFile(t, "scope.sim", source(wFirst)))
		diags := rep.Diagnostics()
		found := 0
		for _, diag := range diags {
			if diag.Code == report.MissingTraitImpl && strings.Contains(diag.Message, "Box<Foo>") {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("wFirst=%v diagnostics = %+v, want exactly one Box<Foo> missing-trait-impl", wFirst, diags)
		}
	}
}

func TestRound12AssumptionSignatureInjectiveAndOrderIndependent(t *testing.T) {
	makeAnalyzer := func(ass *validationAssumptions) *Analyzer {
		a := New(report.NewReporter())
		a.typeAssumptions = ass
		return a
	}
	build := func(entries [][2]string) *validationAssumptions {
		ass := newValidationAssumptions()
		for _, entry := range entries {
			set := make(map[hir.TraitKey]bool)
			set[hir.TraitKey{PackagePath: "p", Name: entry[1]}] = true
			ass.byType[entry[0]] = set
		}
		return ass
	}
	a1 := makeAnalyzer(build([][2]string{{"a", "x,y"}, {"b=c", "d"}}))
	a2 := makeAnalyzer(build([][2]string{{"a", "x"}, {"y;b=c", "d"}}))
	if validationAssumptionSignature(a1) == validationAssumptionSignature(a2) {
		t.Fatal("signature collided for distinct assumption keys/trait names containing delimiters")
	}
	reordered := makeAnalyzer(build([][2]string{{"b=c", "d"}, {"a", "x,y"}}))
	if validationAssumptionSignature(a1) != validationAssumptionSignature(reordered) {
		t.Fatal("signature must be canonical for equal assumption maps")
	}
}

func TestRound12AssumptionSignatureSetBounded(t *testing.T) {
	keys := make(map[int]map[string]string)
	for i := 0; i < 100; i++ {
		setGenericAssumptionKey(keys, 1, "k", "signature-"+strings.Repeat("x", i%7)+string(rune('A'+i%26)))
		tokens := assumptionSignatureTokens(keys[1]["k"])
		if len(tokens) > maxRecordedAssumptionSignatures {
			t.Fatalf("recorded %d signatures, want <= %d", len(tokens), maxRecordedAssumptionSignatures)
		}
	}
	if getGenericAssumptionKey(keys, 1, "k") == "" {
		t.Fatal("latest signature was not retained")
	}
}

func TestRound12ValidationScopeClearsAssumptionSignatures(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	tmpl := &genericType{name: "T"}
	restore := a.enterValidationOnlyContext()
	sig := validationAssumptionSignature(a)
	setGenericAssumptionKey(a.genericTypeAssumptionKeys, tmpl, "k", sig)
	if !hasGenericAssumptionSignature(a.genericTypeAssumptionKeys, tmpl, "k", sig) {
		t.Fatal("validation scope signature was not recorded")
	}
	restore()
	if len(a.genericTypeAssumptionKeys) != 0 {
		t.Fatalf("scope-specific signature leaked after scope exit: %v", a.genericTypeAssumptionKeys)
	}
}

func TestRound12PruneValidationMetadataInstancesAndProbeInfo(t *testing.T) {
	ctx := types.NewContext()
	a := newAnalyzer(report.NewReporter(), ctx, hir.NewSymbolTable())
	a.genericImplStore = &genericImplStore{}
	a.genericMethodStore = &genericMethodStore{}

	validationImpl := &hir.TraitImpl{}
	realImpl := &hir.TraitImpl{}
	gi := &genericImpl{}
	a.genericImplInstances[gi] = map[string]*hir.TraitImpl{"v": validationImpl, "r": realImpl}
	a.genericImplAssumptionKeys[gi] = map[string]string{"v": "\x00v", "r": "\x00r"}

	validationMethod := &hir.Method{}
	realMethod := &hir.Method{}
	gm := &genericMethod{}
	a.genericMethodInstances[gm] = map[string]*hir.Method{"v": validationMethod, "r": realMethod}
	a.genericMethodAssumptionKeys[gm] = map[string]string{"v": "\x00v", "r": "\x00r"}

	validationFn := &hir.Function{Name: "vf"}
	realFn := &hir.Function{Name: "rf"}
	fnTmpl := &genericFn{name: "f"}
	a.genericFnInstances[fnTmpl] = map[string]*hir.Function{"v": validationFn, "r": realFn}
	a.genericFnAssumptionKeys[fnTmpl] = map[string]string{"v": "\x00v", "r": "\x00r"}
	a.markValidationOnlyActive(validationFn)

	a.genericImplStore.validationImpls = map[*hir.TraitImpl]bool{validationImpl: true}
	a.genericImplStore.validationMethods = map[*hir.Method]bool{validationMethod: true}
	a.genericImplStore.validationGenericMethods = map[*genericMethod]bool{}

	probeNom := ctx.Nominal(types.NominalKey{PackagePath: copyProbePackagePath, Name: "probe"})
	ctx.SetNominalInfo(probeNom, types.NominalInfo{Copy: true})
	a.genericImplStore.probeNominals = map[*types.Nominal]bool{probeNom: true}

	a.filterValidationMetadata()

	if len(a.genericImplInstances[gi]) != 1 || a.genericImplInstances[gi]["r"] != realImpl {
		t.Fatalf("generic impl validation instance not pruned: %v", a.genericImplInstances)
	}
	if _, ok := a.genericImplAssumptionKeys[gi]["v"]; ok {
		t.Fatal("validation generic impl assumption key not pruned")
	}
	if len(a.genericMethodInstances[gm]) != 1 || a.genericMethodInstances[gm]["r"] != realMethod {
		t.Fatalf("generic method validation instance not pruned: %v", a.genericMethodInstances)
	}
	if len(a.genericFnInstances[fnTmpl]) != 1 || a.genericFnInstances[fnTmpl]["r"] != realFn {
		t.Fatalf("generic fn validation instance not pruned: %v", a.genericFnInstances)
	}
	if len(a.genericImplStore.validationImpls) != 0 || len(a.genericImplStore.validationMethods) != 0 {
		t.Fatalf("validation marker maps leaked: impls=%v methods=%v", a.genericImplStore.validationImpls, a.genericImplStore.validationMethods)
	}
	if ctx.NominalInfo(probeNom).Copy {
		t.Fatal("probe nominal Copy info leaked after filter")
	}
}

func TestRound12BuiltinTraitFallbackAlternatePathImplications(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	altOrd := hir.TraitKey{PackagePath: "std/prelude", Name: "Ord", Builtin: true}
	altPartialEq := hir.TraitKey{PackagePath: "std/prelude", Name: "PartialEq", Builtin: true}
	canonPartialEq := hir.TraitKey{PackagePath: prelude.PackagePath, Name: "PartialEq", Builtin: true}

	ass := newValidationAssumptions()
	a.addTraitKeyToAssumptions(ass, types.I32, altOrd)
	if !a.assumptionsImplyTraitKey(ass, types.I32, altPartialEq) {
		t.Fatal("alternate-path Ord assumption did not imply alternate-path PartialEq")
	}
	if !a.assumptionsImplyTraitKey(ass, types.I32, canonPartialEq) {
		t.Fatal("alternate-path Ord assumption did not imply canonical PartialEq")
	}
	first := a.builtinTraitFallback(altOrd)
	second := a.builtinTraitFallback(altOrd)
	if first == nil || first != second {
		t.Fatal("builtinTraitFallback must cache fallback traits per analyzer")
	}
}

func TestRound12TakeDirtyUnregisteredTotalOrder(t *testing.T) {
	reg := newValidationRegistry()
	a1 := &Analyzer{packagePath: "same"}
	a2 := &Analyzer{packagePath: "same"}
	reg.markDirty(a2)
	reg.markDirty(a1)
	order1 := reg.takeDirty()
	reg.markDirty(a1)
	reg.markDirty(a2)
	order2 := reg.takeDirty()
	if len(order1) != 2 || len(order2) != 2 || order1[0] != order2[0] || order1[1] != order2[1] {
		t.Fatalf("takeDirty order not deterministic for unregistered analyzers: %v vs %v", order1, order2)
	}
}

func TestRound12ProbeResolveTraitRefIsPureAndCached(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	sentinelSubst := map[string]types.Type{"S": types.I32}
	a.typeSubst = sentinelSubst
	rep := a.reporter
	gi := &genericImpl{owner: a}
	ref := &ast.TraitRef{Segments: []token.Token{{Kind: token.Ident, Text: "Copy"}}}
	subst := map[string]types.Type{"T": types.I64}
	first := a.probeResolveTraitRef(gi, ref, subst)
	if first == nil || first.Name != "Copy" {
		t.Fatalf("probeResolveTraitRef(Copy) = %+v", first)
	}
	if a.typeSubst == nil || len(a.typeSubst) != 1 || a.typeSubst["S"] != types.I32 {
		t.Fatalf("probeResolveTraitRef mutated owner.typeSubst: %v", a.typeSubst)
	}
	if a.reporter != rep {
		t.Fatal("probeResolveTraitRef mutated owner.reporter")
	}
	second := a.probeResolveTraitRef(gi, ref, subst)
	if first != second {
		t.Fatal("probeResolveTraitRef did not reuse cached probe trait")
	}
}

func TestRound12PruneCopyProbeStatePrunesGenericFnInstances(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	tmpl := &genericFn{name: "f"}
	a.genericFnInstances[tmpl] = map[string]*hir.Function{"$copyprobe:f": {Name: "probe"}}
	a.genericFnAssumptionKeys[tmpl] = map[string]string{"$copyprobe:f": "\x00v"}
	pruneCopyProbeState(a)
	if len(a.genericFnInstances) != 0 || len(a.genericFnAssumptionKeys) != 0 {
		t.Fatalf("generic fn probe instances leaked: %v %v", a.genericFnInstances, a.genericFnAssumptionKeys)
	}
}
