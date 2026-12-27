package parse_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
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
	if len(file.Decls) != 1 || file.Decls[0].Name.Text != "main" {
		t.Fatalf("decls = %+v", file.Decls)
	}
	if got := len(file.Decls[0].Body.Stmts); got != 0 {
		t.Fatalf("main body statement count = %d, want 0", got)
	}
}

func TestParseNestedBlocksAndSeparators(t *testing.T) {
	source := "; \n fn let(\n\n) {\n;\n{ {} }\n;\n{ }\n}\n;\nfn true() {}"
	file, diags := parseSource(source)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if got := len(file.Decls); got != 2 {
		t.Fatalf("declaration count = %d, want 2", got)
	}
	body := file.Decls[0].Body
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
		{"unsupported statement", "fn main() { let }", report.UnexpectedToken},
		{"block comment hides its internal newline", "fn main() { {} /*\n*/ {} }", report.ExpectedSeparator},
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
