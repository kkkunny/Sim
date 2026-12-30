package token_test

import (
	"testing"

	"github.com/kkkunny/Sim/compiler/token"
)

func TestLookupIdentKeywords(t *testing.T) {
	keywords := map[string]token.Kind{
		"fn": token.Fn, "let": token.Let, "mut": token.Mut, "const": token.Const,
		"if": token.If, "impl": token.Impl, "else": token.Else, "for": token.For,
		"match": token.Match, "type": token.Type, "trait": token.Trait,
		"struct": token.Struct, "enum": token.Enum, "pub": token.Pub,
		"use": token.Use, "as": token.As, "in": token.In, "where": token.Where,
		"break": token.Break, "continue": token.Continue, "return": token.Return,
		"self": token.Self, "Self": token.SelfType, "true": token.True,
		"false": token.False,
	}
	for text, want := range keywords {
		if got := token.LookupIdent(text); got != want {
			t.Errorf("LookupIdent(%q) = %v, want %v", text, got, want)
		}
	}
	for _, text := range []string{"", "fnx", "TRUE", "Self_", "let1"} {
		if got := token.LookupIdent(text); got != token.Ident {
			t.Errorf("LookupIdent(%q) = %v, want Ident", text, got)
		}
	}
}

func TestKindStringNotEmpty(t *testing.T) {
	// Kind 当前定义为连续枚举；确保每个已定义 kind 都有稳定的非空描述。
	for k := token.Eof; k <= token.Question; k++ {
		if text := k.String(); text == "" {
			t.Fatalf("Kind(%d).String() is empty", k)
		}
	}
}

func TestTokenStringQuotesTextualKinds(t *testing.T) {
	tok := token.Token{Kind: token.Ident, Text: "value"}
	if got := tok.String(); got != `identifier "value"` {
		t.Fatalf("Ident token String() = %q", got)
	}
	tok = token.Token{Kind: token.Integer, Text: "42"}
	if got := tok.String(); got != `integer literal "42"` {
		t.Fatalf("Integer token String() = %q", got)
	}
	tok = token.Token{Kind: token.Fn}
	if got := tok.String(); got != "'fn'" {
		t.Fatalf("Fn token String() = %q", got)
	}
}
