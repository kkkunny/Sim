package token

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/reader"
)

type Token struct {
	Kind Kind
	Text string
	Pos  reader.Position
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
	case "else":
		return Else
	case "for":
		return For
	case "type":
		return Type
	case "pub":
		return Pub
	case "use":
		return Use
	case "as":
		return As
	case "break":
		return Break
	case "continue":
		return Continue
	case "return":
		return Return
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
