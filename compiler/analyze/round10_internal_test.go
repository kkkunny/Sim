package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound10CaptureCopyUsesValidationAssumptions(t *testing.T) {
	source := `trait WhereCopy where Self: Copy {
    fn run(self: Self) -> i32 {
        let f = fn() -> Self { return self }
        let _ = f
        let v = self
        let _ = v
        return 1
    }
}
trait MethodWhere {
    type Item;
    fn keep(self: &Self, x: Self::Item) -> i32 where Self::Item: Copy {
        let f = fn() -> Self::Item { return x }
        let _ = f
        let v = x
        let _ = v
        return 0
    }
}
fn require1<U: WhereCopy>() {}
fn require2<U: MethodWhere>() {}
fn main() {}`
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round10-capture.sim", source))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	found := 0
	seen := make(map[*hir.Function]bool)
	check := func(fn *hir.Function) {
		if fn == nil || seen[fn] {
			return
		}
		seen[fn] = true
		for _, cap := range fn.Captures {
			if cap == nil {
				continue
			}
			if cap.Mode != hir.CaptureCopy {
				t.Fatalf("capture of type %s mode = %v, want copy under trait/method Copy assumption", cap.Type, cap.Mode)
			}
			found++
		}
	}
	for _, fn := range pkg.HiddenFunctions {
		check(fn)
	}
	for _, fn := range analyzer.validationFunctions {
		check(fn)
	}
	if found < 2 {
		t.Fatalf("copy captures found = %d, want at least 2", found)
	}
}

func TestRound10AbstractSelfDetectionRecursesNestedClosures(t *testing.T) {
	ctx := types.NewContext()
	proj := ctx.Projection("pkg::Trait", "Item")
	nestedParam := &hir.Function{
		Params: []*hir.Param{{Local: &hir.Local{Name: "x", Type: types.SelfType}}},
	}
	outer := &hir.Function{
		Result: types.I32,
		Body: &hir.Block{Type: types.UnitType, Stmts: []hir.Stmt{
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.FnExpr{Function: nestedParam}},
		}},
	}
	if !functionContainsAbstractSelf(outer) {
		t.Fatal("nested closure parameter Self was not detected")
	}
	nestedCapture := &hir.Function{
		Captures: []*hir.Capture{{Type: proj}},
	}
	outerCapture := &hir.Function{
		Result: types.I32,
		Body: &hir.Block{Type: types.UnitType, Stmts: []hir.Stmt{
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.FnExpr{Function: nestedCapture}},
		}},
	}
	if !functionContainsAbstractSelf(outerCapture) {
		t.Fatal("nested closure capture projection was not detected")
	}
	// 自引用闭包图必须有限终止且不误报抽象 Self。
	cycle := &hir.Function{Result: types.I32}
	cycle.Body = &hir.Block{Type: types.UnitType, Stmts: []hir.Stmt{
		&hir.ExprStmt{Type: types.UnitType, Value: &hir.FnExpr{Function: cycle}},
	}}
	if functionContainsAbstractSelf(cycle) {
		t.Fatal("cycle without abstract Self falsely reported abstract Self")
	}
}

func TestRound10FailedFirstBoundDoesNotAddAssumption(t *testing.T) {
	rep := report.NewReporter()
	New(rep).Analyze(parseArchitectureTestFile(t, "round10-bounds.sim", `trait A {}
trait B: A {}
fn f<T: B & A>() {}
fn main() {
    f::<i32>();
}`))
	diags := rep.Diagnostics()
	if len(diags) != 2 {
		t.Fatalf("diagnostics = %+v, want two missing-trait-impl diagnostics", diags)
	}
	for i, diag := range diags {
		if diag.Code != report.MissingTraitImpl {
			t.Fatalf("diagnostic %d code = %s, want missing-trait-impl", i, diag.Code)
		}
	}
	if !strings.Contains(diags[0].Message, "`B`") || !strings.Contains(diags[1].Message, "`A`") {
		t.Fatalf("diagnostics = %+v, want B failure not to satisfy A bound", diags)
	}
}

func TestRound10TraitMethodSymbolKeyDistinctFromTopLevel(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round10-symbol.sim", `trait T {
    fn f(self: &Self) -> i32 { return 1 }
}
type S struct {}
impl T for S {}
fn f() -> i32 { return 2 }
fn main() {}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(pkg.Traits) != 1 || len(pkg.Traits[0].Methods) != 1 || len(pkg.Functions) != 2 {
		t.Fatalf("unexpected package shape: traits=%d methods=%d functions=%d", len(pkg.Traits), len(pkg.Traits[0].Methods), len(pkg.Functions))
	}
	methodFn := pkg.Traits[0].Methods[0].Fn
	var topFn *hir.Function
	for _, fn := range pkg.Functions {
		if fn.Name == "f" {
			topFn = fn
		}
	}
	if topFn == nil || methodFn == nil {
		t.Fatalf("missing trait/top-level f: top=%v method=%v", topFn, methodFn)
	}
	if methodFn.Name != "f" || topFn.Name != "f" {
		t.Fatalf("logical names changed: method=%q top=%q", methodFn.Name, topFn.Name)
	}
	if methodFn.Key() == topFn.Key() {
		t.Fatalf("trait method and top-level function share SymbolKey %+v", methodFn.Key())
	}
}

func TestRound10FunctionDependenciesOnlyFollowFunctionSymbols(t *testing.T) {
	key := hir.SymbolKey{PackagePath: "pkg", Name: "f"}
	target := &hir.Function{Name: "f", PackagePath: "pkg"}
	index := map[hir.SymbolKey]*hir.Function{key: target}
	analyzer := &Analyzer{}
	fn := &hir.Function{PackagePath: "pkg", Name: "caller", Body: &hir.Block{
		Type: types.UnitType,
		Stmts: []hir.Stmt{
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.ConstRef{Target: key}},
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.GlobalRef{Target: key}},
		},
	}}
	if deps := analyzer.functionDependencies(fn, index); len(deps) != 0 {
		t.Fatalf("const/global symbol targets produced function deps: %+v", deps)
	}
	fn.Body.Stmts = append(fn.Body.Stmts, &hir.ExprStmt{
		Type: types.UnitType,
		Value: &hir.CallExpr{
			Callee: key,
		},
	})
	deps := analyzer.functionDependencies(fn, index)
	if len(deps) != 1 || deps[0] != target {
		t.Fatalf("function deps = %+v, want only target function", deps)
	}
	fnValue := &hir.Function{PackagePath: "pkg", Name: "value", Body: &hir.Block{
		Type: types.UnitType,
		Stmts: []hir.Stmt{
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.FunctionValueExpr{Target: key}},
		},
	}}
	if deps := analyzer.functionDependencies(fnValue, index); len(deps) != 1 || deps[0] != target {
		t.Fatalf("function value deps = %+v, want target", deps)
	}
	compound := &hir.Function{PackagePath: "pkg", Name: "compound", Body: &hir.Block{
		Type: types.UnitType,
		Stmts: []hir.Stmt{
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.AssignExpr{Compound: &hir.CompoundAssign{Callee: key}}},
		},
	}}
	if deps := analyzer.functionDependencies(compound, index); len(deps) != 1 || deps[0] != target {
		t.Fatalf("compound assign deps = %+v, want target", deps)
	}
}

func TestRound10BuiltinTraitFallbackConsistentForDrop(t *testing.T) {
	dropKey := hir.TraitKey{PackagePath: "std/prelude", Name: "Drop", Builtin: true}
	copyKey := hir.TraitKey{PackagePath: "std/prelude", Name: "Copy", Builtin: true}
	for _, key := range []hir.TraitKey{dropKey, copyKey} {
		trait := builtinTraitFallback(key)
		if trait == nil || trait.Name != key.Name || !trait.Builtin {
			t.Fatalf("builtinTraitFallback(%+v) = %+v", key, trait)
		}
	}
	if builtinTraitFallback(hir.TraitKey{PackagePath: "std/prelude", Name: "NotABuiltin", Builtin: true}) != nil {
		t.Fatal("unknown builtin trait must not have fallback")
	}
	a := newAnalyzer(report.NewReporter(), types.NewContext(), hir.NewSymbolTable())
	ass := newValidationAssumptions()
	a.addTraitKeyToAssumptions(ass, types.I32, dropKey)
	if !a.assumptionsImplyTraitKey(ass, types.I32, dropKey) {
		t.Fatal("Drop assumption did not imply Drop")
	}
}

func TestRound10ValidationHiddenSyncWorklistConverges(t *testing.T) {
	ctx := types.NewContext()
	symbols := hir.NewSymbolTable()
	rep := report.NewReporter()
	a1 := newAnalyzer(rep, ctx, symbols)
	a1.packagePath = "a"
	a1.pkg = &hir.Package{Path: "a"}
	a2 := newAnalyzer(rep, ctx, symbols)
	a2.packagePath = "b"
	a2.pkg = &hir.Package{Path: "b"}
	reg := newValidationRegistry()
	a1.validationRegistry = reg
	reg.registerAnalyzer(a1)
	a2.validationRegistry = reg
	reg.registerAnalyzer(a2)

	dep := &hir.Function{
		Name: "$helper", PackagePath: "b", Result: types.UnitType,
		Body: &hir.Block{Type: types.UnitType},
	}
	root := &hir.Function{
		Name: "root", PackagePath: "a", Result: types.UnitType,
		Body: &hir.Block{Type: types.UnitType, Stmts: []hir.Stmt{
			&hir.ExprStmt{Type: types.UnitType, Value: &hir.CallExpr{Callee: dep.Key()}},
		}},
	}
	a1.pkg.Functions = []*hir.Function{root}
	a2.validationFunctions = []*hir.Function{dep}
	a2.validationFunctionSeen[dep] = true
	reg.active[dep] = true
	reg.owner[dep] = a2
	symbols.AddFunction(root)
	symbols.AddFunction(dep)

	syncValidationHiddenFunctions([]*Analyzer{a1, a2}, reg)
	if reg.active[dep] {
		t.Fatal("reachable validation helper was not promoted by worklist")
	}
	found := false
	for _, fn := range a2.pkg.HiddenFunctions {
		if fn == dep {
			found = true
		}
	}
	if !found {
		t.Fatalf("promoted helper missing from owner package hidden functions: %+v", a2.pkg.HiddenFunctions)
	}
	if len(reg.dirty) != 0 {
		t.Fatalf("dirty worklist not drained: %d", len(reg.dirty))
	}
}

func TestRound10ValidationOnlyActiveUsesSharedRegistry(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round10-active.sim", `fn helper<U>() -> i32 { return 1 }
trait W {
    fn run(self: &Self) -> i32 {
        return helper::<i32>()
    }
}
fn main() {}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if analyzer.validationRegistry == nil {
		t.Fatal("missing validation registry")
	}
	found := false
	for _, fn := range analyzer.validationFunctions {
		if fn == nil {
			continue
		}
		if analyzer.validationRegistry.active[fn] || analyzer.isValidationActive(fn) {
			found = true
		}
	}
	if !found {
		t.Fatal("validation-only functions are not tracked in shared registry active map")
	}
}
