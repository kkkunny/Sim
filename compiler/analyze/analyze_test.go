package analyze_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/analyze"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/parse"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func analyzeSource(source string) ([]report.Diagnostic, int) {
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	file := parse.New(lex.New(src, reporter), reporter).Parse()
	if reporter.HasErrors() {
		return reporter.Diagnostics(), 0
	}
	pkg := analyze.New(reporter).Analyze(file)
	return reporter.Diagnostics(), len(pkg.Functions)
}

func TestAnalyzeMainAndHelpers(t *testing.T) {
	diags, count := analyzeSource("fn let() {}; fn main() {}; fn true() { {} }")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if count != 3 {
		t.Fatalf("function count = %d, want 3", count)
	}
}

func TestAnalyzeRequiresMain(t *testing.T) {
	for _, source := range []string{"", "// only a comment", "fn helper() {}"} {
		diags, _ := analyzeSource(source)
		if len(diags) != 1 || diags[0].Code != report.MissingMain {
			t.Fatalf("%q: diagnostics = %+v", source, diags)
		}
	}
}

func TestAnalyzeRejectsDuplicateFunctions(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{
		{"duplicate main", "fn main() {}; fn main() {}"},
		{"duplicate helper", "fn main() {}; fn helper() {}; fn helper() {}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags, _ := analyzeSource(tt.source)
			if len(diags) != 1 || diags[0].Code != report.DuplicateFunction {
				t.Fatalf("diagnostics = %+v", diags)
			}
		})
	}
}
