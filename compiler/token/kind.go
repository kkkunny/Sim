package token

import "fmt"

type Kind uint8

const (
	Eof Kind = iota
	Illegal
	Newline
	Ident
	Fn
	Semicolon
	LParen
	RParen
	LBrace
	RBrace
)

func (k Kind) String() string {
	switch k {
	case Eof:
		return "end of file"
	case Illegal:
		return "illegal token"
	case Newline:
		return "newline"
	case Ident:
		return "identifier"
	case Fn:
		return "'fn'"
	case Semicolon:
		return "';'"
	case LParen:
		return "'('"
	case RParen:
		return "')'"
	case LBrace:
		return "'{'"
	case RBrace:
		return "'}'"
	default:
		return fmt.Sprintf("token(%d)", k)
	}
}
