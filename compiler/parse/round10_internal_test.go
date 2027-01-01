package parse

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func TestParseTypeArgMemoCarriesLimitFailed(t *testing.T) {
	src := reader.New("test.sim", []byte("type X = A::<i32>"))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	for p.current.Kind != token.Lt {
		if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
			t.Fatalf("did not reach `<`, stopped at %s", p.current.Kind)
		}
		p.advance()
	}
	key := typeArgMemoKey{
		cursor:      p.cursor,
		parenDepth:  p.parenDepth,
		noStructLit: p.noStructLit,
		bound:       false,
		prefer:      p.typeArgPreferConservative,
		listDepth:   p.typeArgLists,
		depth:       p.typeArgDepth,
	}
	p.typeArgMemo = map[typeArgMemoKey]typeArgMemoResult{
		key: {
			cursor:      p.cursor + 1,
			current:     p.current,
			failed:      true,
			limitFailed: true,
		},
	}
	p.parseTypeArgs()
	if !p.failed || !p.limitFailed {
		t.Fatalf("memo hit state = failed=%v limitFailed=%v, want both true", p.failed, p.limitFailed)
	}
}

func TestParseTypeArgsContextClearsStickyLimitFailed(t *testing.T) {
	src := reader.New("test.sim", []byte("type X = A::<i32>"))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	for p.current.Kind != token.Lt {
		if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
			t.Fatalf("did not reach `<`, stopped at %s", p.current.Kind)
		}
		p.advance()
	}
	p.limitFailed = true
	args := p.parseTypeArgs()
	if p.failed || p.limitFailed {
		t.Fatalf("parseTypeArgs state = failed=%v limitFailed=%v, want clean success", p.failed, p.limitFailed)
	}
	if len(args) != 1 {
		t.Fatalf("arguments = %#v, want one argument", args)
	}
	if len(reporter.Diagnostics()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", reporter.Diagnostics())
	}
}

func TestParseLimitFailureRecoveryUsesExplicitDepthForSyntheticCloser(t *testing.T) {
	src := reader.New("test.sim", []byte("type X = A::<B::<i32>>\nfn main() {}\n"))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	for p.current.Kind != token.Shr {
		if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
			t.Fatalf("did not reach `>>`, stopped at %s", p.current.Kind)
		}
		p.advance()
	}
	if !p.consumeTypeArgGt() {
		t.Fatal("consumeTypeArgGt on `>>` returned false")
	}
	if !p.isSyntheticCurrent() || p.current.Kind != token.Gt {
		t.Fatalf("current = %+v synthetic=%v, want synthetic `>`", p.current, p.isSyntheticCurrent())
	}
	if depth := p.currentNestingDepth(); depth != 1 {
		t.Fatalf("current nesting depth = %d, want 1 for remaining synthetic closer", depth)
	}
	p.failed = true
	p.limitFailed = true
	p.synchronizeDeclaration()
	if p.current.Kind != token.Fn {
		t.Fatalf("synchronize stopped at %s (%q), want fn declaration", p.current.Kind, p.current.Text)
	}
}

func TestParseTypeArgBudgetNearLimitIgnoresDiscardedCandidates(t *testing.T) {
	const argCount = maxTypeArgAttempts - 1
	var b strings.Builder
	b.WriteString("type T = A::<")
	for i := 0; i < argCount; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("i32")
	}
	b.WriteString(">\nfn main() {}")
	src := reader.New("test.sim", []byte(b.String()))
	reporter := report.NewReporter()
	p := New(lex.New(src, reporter), reporter)
	file := p.Parse()
	if p.failed {
		t.Fatalf("parse failed: %+v", reporter.Diagnostics())
	}
	if len(reporter.Diagnostics()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", reporter.Diagnostics())
	}
	if p.typeArgLimitCount != 0 {
		t.Fatalf("typeArgLimitCount = %d, want 0 (discarded candidates must not consume limit counters)", p.typeArgLimitCount)
	}
	if len(p.typeArgMemo) == 0 {
		t.Fatal("typeArgMemo is empty; discarded candidate must not disable memoization")
	}
	if len(file.Decls) != 2 {
		t.Fatalf("declarations = %d, want type T and fn main", len(file.Decls))
	}
}
