package token

import "fmt"

type Kind uint8

const (
	Eof Kind = iota
	Illegal
	Newline
	Ident
	Integer
	True
	False
	Fn
	Let
	Mut
	Semicolon
	Colon
	Comma
	Assign
	Plus
	Minus
	Star
	Slash
	Percent
	Bang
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
	case Integer:
		return "integer literal"
	case True:
		return "'true'"
	case False:
		return "'false'"
	case Fn:
		return "'fn'"
	case Let:
		return "'let'"
	case Mut:
		return "'mut'"
	case Semicolon:
		return "';'"
	case Colon:
		return "':'"
	case Comma:
		return "','"
	case Assign:
		return "'='"
	case Plus:
		return "'+'"
	case Minus:
		return "'-'"
	case Star:
		return "'*'"
	case Slash:
		return "'/'"
	case Percent:
		return "'%'"
	case Bang:
		return "'!'"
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
