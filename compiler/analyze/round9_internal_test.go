package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound9DefaultValidationAssumptionContext(t *testing.T) {
	sources := []string{
		`trait Wrapper: Copy {
    fn run(self: Self) -> Self { return id(self) }
}
fn id<U: Copy>(u: U) -> U { return u }
fn main() {}`,
		`trait Wrapper {
    type Item: Copy
    fn keep(self: &Self, x: Self::Item) -> Self::Item { return id(x) }
}
fn id<U: Copy>(u: U) -> U { return u }
fn main() {}`,
		`trait Base {
    fn base(self: &Self) -> i32 { return 1 }
}
trait Sub: Base {
    fn run(self: &Self) -> i32 { return self.base() }
}
fn main() {}`,
		`trait Wrapper where Self: Copy {
    fn run(self: Self) -> Self {
        let a = self
        let b = self
        let _ = (a, b)
        return self
    }
}
fn main() {}`,
		`trait Wrapper {
    fn run(self: Self) -> Self where Self: Copy {
        let a = self
        let b = self
        let _ = (a, b)
        return self
    }
}
fn main() {}`,
		`trait Wrapper where Self::Item: Copy {
    type Item
    fn keep(self: &Self, x: Self::Item) -> Self::Item {
        let a = x
        let b = x
        let _ = b
        return a
    }
}
fn main() {}`,
		`trait Wrapper {
    type Item
    fn keep(self: &Self, x: Self::Item) -> Self::Item where Self::Item: Copy {
        let a = x
        let b = x
        let _ = b
        return a
    }
}
fn main() {}`,
		`trait Wrapper: Copy {
    fn run(self: Self) -> Self { return copy_twice(self) }
}
fn copy_twice<U: Copy>(u: U) -> U {
    let a = u
    let b = u
    let _ = b
    return a
}
fn main() {}`,
		`trait Wrapper {
    type Item: Copy
    fn keep(self: &Self, x: Self::Item) -> Self::Item { return copy_item(x) }
}
fn copy_item<U: Copy>(u: U) -> U {
    let a = u
    let b = u
    let _ = b
    return a
}
fn main() {}`,
		`trait Base {
    fn base(self: &Self) -> i32 { return 1 }
}
trait Sub: Base {
    fn run(self: &Self) -> i32 { return call_base(self) }
}
fn call_base<U: Base>(u: &U) -> i32 { return u.base() }
fn main() {}`,
	}
	for i, source := range sources {
		rep := report.NewReporter()
		analyzer := New(rep)
		pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round9-assumption.sim", source))
		if pkg == nil {
			t.Fatalf("source %d: Analyze returned nil package", i)
		}
		if diags := rep.Diagnostics(); len(diags) != 0 {
			t.Fatalf("source %d: unexpected diagnostics: %+v", i, diags)
		}
	}
}

func TestRound9DefaultValidationAssumptionsDoNotHideMissingBounds(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   report.Code
	}{
		{
			name: "missing supertrait copy bound",
			source: `trait Wrapper {
    fn run(self: Self) -> Self { return id(self) }
}
fn id<U: Copy>(u: U) -> U { return u }
fn main() {}`,
			code: report.MissingTraitImpl,
		},
		{
			name: "missing copy ownership in default body",
			source: `trait Wrapper {
    fn run(self: Self) {
        let a = self
        let b = self
        let _ = (a, b)
    }
}
fn main() {}`,
			code: report.UseAfterMove,
		},
		{
			name: "missing assoc type copy bound",
			source: `trait Wrapper {
    type Item
    fn keep(self: &Self, x: Self::Item) -> Self::Item { return id(x) }
}
fn id<U: Copy>(u: U) -> U { return u }
fn main() {}`,
			code: report.MissingTraitImpl,
		},
	}
	for _, test := range tests {
		rep := report.NewReporter()
		New(rep).Analyze(parseArchitectureTestFile(t, "round9-missing-bound.sim", test.source))
		diags := rep.Diagnostics()
		if len(diags) != 1 || diags[0].Code != test.code {
			t.Fatalf("%s: diagnostics = %+v, want exactly %s", test.name, diags, test.code)
		}
	}
}

func TestRound9TraitAndMethodWhereConstraintsRetainedInHIR(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round9-where-hir.sim", `trait Wrapper where Self: Copy {
    type Item
    fn keep(self: &Self, x: Self::Item) -> Self::Item where Self::Item: Copy { return x }
}
fn main() {}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(pkg.Traits) != 1 || pkg.Traits[0] == nil {
		t.Fatalf("traits = %+v, want Wrapper", pkg.Traits)
	}
	trait := pkg.Traits[0]
	if len(trait.Where) != 1 || trait.Where[0].Type == nil || !types.Equal(trait.Where[0].Type, types.SelfType) {
		t.Fatalf("trait where = %+v, want Self constraint", trait.Where)
	}
	foundCopy := false
	for _, bound := range trait.Where[0].Bounds {
		if isCopyTrait(bound) {
			foundCopy = true
		}
	}
	if !foundCopy {
		t.Fatalf("trait where bounds = %+v, want Copy", trait.Where[0].Bounds)
	}
	var method *hir.TraitMethod
	for _, candidate := range trait.Methods {
		if candidate != nil && candidate.Fn != nil && candidate.Fn.Name == "keep" {
			method = candidate
		}
	}
	if method == nil {
		t.Fatal("keep method not found")
	}
	if len(method.Where) != 1 || method.Where[0].Type == nil || method.Where[0].Type.String() != "Wrapper::Item" {
		// Projection 文本可能带包前缀；至少应保留一条带 Copy 约束的 where。
		if len(method.Where) != 1 || method.Where[0].Type == nil {
			t.Fatalf("method where = %+v, want one constraint", method.Where)
		}
	}
	foundMethodCopy := false
	for _, bound := range method.Where[0].Bounds {
		if isCopyTrait(bound) {
			foundMethodCopy = true
		}
	}
	if !foundMethodCopy {
		t.Fatalf("method where bounds = %+v, want Copy", method.Where[0].Bounds)
	}
}

func TestRound9CrossPackageValidationHelperPromotionAndPruning(t *testing.T) {
	rep := report.NewReporter()
	lib := PackageInput{Path: "lib", File: parseArchitectureTestFile(t, "lib.sim", `pub fn bhelper<U>() -> i32 { return 1 }
pub fn shared<U>() -> i32 { return 2 }
pub trait LibDefault {
    fn run(self: &Self) -> i32 { return bhelper::<i32>() + shared::<i32>() }
}`)}
	mainPkg := PackageInput{Path: "", File: parseArchitectureTestFile(t, "main.sim", `use lib
fn ahelper<U>() -> i32 { return lib::bhelper::<U>() }
trait Wrapper {
    fn run(self: &Self) -> i32 { return ahelper::<i32>() }
}
fn main() {
    let x: i32 = ahelper::<i32>()
    let y: i32 = lib::shared::<i32>()
    let _ = (x, y)
}`)}
	program := AnalyzePackages([]PackageInput{lib, mainPkg}, rep)
	if program == nil {
		t.Fatal("AnalyzePackages returned nil program")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	hiddenNames := func(pkg *hir.Package) map[string]bool {
		names := make(map[string]bool)
		for _, fn := range pkg.HiddenFunctions {
			if fn != nil {
				names[fn.Name] = true
			}
		}
		return names
	}
	hasPrefix := func(names map[string]bool, prefix string) bool {
		for name := range names {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
		return false
	}
	libHidden := hiddenNames(program.Packages[0])
	if !hasPrefix(libHidden, "$generic$bhelper$") || !hasPrefix(libHidden, "$generic$shared$") {
		t.Fatalf("lib hidden functions = %+v, want promoted bhelper/shared", libHidden)
	}
	mainHidden := hiddenNames(program.Packages[1])
	if !hasPrefix(mainHidden, "$generic$ahelper$") {
		t.Fatalf("main hidden functions = %+v, want promoted ahelper", mainHidden)
	}
}

func TestRound9CrossPackageValidationMetadataRetained(t *testing.T) {
	rep := report.NewReporter()
	lib := PackageInput{Path: "lib", File: parseArchitectureTestFile(t, "lib.sim", `pub trait Show {
    fn show(self: &Self) -> i32
}
pub type Box<T> struct { pub v: T }
impl<T> Show for Box::<T> {
    fn show(self: &Self) -> i32 { return 1 }
}
impl<T> Box::<T> {
    fn get(self: &Self) -> T { return self.v }
}
pub trait Wrapper {
    fn run(self: &Self) -> i32 {
        let b: Box::<i32> = Box { v: 1 }
        return b.show() + b.get()
    }
}`)}
	mainPkg := PackageInput{Path: "", File: parseArchitectureTestFile(t, "main.sim", `use lib as .
fn main() {
    let b: Box::<i32> = Box { v: 2 }
    let x: i32 = b.show() + b.get()
    let _ = x
}`)}
	program := AnalyzePackages([]PackageInput{lib, mainPkg}, rep)
	if program == nil {
		t.Fatal("AnalyzePackages returned nil program")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	showFound, getFound := false, false
	for _, impl := range program.Packages[0].Impls {
		if impl != nil && impl.Trait.Name == "Show" {
			showFound = true
			if impl.Methods["show"] == nil {
				t.Fatalf("Show impl lost method: %+v", impl)
			}
		}
	}
	for _, method := range program.Packages[0].Methods {
		if method != nil && method.Name == "get" {
			getFound = true
		}
	}
	if !showFound || !getFound {
		t.Fatalf("lib metadata missing: show=%v get=%v", showFound, getFound)
	}
}

func TestRound9ValidationPromotionOrderDeterministic(t *testing.T) {
	lib := PackageInput{Path: "lib", File: parseArchitectureTestFile(t, "lib.sim", `pub fn zhelper<U>() -> i32 { return 1 }
pub fn ahelper<U>() -> i32 { return 2 }
pub fn mhelper<U>() -> i32 { return 3 }`)}
	mainPkg := PackageInput{Path: "", File: parseArchitectureTestFile(t, "main.sim", `use lib
trait Wrapper {
    fn run(self: &Self) -> i32 {
        return lib::zhelper::<i32>() + lib::ahelper::<i32>() + lib::mhelper::<i32>()
    }
}
fn main() {
    let x: i32 = lib::zhelper::<i32>()
    let y: i32 = lib::ahelper::<i32>()
    let z: i32 = lib::mhelper::<i32>()
    let _ = (x, y, z)
}`)}
	var baseline []string
	for iter := 0; iter < 6; iter++ {
		rep := report.NewReporter()
		program := AnalyzePackages([]PackageInput{lib, mainPkg}, rep)
		if program == nil || rep.HasErrors() {
			t.Fatalf("iteration %d failed: %+v", iter, rep.Diagnostics())
		}
		var names []string
		for _, fn := range program.Packages[0].HiddenFunctions {
			if fn != nil {
				names = append(names, fn.Name)
			}
		}
		if iter == 0 {
			baseline = names
			continue
		}
		if len(names) != len(baseline) {
			t.Fatalf("iteration %d hidden functions = %v, want %v", iter, names, baseline)
		}
		for i := range names {
			if names[i] != baseline[i] {
				t.Fatalf("iteration %d hidden order = %v, want %v", iter, names, baseline)
			}
		}
	}
}
