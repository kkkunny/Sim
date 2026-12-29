package token

import "fmt"

type Kind uint8

const (
	Eof Kind = iota
	Illegal
	Newline
	Ident
	Integer
	Float
	Char
	String
	True
	False
	Fn
	Let
	Mut
	Const
	If
	Else
	Impl
	For
	Match
	Type
	Trait
	Struct
	Enum
	Pub
	Use
	As
	In
	Where
	Break
	Continue
	Return
	Self
	SelfType
	Semicolon
	Colon
	ColonColon
	Comma
	Assign
	PlusAssign
	MinusAssign
	StarAssign
	SlashAssign
	PercentAssign
	BitAndAssign
	BitOrAssign
	BitXorAssign
	ShlAssign
	ShrAssign
	FatArrow
	Dot
	Eq
	Ne
	Lt
	Le
	Gt
	Ge
	AndAnd
	OrOr
	BitAnd
	BitOr
	BitXor
	Shl
	Shr
	Plus
	Minus
	Arrow
	Star
	Slash
	Percent
	Bang
	LParen
	RParen
	LBracket
	RBracket
	LBrace
	RBrace
	At
	Question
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
	case Float:
		return "float literal"
	case Char:
		return "character literal"
	case String:
		return "string literal"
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
	case Const:
		return "'const'"
	case If:
		return "'if'"
	case Impl:
		return "'impl'"
	case Else:
		return "'else'"
	case For:
		return "'for'"
	case Match:
		return "'match'"
	case Type:
		return "'type'"
	case Trait:
		return "'trait'"
	case Struct:
		return "'struct'"
	case Enum:
		return "'enum'"
	case Pub:
		return "'pub'"
	case Use:
		return "'use'"
	case As:
		return "'as'"
	case In:
		return "'in'"
	case Where:
		return "'where'"
	case Break:
		return "'break'"
	case Continue:
		return "'continue'"
	case Return:
		return "'return'"
	case Self:
		return "'self'"
	case SelfType:
		return "'Self'"
	case Semicolon:
		return "';'"
	case Colon:
		return "':'"
	case ColonColon:
		return "'::'"
	case Comma:
		return "','"
	case Assign:
		return "'='"
	case PlusAssign:
		return "'+='"
	case MinusAssign:
		return "'-='"
	case StarAssign:
		return "'*='"
	case SlashAssign:
		return "'/='"
	case PercentAssign:
		return "'%='"
	case BitAndAssign:
		return "'&='"
	case BitOrAssign:
		return "'|='"
	case BitXorAssign:
		return "'^='"
	case ShlAssign:
		return "'<<='"
	case ShrAssign:
		return "'>>='"
	case FatArrow:
		return "'=>'"
	case Dot:
		return "'.'"
	case Eq:
		return "'=='"
	case Ne:
		return "'!='"
	case Lt:
		return "'<'"
	case Le:
		return "'<='"
	case Gt:
		return "'>'"
	case Ge:
		return "'>='"
	case AndAnd:
		return "'&&'"
	case OrOr:
		return "'||'"
	case BitAnd:
		return "'&'"
	case BitOr:
		return "'|'"
	case BitXor:
		return "'^'"
	case Shl:
		return "'<<'"
	case Shr:
		return "'>>'"
	case Plus:
		return "'+'"
	case Minus:
		return "'-'"
	case Arrow:
		return "'->'"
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
	case LBracket:
		return "'['"
	case RBracket:
		return "']'"
	case LBrace:
		return "'{'"
	case RBrace:
		return "'}'"
	case At:
		return "'@'"
	case Question:
		return "'?'"
	default:
		return fmt.Sprintf("token(%d)", k)
	}
}
