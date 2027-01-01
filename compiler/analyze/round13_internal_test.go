package analyze

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound13MarkerFixpointExplicitExhaustion(t *testing.T) {
	rep := report.NewReporter()
	a := New(rep)
	a.Analyze(parseArchitectureTestFile(t, "round13-marker.sim", `type Box<T> struct { pub v: T }
impl<T> Drop for Box::<T> {
    fn drop(self: &mut Self) {}
}
fn main() {
    let b: Box::<i32> = Box { v: 1 }
    let _ = b
}
`))
	if rep.HasErrors() {
		t.Fatalf("unexpected analysis errors: %+v", rep.Diagnostics())
	}
	var removed bool
	for gi, instances := range a.genericImplInstances {
		if gi == nil || gi.trait == nil || !isDropTrait(gi.trait.Key()) {
			continue
		}
		for key := range instances {
			delete(instances, key)
			removed = true
		}
	}
	if !removed {
		t.Fatal("expected a materialized generic Drop impl instance")
	}
	if applyProjectMarkerFixpointWithLimit([]*Analyzer{a}, 1) {
		t.Fatal("marker fixpoint with limit 1 reported convergence despite pending work")
	}
	if !applyProjectMarkerFixpointWithLimit([]*Analyzer{a}, 4) {
		t.Fatal("marker fixpoint did not converge after recreating Drop impl")
	}
}

func TestRound13HiddenSyncBudgetFailureClearsQueue(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	rep := report.NewReporter()
	a := newAnalyzer(rep, ctx, symbols)
	a.packagePath = "a"
	a.pkg = &hir.Package{Path: "a"}
	reg := newValidationRegistry()
	a.validationRegistry = reg
	reg.registerAnalyzer(a)
	if syncValidationHiddenFunctionsWithBudget([]*Analyzer{a}, reg, 0) {
		t.Fatal("sync with zero budget unexpectedly succeeded")
	}
	if len(reg.dirty) != 0 {
		t.Fatalf("dirty queue not cleared on failure: %v", reg.dirty)
	}
}

func TestRound13TakeDirtyStableAcrossRegistries(t *testing.T) {
	order := func() []int {
		reg := newValidationRegistry()
		a1 := &Analyzer{packagePath: "same"}
		a2 := &Analyzer{packagePath: "same"}
		reg.markDirty(a2)
		reg.markDirty(a1)
		got := reg.takeDirty()
		if len(got) != 2 {
			t.Fatalf("takeDirty returned %d entries", len(got))
		}
		result := make([]int, len(got))
		for i, a := range got {
			switch a {
			case a1:
				result[i] = 1
			case a2:
				result[i] = 2
			default:
				t.Fatalf("unexpected analyzer %p", a)
			}
		}
		return result
	}
	first := order()
	second := order()
	if first[0] != second[0] || first[1] != second[1] {
		t.Fatalf("takeDirty order changed across constructions: %v vs %v", first, second)
	}
}

func TestRound13ResetProbeNominalInfosClearsCacheWithEmptyNominals(t *testing.T) {
	store := &genericImplStore{
		probeTraitCache: map[probeTraitCacheKey]probeTraitCacheEntry{
			{validationScope: 3}: {valid: true},
		},
	}
	resetProbeNominalInfos(types.NewContext(), store)
	if len(store.probeTraitCache) != 0 {
		t.Fatalf("probeTraitCache not cleared when probeNominals empty: %v", store.probeTraitCache)
	}
}

func TestRound13ProbeOwnerContextTokenTracksResolutionState(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	base := probeOwnerContextToken(a)
	a.currentImpl = &hir.TraitImpl{}
	withImpl := probeOwnerContextToken(a)
	if withImpl == base {
		t.Fatal("probe context token ignored currentImpl")
	}
	a.implSelf = types.I32
	withSelf := probeOwnerContextToken(a)
	if withSelf == withImpl {
		t.Fatal("probe context token ignored implSelf")
	}
	a.typeSubst = map[string]types.Type{"T": types.I32}
	if got := probeOwnerContextToken(a); got == withSelf {
		t.Fatal("probe context token ignored typeSubst")
	}
}

func TestRound13ValidationScopePrunesCachesAndParentMap(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	store := a.genericImplStore
	restore := a.enterValidationOnlyContext()
	scope := a.currentValidationScopeID()
	if scope == 0 {
		t.Fatal("validation scope id must be non-zero")
	}
	store.probeTraitCache = map[probeTraitCacheKey]probeTraitCacheEntry{
		{validationScope: scope}:     {valid: true},
		{validationScope: scope + 1}: {valid: true},
	}
	store.validationScopes[scope] = 0
	tmpl := &genericType{name: "T", owner: a}
	sig := validationAssumptionSignature(a)
	setGenericAssumptionKey(a.genericTypeAssumptionKeys, tmpl, "k", sig)
	if len(a.genericTypeAssumptionKeys[tmpl]) == 0 {
		t.Fatal("scoped assumption signature was not recorded")
	}
	restore()
	if len(a.genericTypeAssumptionKeys) != 0 {
		t.Fatalf("scoped assumption signature leaked after exit: %v", a.genericTypeAssumptionKeys)
	}
	if len(store.probeTraitCache) != 1 {
		t.Fatalf("probe cache entries for exited scope not pruned: %v", store.probeTraitCache)
	}
	if _, ok := store.validationScopes[scope]; ok {
		t.Fatal("validation parent map entry was not pruned on scope exit")
	}
	if len(a.validationRegistry.scopeAssumptionKeys) != 0 {
		t.Fatalf("scope assumption index not pruned: %v", a.validationRegistry.scopeAssumptionKeys)
	}
}

func TestRound13MemoCacheInvalidatesOnMarkerAndImplChanges(t *testing.T) {
	ctx := types.NewContext()
	a := newAnalyzer(report.NewReporter(), ctx, hir.NewSymbolTable())
	a.genericImplStore = &genericImplStore{}

	nom := ctx.Nominal(types.NominalKey{PackagePath: "p", Name: "N"})
	ass := newValidationAssumptions()
	if a.isCopyUnderAssumptions(nom, ass) {
		t.Fatal("new nominal unexpectedly Copy")
	}
	ctx.SetNominalInfo(nom, types.NominalInfo{Copy: true})
	if !a.isCopyUnderAssumptions(nom, ass) {
		t.Fatal("stale false copy memo survived Copy marker change")
	}

	trait := &hir.Trait{Name: "Trait", PackagePath: "p"}
	target := ctx.Nominal(types.NominalKey{PackagePath: "p", Name: "M"})
	ass2 := newValidationAssumptions()
	if a.typeImplementsTraitWithAssumptions(trait, target, ass2, newAssumptionEvalState()) {
		t.Fatal("unexpected trait implementation before adding impl")
	}
	a.globalImpls = append(a.globalImpls, &hir.TraitImpl{Trait: trait.Key(), SelfType: target})
	if !a.typeImplementsTraitWithAssumptions(trait, target, ass2, newAssumptionEvalState()) {
		t.Fatal("stale false trait memo survived impl addition")
	}
}

func TestRound13ValidationSignatureIncludesOwnerScopeStack(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	owner := newAnalyzer(report.NewReporter(), ctx, symbols)
	requester := newAnalyzer(report.NewReporter(), ctx, symbols)
	owner.genericImplStore = &genericImplStore{}

	owner.validationScopeStack = []uint64{7}
	owner.validationOnlyDepth = 1
	sig := validationAssumptionSignatureFor(owner, requester)
	ids := parseSignatureScopeIDs(sig)
	found := false
	for _, id := range ids {
		if id == "7" {
			found = true
		}
	}
	if !found {
		t.Fatalf("signature %q did not encode owner validation scope stack: %v", sig, ids)
	}
	owner.validationScopeStack = []uint64{8}
	other := validationAssumptionSignatureFor(owner, requester)
	if other == sig {
		t.Fatal("signature did not change with owner validation scope identity")
	}
}

func TestRound13SelfInstantiationDoesNotDuplicateScopeStack(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	a.validationScopeStack = []uint64{5}
	a.validationOnlyDepth = 1
	env := a.enterInstantiation(a)
	if len(a.validationScopeStack) != 1 || a.validationScopeStack[0] != 5 {
		t.Fatalf("self instantiation duplicated validation scope stack: %v", a.validationScopeStack)
	}
	env.restore()
	if len(a.validationScopeStack) != 1 || a.validationScopeStack[0] != 5 {
		t.Fatalf("restore corrupted validation scope stack: %v", a.validationScopeStack)
	}
}

func TestRound13FilterValidationMetadataAcrossClearsAllStores(t *testing.T) {
	a1 := New(report.NewReporter())
	a2 := New(report.NewReporter())
	a1.genericImplStore = &genericImplStore{}
	a2.genericImplStore = &genericImplStore{}
	a1.genericMethodStore = &genericMethodStore{}
	a2.genericMethodStore = &genericMethodStore{}

	for _, a := range []*Analyzer{a1, a2} {
		a.pkg = &hir.Package{}
		impl := &hir.TraitImpl{PackagePath: "p", SelfType: types.I32}
		a.genericImplStore.validationImpls = map[*hir.TraitImpl]bool{impl: true}
		a.genericImplStore.validationImplScopes = map[*hir.TraitImpl]uint64{impl: 4}
		probeNom := a.typeCtx.Nominal(types.NominalKey{PackagePath: copyProbePackagePath, Name: "probe"})
		a.typeCtx.SetNominalInfo(probeNom, types.NominalInfo{Copy: true})
		a.genericImplStore.probeNominals = map[*types.Nominal]bool{probeNom: true}
		a.genericImplStore.probeTraitCache = map[probeTraitCacheKey]probeTraitCacheEntry{{validationScope: 4}: {valid: true}}
	}
	px := probeNominalForTest(a1)
	filterValidationMetadataAcross([]*Analyzer{a1, a2})
	if len(a1.genericImplStore.validationImpls) != 0 || len(a2.genericImplStore.validationImpls) != 0 {
		t.Fatal("validation impl markers leaked across analyzers")
	}
	if len(a1.genericImplStore.probeTraitCache) != 0 || len(a2.genericImplStore.probeTraitCache) != 0 {
		t.Fatal("probe trait caches leaked across analyzers")
	}
	if px != nil && a1.typeCtx.NominalInfo(px).Copy {
		t.Fatal("probe nominal Copy marker leaked across analyzers")
	}
}

func probeNominalForTest(a *Analyzer) *types.Nominal {
	for nominal := range a.genericImplStore.probeNominals {
		return nominal
	}
	return nil
}

func TestRound13ImplyMemoInvalidatedByProbeTraitState(t *testing.T) {
	a := New(report.NewReporter())
	a.genericImplStore = &genericImplStore{}
	ass := newValidationAssumptions()
	assumed := hir.TraitKey{PackagePath: "p", Name: "Child"}
	parent := hir.TraitKey{PackagePath: "p", Name: "Parent"}
	a.addTraitKeyToAssumptions(ass, types.I32, assumed)
	if a.assumptionsImplyTraitKey(ass, types.I32, parent) {
		t.Fatal("parent unexpectedly implied before trait relation exists")
	}
	a.genericImplStore.probeTraits = map[hir.TraitKey]*hir.Trait{
		assumed: {Name: "Child", PackagePath: "p", Supertraits: []hir.TraitKey{parent}},
		parent:  {Name: "Parent", PackagePath: "p"},
	}
	if !a.assumptionsImplyTraitKey(ass, types.I32, parent) {
		t.Fatal("stale imply memo ignored probe trait supertrait state change")
	}
}

func TestRound13AssumptionSignatureKeysAreInjectiveForTraitKeys(t *testing.T) {
	a1 := New(report.NewReporter())
	a2 := New(report.NewReporter())
	ass1 := newValidationAssumptions()
	ass1.byType["T"] = map[hir.TraitKey]bool{{PackagePath: "a", Name: "b|c"}: true}
	ass2 := newValidationAssumptions()
	ass2.byType["T"] = map[hir.TraitKey]bool{{PackagePath: "a|b", Name: "c"}: true}
	a1.typeAssumptions = ass1
	a2.typeAssumptions = ass2
	if validationAssumptionSignature(a1) == validationAssumptionSignature(a2) {
		t.Fatal("signature collided for distinct trait key components")
	}
}

func TestRound13PostFinalMarkerFixpointIsNoOp(t *testing.T) {
	rep := report.NewReporter()
	a := New(rep)
	a.Analyze(parseArchitectureTestFile(t, "round13-final.sim", `type D<T> struct { pub v: T }
impl<T> Drop for D::<T> {
    fn drop(self: &mut Self) {}
}
fn main() {
    let d: D::<i32> = D { v: 1 }
    let _ = d
}
`))
	if rep.HasErrors() {
		t.Fatalf("unexpected analysis errors: %+v", rep.Diagnostics())
	}
	before := markerStateForAnalyzers([]*Analyzer{a})
	if !applyProjectMarkerFixpoint([]*Analyzer{a}) {
		t.Fatal("post-final marker fixpoint did not converge")
	}
	after := markerStateForAnalyzers([]*Analyzer{a})
	if after != before {
		t.Fatalf("post-final marker fixpoint changed HIR state: before=%+v after=%+v", before, after)
	}
}

func TestRound13GenericTypeRevalidationGuardReentryFails(t *testing.T) {
	rep := report.NewReporter()
	a := New(rep)
	a.Analyze(parseArchitectureTestFile(t, "round13-reval.sim", `trait M {}
type S struct {}
impl M for S {}
type Wrap<T: M> struct { pub v: T }
fn main() {
    let w: Wrap::<S> = Wrap { v: S {} }
    let _ = w
}
`))
	if rep.HasErrors() {
		t.Fatalf("unexpected analysis errors: %+v", rep.Diagnostics())
	}
	tmpl := a.genericTypes["Wrap"]
	if tmpl == nil {
		t.Fatal("missing Wrap template")
	}
	instances := a.genericTypeInstances[tmpl]
	if len(instances) == 0 {
		t.Fatal("missing Wrap instance")
	}
	var key string
	var args []types.Type
	for k, inst := range instances {
		key = k
		if n, ok := inst.(*types.Nominal); ok {
			args = append([]types.Type(nil), n.TypeArgs...)
		}
	}
	delete(a.genericTypeAssumptionKeys[tmpl], key)
	revalKey := genericTypeRevalidationKey{tmpl: tmpl, key: key}
	a.genericTypeRevalidating[revalKey] = true
	if got := tmpl.owner.instantiateGenericType(tmpl, args, a, parseArchitectureTestFile(t, "x.sim", "fn main() {}").Decls[0].Position()); got != nil {
		t.Fatal("guard-hit revalidation returned an instance instead of cycle failure")
	}
	delete(a.genericTypeRevalidating, revalKey)
	if got := tmpl.owner.instantiateGenericType(tmpl, args, a, parseArchitectureTestFile(t, "x.sim", "fn main() {}").Decls[0].Position()); got == nil {
		t.Fatal("revalidation failed after guard cleared")
	}
}

func TestRound13ResolveTraitRefPatternPreservesArityDiagnostic(t *testing.T) {
	rep := report.NewReporter()
	a := New(rep)
	a.Analyze(parseArchitectureTestFile(t, "round13-arity.sim", `trait G<T> {}
fn main() {}
`))
	rep = report.NewReporter()
	a.reporter = rep
	ref := &ast.TraitRef{Segments: []token.Token{{Kind: token.Ident, Text: "G"}}}
	if got := a.resolveTraitRefPattern(a, ref, nil, nil, nil); got != nil {
		t.Fatal("wrong-arity generic trait reference unexpectedly resolved")
	}
	found := false
	for _, diag := range rep.Diagnostics() {
		if diag.Code == report.InvalidTypeArguments {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected invalid-type-arguments diagnostic, got %+v", rep.Diagnostics())
	}
}

func TestRound13ResolveTraitRefPatternPreservesPrivateDiagnostic(t *testing.T) {
	rep := report.NewReporter()
	a := New(rep)
	rep = report.NewReporter()
	a.reporter = rep
	exp := &packageExports{
		Path:          "lib",
		GenericTraits: map[string]*genericTrait{},
	}
	tmpl := &genericTrait{
		name:        "Secret",
		packagePath: "lib",
		decl:        &ast.TraitDecl{Pub: false},
	}
	exp.GenericTraits["Secret"] = tmpl
	a.projectPackages = map[string]*packageExports{"lib": exp}
	ref := &ast.TraitRef{Segments: []token.Token{
		{Kind: token.Ident, Text: "lib"},
		{Kind: token.Ident, Text: "Secret"},
	}, Args: nil}
	// resolveGenericTraitTemplate reports private after resolving external package;
	// give the private template one parameter so arity is not the reported error.
	tmpl.params = []*ast.TypeParam{{Name: token.Token{Kind: token.Ident, Text: "T"}}}
	// Trigger private-trait path with matching arity.
	ref.Args = []ast.TypeExpr{&ast.TypeName{Name: token.Token{Kind: token.Ident, Text: "i32"}}}
	if got := a.resolveTraitRefPattern(a, ref, nil, nil, nil); got != nil {
		t.Fatal("private generic trait reference unexpectedly resolved")
	}
	found := false
	for _, diag := range rep.Diagnostics() {
		if diag.Code == report.PrivateItem {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected private-item diagnostic, got %+v", rep.Diagnostics())
	}
}
