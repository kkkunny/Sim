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

func TestTypeArgCloserFollowedByOperandReusesNewlineRunCache(t *testing.T) {
	const newlines = 100000
	const calls = 10000
	cases := []struct {
		name  string
		kind  token.Kind
		op    string
		right string
	}{
		{name: "gt", kind: token.Gt, op: ">", right: "0"},
		{name: "shr", kind: token.Shr, op: ">>", right: "1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := "type X = N " + tc.op + strings.Repeat("\n", newlines) + tc.right + "\n"
			src := reader.New("test.sim", []byte(source))
			reporter := report.NewReporter()
			p := New(lex.New(src, reporter), reporter)
			for p.current.Kind != tc.kind {
				if p.current.Kind == token.Illegal || p.current.Kind == token.Eof {
					t.Fatalf("did not reach %s candidate, stopped at %s", tc.kind, p.current.Kind)
				}
				p.advance()
			}
			start := time.Now()
			for i := 0; i < calls; i++ {
				if !p.typeArgCloserFollowedByOperand() {
					t.Fatalf("call %d: closer followed by operand = false, want true", i)
				}
			}
			if elapsed := time.Since(start); elapsed >= parsePerfDeadline() {
				t.Fatalf("%d lookahead calls over a %d-newline run took %s, want <%s", calls, newlines, elapsed, parsePerfDeadline())
			}
		})
	}
}
