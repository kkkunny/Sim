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
	tokens, diags := scan("fn let mut return true false if else")
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	want := []token.Kind{
		token.Fn, token.Let, token.Mut, token.Return, token.True, token.False, token.Ident, token.Ident,
	}
	if got := kinds(tokens); !equalKinds(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	if tokens[6].Text != "if" || tokens[7].Text != "else" {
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
