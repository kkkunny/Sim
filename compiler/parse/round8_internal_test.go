package parse

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestParseTypeDeclLookaheadStopsAtNewlineDeclaration(t *testing.T) {
	var b strings.Builder
	b.WriteString("type X = A::<B::<i32>\n")
	b.WriteString("fn helper() {\n")
	for i := 0; i < 300; i++ {
		b.WriteString("let x = 1\n")
	}
	b.WriteString("}\n")
	src := reader.New("test.sim", []byte(b.String()))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	decl := p.parseTypeDecl()
	if decl != nil || !p.failed {
		t.Fatalf("parseTypeDecl = %#v failed=%v, want failure at newline declaration boundary", decl, p.failed)
	}
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.ExpectedToken {
		t.Fatalf("diagnostics = %+v, want one expected-token error", diags)
	}
	if len(p.tokens) > 64 {
		t.Fatalf("parseTypeDecl scanned %d tokens, want lazy lookahead stopped at `fn`", len(p.tokens))
	}
}

func TestParseMemoKeyTracksListDepth(t *testing.T) {
	src := reader.New("test.sim", []byte("(A::<i32>)>"))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	start := p.saveState()
	p.typeArgDepth = 1
	p.typeArgLists = 2
	if expr := p.parseGroup(); expr != nil || !p.failed {
		t.Fatalf("list depth 2: parseGroup = %#v failed=%v, want cached failure", expr, p.failed)
	}
	if len(p.failMemo) != 1 {
		t.Fatalf("failure memo entries = %d, want 1", len(p.failMemo))
	}

	p.restoreState(start)
	p.reporter = report.NewReporter()
	p.typeArgDepth = 1
	p.typeArgLists = 1
	expr := p.parseGroup()
	if expr == nil || p.failed {
		t.Fatalf("list depth 1: parseGroup = %#v failed=%v diags=%+v, want success without cross-context memo hit", expr, p.failed, p.reporter.Diagnostics())
	}
	if len(p.failMemo) != 1 {
		t.Fatalf("failure memo entries after second context = %d, want 1 (successful parse must not add failure)", len(p.failMemo))
	}
}

func TestParseMemoKeyTracksParsingContextModes(t *testing.T) {
	src := reader.New("test.sim", []byte("(A::<i32>)>"))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	start := p.saveState()
	p.typeArgDepth = 1
	p.typeArgLists = 2
	p.typeArgExpr = 2
	p.typeArgStop = true
	p.typeArgPreferConservative = true
	p.typeArgBoundContext = true
	p.typeArgSuppressed = p.current
	p.hasTypeArgSuppressed = true
	if expr := p.parseGroup(); expr != nil || !p.failed {
		t.Fatalf("context A: parseGroup = %#v failed=%v, want failure", expr, p.failed)
	}

	p.restoreState(start)
	p.reporter = report.NewReporter()
	p.typeArgDepth = 1
	p.typeArgLists = 2
	p.typeArgExpr = 0
	p.typeArgStop = false
	p.typeArgPreferConservative = false
	p.typeArgBoundContext = false
	if expr := p.parseGroup(); expr != nil || !p.failed {
		t.Fatalf("context B: parseGroup = %#v failed=%v, want failure", expr, p.failed)
	}
	if p.typeArgExpr != 0 || p.typeArgStop || p.typeArgPreferConservative || p.typeArgBoundContext || p.hasTypeArgSuppressed || p.typeArgSuppressed.Kind != 0 {
		t.Fatalf("context B parser state corrupted by memo hit: expr=%d stop=%v prefer=%v bound=%v suppressed=%v/%v",
			p.typeArgExpr, p.typeArgStop, p.typeArgPreferConservative, p.typeArgBoundContext, p.hasTypeArgSuppressed, p.typeArgSuppressed)
	}
	if len(p.failMemo) < 2 {
		t.Fatalf("failure memo entries = %d, want distinct entries for distinct contexts", len(p.failMemo))
	}
}
