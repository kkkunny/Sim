package lex_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func scan(source string) ([]token.Token, []report.Diagnostic) {
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	lexer := lex.New(src, reporter)
	var tokens []token.Token
	for {
		tok := lexer.Scan()
		if tok.Kind == token.Eof {
			break
		}
		tokens = append(tokens, tok)
		if tok.Kind == token.Illegal {
			break
		}
	}
	return tokens, reporter.Diagnostics()
}

func kinds(tokens []token.Token) []token.Kind {
	result := make([]token.Kind, len(tokens))
	for i, tok := range tokens {
		result[i] = tok.Kind
	}
	return result
}

func equalKinds(got, want []token.Kind) bool {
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

func TestKeywordBoundaries(t *testing.T) {
	tokens, diags := scan("fn let mut return if else true false struct match loop in _in")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{
		token.Fn, token.Let, token.Mut, token.Return, token.If, token.Else, token.True, token.False, token.Struct, token.Match, token.Ident, token.In, token.Ident,
	}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	if tokens[10].Text != "loop" {
		t.Fatalf("unimplemented keywords must remain identifiers: %+v", tokens)
	}
}

func TestIntegerAndPunctuationTokens(t *testing.T) {
	tokens, diags := scan("123 007 :=_true")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{
		token.Integer, token.Integer, token.Colon, token.Assign, token.Ident,
	}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	if tokens[0].Text != "123" || tokens[1].Text != "007" || tokens[4].Text != "_true" {
		t.Fatalf("texts = %+v", tokens)
	}
}

func TestArithmeticOperatorTokens(t *testing.T) {
	tokens, diags := scan("a+b-c*d/e%f")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{
		token.Ident, token.Plus, token.Ident,
		token.Minus, token.Ident,
		token.Star, token.Ident,
		token.Slash, token.Ident,
		token.Percent, token.Ident,
	}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestUnaryOperatorToken(t *testing.T) {
	tokens, diags := scan("!a+-b")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{token.Bang, token.Ident, token.Plus, token.Minus, token.Ident}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestSlashOperatorAndComments(t *testing.T) {
	tokens, diags := scan("a/b// c\nd/*e*/f")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{
		token.Ident, token.Slash, token.Ident,
		token.Newline, token.Ident, token.Ident,
	}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestWhitespaceAndNewlines(t *testing.T) {
	tokens, diags := scan("fn\rmain\r\n()")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{token.Fn, token.Ident, token.Newline, token.LParen, token.RParen}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestLineCommentLeavesNewline(t *testing.T) {
	tokens, diags := scan("// 注释\r\nfn")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{token.Newline, token.Fn}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestNestedBlockComment(t *testing.T) {
	tokens, diags := scan("a/* outer\n/* inner */\nend */b")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{token.Ident, token.Ident}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestUnterminatedBlockComment(t *testing.T) {
	_, diags := scan("fn /* outer /* inner */")
	if len(diags) != 1 || diags[0].Code != report.UnterminatedBlockComment {
		t.Fatalf("diagnostics = %+v", diags)
	}
}

func TestUnterminatedBlockCommentScanTerminates(t *testing.T) {
	source := "fn /* outer\nstill open"
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	lexer := lex.New(src, reporter)
	var tokens []token.Token
	for i := 0; i < 5; i++ {
		tok := lexer.Scan()
		tokens = append(tokens, tok)
		if tok.Kind == token.Eof {
			break
		}
	}
	if len(tokens) != 3 || tokens[0].Kind != token.Fn ||
		tokens[1].Kind != token.Illegal || tokens[2].Kind != token.Eof {
		t.Fatalf("tokens = %+v, want fn, illegal, eof", tokens)
	}
	if tokens[1].Pos.Begin != 3 || tokens[1].Pos.End != len(source) {
		t.Fatalf("illegal token span = [%d,%d), want [3,%d)", tokens[1].Pos.Begin, tokens[1].Pos.End, len(source))
	}
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.UnterminatedBlockComment {
		t.Fatalf("diagnostics = %+v", diags)
	}
	if eof := lexer.Scan(); eof.Kind != token.Eof {
		t.Fatalf("scan after eof = %+v", eof)
	}
}

func TestLineContinuationTokens(t *testing.T) {
	continuations := []string{
		"+", "-", "*", "/", "%", "&", "|", "^", "<<",
		"==", "!=", "<", "<=", ">=", "&&", "||",
		"=", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>=",
		",", "::", "->", "=>",
	}
	for _, op := range continuations {
		source := "a " + op + "\nident"
		tokens, diags := scan(source)
		if len(diags) != 0 {
			t.Fatalf("%q: unexpected diagnostics: %+v", source, diags)
		}
		for _, tok := range tokens {
			if tok.Kind == token.Newline {
				t.Fatalf("%q: emitted newline in tokens %+v", source, tokens)
			}
		}
		if len(tokens) < 2 || tokens[len(tokens)-1].Kind != token.Ident {
			t.Fatalf("%q: tokens = %+v, want trailing identifier", source, tokens)
		}
	}
	questionContinuations := []string{
		"a?\n.b", "a?\n+ b", "a?\n::b", "a?\n[0]", "a?\n? b",
		"a?\n> b", "a?\n>> b",
	}
	for _, source := range questionContinuations {
		tokens, diags := scan(source)
		if len(diags) != 0 {
			t.Fatalf("%q: unexpected diagnostics: %+v", source, diags)
		}
		for _, tok := range tokens {
			if tok.Kind == token.Newline {
				t.Fatalf("%q: emitted newline in tokens %+v", source, tokens)
			}
		}
	}
	tokens, diags := scan("a?\nreturn")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	foundNewline := false
	for _, tok := range tokens {
		if tok.Kind == token.Newline {
			foundNewline = true
		}
	}
	if !foundNewline {
		t.Fatalf("`?` followed by statement keyword should keep newline: %+v", tokens)
	}
}

func TestBangDoesNotContinueLine(t *testing.T) {
	tokens, diags := scan("a !\nb")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{token.Ident, token.Bang, token.Newline, token.Ident}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v (tokens=%+v)", got, want, tokens)
	}
}

func TestQuestionContinuationExcludesPrefixOnlyTokens(t *testing.T) {
	cases := []struct {
		source string
		want   []token.Kind
	}{
		{
			source: "a?\n!b",
			want:   []token.Kind{token.Ident, token.Question, token.Newline, token.Bang, token.Ident},
		},
		{
			source: "a?\n-> b",
			want:   []token.Kind{token.Ident, token.Question, token.Newline, token.Arrow, token.Ident},
		},
		{
			source: "a?\n=> b",
			want:   []token.Kind{token.Ident, token.Question, token.Newline, token.FatArrow, token.Ident},
		},
	}
	for _, tc := range cases {
		tokens, diags := scan(tc.source)
		if len(diags) != 0 {
			t.Fatalf("%q: unexpected diagnostics: %+v", tc.source, diags)
		}
		if got := kinds(tokens); !equalKinds(got, tc.want) {
			t.Fatalf("%q: kinds = %v, want %v (tokens=%+v)", tc.source, got, tc.want, tokens)
		}
	}
}

func TestQuestionContinuationStopsAtBlankLine(t *testing.T) {
	tokens, diags := scan("a?\n\n+ b")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{
		token.Ident, token.Question, token.Newline, token.Newline, token.Plus, token.Ident,
	}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v (tokens=%+v)", got, want, tokens)
	}
	cases := []struct {
		source   string
		newlines int
	}{
		{source: "a? // comment\n+ b", newlines: 0},
		{source: "a?\n+ b", newlines: 0},
		{source: "a?\n\n.b", newlines: 2},
		{source: "a?\n// comment\n+ b", newlines: 2},
	}
	for _, tc := range cases {
		tokens, diags := scan(tc.source)
		if len(diags) != 0 {
			t.Fatalf("%q: unexpected diagnostics: %+v", tc.source, diags)
		}
		newlines := 0
		for _, tok := range tokens {
			if tok.Kind == token.Newline {
				newlines++
			}
		}
		if newlines != tc.newlines {
			t.Fatalf("%q: newlines = %d, want %d: %+v", tc.source, newlines, tc.newlines, tokens)
		}
	}
}

func TestInvalidCharacters(t *testing.T) {
	for _, source := range []string{"fn #", "fn 名称", "fn \x00"} {
		tokens, diags := scan(source)
		if len(diags) != 1 || diags[0].Code != report.InvalidCharacter {
			t.Fatalf("%q: diagnostics = %+v", source, diags)
		}
		if len(tokens) == 0 || tokens[len(tokens)-1].Kind != token.Illegal {
			t.Fatalf("%q: final token = %+v, want illegal", source, tokens)
		}
	}
}

func TestInvalidUTF8(t *testing.T) {
	tokens, diags := scan("// \xff")
	if len(diags) != 1 || diags[0].Code != report.InvalidUTF8 {
		t.Fatalf("diagnostics = %+v", diags)
	}
	if len(tokens) != 1 || tokens[0].Kind != token.Illegal {
		t.Fatalf("tokens = %+v, want one illegal token", tokens)
	}
}

func TestLiteralDecoding(t *testing.T) {
	tokens, diags := scan(`0xFF 1_000 1.5e2 "a\n\u{1F600}" '\x41'`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	wantKinds := []token.Kind{
		token.Integer, token.Integer, token.Float, token.String, token.Char,
	}
	if got := kinds(tokens); !equalKinds(got, wantKinds) {
		t.Fatalf("kinds = %v, want %v", got, wantKinds)
	}
	if tokens[0].Lit.Int != 0xFF || tokens[1].Lit.Int != 1000 {
		t.Fatalf("integer values = %+v", tokens[:2])
	}
	if tokens[2].Lit.Float64 != 150 || tokens[2].Lit.Float32 != 150 {
		t.Fatalf("float values = %+v", tokens[2].Lit)
	}
	if tokens[3].Lit.Str != "a\n😀" {
		t.Fatalf("string value = %q", tokens[3].Lit.Str)
	}
	if tokens[4].Lit.Char != 'A' {
		t.Fatalf("char value = %q", tokens[4].Lit.Char)
	}
}

func TestLiteralOverflowFlags(t *testing.T) {
	long := `999999999999999999999999999999`
	tokens, diags := scan(long + ` 1e400 1e39`)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if !tokens[0].Lit.IntOverflow {
		t.Fatalf("expected integer overflow flag: %+v", tokens[0].Lit)
	}
	if !tokens[1].Lit.Float64Overflow || !tokens[1].Lit.Float32Overflow {
		t.Fatalf("expected f64 and f32 overflow flags: %+v", tokens[1].Lit)
	}
	if tokens[2].Lit.Float64Overflow || !tokens[2].Lit.Float32Overflow {
		t.Fatalf("expected only f32 overflow flag: %+v", tokens[2].Lit)
	}
}

func TestInvalidLiteralDiagnostics(t *testing.T) {
	cases := []struct {
		source string
		code   report.Code
	}{
		{`"\q"`, report.InvalidEscape},
		{`'\q'`, report.InvalidEscape},
		{`''`, report.InvalidCharLiteral},
		{`'ab'`, report.InvalidCharLiteral},
	}
	for _, tc := range cases {
		tokens, diags := scan(tc.source)
		if len(diags) != 1 || diags[0].Code != tc.code {
			t.Fatalf("%s: diagnostics = %+v", tc.source, diags)
		}
		if len(tokens) != 1 || tokens[0].Kind != token.Illegal {
			t.Fatalf("%s: tokens = %+v, want one illegal token", tc.source, tokens)
		}
	}
}

func TestQuestionLookaheadKeepsUnterminatedBlockComment(t *testing.T) {
	source := "a?\n/* open"
	src := reader.New("test.sim", []byte(source))
	reporter := report.NewReporter()
	lexer := lex.New(src, reporter)
	var tokens []token.Token
	for i := 0; i < 10; i++ {
		tok := lexer.Scan()
		tokens = append(tokens, tok)
		if tok.Kind == token.Eof {
			break
		}
	}
	want := []token.Kind{token.Ident, token.Question, token.Newline, token.Illegal, token.Eof}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("tokens = %+v, want kinds %v", tokens, want)
	}
	illegal := tokens[3]
	if illegal.Pos.Begin != 3 || illegal.Pos.End != len(source) {
		t.Fatalf("illegal span = [%d,%d), want [3,%d)", illegal.Pos.Begin, illegal.Pos.End, len(source))
	}
	diags := reporter.Diagnostics()
	if len(diags) != 1 || diags[0].Code != report.UnterminatedBlockComment {
		t.Fatalf("diagnostics = %+v, want one unterminated-block-comment", diags)
	}
	if eof := lexer.Scan(); eof.Kind != token.Eof {
		t.Fatalf("scan after eof = %+v", eof)
	}
}
