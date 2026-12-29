package token

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/reader"
)

type Token struct {
	Kind Kind
	Text string
	Pos  reader.Position
	// Lit 保存字面量解码后的值，仅 Integer/Float/Char/String 使用
	Lit Literal
}

// Literal 保存字面量 token 的解码结果
type Literal struct {
	Int     uint64  // Integer 字面量值；超出 uint64 时 IntOverflow 为 true
	Float64 float64 // Float 字面量按 f64 舍入的值
	Float32 float32 // Float 字面量按 f32 舍入的值
	Char    rune    // Char 字面量解码后的 Unicode 标量
	Str     string  // String 字面量解码转义后的内容

	IntOverflow     bool
	Float64Overflow bool
	Float32Overflow bool
}

func LookupIdent(s string) Kind {
	switch s {
	case "fn":
		return Fn
	case "let":
		return Let
	case "mut":
		return Mut
	case "const":
		return Const
	case "if":
		return If
	case "impl":
		return Impl
	case "else":
		return Else
	case "for":
		return For
	case "match":
		return Match
	case "type":
		return Type
	case "trait":
		return Trait
	case "struct":
		return Struct
	case "enum":
		return Enum
	case "pub":
		return Pub
	case "use":
		return Use
	case "as":
		return As
	case "in":
		return In
	case "where":
		return Where
	case "break":
		return Break
	case "continue":
		return Continue
	case "return":
		return Return
	case "self":
		return Self
	case "Self":
		return SelfType
	case "true":
		return True
	case "false":
		return False
	default:
		return Ident
	}
}

func (t Token) String() string {
	switch t.Kind {
	case Ident, Illegal, Integer:
		return fmt.Sprintf("%s %q", t.Kind, t.Text)
	default:
		return t.Kind.String()
	}
}
