package parse

import (
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func newRound12Parser(t *testing.T, source string) (*Parser, *report.Reporter) {
	t.Helper()
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	return New(lex.New(src, reporter), reporter), reporter
}

func findNextTokenIndex(t *testing.T, p *Parser, kind token.Kind) int {
	t.Helper()
	for i := p.cursor + 1; ; i++ {
		tok := p.rawTokenAt(i)
		if tok.Kind == kind {
			return i
		}
		if tok.Kind == token.Eof || tok.Kind == token.Illegal {
			t.Fatalf("did not find %s token after cursor %d", kind, p.cursor)
		}
	}
}

func TestParseLongTypeArgCallListBoundedWork(t *testing.T) {
	const count = 600
	args := make([]string, count)
	for i := range args {
		args[i] = "id::<i32>(1)"
	}
	source := "type X = Outer::<" + strings.Join(args, ", ") + ">\n"
	p, reporter := newRound12Parser(t, source)
	start := time.Now()
	_ = p.Parse()
	elapsed := time.Since(start)
	if elapsed >= parsePerfDeadline() {
		t.Fatalf("parsing %d type arguments with generic calls took %s, want <%s", count, elapsed, parsePerfDeadline())
	}
	diags := reporter.Diagnostics()
	if len(diags) != 0 {
		t.Fatalf("diagnostics = %+v, want none", diags)
	}
	if p.typeArgLimitCount != 0 {
		t.Fatalf("typeArgLimitCount = %d, want 0", p.typeArgLimitCount)
	}
	if want := 9*count + 8; len(p.tokens) != want {
		t.Fatalf("scanned %d tokens, want %d", len(p.tokens), want)
	}
	if len(p.tokenNesting) > len(p.tokens)+1 || len(p.tokenAngleNesting) > len(p.tokens)+1 {
		t.Fatalf("token nesting arrays = %d/%d entries, want bounded by %d", len(p.tokenNesting), len(p.tokenAngleNesting), len(p.tokens)+1)
	}
	if len(p.defaultCloserCache) > len(p.tokens) {
		t.Fatalf("default closer cache = %d entries, want <= %d", len(p.defaultCloserCache), len(p.tokens))
	}
	if len(p.closerSuffixCache) > len(p.tokens)+1 {
		t.Fatalf("closer suffix cache = %d entries, want <= %d", len(p.closerSuffixCache), len(p.tokens)+1)
	}
}

func TestAngleOverrideLookupAndRestoreBounded(t *testing.T) {
	const count = 2000
	p, _ := newRound12Parser(t, strings.Repeat("> x ", count))
	p.rawTokenAt(2*count - 1)
	base := p.angleOverrides
	start := time.Now()
	for i := 0; i < count; i++ {
		idx := i * 2
		p.setAngleOverride(idx, 1)
		if v, ok := p.effectiveAngleOverride(idx); !ok || v != 1 {
			t.Fatalf("override at %d = (%d, %v), want (1, true)", idx, v, ok)
		}
	}
	full := p.angleOverrides
	for i := 0; i < 200; i++ {
		p.restoreAngleOverrides(base)
		if _, ok := p.effectiveAngleOverride(0); ok {
			t.Fatal("restored empty override state still has override at 0")
		}
		p.restoreAngleOverrides(full)
		if v, ok := p.effectiveAngleOverride((count - 1) * 2); !ok || v != 1 {
			t.Fatalf("restored override at %d = (%d, %v), want (1, true)", (count-1)*2, v, ok)
		}
	}
	if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
		t.Fatalf("override lookup/restore cycle took %s, want <%s", elapsed, parsePerfDeadline())
	}
}

func TestTypeArgMemoKeyTracksAngleOverrides(t *testing.T) {
	p, _ := newRound12Parser(t, "A::<i32>\n")
	for p.current.Kind != token.Lt {
		p.advance()
	}
	gtIdx := findNextTokenIndex(t, p, token.Gt)
	start := p.saveState()
	if args := p.parseTypeArgs(); len(args) != 1 {
		t.Fatalf("first parseTypeArgs = %#v, want one argument", args)
	}
	if len(p.typeArgMemo) != 1 {
		t.Fatalf("typeArgMemo entries = %d, want 1", len(p.typeArgMemo))
	}

	p.restoreState(start)
	p.setAngleOverride(gtIdx, 0)
	if v, ok := p.effectiveAngleOverride(gtIdx); !ok || v != 0 {
		t.Fatalf("override at %d = (%d, %v), want explicit (0, true)", gtIdx, v, ok)
	}
	if args := p.parseTypeArgs(); len(args) != 1 {
		t.Fatalf("second parseTypeArgs = %#v, want one argument", args)
	}
	if len(p.typeArgMemo) != 2 {
		t.Fatalf("typeArgMemo entries = %d, want 2 distinct entries for differing angle overrides", len(p.typeArgMemo))
	}
}

func TestTypeArgSearchMemoKeyTracksAngleOverrides(t *testing.T) {
	p, _ := newRound12Parser(t, "A::<i32>\n")
	for p.current.Kind != token.Lt {
		p.advance()
	}
	gtIdx := findNextTokenIndex(t, p, token.Gt)
	search := &typeArgListSearch{p: p, prefer: false, failed: make(map[typeArgMemoKey]typeArgSearchResult)}
	baseKey := search.memoKey()
	search.failed[baseKey] = typeArgSearchResult{}

	// Model the differing override states left behind by speculative greedy and
	// conservative candidates at the same cursor.
	p.setAngleOverride(gtIdx, 0)
	overrideKey := search.memoKey()
	if overrideKey == baseKey {
		t.Fatalf("type-arg search key did not change with angle override state: %+v", overrideKey)
	}
	if _, ok := search.failed[overrideKey]; ok {
		t.Fatal("failed search memo reused an entry across differing angle override states")
	}
}

func TestParserStatesEquivalentAndMemoKeysTrackAngleOverrides(t *testing.T) {
	p, _ := newRound12Parser(t, "A::<i32>\n")
	for p.current.Kind != token.Lt {
		p.advance()
	}
	gtIdx := findNextTokenIndex(t, p, token.Gt)
	base := p.saveState()
	baseKey := p.makeMemoKey(parseMemoGroup)

	p.setAngleOverride(gtIdx, 0)
	overridden := p.saveState()
	if parserStatesEquivalent(base, overridden) {
		t.Fatal("parserStatesEquivalent treated states with differing angle overrides as equivalent")
	}
	if key := p.makeMemoKey(parseMemoGroup); key == baseKey {
		t.Fatalf("parse memo key did not change with angle override state: %+v", key)
	}

	// Recreating the same semantic override state through another update path
	// must keep equivalent states and memo keys identical.
	first := p.saveState()
	firstKey := p.makeMemoKey(parseMemoGroup)
	p.setAngleOverride(gtIdx, 1)
	p.setAngleOverride(gtIdx, 0)
	second := p.saveState()
	secondKey := p.makeMemoKey(parseMemoGroup)
	if !parserStatesEquivalent(first, second) {
		t.Fatal("parserStatesEquivalent rejected semantically identical angle override states")
	}
	if firstKey != secondKey {
		t.Fatalf("parse memo key changed for semantically identical angle override states: %+v != %+v", firstKey, secondKey)
	}
}

func TestSyntheticCloserConsumedAsOperatorUpdatesOverride(t *testing.T) {
	p, reporter := newRound12Parser(t, "type X = Outer::<Inner::<i32>>\n0>\n")
	_ = p.Parse()
	if diags := reporter.Diagnostics(); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	shrIdx := -1
	newlineIdx := -1
	for i, tok := range p.tokens {
		if tok.Kind == token.Shr && shrIdx < 0 {
			shrIdx = i
		}
		if tok.Kind == token.Newline && shrIdx >= 0 && newlineIdx < 0 {
			newlineIdx = i
		}
	}
	if shrIdx < 0 || newlineIdx < 0 {
		t.Fatalf("did not find Shr/newline tokens in %v", p.tokens)
	}
	if v, ok := p.effectiveAngleOverride(shrIdx); !ok || v != 1 {
		t.Fatalf("Shr override = (%d, %v), want (1, true) after remaining synthetic closer became comparison operator", v, ok)
	}
	if angle := p.tokenAngleNestingAt(newlineIdx); angle != 1 {
		t.Fatalf("angle nesting at newline = %d, want 1 while Outer remains open", angle)
	}
	if total := p.tokenNestingAt(newlineIdx); total != 1 {
		t.Fatalf("total nesting at newline = %d, want 1 while Outer remains open", total)
	}
}
