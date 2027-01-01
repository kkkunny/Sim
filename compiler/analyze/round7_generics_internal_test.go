package analyze

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestRound7DefaultValidationDoesNotLeakValidationClosures(t *testing.T) {
	sources := []string{
		`trait Wrapper<T> {
    fn run(self: &Self, x: T) -> i32 {
        let f = fn() -> i32 { let _ = self; return 2 }
        return f()
    }
}
fn require<U: Wrapper::<i32>>() {}
fn main() {}`,
		`trait Wrapper<T> {
    fn run(self: &Self, x: T) -> i32 {
        let f = fn() -> i32 { let _ = self; return 2 }
        return f()
    }
}
type S struct {}
impl Wrapper::<i32> for S {
    fn run(self: &Self, x: i32) -> i32 { return x }
}
fn main() {}`,
		`trait Wrapper<T> {
    fn run(self: &Self, x: T) -> i32 {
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
		pkg := analyzer.Analyze(parseArchitectureTestFile(t, "default-validation-leak.sim", source))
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
			if strings.HasPrefix(fn.Name, "$closure$") || strings.HasPrefix(fn.Name, "$zero$") {
				t.Fatalf("source %d: validation-only hidden function %q leaked into package", i, fn.Name)
			}
			if functionContainsAbstractSelf(fn) {
				t.Fatalf("source %d: hidden function %q references abstract Self", i, fn.Name)
			}
		}
		if len(analyzer.validationFunctions) == 0 {
			t.Fatalf("source %d: expected validation-only functions to be tracked for final checks", i)
		}
	}
}

func TestRound7DefaultValidationFixedPointAcrossAnalyzers(t *testing.T) {
	lib := PackageInput{Path: "lib", File: parseArchitectureTestFile(t, "lib.sim", `pub trait Inner<A, B> {
    fn keep(self: &Self, a: A, b: B) -> A {
        return true
    }
}
`)}
	mainPkg := PackageInput{Path: "", File: parseArchitectureTestFile(t, "main.sim", `use lib

fn need<U: lib::Inner::<U, i32>>() {}

trait Outer<T> {
    fn run(self: &Self, x: T) {
        need::<T>();
    }
}

fn require<X: Outer::<i32>>() {}

fn main() {}
`)}
	rep := report.NewReporter()
	program := AnalyzePackages([]PackageInput{lib, mainPkg}, rep)
	if program == nil {
		t.Fatal("AnalyzePackages returned nil program")
	}
	foundDefaultError := false
	for _, diag := range rep.Diagnostics() {
		if diag.Code == report.ReturnTypeMismatch && strings.Contains(diag.Message, "i32") {
			foundDefaultError = true
		}
	}
	if !foundDefaultError {
		t.Fatalf("transitively instantiated generic trait default was not validated: %+v", rep.Diagnostics())
	}
	for _, pkg := range program.Packages {
		if pkg == nil {
			continue
		}
		for _, fn := range pkg.HiddenFunctions {
			if fn != nil && functionContainsAbstractSelf(fn) {
				t.Fatalf("package %q leaked hidden function %q with abstract Self", pkg.Path, fn.Name)
			}
		}
	}
}

func TestRound7ParamScannerPathPrefixes(t *testing.T) {
	ident := func(name string) token.Token {
		return token.Token{Kind: token.Ident, Text: name}
	}
	self := token.Token{Kind: token.SelfType, Text: "Self"}
	params := map[string]*ast.TypeParam{
		"std":  {Name: ident("std")},
		"pkg":  {Name: ident("pkg")},
		"T":    {Name: ident("T")},
		"Self": {Name: self},
		"N":    {Name: ident("N"), IsConst: true},
	}
	analyzer := New(report.NewReporter())
	analyzer.projectPackages = map[string]*packageExports{
		"std/prelude": {Path: "std/prelude"},
	}
	analyzer.imports = map[string]*packageExports{
		"pkg": {Path: "pkg"},
	}

	runType := func(path *ast.TypePath) map[string]bool {
		refs := make(map[string]bool)
		analyzer.scanTypeExprParamReferences(path, params, refs)
		return refs
	}
	runExpr := func(path *ast.PathExpr) map[string]bool {
		refs := make(map[string]bool)
		analyzer.scanExprParamReferences(path, params, refs)
		return refs
	}

	if refs := runType(&ast.TypePath{Segments: []token.Token{ident("std"), ident("prelude"), ident("Option")}, Args: []ast.TypeExpr{&ast.TypeName{Name: ident("i32")}}}); refs["std"] {
		t.Fatalf("TypePath package prefix `std::prelude::Option` falsely referenced param std: %+v", refs)
	}
	if refs := runType(&ast.TypePath{Segments: []token.Token{ident("pkg"), ident("Type")}}); refs["pkg"] {
		t.Fatalf("TypePath import namespace prefix falsely referenced param pkg: %+v", refs)
	}
	if refs := runType(&ast.TypePath{Segments: []token.Token{ident("T"), ident("Assoc")}}); !refs["T"] {
		t.Fatalf("TypePath param associated-type prefix `T::Assoc` was not recognized: %+v", refs)
	}
	if refs := runType(&ast.TypePath{Segments: []token.Token{self, ident("Assoc")}, Args: []ast.TypeExpr{&ast.TypeName{Name: ident("T")}}}); refs["Self"] || !refs["T"] {
		t.Fatalf("Self::Assoc scanner refs = %+v, want only argument param T", refs)
	}
	if refs := runExpr(&ast.PathExpr{Path: []token.Token{ident("std"), ident("prelude"), ident("foo")}}); refs["std"] {
		t.Fatalf("PathExpr package prefix falsely referenced param std: %+v", refs)
	}
	if refs := runExpr(&ast.PathExpr{Path: []token.Token{ident("T"), ident("CONST")}}); !refs["T"] {
		t.Fatalf("PathExpr param associated-const prefix `T::CONST` was not recognized: %+v", refs)
	}
	if refs := runExpr(&ast.PathExpr{Path: []token.Token{self, ident("CONST")}}); refs["Self"] {
		t.Fatalf("PathExpr Self::CONST falsely referenced param Self: %+v", refs)
	}
	if refs := runExpr(&ast.PathExpr{Path: []token.Token{ident("N"), ident("foo")}}); refs["N"] {
		t.Fatalf("const param prefix `N::foo` must not be treated as associated-type prefix: %+v", refs)
	}
	nRefs := make(map[string]bool)
	analyzer.scanExprParamReferences(&ast.IdentExpr{Name: ident("N")}, params, nRefs)
	if !nRefs["N"] {
		t.Fatalf("const param IdentExpr N was not recognized: %+v", nRefs)
	}

	// 无分析器上下文时多段路径不能被证明为参数前缀，保守地不视为参数引用。
	plainRefs := make(map[string]bool)
	scanTypeExprParamReferences(&ast.TypePath{Segments: []token.Token{ident("T"), ident("Assoc")}}, params, plainRefs)
	if plainRefs["T"] {
		t.Fatalf("plain scanner falsely treated unproven multi-segment TypePath as param reference: %+v", plainRefs)
	}
}

func TestRound7ImplParamOutsideScanIsSinglePassAndNamespaceAware(t *testing.T) {
	decl := &ast.ImplDecl{
		TypeParams: []*ast.TypeParam{
			{Name: token.Token{Kind: token.Ident, Text: "std"}},
			{Name: token.Token{Kind: token.Ident, Text: "T"}},
		},
		Target: &ast.TypeName{Name: token.Token{Kind: token.Ident, Text: "X"}},
		Items: []ast.ImplItem{
			&ast.ImplAssocType{
				Name: token.Token{Kind: token.Ident, Text: "A"},
				Value: &ast.TypePath{Segments: []token.Token{
					{Kind: token.Ident, Text: "std"},
					{Kind: token.Ident, Text: "prelude"},
					{Kind: token.Ident, Text: "Option"},
				}, Args: []ast.TypeExpr{&ast.TypeName{Name: token.Token{Kind: token.Ident, Text: "T"}}}},
			},
		},
	}
	analyzer := New(report.NewReporter())
	analyzer.projectPackages = map[string]*packageExports{"std/prelude": {Path: "std/prelude"}}
	refs := analyzer.collectImplOutsideParamRefs(decl)
	if refs["std"] {
		t.Fatalf("package namespace prefix marked param std as referenced: %+v", refs)
	}
	if !refs["T"] {
		t.Fatalf("nested type argument T was not collected: %+v", refs)
	}
	if implParamConstrained(decl, decl.TypeParams[0]) {
		t.Fatal("unused param std must not be considered constrained by package path")
	}
}

func BenchmarkImplParamReferenceScanDeepExpr(b *testing.B) {
	name := func(s string) token.Token { return token.Token{Kind: token.Ident, Text: s} }
	var expr ast.Expr = &ast.IdentExpr{Name: name("T")}
	for i := 0; i < 512; i++ {
		expr = &ast.BinaryExpr{Op: token.Token{Kind: token.Plus, Text: "+"}, Left: expr, Right: &ast.IdentExpr{Name: name("x")}}
	}
	decl := &ast.ImplDecl{
		TypeParams: []*ast.TypeParam{{Name: name("T")}},
		Target:     &ast.TypeName{Name: name("X")},
		Items: []ast.ImplItem{&ast.ImplFn{Decl: &ast.FnDecl{
			Name: name("f"),
			Body: &ast.Block{Stmts: []ast.Stmt{&ast.ExprStmt{Value: expr}}},
		}}},
	}
	analyzer := New(report.NewReporter())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		refs := analyzer.collectImplOutsideParamRefs(decl)
		if !refs["T"] {
			b.Fatal("expected T reference")
		}
	}
}
