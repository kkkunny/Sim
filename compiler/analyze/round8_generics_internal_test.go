package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func TestRound8DefaultValidationAbstractHelperGraphDoesNotLeak(t *testing.T) {
	sources := []string{
		`trait Wrapper<T> {
    fn run(self: &Self) -> i32 {
        return helper::<Self>()
    }
}
fn helper<U>() -> i32 {
    let _: Option::<U> = Option::None;
    return 1
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
		`fn helper<U>(u: U) -> U { return u }
trait Wrapper<T> {
    type Item;
    fn keep(self: &Self, x: Self::Item) -> Self::Item {
        return helper(x)
    }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
		`fn inner<U>(u: U) -> U { return u }
fn helper<U>(u: U) -> U { return inner(u) }
trait Wrapper<T> {
    type Item;
    fn keep(self: &Self, x: Self::Item) -> Self::Item {
        return helper(x)
    }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
	}
	for i, source := range sources {
		rep := report.NewReporter()
		analyzer := New(rep)
		pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-abstract-helper.sim", source))
		if pkg == nil {
			t.Fatalf("source %d: Analyze returned nil package", i)
		}
		if diags := rep.Diagnostics(); len(diags) != 0 {
			t.Fatalf("source %d: unexpected diagnostics: %+v", i, diags)
		}
		for _, fn := range pkg.HiddenFunctions {
			if fn == nil {
				continue
			}
			if functionContainsAbstractSelf(fn) {
				t.Fatalf("source %d: hidden function %q leaks abstract Self/Projection", i, fn.Name)
			}
			if strings.HasPrefix(fn.Name, "$generic$") || strings.HasPrefix(fn.Name, "$closure$") || strings.HasPrefix(fn.Name, "$zero$") {
				t.Fatalf("source %d: validation-only helper %q leaked into package hidden functions", i, fn.Name)
			}
		}
		foundAbstractValidationHelper := false
		for _, fn := range analyzer.validationFunctions {
			if fn == nil || !strings.Contains(fn.Name, "$generic$helper") {
				continue
			}
			if functionContainsAbstractSelf(fn) {
				foundAbstractValidationHelper = true
			}
		}
		if !foundAbstractValidationHelper {
			t.Fatalf("source %d: abstract validation helper was not detected by functionContainsAbstractSelf", i)
		}
	}
}

func TestRound8DefaultValidationConcreteHelperGraphDoesNotLeak(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-concrete-helper.sim", `fn inner<U>() -> i32 {
    let f = fn() -> i32 { return 1 }
    return f()
}
fn helper<U>() -> i32 {
    return inner::<U>()
}
trait Wrapper<T> {
    fn run(self: &Self) -> i32 { return helper::<i32>() }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	for _, fn := range pkg.HiddenFunctions {
		if fn == nil {
			continue
		}
		if strings.HasPrefix(fn.Name, "$generic$") || strings.HasPrefix(fn.Name, "$closure$") {
			t.Fatalf("validation-only concrete helper %q leaked into package hidden functions", fn.Name)
		}
	}
	if len(pkg.Methods) != 0 || len(pkg.Impls) != 0 {
		for _, method := range pkg.Methods {
			if method != nil && method.Fn != nil && strings.HasPrefix(method.Fn.Name, "$method$") {
				t.Fatalf("validation-only method %q leaked into package methods", method.Fn.Name)
			}
		}
	}
	foundHelper := false
	for _, fn := range analyzer.validationFunctions {
		if fn != nil && strings.HasPrefix(fn.Name, "$generic$helper") {
			foundHelper = true
		}
	}
	if !foundHelper {
		t.Fatal("expected concrete helper instantiation to be tracked as validation-only")
	}
}

func TestRound8DefaultValidationConcreteHelperSharedWithRealCodeStaysHidden(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-shared-helper.sim", `fn helper<U>() -> i32 {
    let f = fn() -> i32 { return 1 }
    return f()
}
trait Wrapper<T> {
    fn run(self: &Self) -> i32 { return helper::<i32>() }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {
    let x: i32 = helper::<i32>()
    let _ = x
}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	helpers, closures := 0, 0
	for _, fn := range pkg.HiddenFunctions {
		if fn == nil {
			continue
		}
		if strings.HasPrefix(fn.Name, "$generic$helper") {
			helpers++
		}
		if strings.HasPrefix(fn.Name, "$closure$") {
			closures++
		}
	}
	if helpers != 1 || closures != 1 {
		t.Fatalf("shared real helper hidden functions = %d generic helper, %d closure; want 1 and 1", helpers, closures)
	}
}

func TestRound8AbstractTypeDetectionCoversTypedExprFields(t *testing.T) {
	ctx := types.NewContext()
	proj := ctx.Projection("pkg::Trait", "Item")
	nested := ctx.Tuple([]types.Type{types.SelfType, ctx.Ref(proj, false)})
	if !typeContainsAbstractSelf(nested) {
		t.Fatal("nested Self/Projection container was not detected")
	}
	fnType := ctx.Function([]types.Type{proj}, types.I32)
	exprs := []struct {
		name string
		expr hir.Expr
	}{
		{"block", &hir.BlockExpr{Type: proj}},
		{"if", &hir.IfExpr{Type: proj}},
		{"str", &hir.StrLit{Type: proj}},
		{"const", &hir.ConstRef{Type: proj}},
		{"global", &hir.GlobalRef{Type: proj}},
		{"function", &hir.FunctionValueExpr{Type: fnType}},
		{"call", &hir.CallExpr{Type: types.I32, CalleeType: fnType}},
		{"assign", &hir.AssignExpr{TargetType: proj}},
		{"compound-assign", &hir.AssignExpr{TargetType: types.I32, Compound: &hir.CompoundAssign{CalleeType: fnType}}},
		{"binary", &hir.BinaryExpr{Type: types.I32, OperandType: proj}},
		{"for", &hir.ForExpr{Type: proj}},
		{"match", &hir.MatchExpr{Type: types.I32, ScrutineeType: proj}},
		{"logical", &hir.LogicalExpr{Type: proj}},
		{"index", &hir.IndexExpr{Type: types.I32, BaseType: proj}},
		{"array", &hir.ArrayLit{Type: proj}},
		{"tuple", &hir.TupleLit{Type: proj}},
		{"struct", &hir.StructLit{Type: proj}},
		{"enum", &hir.EnumLit{Type: proj}},
		{"field", &hir.FieldExpr{Type: types.I32, BaseType: proj}},
		{"borrow", &hir.BorrowExpr{Type: proj}},
		{"deref", &hir.DerefExpr{Type: proj}},
		{"cast-source", &hir.CastExpr{Source: proj, Type: types.I32}},
		{"cast", &hir.CastExpr{Source: types.I32, Type: proj}},
		{"unary", &hir.UnaryExpr{Type: proj}},
		{"fn", &hir.FnExpr{Type: fnType}},
		{"capture", &hir.CaptureRef{Type: proj}},
	}
	for _, test := range exprs {
		fn := &hir.Function{
			Result: types.I32,
			Body: &hir.Block{
				Type: types.UnitType,
				Stmts: []hir.Stmt{
					&hir.ExprStmt{Type: types.UnitType, Value: test.expr},
				},
			},
		}
		if !functionContainsAbstractSelf(fn) {
			t.Fatalf("function with abstract type in %s expr field was not detected", test.name)
		}
	}
	stmts := []struct {
		name  string
		stmt  hir.Stmt
		block bool
	}{
		{"discard", &hir.DiscardStmt{Type: proj}, false},
		{"expr-stmt", &hir.ExprStmt{Type: proj}, false},
		{"block", nil, true},
	}
	for _, test := range stmts {
		body := &hir.Block{Type: types.UnitType}
		if test.block {
			body.Stmts = []hir.Stmt{&hir.BlockStmt{Block: &hir.Block{Type: proj}}}
		} else {
			body.Stmts = []hir.Stmt{test.stmt}
		}
		fn := &hir.Function{Result: types.I32, Body: body}
		if !functionContainsAbstractSelf(fn) {
			t.Fatalf("function with abstract type in %s was not detected", test.name)
		}
	}
	patterns := []struct {
		name string
		pat  hir.Pattern
	}{
		{"literal", &hir.LiteralPattern{Type: proj}},
		{"variant", &hir.VariantPattern{EnumType: proj}},
	}
	for _, test := range patterns {
		fn := &hir.Function{
			Result: types.I32,
			Body: &hir.Block{
				Type: types.UnitType,
				Stmts: []hir.Stmt{&hir.ExprStmt{
					Type: types.UnitType,
					Value: &hir.MatchExpr{
						Type: types.I32,
						Arms: []*hir.MatchArm{{Pattern: test.pat}},
					},
				}},
			},
		}
		if !functionContainsAbstractSelf(fn) {
			t.Fatalf("function with abstract type in %s pattern was not detected", test.name)
		}
	}
	captureFn := &hir.Function{Result: types.I32, Captures: []*hir.Capture{{Type: proj}}}
	if !functionContainsAbstractSelf(captureFn) {
		t.Fatal("function with abstract capture type was not detected")
	}
}

func TestRound8SpeculativeTraitRefsWithSelfArgsStayContextDependent(t *testing.T) {
	sources := []string{
		`trait Consume<T> { fn take(self: &Self, x: T); }
trait Caller {
    type Item;
    fn go(self: &Self) where Self: Consume::<Self::Item>;
}
fn main() {}`,
		`trait Consume<T> { fn take(self: &Self, x: T); }
trait Caller<T> {
    type Item;
    fn go(self: &Self) where Self: Consume::<Self::Item>;
}
fn require<U: Caller::<i32>>() {}
fn main() {}`,
		`trait Consume<T> { fn take(self: &Self, x: T); }
trait Caller {
    type Item;
    fn go(self: &Self) where Self: Consume::<Self::Item>;
}
type S struct {}
impl Consume::<i32> for S {
    fn take(self: &Self, x: i32) { let _ = x }
}
impl Caller for S {
    type Item = i32;
    fn go(self: &Self) where Self: Consume::<Self::Item> {
        self.take(1);
    }
}
fn main() {}`,
		`trait Consume<T> { fn take(self: &Self, x: T); }
trait Caller {
    type Item;
    fn keep(self: &Self, x: Self::Item) -> Self::Item { return x }
    fn go(self: &Self) where Self: Consume::<Self::Item>;
}
fn main() {}`,
	}
	for i, source := range sources {
		rep := report.NewReporter()
		analyzer := New(rep)
		pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-self-args.sim", source))
		if pkg == nil {
			t.Fatalf("source %d: Analyze returned nil package", i)
		}
		if diags := rep.Diagnostics(); len(diags) != 0 {
			t.Fatalf("source %d: unexpected diagnostics: %+v", i, diags)
		}
	}
}

func TestRound8CopyProbeAliasTypeCacheDoesNotLeak(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-copy-alias-probe.sim", `type Alias<T> = i32
trait Base<X> {}
type Box<U> struct { pub v: U }
impl<U: Base::<Alias::<U>> & Copy> Copy for Box::<U> {}
fn main() {}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	for tmpl, instances := range analyzer.genericTypeInstances {
		for key, instance := range instances {
			if keyReferencesSyntheticProbe(key) || typeReferencesSyntheticProbe(instance) {
				t.Fatalf("generic type instance for %s leaked synthetic alias key=%q instance=%v", tmpl.name, key, instance)
			}
		}
	}
}

func TestRound8ConstGenericImplParamShadowedByLocalDoesNotCountOutside(t *testing.T) {
	rep := report.NewReporter()
	analyzer := New(rep)
	pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-const-shadow.sim", `trait Has {
    type A
    fn f(self: &Self)
}
type X struct {}
impl<const N: usize> Has for X {
    type A = i32
    fn f(self: &Self) {
        let N: i32 = 1
        let _ = N
        let g = fn(N: i32) -> i32 { return N }
        let _ = g
        match (1, 2) {
            (N, _) => { let _ = N }
        }
    }
}
fn main() {}`))
	if pkg == nil {
		t.Fatal("Analyze returned nil package")
	}
	if diags := rep.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestRound8DefaultValidationMethodAndImplArtifactsDoNotLeak(t *testing.T) {
	sources := []string{
		`type Holder struct { pub v: i32 }
impl Holder {
    fn pick<U>(self: &Self) -> i32 { return self.v }
}
trait Wrapper<T> {
    fn run(self: &Self) -> i32 {
        let h = Holder { v: 1 }
        return h.pick::<T>()
    }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
		`trait Show { fn show(self: &Self) -> i32; }
type Box<U> struct { pub v: U }
impl<U> Show for Box::<U> {
    fn show(self: &Self) -> i32 { return 1 }
}
trait Wrapper<T> {
    fn run(self: &Self) -> i32 {
        let b: Box::<i32> = Box { v: 1 }
        return b.show()
    }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
		`trait Wrapper<T> {
    fn run(self: &Self) -> i32 {
        let z: () -> i32
        return z()
    }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
	}
	for i, source := range sources {
		rep := report.NewReporter()
		analyzer := New(rep)
		pkg := analyzer.Analyze(parseArchitectureTestFile(t, "round8-validation-artifacts.sim", source))
		if pkg == nil {
			t.Fatalf("source %d: Analyze returned nil package", i)
		}
		if diags := rep.Diagnostics(); len(diags) != 0 {
			t.Fatalf("source %d: unexpected diagnostics: %+v", i, diags)
		}
		for _, fn := range pkg.HiddenFunctions {
			if fn == nil {
				continue
			}
			if strings.HasPrefix(fn.Name, "$generic$") || strings.HasPrefix(fn.Name, "$method$") ||
				strings.HasPrefix(fn.Name, "$closure$") || strings.HasPrefix(fn.Name, "$zero$") {
				t.Fatalf("source %d: validation-only hidden function %q leaked", i, fn.Name)
			}
		}
		for _, method := range pkg.Methods {
			if method != nil && analyzer.isValidationOnlyMethod(method) {
				t.Fatalf("source %d: validation-only method %q leaked into package", i, method.Name)
			}
			if method != nil && method.Fn != nil && strings.HasPrefix(method.Fn.Name, "$method$") {
				t.Fatalf("source %d: validation-only method function %q leaked into package", i, method.Fn.Name)
			}
		}
		for _, impl := range pkg.Impls {
			if impl != nil && analyzer.isValidationOnlyImpl(impl) {
				t.Fatalf("source %d: validation-only impl for %s leaked into package", i, impl.SelfType)
			}
		}
		if len(analyzer.validationFunctions) == 0 {
			t.Fatalf("source %d: expected validation-only functions to be tracked", i)
		}
	}
}
