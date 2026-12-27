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
	if s == "fn" {
		return Fn
	}
	return Ident
}

func (t Token) String() string {
	switch t.Kind {
	case Ident, Illegal:
		return fmt.Sprintf("%s %q", t.Kind, t.Text)
	default:
		return t.Kind.String()
	}
}
