package parse

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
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

func TestParseMemoKeyTracksEachContextFieldIndependently(t *testing.T) {
	newParser := func() *Parser {
		src := reader.New("test.sim", []byte("(A::<i32>)>"))
		reporter := report.NewReporter()
		p := New(lex.New(src, reporter), reporter)
		p.typeArgDepth = 1
		p.typeArgLists = 2
		return p
	}
	cases := []struct {
		name   string
		mutate func(*Parser) parseMemoKey
	}{
		{
			name: "entry",
			mutate: func(p *Parser) parseMemoKey {
				return p.makeMemoKey(parseMemoParen)
			},
		},
		{
			name: "cursor",
			mutate: func(p *Parser) parseMemoKey {
				p.cursor++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "current kind",
			mutate: func(p *Parser) parseMemoKey {
				previous := p.current.Kind
				p.current.Kind = token.Integer
				if p.current.Kind == previous {
					p.current.Kind = token.Ident
				}
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "current text",
			mutate: func(p *Parser) parseMemoKey {
				p.current.Text += "x"
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "current pos source",
			mutate: func(p *Parser) parseMemoKey {
				p.current.Pos.Source = reader.New("other.sim", nil)
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "current pos begin",
			mutate: func(p *Parser) parseMemoKey {
				p.current.Pos.Begin++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "current pos end",
			mutate: func(p *Parser) parseMemoKey {
				p.current.Pos.End++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "failed",
			mutate: func(p *Parser) parseMemoKey {
				p.failed = true
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "paren depth",
			mutate: func(p *Parser) parseMemoKey {
				p.parenDepth++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "no struct literal",
			mutate: func(p *Parser) parseMemoKey {
				p.noStructLit = true
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg expr",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgExpr++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg stop",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgStop = true
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg prefer conservative",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgPreferConservative = true
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg bound context",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgBoundContext = true
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg suppressed token",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgSuppressed = token.Token{Kind: token.Gt, Text: ">"}
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "has type arg suppressed",
			mutate: func(p *Parser) parseMemoKey {
				p.hasTypeArgSuppressed = true
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg lists",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgLists++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "type arg depth",
			mutate: func(p *Parser) parseMemoKey {
				p.typeArgDepth++
				return p.makeMemoKey(parseMemoGroup)
			},
		},
		{
			name: "angle overrides",
			mutate: func(p *Parser) parseMemoKey {
				p.angleOverrides = p.angleOverrides.withOverride(0, 0, false, 1, true)
				return p.makeMemoKey(parseMemoGroup)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newParser()
			before := p.makeMemoKey(parseMemoGroup)
			got := tc.mutate(p)
			if got == before {
				t.Fatalf("makeMemoKey key did not change when %s changed: %+v", tc.name, got)
			}
		})
	}

	p := newParser()
	beforeReporterChange := p.makeMemoKey(parseMemoGroup)
	p.reporter = report.NewReporter()
	if got := p.makeMemoKey(parseMemoGroup); got != beforeReporterChange {
		t.Fatalf("memo key changed when only reporter changed: %+v != %+v", got, beforeReporterChange)
	}
}

func TestParseGroupFailureMemoSameStartCacheHit(t *testing.T) {
	src := reader.New("test.sim", []byte("(A::<i32>)>"))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	p.typeArgDepth = 1
	p.typeArgLists = 2
	start := p.saveState()
	if expr := p.parseGroup(); expr != nil || !p.failed {
		t.Fatalf("first parseGroup = %#v failed=%v, want cached failure", expr, p.failed)
	}
	if len(p.failMemo) != 1 {
		t.Fatalf("failure memo entries = %d, want 1", len(p.failMemo))
	}
	firstDiags := reporter.Diagnostics()
	if len(firstDiags) == 0 {
		t.Fatal("first parseGroup reported no diagnostic")
	}
	firstCursor := p.cursor
	firstCurrent := p.current
	scannedTokens := len(p.tokens)

	p.restoreState(start)
	cachedReporter := report.NewReporter()
	p.reporter = cachedReporter
	if expr := p.parseGroup(); expr != nil || !p.failed {
		t.Fatalf("same-start parseGroup = %#v failed=%v, want cached failure", expr, p.failed)
	}
	if len(p.failMemo) != 1 {
		t.Fatalf("failure memo entries after same-start hit = %d, want 1", len(p.failMemo))
	}
	if len(p.tokens) != scannedTokens {
		t.Fatalf("same-start cache hit scanned %d extra tokens, want 0", len(p.tokens)-scannedTokens)
	}
	if p.cursor != firstCursor || p.current.Kind != firstCurrent.Kind ||
		p.current.Pos != firstCurrent.Pos || p.current.Text != firstCurrent.Text {
		t.Fatalf("same-start cache hit state = cursor %d current %+v, want cursor %d current %+v",
			p.cursor, p.current, firstCursor, firstCurrent)
	}
	secondDiags := cachedReporter.Diagnostics()
	if len(secondDiags) != len(firstDiags) || secondDiags[0].Code != firstDiags[0].Code ||
		secondDiags[0].Message != firstDiags[0].Message {
		t.Fatalf("same-start cache hit diagnostics = %+v, want replay of %+v", secondDiags, firstDiags)
	}
}
