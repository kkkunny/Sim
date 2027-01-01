package parse

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestAngleNestingIgnoresExpressionOperators(t *testing.T) {
	sources := []string{
		"type X = Outer::<1 > 0, Inner::<i32>,\n\nconst 2>",
		"type X = Outer::<1 >> 2, Inner::<i32>,\n\nconst 2>",
		"type X = Outer::<1 >= 2, Inner::<i32>,\n\nconst 2>",
		"type X = Outer::<Inner::<1 > 0>, Inner2::<i32>,\n\nconst 2>",
	}
	for _, source := range sources {
		src := reader.New("test.sim", []byte(source))
		reporter := report.NewReporter()
		p := New(lex.New(src, reporter), reporter)
		_ = p.Parse()
		if p.failed || len(reporter.Diagnostics()) != 0 {
			t.Fatalf("%q: parse failed: %+v", source, reporter.Diagnostics())
		}
		foundNewline := false
		for i, tok := range p.tokens {
			if tok.Kind != token.Newline {
				continue
			}
			foundNewline = true
			if angle := p.tokenAngleNestingAt(i); angle != 1 {
				t.Fatalf("%q: angle nesting at newline %d = %d, want 1", source, i, angle)
			}
			if total := p.tokenNestingAt(i); total != 1 {
				t.Fatalf("%q: total nesting at newline %d = %d, want 1", source, i, total)
			}
		}
		if !foundNewline {
			t.Fatalf("%q: no newline token found", source)
		}
	}
}

func TestSyntheticCloserDepthIgnoresEarlierExpressionOperators(t *testing.T) {
	cases := []struct {
		name   string
		source string
		shrs   int
	}{
		{name: "comparison", source: "type X = A::<B::<1 > 0>>", shrs: 1},
		{name: "ge", source: "type X = A::<B::<1 >= 2>>", shrs: 1},
		{name: "shift", source: "type X = A::<B::<1 >> 2>>", shrs: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := reader.New("test.sim", []byte(tc.source))
			reporter := report.NewReporter()
			p := New(lex.New(src, reporter), reporter)
			seen := 0
			for {
				if p.current.Kind == token.Shr {
					seen++
					if seen == tc.shrs {
						break
					}
				}
				if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
					t.Fatalf("did not reach Shr %d, stopped at %s", tc.shrs, p.current.Kind)
				}
				p.advance()
			}
			idx := p.cursor
			if angle := p.tokenAngleNestingAt(idx); angle != 2 {
				t.Fatalf("angle nesting before closing Shr = %d, want 2", angle)
			}
			if !p.consumeTypeArgGt() {
				t.Fatal("consumeTypeArgGt on closing Shr returned false")
			}
			if !p.isSyntheticCurrent() || p.current.Kind != token.Gt {
				t.Fatalf("current = %+v synthetic=%v, want synthetic `>`", p.current, p.isSyntheticCurrent())
			}
			if depth := p.currentNestingDepth(); depth != 1 {
				t.Fatalf("current nesting depth = %d, want 1 for remaining synthetic closer", depth)
			}
		})
	}
}

func TestAngleNestingParserContextForGenericDeclarationsAndCalls(t *testing.T) {
	source := "fn f<T>() {}\nfn main() { let x = f::<i32>(1)\n let y = 2 }\n"
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	_ = p.Parse()
	if p.failed || len(reporter.Diagnostics()) != 0 {
		t.Fatalf("parse failed: %+v", reporter.Diagnostics())
	}
	var nextFnIdx = -1
	var callNewlineIdx = -1
	for i, tok := range p.tokens {
		if tok.Kind == token.Fn && i+1 < len(p.tokens) && p.tokens[i+1].Text == "main" && nextFnIdx < 0 {
			nextFnIdx = i
		}
		if tok.Kind == token.Newline && i+1 < len(p.tokens) && p.tokens[i+1].Text == "let" && callNewlineIdx < 0 {
			callNewlineIdx = i
		}
	}
	if nextFnIdx < 0 {
		t.Fatal("did not find fn main token")
	}
	if angle := p.tokenAngleNestingAt(nextFnIdx); angle != 0 {
		t.Fatalf("angle nesting before fn main = %d, want 0 after generic fn declaration", angle)
	}
	if total := p.tokenNestingAt(nextFnIdx); total != 0 {
		t.Fatalf("total nesting before fn main = %d, want 0", total)
	}
	if callNewlineIdx < 0 {
		t.Fatal("did not find newline after generic call")
	}
	if angle := p.tokenAngleNestingAt(callNewlineIdx); angle != 0 {
		t.Fatalf("angle nesting after generic call = %d, want 0", angle)
	}
	if total := p.tokenNestingAt(callNewlineIdx); total != 1 {
		t.Fatalf("total nesting after generic call = %d, want 1 for function block", total)
	}
}

func TestAngleNestingSpeculativeCandidateDoesNotLeak(t *testing.T) {
	source := "type X = Outer::<Inner::<1 >> 2>, Inner2::<i32>,\n\nfn() {}>"
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	_ = p.Parse()
	if p.failed || len(reporter.Diagnostics()) != 0 {
		t.Fatalf("parse failed: %+v", reporter.Diagnostics())
	}
	firstShr := -1
	for i, tok := range p.tokens {
		if tok.Kind == token.Shr {
			firstShr = i
			break
		}
	}
	if firstShr < 0 {
		t.Fatal("did not find first Shr token")
	}
	if v, ok := p.effectiveAngleOverride(firstShr); ok {
		t.Fatalf("first Shr has leaked angle override %d, want default expression operator", v)
	}
	if angle := p.tokenAngleNestingAt(firstShr); angle != 2 {
		t.Fatalf("angle nesting before shift operator = %d, want 2", angle)
	}
}

func TestTypeArgCloserFollowedByOperandShrNewlineClassification(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{name: "const operand", source: "type X = N >>\nconst 2\n", want: true},
		{name: "fn operand", source: "type X = N >>\nfn() {}\n", want: true},
		{name: "type operand", source: "type X = N >>\ntype\n", want: true},
		{name: "const declaration", source: "type X = N >>\nconst C: i32 = 1\n", want: false},
		{name: "fn declaration", source: "type X = N >>\nfn main() {}\n", want: false},
		{name: "type declaration", source: "type X = N >>\ntype Y = i32\n", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := reader.New("test.sim", []byte(tc.source))
			reporter := report.NewReporter()
			p := New(lex.New(src, reporter), reporter)
			for p.current.Kind != token.Shr {
				if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
					t.Fatalf("did not reach Shr, stopped at %s", p.current.Kind)
				}
				p.advance()
			}
			if got := p.typeArgCloserFollowedByOperand(); got != tc.want {
				t.Fatalf("typeArgCloserFollowedByOperand() = %v, want %v", got, tc.want)
			}
		})
	}
}
