package parse

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestParseTypeDeclDoesNotEagerlyScanRestOfFile(t *testing.T) {
	var b strings.Builder
	b.WriteString("type X = A::<B::<i32>>\n")
	for i := 0; i < 2000; i++ {
		b.WriteString("fn helper() {}\n")
	}
	src := reader.New("test.sim", []byte(b.String()))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	decl := p.parseTypeDecl()
	if decl == nil || p.failed {
		t.Fatalf("parseTypeDecl failed: decl=%#v failed=%v diags=%+v", decl, p.failed, reporter.Diagnostics())
	}
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if len(p.tokens) > 64 {
		t.Fatalf("parseTypeDecl scanned %d tokens, want lazy bounded lookahead", len(p.tokens))
	}
}
