package tests

import (
	"strings"
	"testing"

	"github.com/kkkunny/Sim/compiler/config"
	"github.com/kkkunny/Sim/compiler/driver"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func scanContinuationTokens(t *testing.T, source string) ([]token.Kind, []report.Diagnostic) {
	t.Helper()
	src := reader.New("continuation.sim", []byte(source))
	reporter := report.NewReporter()
	scanner := lex.New(src, reporter)
	var kinds []token.Kind
	for {
		tok := scanner.Scan()
		kinds = append(kinds, tok.Kind)
		if tok.Kind == token.Eof {
			break
		}
	}
	return kinds, reporter.Diagnostics()
}

func equalTokenKinds(got, want []token.Kind) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestContinuationBlankLineAfterArrowAndFatArrowKeepsSeparator(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   []token.Kind
	}{
		{
			name:   "arrow single newline continues",
			source: "a ->\nb",
			want:   []token.Kind{token.Ident, token.Arrow, token.Ident, token.Eof},
		},
		{
			name:   "arrow blank line keeps newline",
			source: "a ->\n\nb",
			want:   []token.Kind{token.Ident, token.Arrow, token.Newline, token.Ident, token.Eof},
		},
		{
			name:   "fat arrow single newline continues",
			source: "a =>\nb",
			want:   []token.Kind{token.Ident, token.FatArrow, token.Ident, token.Eof},
		},
		{
			name:   "fat arrow blank line keeps newline",
			source: "a =>\n\nb",
			want:   []token.Kind{token.Ident, token.FatArrow, token.Newline, token.Ident, token.Eof},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kinds, diags := scanContinuationTokens(t, tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if !equalTokenKinds(kinds, tc.want) {
				t.Fatalf("token kinds = %v, want %v", kinds, tc.want)
			}
		})
	}
}

func TestContinuationQuestionBeforeArrowAndFatArrowKeepsSeparator(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   []token.Kind
	}{
		{
			name:   "question before arrow",
			source: "a?\n-> b",
			want:   []token.Kind{token.Ident, token.Question, token.Newline, token.Arrow, token.Ident, token.Eof},
		},
		{
			name:   "question before fat arrow",
			source: "a?\n=> b",
			want:   []token.Kind{token.Ident, token.Question, token.Newline, token.FatArrow, token.Ident, token.Eof},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kinds, diags := scanContinuationTokens(t, tc.source)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if !equalTokenKinds(kinds, tc.want) {
				t.Fatalf("token kinds = %v, want %v", kinds, tc.want)
			}
		})
	}
}

func TestParseQuestionBeforeArrowLeavesStatementSeparator(t *testing.T) {
	cases := []struct {
		name   string
		source string
		arrow  string
	}{
		{
			name:   "arrow",
			source: "fn main() {\n    let x = opt?\n    -> i32\n}\n",
			arrow:  "->",
		},
		{
			name:   "fat arrow",
			source: "fn main() {\n    let x = opt?\n    => i32\n}\n",
			arrow:  "=>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := driver.New(config.Options{})
			_ = session.ParseSource("question.sim", []byte(tc.source))
			diags := session.Reporter().Diagnostics()
			if len(diags) != 1 {
				t.Fatalf("diagnostics = %+v, want one parser error at the arrow", diags)
			}
			diag := diags[0]
			if diag.Code != report.UnexpectedToken || !strings.Contains(diag.Message, "expected a statement") {
				t.Fatalf("diagnostic = %+v, want unexpected-token statement error at %q", diag, tc.arrow)
			}
			wantBegin := strings.Index(tc.source, tc.arrow)
			if diag.Position.Begin != wantBegin || diag.Position.End != wantBegin+len(tc.arrow) {
				t.Fatalf("diagnostic span = [%d,%d), want arrow [%d,%d); newline must remain a separator",
					diag.Position.Begin, diag.Position.End, wantBegin, wantBegin+len(tc.arrow))
			}
		})
	}
}
