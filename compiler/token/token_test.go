package token_test

import (
	"fmt"
	goast "go/ast"
	goparser "go/parser"
	gotoken "go/token"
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

func TestKindStringCoversAllDeclaredKinds(t *testing.T) {
	// 从 kind.go 推导连续枚举的完整范围，避免新增 Kind 后测试漏检。
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, "kind.go", nil, 0)
	if err != nil {
		t.Fatalf("parse kind.go: %v", err)
	}
	count := -1
	for _, decl := range file.Decls {
		gen, ok := decl.(*goast.GenDecl)
		if !ok || gen.Tok != gotoken.CONST || count >= 0 {
			continue
		}
		var names []string
		isKindBlock := false
		for _, spec := range gen.Specs {
			vs, ok := spec.(*goast.ValueSpec)
			if !ok {
				continue
			}
			if len(names) == 0 && len(vs.Names) > 0 {
				if ident, ok := vs.Type.(*goast.Ident); ok && ident.Name == "Kind" {
					isKindBlock = true
				}
			}
			for _, name := range vs.Names {
				names = append(names, name.Name)
			}
		}
		if isKindBlock {
			count = len(names)
		}
	}
	if count <= 0 {
		t.Fatal("could not determine declared Kind count from kind.go")
	}
	for i := 0; i < count; i++ {
		k := token.Kind(i)
		text := k.String()
		if text == "" {
			t.Fatalf("Kind(%d).String() is empty", k)
		}
		if fallback := fmt.Sprintf("token(%d)", k); text == fallback {
			t.Fatalf("Kind(%d).String() fell back to %q for declared kind", k, fallback)
		}
	}
	unknown := token.Kind(count)
	if got := unknown.String(); got != fmt.Sprintf("token(%d)", unknown) {
		t.Fatalf("unknown Kind(%d).String() = %q, want fallback", count, got)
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
