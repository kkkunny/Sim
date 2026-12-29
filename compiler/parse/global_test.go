package parse_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestParseTopLevelLetDecls(t *testing.T) {
	file, diags := parseSource(`pub let mut COUNTER: i32 = 0
let FLAG: bool
let INFERRED = 1 + 2
@import(c_var)
let C_VAR: i32`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(file.Decls) != 4 {
		t.Fatalf("declaration count = %d, want 4", len(file.Decls))
	}
	counter, ok := file.Decls[0].(*ast.LetDecl)
	if !ok || !counter.Pub || !counter.Mut || counter.Name.Text != "COUNTER" || counter.Type == nil || counter.Value == nil {
		t.Fatalf("first decl = %#v", file.Decls[0])
	}
	flag, ok := file.Decls[1].(*ast.LetDecl)
	if !ok || flag.Mut || flag.Name.Text != "FLAG" || flag.Type == nil || flag.Value != nil {
		t.Fatalf("second decl = %#v", file.Decls[1])
	}
	inferred, ok := file.Decls[2].(*ast.LetDecl)
	if !ok || inferred.Type != nil || inferred.Value == nil {
		t.Fatalf("third decl = %#v", file.Decls[2])
	}
	imported, ok := file.Decls[3].(*ast.LetDecl)
	if !ok || len(imported.Attrs) != 1 || imported.Name.Text != "C_VAR" {
		t.Fatalf("fourth decl = %#v", file.Decls[3])
	}
}

func TestParseTopLevelLetDiagnostics(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   report.Code
	}{
		{"missing type and value", "let G", report.MissingLetTypeOrValue},
		{"discard name", "let _: i32 = 1", report.ExpectedToken},
		{"missing type name", "let G: = 1", report.ExpectedToken},
		{"missing initializer", "let G =", report.UnexpectedToken},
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
