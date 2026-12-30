package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/types"
)

func analyzeProgram(source string) (*hir.Program, []report.Diagnostic) {
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		return nil, reporter.Diagnostics()
	}
	program := analyze.AnalyzePackages([]analyze.PackageInput{{Path: "", File: file}}, reporter)
	return program, reporter.Diagnostics()
}

func analyzeSource(source string) (*hir.Package, []report.Diagnostic) {
	program, diags := analyzeProgram(source)
	if program == nil || len(program.Packages) == 0 {
		return nil, diags
	}
	return program.Packages[0], diags
}

func expectDiagnostic(t *testing.T, source string, code report.Code) {
	t.Helper()
	_, diags := analyzeSource(source)
	if len(diags) == 0 {
		t.Fatalf("expected %s, got no diagnostics", code)
	}
	if diags[0].Code != code {
		t.Fatalf("first diagnostic = %s (%s), want %s", diags[0].Code, diags[0].Message, code)
	}
}

func TestAnalyzeMainAndHelpers(t *testing.T) {
	pkg, diags := analyzeSource("fn helper() {;{}}; fn main() {;{}}; fn loop() { {} ;{}}")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if got := len(pkg.Functions); got != 3 {
		t.Fatalf("function count = %d, want 3", got)
	}
}

func TestAnalyzeRequiresMain(t *testing.T) {
	for _, source := range []string{"", "// only a comment", "fn helper() {;{}}"} {
		_, diags := analyzeSource(source)
		if len(diags) != 1 || diags[0].Code != report.MissingMain {
			t.Fatalf("%q: diagnostics = %+v", source, diags)
		}
	}
}

func TestAnalyzeRejectsDuplicateFunctions(t *testing.T) {
	expectDiagnostic(t, "fn main() {;{}}; fn main() {;{}}", report.DuplicateFunction)
	expectDiagnostic(t, "fn main() {;{}}; fn helper() {;{}}; fn helper() {;{}}", report.DuplicateFunction)
}

func TestAnalyzeBindingsAndScopes(t *testing.T) {
	source := `fn main() {
    let x: i8 = 1
    let mut y = x
    y = 2
    let mut flag: bool
    flag = true
    {
        let x = false
        x;
    }
    x;
    flag;

{}}`
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body
	if len(body.Stmts) != 9 {
		t.Fatalf("top-level statement count = %d, want 9", len(body.Stmts))
	}
	x := body.Stmts[0].(*hir.LetStmt).Local
	if !types.Equal(x.Type, types.I8) || x.Mutable {
		t.Fatalf("x = %+v", x)
	}
	y := body.Stmts[1].(*hir.LetStmt).Local
	if !types.Equal(y.Type, types.I8) || !y.Mutable {
		t.Fatalf("y = %+v", y)
	}
	flag := body.Stmts[3].(*hir.LetStmt).Local
	if !types.Equal(flag.Type, types.BoolType) || !flag.Mutable {
		t.Fatalf("flag = %+v", flag)
	}
}

func TestAnalyzeZeroInitialization(t *testing.T) {
	pkg, diags := analyzeSource(`fn main() {
    let a: i16
    let b: u64
    let c: bool
    a; b; c;

{}}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body
	aInit := body.Stmts[0].(*hir.LetStmt).Init.(*hir.IntLit)
	if aInit.Value != 0 || !types.Equal(aInit.Type, types.I16) {
		t.Fatalf("i16 zero = %+v", aInit)
	}
	bInit := body.Stmts[1].(*hir.LetStmt).Init.(*hir.IntLit)
	if bInit.Value != 0 || !types.Equal(bInit.Type, types.U64) {
		t.Fatalf("u64 zero = %+v", bInit)
	}
	cInit := body.Stmts[2].(*hir.LetStmt).Init.(*hir.BoolLit)
	if cInit.Value {
		t.Fatalf("bool zero = %+v", cInit)
	}
}

func TestAnalyzeLiteralAdaptation(t *testing.T) {
	source := `fn main() {
    let a: i8 = 127
    let b: i16 = 32767
    let c: i32 = 2147483647
    let d: i64 = 9223372036854775807
    let e: u8 = 255
    let f: u16 = 65535
    let g: u32 = 4294967295
    let h: u64 = 18446744073709551615
    a; b; c; d; e; f; g; h;

{}}`
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []types.Type{
		types.I8, types.I16, types.I32, types.I64,
		types.U8, types.U16, types.U32, types.U64,
	}
	body := pkg.Functions[0].Body
	for i, typ := range want {
		local := body.Stmts[i].(*hir.LetStmt).Local
		if !types.Equal(local.Type, typ) {
			t.Errorf("binding %s type = %s, want %s", local.Name, local.Type, typ)
		}
	}
}

func TestAnalyzeDefaultIntegerIsI64(t *testing.T) {
	pkg, diags := analyzeSource("fn main() { let x = 1; x; ;{}}")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	local := pkg.Functions[0].Body.Stmts[0].(*hir.LetStmt).Local
	if !types.Equal(local.Type, types.I64) {
		t.Fatalf("default integer type = %s, want i64", local.Type)
	}
}

func TestAnalyzeIntegerLiteralOutOfRange(t *testing.T) {
	sources := []string{
		"fn main() { let x: i8 = 128; x; ;{}}",
		"fn main() { let x: u8 = 256; x; ;{}}",
		"fn main() { let x = 9223372036854775808; x; ;{}}",
		"fn main() { let x: u64 = 18446744073709551616; x; ;{}}",
	}
	for _, source := range sources {
		expectDiagnostic(t, source, report.IntegerLiteralOutOfRange)
	}
}

func TestAnalyzeNoImplicitIntegerConversion(t *testing.T) {
	expectDiagnostic(t, "fn main() { let x: i32 = 1; let y: i64 = x; y; ;{}}", report.TypeMismatch)
	expectDiagnostic(t, "fn main() { let x: bool = 1; x; ;{}}", report.TypeMismatch)
	expectDiagnostic(t, "fn main() { let mut x: i32 = 1; x = true; ;{}}", report.AssignmentTypeMismatch)
}

func TestAnalyzeAssignmentRules(t *testing.T) {
	t.Run("immutable", func(t *testing.T) {
		expectDiagnostic(t, "fn main() { let x = 1; x = 2 ;{}}", report.ImmutableAssignment)
	})
	t.Run("literal target", func(t *testing.T) {
		expectDiagnostic(t, "fn main() { 1 = 2 ;{}}", report.InvalidAssignmentTarget)
	})
	t.Run("right associative chain", func(t *testing.T) {
		expectDiagnostic(t, "fn main() { let mut x = 1; let mut y = 2; x = y = 3 ;{}}", report.AssignmentTypeMismatch)
	})
	t.Run("unknown target", func(t *testing.T) {
		expectDiagnostic(t, "fn main() { x = 1 ;{}}", report.UnknownIdentifier)
	})
	t.Run("assignment counts as use", func(t *testing.T) {
		_, diags := analyzeSource("fn main() { let mut x = 0; x = 2 ;{}}")
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})
	t.Run("inner shadow is immutable", func(t *testing.T) {
		expectDiagnostic(t, `fn main() {
    let mut x = 1
    { let x = 2; x = 3 }
    x = 4

{}}`, report.ImmutableAssignment)
	})
}

func TestAnalyzeArithmeticTypesAndLiteralAdaptation(t *testing.T) {
	source := `fn main() {
    let a: i8 = 1 + 2 * 3
    let b: u16 = 400 / 2 % 7
    let x: i32 = 10
    let c = x + 2 * 3
    let d = 2 + x
    a; b; c; d;

{}}`
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body

	a := body.Stmts[0].(*hir.LetStmt)
	if !types.Equal(a.Local.Type, types.I8) {
		t.Fatalf("a type = %s, want i8", a.Local.Type)
	}
	aAdd := a.Init.(*hir.BinaryExpr)
	if aAdd.Op != hir.Add || aAdd.Type != types.I8 {
		t.Fatalf("a init = %+v, want i8 add", aAdd)
	}
	if mul, ok := aAdd.Right.(*hir.BinaryExpr); !ok || mul.Op != hir.Mul || mul.Type != types.I8 {
		t.Fatalf("a add right = %#v, want i8 mul", aAdd.Right)
	}

	b := body.Stmts[1].(*hir.LetStmt)
	if !types.Equal(b.Local.Type, types.U16) {
		t.Fatalf("b type = %s, want u16", b.Local.Type)
	}
	if rem, ok := b.Init.(*hir.BinaryExpr); !ok || rem.Op != hir.Rem || rem.Type != types.U16 {
		t.Fatalf("b init = %#v, want u16 rem", b.Init)
	}

	c := body.Stmts[3].(*hir.LetStmt)
	if !types.Equal(c.Local.Type, types.I32) {
		t.Fatalf("c type = %s, want i32", c.Local.Type)
	}
	d := body.Stmts[4].(*hir.LetStmt)
	if !types.Equal(d.Local.Type, types.I32) {
		t.Fatalf("d type = %s, want i32", d.Local.Type)
	}
	dAdd := d.Init.(*hir.BinaryExpr)
	if lit, ok := dAdd.Left.(*hir.IntLit); !ok || lit.Type != types.I32 {
		t.Fatalf("d add left = %#v, want i32 literal", dAdd.Left)
	}
}

func TestAnalyzeArithmeticErrors(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   report.Code
	}{
		{"bool plus bool", "fn main() { let x = true + false ;{}}", report.OperatorTypeMismatch},
		{"bool times int", "fn main() { let x = true * 1 ;{}}", report.OperatorTypeMismatch},
		{"mixed widths", "fn main() { let a: i8 = 1; let b: i32 = 2; let c = a + b ;{}}", report.OperatorTypeMismatch},
		{"mixed signedness", "fn main() { let a: i8 = 1; let b: u8 = 2; let c = a - b ;{}}", report.OperatorTypeMismatch},
		{"operator precedence mixed widths", "fn main() { let a: i8 = 1; let x: i32 = a + 1 ;{}}", report.OperatorTypeMismatch},
		{"result annotation mismatch", "fn main() { let x: bool = 1 + 2; x; ;{}}", report.TypeMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := analyzeSource(tt.source)
			if len(diags) != 1 || diags[0].Code != tt.code {
				t.Fatalf("diagnostics = %+v, want exactly one %s", diags, tt.code)
			}
		})
	}
}

func TestAnalyzeUnary(t *testing.T) {
	source := `fn main() {
    let flag: bool = true
    let a: i8 = -1
    let b: i8 = +2
    let c: i8 = -128
    let d: bool = !flag
    let f: i32 = 3
    let g = -f
    flag; a; b; c; d; f; g;

{}}`
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body

	a := body.Stmts[1].(*hir.LetStmt)
	if !types.Equal(a.Local.Type, types.I8) {
		t.Fatalf("a type = %s, want i8", a.Local.Type)
	}
	if lit, ok := a.Init.(*hir.IntLit); !ok || lit.Type != types.I8 || uint8(lit.Value) != 0xff {
		t.Fatalf("a init = %#v, want i8 -1", a.Init)
	}
	c := body.Stmts[3].(*hir.LetStmt)
	if lit, ok := c.Init.(*hir.IntLit); !ok || lit.Type != types.I8 || uint8(lit.Value) != 0x80 {
		t.Fatalf("c init = %#v, want i8 min", c.Init)
	}
	d := body.Stmts[4].(*hir.LetStmt)
	if un, ok := d.Init.(*hir.UnaryExpr); !ok || un.Op != hir.Not || !types.Equal(un.Type, types.BoolType) {
		t.Fatalf("d init = %#v, want bool not", d.Init)
	}
	g := body.Stmts[6].(*hir.LetStmt)
	if un, ok := g.Init.(*hir.UnaryExpr); !ok || un.Op != hir.Neg || un.Type != types.I32 {
		t.Fatalf("g init = %#v, want i32 neg", g.Init)
	}
}

func TestAnalyzeGrouping(t *testing.T) {
	source := `fn main() {
    let flag: bool = true
    let e: bool = !(flag)
    let f: i32 = (1 + 2) * 3
    let mut h: i32 = 0
    (h) = (f)
    flag; e; f; h;

{}}`
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	body := pkg.Functions[0].Body

	e := body.Stmts[1].(*hir.LetStmt)
	if un, ok := e.Init.(*hir.UnaryExpr); !ok || un.Op != hir.Not || !types.Equal(un.Type, types.BoolType) {
		t.Fatalf("e init = %#v, want bool not", e.Init)
	}
	f := body.Stmts[2].(*hir.LetStmt)
	if !types.Equal(f.Local.Type, types.I32) {
		t.Fatalf("f type = %s, want i32", f.Local.Type)
	}
	if mul, ok := f.Init.(*hir.BinaryExpr); !ok || mul.Op != hir.Mul || mul.Type != types.I32 {
		t.Fatalf("f init = %#v, want i32 mul", f.Init)
	}
}

func TestAnalyzeUnaryErrors(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   report.Code
	}{
		{"neg bool", "fn main() { let x = -true ;{}}", report.OperatorTypeMismatch},
		{"pos bool", "fn main() { let x = +true ;{}}", report.OperatorTypeMismatch},
		{"not integer", "fn main() { let x = !1 ;{}}", report.OperatorTypeMismatch},
		{"negative literal overflow", "fn main() { let x: i8 = -129 ;{}}", report.IntegerLiteralOutOfRange},
		{"negative literal unsigned", "fn main() { let x: u8 = -1; x; ;{}}", report.IntegerLiteralOutOfRange},
		{"unary result annotation mismatch", "fn main() { let a: i32 = 1; let b: i8 = -a; b; ;{}}", report.TypeMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := analyzeSource(tt.source)
			if len(diags) != 1 || diags[0].Code != tt.code {
				t.Fatalf("diagnostics = %+v, want exactly one %s", diags, tt.code)
			}
		})
	}
}

func TestAnalyzeGroupingErrors(t *testing.T) {
	_, diags := analyzeSource("fn main() { let x: bool = (1 + 2); x; ;{}}")
	if len(diags) != 1 || diags[0].Code != report.TypeMismatch {
		t.Fatalf("diagnostics = %+v, want exactly one type-mismatch", diags)
	}
}

func TestAnalyzeUnitIsNotStorable(t *testing.T) {
	expectDiagnostic(t, "fn main() { let mut x = 1; let y = x = 2 ;{}}", report.UnitNotStorable)
	expectDiagnostic(t, "fn main() { let mut x = 1; let y: i32 = x = 2; y; ;{}}", report.TypeMismatch)
}

func TestAnalyzeDuplicateLocal(t *testing.T) {
	expectDiagnostic(t, "fn main() { let x = 1; let x = 2 ;{}}", report.DuplicateLocal)
}

func TestAnalyzeUnusedLocal(t *testing.T) {
	expectDiagnostic(t, "fn main() { let x = 1 ;{}}", report.UnusedLocal)
	expectDiagnostic(t, `fn main() {
    let x = 1
    { let x = 2; x; }

{}}`, report.UnusedLocal)
}

func TestAnalyzeUnknownNames(t *testing.T) {
	expectDiagnostic(t, "fn main() { let x = missing; x; ;{}}", report.UnknownIdentifier)
	expectDiagnostic(t, "fn main() { let x: missing = 1 ;{}}", report.UnknownType)
}

func TestAnalyzeSameScopeDueShadowing(t *testing.T) {
	// 内层初始化器看到外层绑定，而不是即将声明的新绑定。
	_, diags := analyzeSource(`fn main() {
    let x = 1
    {
        let x = x
        x;
    }

{}}`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
}

func TestAnalyzeStructLiteralFieldsUseDeclarationOrder(t *testing.T) {
	source := `type Point struct {
    pub x: i32,
    pub y: i32,
}

fn main() {
    let p = Point { y: 2, x: 1 }
    p;
    {}
}`
	pkg, diags := analyzeSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	lit := pkg.Functions[0].Body.Stmts[0].(*hir.LetStmt).Init.(*hir.StructLit)
	if len(lit.Fields) != 2 {
		t.Fatalf("struct literal field count = %d, want 2", len(lit.Fields))
	}
	x := lit.Fields[0].(*hir.IntLit)
	y := lit.Fields[1].(*hir.IntLit)
	if x.Value != 1 || y.Value != 2 {
		t.Fatalf("struct literal fields = [%d, %d], want declaration order [1, 2]", x.Value, y.Value)
	}
	if len(lit.EvalOrder) != 2 || lit.EvalOrder[0] != 1 || lit.EvalOrder[1] != 0 {
		t.Fatalf("struct literal eval order = %v, want [1 0] (source order)", lit.EvalOrder)
	}
}
