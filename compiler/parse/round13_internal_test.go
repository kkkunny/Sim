package parse

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func newRound13Parser(t *testing.T, source string) (*Parser, *report.Reporter) {
	t.Helper()
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	return New(lex.New(src, reporter), reporter), reporter
}

func TestMatchingRParenIndexCachesAllNestedPairs(t *testing.T) {
	p, _ := newRound13Parser(t, "((1 + (2)))\n")
	first := -1
	for i := 0; ; i++ {
		tok := p.rawTokenAt(i)
		if tok.Kind == token.LParen {
			first = i
			break
		}
		if tok.Kind == token.Eof || tok.Kind == token.Illegal {
			t.Fatal("did not find `(` token")
		}
	}
	closeIdx := p.matchingRParenIndex(first)
	if closeIdx < 0 {
		t.Fatal("matchingRParenIndex returned -1 for balanced parentheses")
	}
	nested := 0
	for i := first + 1; i < closeIdx; i++ {
		tok := p.rawTokenAt(i)
		if tok.Kind != token.LParen {
			continue
		}
		nested++
		if len(p.matchingRParenCache) <= i || p.matchingRParenCache[i] == 0 {
			t.Fatalf("nested lparen at %d was not cached", i)
		}
		if got := p.matchingRParenIndex(i); got < 0 || got >= closeIdx {
			t.Fatalf("matchingRParenIndex(%d) = %d, want a close inside %d", i, got, closeIdx)
		}
	}
	if nested == 0 {
		t.Fatal("test source has no nested parentheses")
	}
}

func TestHasRemainingGtClosersRespectsOverridesAndContext(t *testing.T) {
	p, _ := newRound13Parser(t, "type X = F::<G::<i32>>\n")
	shrIdx := -1
	for i := 0; ; i++ {
		tok := p.rawTokenAt(i)
		if tok.Kind == token.Shr {
			shrIdx = i
			break
		}
		if tok.Kind == token.Eof || tok.Kind == token.Illegal {
			t.Fatal("did not find Shr token")
		}
	}
	if p.hasRemainingGtClosersFrom(shrIdx, 2) != true {
		t.Fatal("Shr should supply two closers by default")
	}
	p.setAngleOverride(shrIdx, 0)
	if p.hasRemainingGtClosersFrom(shrIdx, 1) {
		t.Fatal("hasRemainingGtClosersFrom counted a token overridden as an operator")
	}
	p.setAngleOverride(shrIdx, 2)
	if !p.hasRemainingGtClosersFrom(shrIdx, 2) {
		t.Fatal("hasRemainingGtClosersFrom did not honor overridden closer count")
	}

	q, _ := newRound13Parser(t, "fn main() { let x = f::<i32>(1) }\n")
	gtIdx := -1
	for i := 0; ; i++ {
		tok := q.rawTokenAt(i)
		if tok.Kind == token.Gt {
			gtIdx = i
			break
		}
		if tok.Kind == token.Eof || tok.Kind == token.Illegal {
			t.Fatal("did not find Gt token")
		}
	}
	tok := q.rawTokenAt(gtIdx)
	if got := q.closerCountForLookaheadAt(gtIdx, tok, false); got != 0 {
		t.Fatalf("contextual closer count before override = %d, want 0 for `>` followed by `(`", got)
	}
	q.setAngleOverride(gtIdx, 1)
	if got := q.closerCountForLookaheadAt(gtIdx, tok, false); got != 1 {
		t.Fatalf("contextual closer count after override = %d, want 1", got)
	}
	if !q.hasRemainingGtClosersContextualFrom(gtIdx, 1) {
		t.Fatal("contextual lookahead ignored explicit closer override")
	}
}
