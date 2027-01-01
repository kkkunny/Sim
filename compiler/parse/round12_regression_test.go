package parse_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kkkunny/Sim/compiler/dump"
	"github.com/kkkunny/Sim/compiler/report"
)

func TestParseLongTypeArgCallListPerf(t *testing.T) {
	for _, count := range []int{600, 800, 1000} {
		t.Run(fmt.Sprintf("%d-args", count), func(t *testing.T) {
			args := make([]string, count)
			for i := range args {
				args[i] = "id::<i32>(1)"
			}
			source := "type X = Outer::<" + strings.Join(args, ", ") + ">\n"
			start := time.Now()
			_, diags := parseSource(source)
			elapsed := time.Since(start)
			if elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing %d type arguments with generic calls took %s, want <%s", count, elapsed, parsePerfDeadline())
			}
			if len(diags) != 1 || diags[0].Code != report.InvalidTypeArguments ||
				!strings.Contains(diags[0].Message, "attempt limit") {
				t.Fatalf("diagnostics = %+v, want one type-argument attempt-limit error", diags)
			}
		})
	}
}

func TestParseManyGenericDeclarationsAndCallsPerf(t *testing.T) {
	shapes := []struct {
		name      string
		source    string
		wantNoErr bool
	}{
		{
			name: "1000-generic-fns-60-calls",
			source: func() string {
				var b strings.Builder
				for i := 0; i < 1000; i++ {
					fmt.Fprintf(&b, "fn f%d<T>() {}\n", i)
				}
				args := make([]string, 60)
				for i := range args {
					args[i] = "f::<i32>(1)"
				}
				b.WriteString("type X = Outer::<" + strings.Join(args, ", ") + ">\n")
				return b.String()
			}(),
		},
		{
			name:      "64k-generic-fns",
			wantNoErr: true,
			source: func() string {
				var b strings.Builder
				for i := 0; i < 64000; i++ {
					fmt.Fprintf(&b, "fn f%d<T>() {}\n", i)
				}
				return b.String()
			}(),
		},
		{
			name:      "32k-generic-calls",
			wantNoErr: true,
			source: func() string {
				var b strings.Builder
				b.WriteString("fn main() {\n")
				for i := 0; i < 32000; i++ {
					b.WriteString("f::<i32>(1)\n")
				}
				b.WriteString("}\n")
				return b.String()
			}(),
		},
		{
			name: "1000-generic-fns-100-args",
			source: func() string {
				var b strings.Builder
				for i := 0; i < 1000; i++ {
					fmt.Fprintf(&b, "fn f%d<T>() {}\n", i)
				}
				args := make([]string, 100)
				for i := range args {
					args[i] = "f::<i32>(1)"
				}
				b.WriteString("type X = Outer::<" + strings.Join(args, ", ") + ">\n")
				return b.String()
			}(),
		},
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			start := time.Now()
			_, diags := parseSource(shape.source)
			elapsed := time.Since(start)
			if elapsed >= parsePerfDeadline() {
				t.Fatalf("parsing %s took %s, want <%s", shape.name, elapsed, parsePerfDeadline())
			}
			if shape.wantNoErr && len(diags) != 0 {
				t.Fatalf("%s diagnostics = %+v, want none", shape.name, diags)
			}
			if !shape.wantNoErr && len(diags) > 1 {
				t.Fatalf("%s diagnostics = %+v, want at most one bounded diagnostic", shape.name, diags)
			}
		})
	}
}

func TestParseExpressionTurbofishShiftNewlineKeywordOperands(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "const operand",
			source: "fn main() { let x = f::<1 >>\nconst 2>(a) }",
			want:   "fn main() {\n    let x = f::<(1 >> const 2)>(a)\n}",
		},
		{
			name:   "fn operand",
			source: "fn main() { let x = f::<1 >>\nfn() {}>(a) }",
			want:   "fn main() {\n    let x = f::<(1 >> fn() {\n})>(a)\n}",
		},
		{
			name:   "type operand",
			source: "fn main() { let x = f::<1 >>\ntype>(a) }",
			want:   "fn main() {\n    let x = f::<(1 >> type)>(a)\n}",
		},
		{
			name:   "nested const operand",
			source: "fn main() { let x = f::<B::<1 >>\nconst 2>>(a) }",
			want:   "fn main() {\n    let x = f::<B::<(1 >> const 2)>>(a)\n}",
		},
		{
			name:   "nested fn operand",
			source: "fn main() { let x = f::<B::<1 >>\nfn() {}>>(a) }",
			want:   "fn main() {\n    let x = f::<B::<(1 >> fn() {\n})>>(a)\n}",
		},
		{
			name:   "nested type operand",
			source: "fn main() { let x = f::<B::<1 >>\ntype>>(a) }",
			want:   "fn main() {\n    let x = f::<B::<(1 >> type)>>(a)\n}",
		},
		{
			name:   "nested comma-separated args",
			source: "fn main() { let x = f::<B::<1 >>\nconst 2, y>>(a) }",
			want:   "fn main() {\n    let x = f::<B::<(1 >> const 2), y>>(a)\n}",
		},
		{
			name:   "same-line shift before call",
			source: "fn main() { let x = f::<a >> b>(0) }",
			want:   "fn main() {\n    let x = f::<(a >> b)>(0)\n}",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := parseSource(tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if len(file.Decls) != 1 {
				t.Fatalf("declarations = %#v, want one function declaration", file.Decls)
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
