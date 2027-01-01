package parse_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/dump"
)

func TestParseGenericCallComparisonAndShiftWithParenthesizedOperands(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "ge with parenthesized RHS",
			source: "fn main() { let x = f::<i32>(1) >= (1) }",
			want:   "fn main() {\n    let x = (f::<i32>(1) >= (1))\n}",
		},
		{
			name:   "shr with parenthesized RHS",
			source: "fn main() { let x = f::<i32>(1) >> (1) }",
			want:   "fn main() {\n    let x = (f::<i32>(1) >> (1))\n}",
		},
		{
			name:   "nested generic call followed by comparison",
			source: "fn main() { let x = f::<g::<i32>(1)> > (2) }",
			want:   "fn main() {\n    let x = (f::<g::<i32>(1)> > (2))\n}",
		},
		{
			name:   "bare gt with parenthesized RHS",
			source: "fn main() { let x = f::<i32>(1) > (2) }",
			want:   "fn main() {\n    let x = (f::<i32>(1) > (2))\n}",
		},
		{
			name:   "type parameter ge with parenthesized RHS",
			source: "fn main() { let x = f::<T>(x) >= (y) }",
			want:   "fn main() {\n    let x = (f::<T>(x) >= (y))\n}",
		},
		{
			name:   "type parameter shr with parenthesized RHS",
			source: "fn main() { let x = f::<T>(x) >> (y) }",
			want:   "fn main() {\n    let x = (f::<T>(x) >> (y))\n}",
		},
		{
			name:   "nested type parameter call followed by comparison",
			source: "fn main() { let x = f::<g::<T>(x)> > (y) }",
			want:   "fn main() {\n    let x = (f::<g::<T>(x)> > (y))\n}",
		},
		{
			name:   "shift assignment after generic call",
			source: "fn main() { let mut x = f::<i32>(1) >>= (2) }",
			want:   "fn main() {\n    let mut x = f::<i32>(1) >>= (2)\n}",
		},
		{
			name:   "ge in type argument context",
			source: "type X = Outer::<f::<i32>(1) >= (1)>",
			want:   "type X = Outer::<(f::<i32>(1) >= (1))>",
		},
		{
			name:   "shr in type argument context",
			source: "type X = Outer::<f::<i32>(1) >> (1)>",
			want:   "type X = Outer::<(f::<i32>(1) >> (1))>",
		},
		{
			name:   "nested call comparison in type argument context",
			source: "type X = Outer::<f::<g::<i32>(1)> > (2)>",
			want:   "type X = Outer::<(f::<g::<i32>(1)> > (2))>",
		},
		{
			name:   "bare gt in type argument context",
			source: "type X = Outer::<f::<i32>(1) > (2)>",
			want:   "type X = Outer::<(f::<i32>(1) > (2))>",
		},
		{
			name:   "type parameter ge in type argument context",
			source: "type X = Outer::<f::<T>(x) >= (y)>",
			want:   "type X = Outer::<(f::<T>(x) >= (y))>",
		},
		{
			name:   "type parameter shr in type argument context",
			source: "type X = Outer::<f::<T>(x) >> (y)>",
			want:   "type X = Outer::<(f::<T>(x) >> (y))>",
		},
		{
			name:   "nested type parameter call comparison in type argument context",
			source: "type X = Outer::<f::<g::<T>(x)> > (y)>",
			want:   "type X = Outer::<(f::<g::<T>(x)> > (y))>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if len(file.Decls) != 1 {
				t.Fatalf("declarations = %#v, want one declaration", file.Decls)
			}
			var b bytes.Buffer
			if err := dump.AST(&b, file); err != nil {
				t.Fatalf("dump AST: %v", err)
			}
			if got := strings.TrimSpace(b.String()); got != tc.want {
				t.Fatalf("AST = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseRejectsGreedyCloserStealingComparisonOrShiftOperator(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{name: "ge", source: "fn main() { let x = f::<N > 0 >= (1) }"},
		{name: "shr", source: "fn main() { let x = f::<N > 0 >> (1) }"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := parseSource(tc.source)
			if len(diags) == 0 {
				t.Fatalf("%q parsed without diagnostic, want rejection instead of silent reassociation", tc.source)
			}
		})
	}
}

func TestParseNestedGenericCallsWithLongSuffixPerf(t *testing.T) {
	cases := []struct {
		name      string
		depth     int
		suffixLen int
	}{
		{name: "depth-100-suffix-20k", depth: 100, suffixLen: 20000},
		{name: "depth-900-suffix-100k", depth: 900, suffixLen: 100000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString("fn main() { let x = ")
			for i := 0; i < tc.depth; i++ {
				b.WriteString("f::<i32>(")
			}
			b.WriteString("1")
			for i := 0; i < tc.suffixLen/2; i++ {
				b.WriteString(" + 1")
			}
			for i := 0; i < tc.depth; i++ {
				b.WriteString(")")
			}
			b.WriteString(" }\n")
			source := b.String()
			start := time.Now()
			file, diags := parseSource(source)
			elapsed := time.Since(start)
			if elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing depth-%d nested generic calls with %d-token suffix took %s, want <%s",
					tc.depth, tc.suffixLen, elapsed, parsePerfDeadline())
			}
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if len(file.Decls) != 1 {
				t.Fatalf("declarations = %#v, want one function declaration", file.Decls)
			}
		})
	}
}
