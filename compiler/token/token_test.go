package token_test

import (
	"fmt"
	goast "go/ast"
	"go/constant"
	"go/importer"
	goparser "go/parser"
	gotoken "go/token"
	"go/types"
	"sort"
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
	// 用 go/types 求值 kind.go 中的常量，避免依赖枚举块的源码形状。
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, "kind.go", nil, 0)
	if err != nil {
		t.Fatalf("parse kind.go: %v", err)
	}
	info := &types.Info{Defs: make(map[*goast.Ident]types.Object)}
	conf := types.Config{Importer: importer.Default()}
	pkg, err := conf.Check("token", fset, []*goast.File{file}, info)
	if err != nil {
		t.Fatalf("type-check kind.go: %v", err)
	}
	kindObj := pkg.Scope().Lookup("Kind")
	if kindObj == nil {
		t.Fatal("kind.go does not declare Kind")
	}
	kindType := kindObj.Type()
	declared := make(map[token.Kind]bool)
	for ident, obj := range info.Defs {
		if ident == nil || obj == nil {
			continue
		}
		c, ok := obj.(*types.Const)
		if !ok || !types.Identical(c.Type(), kindType) {
			continue
		}
		value, ok := constant.Uint64Val(c.Val())
		if !ok || value > uint64(^uint8(0)) {
			t.Fatalf("Kind constant %s has invalid value %v", c.Name(), c.Val())
		}
		k := token.Kind(value)
		if declared[k] {
			t.Fatalf("Kind constant %s duplicates Kind(%d)", c.Name(), value)
		}
		declared[k] = true
	}
	if len(declared) == 0 {
		t.Fatal("could not determine declared Kind constants from kind.go")
	}
	kinds := make([]token.Kind, 0, len(declared))
	for k := range declared {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i] < kinds[j] })
	descriptions := make(map[string]token.Kind, len(kinds))
	for _, k := range kinds {
		text := k.String()
		if text == "" {
			t.Fatalf("Kind(%d).String() is empty", k)
		}
		if fallback := fmt.Sprintf("token(%d)", k); text == fallback {
			t.Fatalf("Kind(%d).String() fell back to %q for declared kind", k, fallback)
		}
		if previous, ok := descriptions[text]; ok {
			t.Fatalf("Kind(%d).String() and Kind(%d).String() share description %q", previous, k, text)
		}
		descriptions[text] = k
	}
	unknown := -1
	for i := 0; i <= 255; i++ {
		if !declared[token.Kind(i)] {
			unknown = i
			break
		}
	}
	if unknown < 0 {
		t.Fatal("no undeclared Kind value available for fallback check")
	}
	unknownKind := token.Kind(unknown)
	if got := unknownKind.String(); got != fmt.Sprintf("token(%d)", unknownKind) {
		t.Fatalf("unknown Kind(%d).String() = %q, want fallback", unknown, got)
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
