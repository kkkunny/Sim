package parse_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func parseSource(source string) (*ast.File, []report.Diagnostic) {
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	return file, reporter.Diagnostics()
}

func TestParseMinimalProgram(t *testing.T) {
	file, diags := parseSource("fn main() {}")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(file.Decls) != 1 || file.Decls[0].(*ast.FnDecl).Name.Text != "main" {
		t.Fatalf("decls = %+v", file.Decls)
	}
	if got := len(file.Decls[0].(*ast.FnDecl).Body.Stmts); got != 0 {
		t.Fatalf("main body statement count = %d, want 0", got)
	}
}

func TestParseNestedBlocksAndSeparators(t *testing.T) {
	source := "; \n fn helper(\n\n) {\n;\n{ {} }\n;\n{ }\n}\n;\nfn loop() {}"
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if got := len(file.Decls); got != 2 {
		t.Fatalf("declaration count = %d, want 2", got)
	}
	body := file.Decls[0].(*ast.FnDecl).Body
	if got := len(body.Stmts); got != 2 {
		t.Fatalf("statement count = %d, want 2", got)
	}
	if got := len(body.Stmts[0].(*ast.BlockStmt).Block.Stmts); got != 1 {
		t.Fatalf("nested statement count = %d, want 1", got)
	}
}

func TestParserSeparatesStatements(t *testing.T) {
	valid := []string{
		"fn main() { {} }",
		"fn main() { {}\n{} }",
		"fn main() { {};{} }",
		"fn main() { {} // 注释\n {} }",
		"fn main() { {} /* 注释 */\n {} }",
		"fn main() {}\nfn helper() {}",
		"fn main() {};fn helper() {}",
	}
	for _, source := range valid {
		if _, diags := parseSource(source); len(diags) != 0 {
			t.Errorf("%q: unexpected diagnostics: %+v", source, diags)
		}
	}
}

func TestParseBindingsAndAssignment(t *testing.T) {
	source := `fn main() {
    let x = 1
    let mut y: i8 = 2
    x = y = 3
}`
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	stmts := file.Decls[0].(*ast.FnDecl).Body.Stmts
	if len(stmts) != 3 {
		t.Fatalf("statement count = %d, want 3", len(stmts))
	}

	first, ok := stmts[0].(*ast.LetStmt)
	if !ok || first.Mut || first.Name.Text != "x" || first.Type != nil || first.Value == nil {
		t.Fatalf("first statement = %#v", stmts[0])
	}
	second, ok := stmts[1].(*ast.LetStmt)
	if !ok || !second.Mut || second.Name.Text != "y" || second.Type == nil || second.Type.(*ast.TypeName).Name.Text != "i8" || second.Value == nil {
		t.Fatalf("second statement = %#v", stmts[1])
	}

	exprStmt, ok := stmts[2].(*ast.ExprStmt)
	if !ok {
		t.Fatalf("third statement = %T, want expression statement", stmts[2])
	}
	outer, ok := exprStmt.Value.(*ast.AssignExpr)
	if !ok {
		t.Fatalf("expression = %T, want assignment", exprStmt.Value)
	}
	if ident, ok := outer.Target.(*ast.IdentExpr); !ok || ident.Name.Text != "x" {
		t.Fatalf("outer assignment target = %#v", outer.Target)
	}
	inner, ok := outer.Value.(*ast.AssignExpr)
	if !ok {
		t.Fatalf("outer assignment value = %T, want nested assignment", outer.Value)
	}
	if ident, ok := inner.Target.(*ast.IdentExpr); !ok || ident.Name.Text != "y" {
		t.Fatalf("inner assignment target = %#v", inner.Target)
	}
	if lit, ok := inner.Value.(*ast.IntegerLit); !ok || lit.Value.Text != "3" {
		t.Fatalf("inner assignment value = %#v", inner.Value)
	}
}

func TestParseArithmeticPrecedenceAndAssociativity(t *testing.T) {
	source := `fn main() {
    let x = 1 + 2 * 3 - 4 / 5 % 6
    let y = 1 - 2 - 3
    let mut z = 0
    z = 1 + 2 * 3
    x; y;
}`
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	stmts := file.Decls[0].(*ast.FnDecl).Body.Stmts
	if len(stmts) != 6 {
		t.Fatalf("statement count = %d, want 6", len(stmts))
	}

	xExpr := stmts[0].(*ast.LetStmt).Value.(*ast.BinaryExpr)
	if xExpr.Op.Kind != token.Minus {
		t.Fatalf("x root op = %s, want '-'", xExpr.Op)
	}
	xLeft := xExpr.Left.(*ast.BinaryExpr)
	if xLeft.Op.Kind != token.Plus {
		t.Fatalf("x left op = %s, want '+'", xLeft.Op)
	}
	if lit, ok := xLeft.Left.(*ast.IntegerLit); !ok || lit.Value.Text != "1" {
		t.Fatalf("x left-left = %#v, want 1", xLeft.Left)
	}
	xMul := xLeft.Right.(*ast.BinaryExpr)
	if xMul.Op.Kind != token.Star {
		t.Fatalf("x mul op = %s, want '*'", xMul.Op)
	}
	xRight := xExpr.Right.(*ast.BinaryExpr)
	if xRight.Op.Kind != token.Percent {
		t.Fatalf("x right op = %s, want '%%'", xRight.Op)
	}
	xDiv := xRight.Left.(*ast.BinaryExpr)
	if xDiv.Op.Kind != token.Slash {
		t.Fatalf("x div op = %s, want '/'", xDiv.Op)
	}

	yExpr := stmts[1].(*ast.LetStmt).Value.(*ast.BinaryExpr)
	if yExpr.Op.Kind != token.Minus {
		t.Fatalf("y root op = %s, want '-'", yExpr.Op)
	}
	yLeft := yExpr.Left.(*ast.BinaryExpr)
	if yLeft.Op.Kind != token.Minus {
		t.Fatalf("y left op = %s, want '-'", yLeft.Op)
	}
	if _, ok := yLeft.Left.(*ast.IntegerLit); !ok {
		t.Fatalf("y left-left = %T, want integer literal", yLeft.Left)
	}

	assign := stmts[3].(*ast.ExprStmt).Value.(*ast.AssignExpr)
	assignValue := assign.Value.(*ast.BinaryExpr)
	if assignValue.Op.Kind != token.Plus {
		t.Fatalf("assignment value op = %s, want '+'", assignValue.Op)
	}
	if mul, ok := assignValue.Right.(*ast.BinaryExpr); !ok || mul.Op.Kind != token.Star {
		t.Fatalf("assignment value right = %#v, want multiplication", assignValue.Right)
	}
}

func TestParseUnaryOperators(t *testing.T) {
	source := `fn main() {
    let a = -x + +y
    let b = !flag
    let c = -x * 2
}`
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	stmts := file.Decls[0].(*ast.FnDecl).Body.Stmts
	if len(stmts) != 3 {
		t.Fatalf("statement count = %d, want 3", len(stmts))
	}

	a := stmts[0].(*ast.LetStmt).Value.(*ast.BinaryExpr)
	if a.Op.Kind != token.Plus {
		t.Fatalf("a root op = %s, want '+'", a.Op)
	}
	aLeft, ok := a.Left.(*ast.UnaryExpr)
	if !ok || aLeft.Op.Kind != token.Minus {
		t.Fatalf("a left = %#v, want unary '-'", a.Left)
	}
	aRight, ok := a.Right.(*ast.UnaryExpr)
	if !ok || aRight.Op.Kind != token.Plus {
		t.Fatalf("a right = %#v, want unary '+'", a.Right)
	}

	b := stmts[1].(*ast.LetStmt).Value.(*ast.UnaryExpr)
	if b.Op.Kind != token.Bang {
		t.Fatalf("b op = %s, want '!'", b.Op)
	}

	c := stmts[2].(*ast.LetStmt).Value.(*ast.BinaryExpr)
	if c.Op.Kind != token.Star {
		t.Fatalf("c root op = %s, want '*'", c.Op)
	}
	cNeg, ok := c.Left.(*ast.UnaryExpr)
	if !ok || cNeg.Op.Kind != token.Minus {
		t.Fatalf("c left = %#v, want unary '-'", c.Left)
	}
}

func TestParseGrouping(t *testing.T) {
	source := `fn main() {
    let c = -(x + y) * 2
    let d = ((x))
    let e = (
        x
        + y
    )
}`
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	stmts := file.Decls[0].(*ast.FnDecl).Body.Stmts
	if len(stmts) != 3 {
		t.Fatalf("statement count = %d, want 3", len(stmts))
	}

	c := stmts[0].(*ast.LetStmt).Value.(*ast.BinaryExpr)
	if c.Op.Kind != token.Star {
		t.Fatalf("c root op = %s, want '*'", c.Op)
	}
	cNeg, ok := c.Left.(*ast.UnaryExpr)
	if !ok || cNeg.Op.Kind != token.Minus {
		t.Fatalf("c left = %#v, want unary '-'", c.Left)
	}
	cGroup, ok := cNeg.Operand.(*ast.GroupExpr)
	if !ok {
		t.Fatalf("c unary operand = %T, want group", cNeg.Operand)
	}
	if inner, ok := cGroup.Value.(*ast.BinaryExpr); !ok || inner.Op.Kind != token.Plus {
		t.Fatalf("c group value = %#v, want plus", cGroup.Value)
	}

	dGroup := stmts[1].(*ast.LetStmt).Value.(*ast.GroupExpr)
	dInner, ok := dGroup.Value.(*ast.GroupExpr)
	if !ok {
		t.Fatalf("d inner = %T, want nested group", dGroup.Value)
	}
	if _, ok := dInner.Value.(*ast.IdentExpr); !ok {
		t.Fatalf("d inner value = %T, want identifier", dInner.Value)
	}

	e := stmts[2].(*ast.LetStmt).Value.(*ast.GroupExpr)
	if inner, ok := e.Value.(*ast.BinaryExpr); !ok || inner.Op.Kind != token.Plus {
		t.Fatalf("e group value = %#v, want multiline plus", e.Value)
	}
}

func TestParseBoolAndIntegerLiterals(t *testing.T) {
	file, diags := parseSource("fn main() { true; false; 42; }")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	stmts := file.Decls[0].(*ast.FnDecl).Body.Stmts
	if len(stmts) != 3 {
		t.Fatalf("statement count = %d, want 3", len(stmts))
	}
	if _, ok := stmts[0].(*ast.ExprStmt).Value.(*ast.BoolLit); !ok {
		t.Fatalf("first literal = %T", stmts[0].(*ast.ExprStmt).Value)
	}
	if _, ok := stmts[1].(*ast.ExprStmt).Value.(*ast.BoolLit); !ok {
		t.Fatalf("second literal = %T", stmts[1].(*ast.ExprStmt).Value)
	}
	if _, ok := stmts[2].(*ast.ExprStmt).Value.(*ast.IntegerLit); !ok {
		t.Fatalf("third literal = %T", stmts[2].(*ast.ExprStmt).Value)
	}
}

func TestParseDiagnostics(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   report.Code
	}{
		{"newline splits signature and body", "fn main()\n{}", report.ExpectedToken},
		{"newline after fn", "fn\nmain() {}", report.ExpectedToken},
		{"missing separator", "fn main() { {} {} }", report.ExpectedSeparator},
		{"missing separator between declarations", "fn main() {} {}", report.ExpectedSeparator},
		{"unclosed outer block", "fn main() { { }", report.UnclosedBlock},
		{"unclosed block at eof", "fn main() {", report.UnclosedBlock},
		{"semicolon in parameter list", "fn main(;) {}", report.ExpectedToken},
		{"unsupported statement", "fn main() { mut x }", report.UnexpectedToken},
		{"block comment hides its internal newline", "fn main() { {} /*\n*/ {} }", report.ExpectedSeparator},
		{"let without type or initializer", "fn main() { let x }", report.MissingLetTypeOrValue},
		{"let missing type name", "fn main() { let x: = 1 }", report.ExpectedToken},
		{"let missing initializer", "fn main() { let x = }", report.UnexpectedToken},
		{"reserved true as variable", "fn main() { let true = 1 }", report.ExpectedToken},
		{"invalid binary literal", "fn main() { let x = 0b2; x; }", report.InvalidIntegerLiteral},
		{"invalid hex literal", "fn main() { let x = 0xG; x; }", report.InvalidIntegerLiteral},
		{"binary operator missing right operand", "fn main() { 1 + }", report.UnexpectedToken},
		{"unary operator missing operand", "fn main() { - }", report.UnexpectedToken},
		{"single-element tuple is not allowed", "fn main() { let x = (1,) }", report.UnexpectedToken},
		{"unclosed grouping", "fn main() { let x = (1 + 2; x; }", report.ExpectedToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := parseSource(tt.source)
			if len(diags) == 0 {
				t.Fatalf("expected %s, got no diagnostics", tt.code)
			}
			if diags[0].Code != tt.code {
				t.Fatalf("first diagnostic = %s (%s), want %s", diags[0].Code, diags[0].Message, tt.code)
			}
		})
	}
}

func TestParseStopsAfterLexicalError(t *testing.T) {
	_, diags := parseSource("fn main() { 名 }")
	if len(diags) != 1 || diags[0].Code != report.InvalidCharacter {
		t.Fatalf("diagnostics = %+v", diags)
	}
}

func TestParseRecoversAfterStatementError(t *testing.T) {
	source := "fn main() {\n    let x = ;\n    let y = ;\n}\n"
	_, diags := parseSource(source)
	if len(diags) != 2 {
		t.Fatalf("diagnostic count = %d, want 2: %+v", len(diags), diags)
	}
	for i, diag := range diags {
		if diag.Code != report.UnexpectedToken {
			t.Fatalf("diagnostic %d code = %s, want unexpected-token", i, diag.Code)
		}
		if diag.Message != "expected an expression, found `;`" {
			t.Fatalf("diagnostic %d message = %q", i, diag.Message)
		}
	}
	if diags[0].Position.Begin >= diags[1].Position.Begin {
		t.Fatalf("diagnostics not in source order: %+v", diags)
	}
}

func TestParseMissingSeparatorHasHelp(t *testing.T) {
	_, diags := parseSource("fn main() { {} {} }")
	if len(diags) != 1 || diags[0].Code != report.ExpectedSeparator {
		t.Fatalf("diagnostics = %+v", diags)
	}
	if len(diags[0].Helps) == 0 {
		t.Fatalf("missing separator diagnostic has no help: %+v", diags[0])
	}
}
