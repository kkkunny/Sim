package lex

import (
	"unicode/utf8"

	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Lexer struct {
	src      *reader.Source
	reporter *report.Reporter
	pos      int

	invalidAt       int
	invalidReturned bool
	unterminated    bool
	lastKind        token.Kind
	buffered        []token.Token
}

func New(src *reader.Source, reporter *report.Reporter) *Lexer {
	l := &Lexer{src: src, reporter: reporter, invalidAt: -1}
	if offset := src.FirstInvalidUTF8(); offset >= 0 {
		l.invalidAt = offset
		reporter.Report(report.NewError(
			src.Position(offset, offset+1), report.InvalidUTF8,
			"source file is not valid UTF-8",
		).WithHelp("encode source files as UTF-8"))
	}
	return l
}

func (l *Lexer) nextRawToken() token.Token {
	if len(l.buffered) > 0 {
		tok := l.buffered[0]
		l.buffered = l.buffered[1:]
		return tok
	}
	return l.scanToken()
}

// Scan 返回下一个 token。未闭合块注释只返回一次 Illegal 并消费到文件末尾，
// 之后再次调用返回 Eof。
func (l *Lexer) Scan() token.Token {
	if l.unterminated && len(l.buffered) == 0 {
		return l.eof()
	}
	for {
		tok := l.nextRawToken()
		if tok.Kind == token.Newline && l.lastKind == token.Question {
			var skipped []token.Token
			next := l.nextRawToken()
			for next.Kind == token.Newline {
				skipped = append(skipped, next)
				next = l.nextRawToken()
			}
			if isQuestionContinuation(next.Kind) {
				l.buffered = append([]token.Token{next}, l.buffered...)
				continue
			}
			rest := append(skipped, next)
			l.buffered = append(rest, l.buffered...)
			l.lastKind = 0
			return tok
		}
		if tok.Kind == token.Newline && isLineContinuation(l.lastKind) {
			l.lastKind = 0
			continue
		}
		if tok.Kind != token.Newline && tok.Kind != token.Eof && tok.Kind != token.Illegal {
			l.lastKind = tok.Kind
		}
		return tok
	}
}

func isQuestionContinuation(kind token.Kind) bool {
	if isLineContinuation(kind) {
		return true
	}
	switch kind {
	case token.Dot, token.ColonColon, token.As, token.Question,
		token.LParen, token.LBracket, token.Gt, token.Shr:
		return true
	default:
		return false
	}
}

// isLineContinuation 判断行尾 token 是否使换行被忽略（见 docs/lexical.md 第 7 节）。
// `>` 与 `>>` 同时是泛型实参的结束符，不能在词法层一概忽略其后的换行；
// 它们作为表达式运算符时的续行由 parse 在消费运算符后处理。
// `.` 同时出现在 `use ... as .` 末尾，其字段访问续行同样由 parse 处理。
func isLineContinuation(kind token.Kind) bool {
	switch kind {
	case token.Plus, token.Minus, token.Star, token.Slash, token.Percent,
		token.BitAnd, token.BitOr, token.BitXor, token.Shl,
		token.Eq, token.Ne, token.Lt, token.Le, token.Ge,
		token.AndAnd, token.OrOr, token.Bang, token.Assign,
		token.PlusAssign, token.MinusAssign, token.StarAssign, token.SlashAssign, token.PercentAssign,
		token.BitAndAssign, token.BitOrAssign, token.BitXorAssign, token.ShlAssign, token.ShrAssign,
		token.FatArrow, token.Comma, token.ColonColon, token.Arrow, token.Question:
		return true
	default:
		return false
	}
}

func (l *Lexer) scanToken() token.Token {
	if l.invalidAt >= 0 {
		if !l.invalidReturned {
			l.invalidReturned = true
			pos := l.src.Position(l.invalidAt, l.invalidAt+1)
			return token.Token{Kind: token.Illegal, Pos: pos}
		}
		return l.eof()
	}

	data := l.src.Bytes()
	for {
		if l.pos >= len(data) {
			return l.eof()
		}

		switch data[l.pos] {
		case ' ', '\t', '\r':
			l.pos++
			continue
		case '\n':
			start := l.pos
			l.pos++
			return l.makeToken(token.Newline, start, l.pos)
		case '/':
			if l.pos+1 < len(data) {
				switch data[l.pos+1] {
				case '/':
					l.scanLineComment()
					continue
				case '*':
					commentStart := l.pos
					if !l.scanBlockComment() {
						l.unterminated = true
						return token.Token{Kind: token.Illegal, Pos: l.src.Position(commentStart, l.pos)}
					}
					continue
				case '=':
					start := l.pos
					l.pos += 2
					return l.makeToken(token.SlashAssign, start, l.pos)
				}
			}
			return l.single(token.Slash)
		}

		c := data[l.pos]
		if isIdentStart(c) {
			return l.scanIdent()
		}
		if c >= '0' && c <= '9' {
			return l.scanInteger()
		}
		switch c {
		case ';':
			return l.single(token.Semicolon)
		case ':':
			if l.pos+1 < len(data) && data[l.pos+1] == ':' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.ColonColon, start, l.pos)
			}
			return l.single(token.Colon)
		case ',':
			return l.single(token.Comma)
		case '=':
			if l.pos+1 < len(data) {
				if data[l.pos+1] == '=' {
					start := l.pos
					l.pos += 2
					return l.makeToken(token.Eq, start, l.pos)
				}
				if data[l.pos+1] == '>' {
					start := l.pos
					l.pos += 2
					return l.makeToken(token.FatArrow, start, l.pos)
				}
			}
			return l.single(token.Assign)
		case '+':
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.PlusAssign, start, l.pos)
			}
			return l.single(token.Plus)
		case '-':
			if l.pos+1 < len(data) && data[l.pos+1] == '>' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.Arrow, start, l.pos)
			}
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.MinusAssign, start, l.pos)
			}
			return l.single(token.Minus)
		case '*':
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.StarAssign, start, l.pos)
			}
			return l.single(token.Star)
		case '%':
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.PercentAssign, start, l.pos)
			}
			return l.single(token.Percent)
		case '!':
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.Ne, start, l.pos)
			}
			return l.single(token.Bang)
		case '<':
			if l.pos+1 < len(data) {
				if data[l.pos+1] == '<' {
					start := l.pos
					if l.pos+2 < len(data) && data[l.pos+2] == '=' {
						l.pos += 3
						return l.makeToken(token.ShlAssign, start, l.pos)
					}
					l.pos += 2
					return l.makeToken(token.Shl, start, l.pos)
				}
				if data[l.pos+1] == '=' {
					start := l.pos
					l.pos += 2
					return l.makeToken(token.Le, start, l.pos)
				}
			}
			return l.single(token.Lt)
		case '>':
			if l.pos+1 < len(data) {
				if data[l.pos+1] == '>' {
					start := l.pos
					if l.pos+2 < len(data) && data[l.pos+2] == '=' {
						l.pos += 3
						return l.makeToken(token.ShrAssign, start, l.pos)
					}
					l.pos += 2
					return l.makeToken(token.Shr, start, l.pos)
				}
				if data[l.pos+1] == '=' {
					start := l.pos
					l.pos += 2
					return l.makeToken(token.Ge, start, l.pos)
				}
			}
			return l.single(token.Gt)
		case '&':
			if l.pos+1 < len(data) && data[l.pos+1] == '&' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.AndAnd, start, l.pos)
			}
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.BitAndAssign, start, l.pos)
			}
			return l.single(token.BitAnd)
		case '|':
			if l.pos+1 < len(data) && data[l.pos+1] == '|' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.OrOr, start, l.pos)
			}
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.BitOrAssign, start, l.pos)
			}
			return l.single(token.BitOr)
		case '^':
			if l.pos+1 < len(data) && data[l.pos+1] == '=' {
				start := l.pos
				l.pos += 2
				return l.makeToken(token.BitXorAssign, start, l.pos)
			}
			return l.single(token.BitXor)
		case '.':
			if l.pos+1 < len(data) && data[l.pos+1] >= '0' && data[l.pos+1] <= '9' {
				return l.scanFractionalFloat()
			}
			return l.single(token.Dot)
		case '\'':
			return l.scanCharLiteral()
		case '"':
			return l.scanStringLiteral()
		case '[':
			return l.single(token.LBracket)
		case ']':
			return l.single(token.RBracket)
		case '(':
			return l.single(token.LParen)
		case ')':
			return l.single(token.RParen)
		case '{':
			return l.single(token.LBrace)
		case '}':
			return l.single(token.RBrace)
		case '@':
			return l.single(token.At)
		case '?':
			return l.single(token.Question)
		}
		return l.illegalCharacter()
	}
}

func (l *Lexer) eof() token.Token {
	pos := l.src.Position(l.pos, l.pos)
	if l.pos >= l.src.Len() {
		pos = l.src.Position(l.src.Len(), l.src.Len())
	}
	return token.Token{Kind: token.Eof, Pos: pos}
}

func (l *Lexer) makeToken(kind token.Kind, begin, end int) token.Token {
	return token.Token{
		Kind: kind,
		Text: string(l.src.Bytes()[begin:end]),
		Pos:  l.src.Position(begin, end),
	}
}

func (l *Lexer) single(kind token.Kind) token.Token {
	start := l.pos
	l.pos++
	return l.makeToken(kind, start, l.pos)
}

func (l *Lexer) scanIdent() token.Token {
	data := l.src.Bytes()
	start := l.pos
	l.pos++
	for l.pos < len(data) && isIdentContinue(data[l.pos]) {
		l.pos++
	}
	text := string(data[start:l.pos])
	return token.Token{
		Kind: token.LookupIdent(text),
		Text: text,
		Pos:  l.src.Position(start, l.pos),
	}
}

func (l *Lexer) scanInteger() token.Token {
	data := l.src.Bytes()
	start := l.pos
	if data[l.pos] == '0' && l.pos+1 < len(data) {
		switch data[l.pos+1] {
		case 'x', 'X', 'b', 'B', 'o', 'O':
			base := data[l.pos+1]
			l.pos += 2
			digits := 0
			valid := true
			for l.pos < len(data) {
				c := data[l.pos]
				if c == '_' {
					l.pos++
					continue
				}
				isDigit := false
				switch base {
				case 'x', 'X':
					isDigit = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
				case 'b', 'B':
					isDigit = c == '0' || c == '1'
				case 'o', 'O':
					isDigit = c >= '0' && c <= '7'
				}
				if isDigit {
					digits++
					l.pos++
					continue
				}
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
					valid = false
					l.pos++
					continue
				}
				break
			}
			if !valid || digits == 0 {
				pos := l.src.Position(start, l.pos)
				l.reporter.Report(report.NewError(
					pos, report.InvalidIntegerLiteral,
					"invalid integer literal %q", string(data[start:l.pos]),
				).WithHelp("use valid digits for the base after the `0x`, `0o` or `0b` prefix"))
				return token.Token{Kind: token.Illegal, Text: string(data[start:l.pos]), Pos: pos}
			}
			return l.integerToken(start, l.pos)
		}
	}
	l.pos++
	l.scanDecimalDigits()
	if l.pos < len(data) && data[l.pos] == '.' && l.pos+1 < len(data) &&
		data[l.pos+1] >= '0' && data[l.pos+1] <= '9' {
		l.pos++
		l.scanDecimalDigits()
		if !l.scanExponent() {
			return l.invalidFloat(start)
		}
		return l.floatToken(start, l.pos)
	}
	if l.pos < len(data) && (data[l.pos] == 'e' || data[l.pos] == 'E') {
		if !l.scanExponent() {
			return l.invalidFloat(start)
		}
		return l.floatToken(start, l.pos)
	}
	return l.integerToken(start, l.pos)
}

func (l *Lexer) scanFractionalFloat() token.Token {
	start := l.pos
	l.pos++ // '.'
	l.scanDecimalDigits()
	if !l.scanExponent() {
		return l.invalidFloat(start)
	}
	return l.floatToken(start, l.pos)
}

func (l *Lexer) integerToken(start, end int) token.Token {
	tok := l.makeToken(token.Integer, start, end)
	value, ok := parseIntegerLiteral(tok.Text)
	tok.Lit.Int = value
	tok.Lit.IntOverflow = !ok
	return tok
}

func (l *Lexer) floatToken(start, end int) token.Token {
	tok := l.makeToken(token.Float, start, end)
	f64, ok64, f32, ok32 := parseFloatLiteral(tok.Text)
	tok.Lit.Float64 = f64
	tok.Lit.Float32 = f32
	tok.Lit.Float64Overflow = !ok64
	tok.Lit.Float32Overflow = !ok32
	return tok
}

func (l *Lexer) scanDecimalDigits() {
	data := l.src.Bytes()
	for l.pos < len(data) {
		c := data[l.pos]
		if (c >= '0' && c <= '9') || c == '_' {
			l.pos++
			continue
		}
		break
	}
}

// scanExponent 扫描可选的指数部分；没有指数返回 true，指数格式错误返回 false。
func (l *Lexer) scanExponent() bool {
	data := l.src.Bytes()
	if l.pos >= len(data) || (data[l.pos] != 'e' && data[l.pos] != 'E') {
		return true
	}
	l.pos++
	if l.pos < len(data) && (data[l.pos] == '+' || data[l.pos] == '-') {
		l.pos++
	}
	digits := 0
	for l.pos < len(data) {
		c := data[l.pos]
		if c >= '0' && c <= '9' {
			digits++
			l.pos++
			continue
		}
		if c == '_' {
			l.pos++
			continue
		}
		break
	}
	return digits > 0
}

func (l *Lexer) invalidFloat(start int) token.Token {
	data := l.src.Bytes()
	pos := l.src.Position(start, l.pos)
	l.reporter.Report(report.NewError(
		pos, report.InvalidFloatLiteral,
		"invalid floating-point literal %q", string(data[start:l.pos]),
	).WithHelp("floating-point literals require digits after `.` and at least one digit in an exponent"))
	return token.Token{Kind: token.Illegal, Text: string(data[start:l.pos]), Pos: pos}
}

func (l *Lexer) scanCharLiteral() token.Token {
	data := l.src.Bytes()
	start := l.pos
	l.pos++
	for l.pos < len(data) && data[l.pos] != '\'' && data[l.pos] != '\n' && data[l.pos] != '\r' {
		if data[l.pos] == '\\' {
			if l.pos+1 < len(data) && data[l.pos+1] != '\n' && data[l.pos+1] != '\r' {
				l.pos += 2
				continue
			}
		}
		l.pos++
	}
	if l.pos >= len(data) || data[l.pos] != '\'' {
		pos := l.src.Position(start, l.pos)
		l.reporter.Report(report.NewError(
			pos, report.UnterminatedChar,
			"unterminated character literal",
		).WithHelp("add a closing `'` on the same line"))
		return token.Token{Kind: token.Illegal, Text: string(data[start:l.pos]), Pos: pos}
	}
	l.pos++
	raw := string(data[start:l.pos])
	r, valid, escErr := decodeCharLiteral(raw)
	if escErr != nil {
		l.reportInvalidEscape(raw, start, escErr, "character")
		return token.Token{Kind: token.Illegal, Text: raw, Pos: l.src.Position(start, l.pos)}
	}
	if !valid {
		pos := l.src.Position(start, l.pos)
		l.reporter.Report(report.NewError(
			pos, report.InvalidCharLiteral,
			"invalid character literal %q", raw,
		).WithHelp("a character literal must contain exactly one Unicode scalar value"))
		return token.Token{Kind: token.Illegal, Text: raw, Pos: pos}
	}
	tok := l.makeToken(token.Char, start, l.pos)
	tok.Lit.Char = r
	return tok
}

func (l *Lexer) scanStringLiteral() token.Token {
	data := l.src.Bytes()
	start := l.pos
	l.pos++
	for l.pos < len(data) && data[l.pos] != '"' && data[l.pos] != '\n' && data[l.pos] != '\r' {
		if data[l.pos] == '\\' {
			if l.pos+1 < len(data) && data[l.pos+1] != '\n' && data[l.pos+1] != '\r' {
				l.pos += 2
				continue
			}
		}
		l.pos++
	}
	if l.pos >= len(data) || data[l.pos] != '"' {
		pos := l.src.Position(start, l.pos)
		l.reporter.Report(report.NewError(
			pos, report.UnterminatedString,
			"unterminated string literal",
		).WithHelp("add a closing `\"` on the same line"))
		return token.Token{Kind: token.Illegal, Text: string(data[start:l.pos]), Pos: pos}
	}
	l.pos++
	raw := string(data[start:l.pos])
	value, escErr := decodeStringLiteral(raw)
	if escErr != nil {
		l.reportInvalidEscape(raw, start, escErr, "string")
		return token.Token{Kind: token.Illegal, Text: raw, Pos: l.src.Position(start, l.pos)}
	}
	tok := l.makeToken(token.String, start, l.pos)
	tok.Lit.Str = value
	return tok
}

func (l *Lexer) escapePosition(start int, escErr *escapeError) reader.Position {
	begin := start + escErr.offset
	return l.src.Position(begin, begin+escErr.length)
}

func (l *Lexer) reportInvalidEscape(raw string, start int, escErr *escapeError, kind string) {
	begin := clampEscOffset(escErr.offset, len(raw))
	end := clampEscOffset(escErr.offset+escErr.length, len(raw))
	sequence := raw[begin:end]
	d := report.NewError(
		l.escapePosition(start, escErr), report.InvalidEscape,
		"invalid escape sequence %q in %s literal", sequence, kind,
	).WithHelp("valid escapes are `\\0`, `\\t`, `\\n`, `\\r`, `\\\\`, `\\\"`, `\\'`, `\\e`, `\\xHH`, and `\\u{...}`")
	l.reporter.Report(d)
}

func clampEscOffset(offset, length int) int {
	if offset < 0 {
		return 0
	}
	if offset > length {
		return length
	}
	return offset
}

func (l *Lexer) illegalCharacter() token.Token {
	start := l.pos
	data := l.src.Bytes()
	_, size := utf8.DecodeRune(data[start:])
	if size <= 0 {
		size = 1
	}
	l.pos += size
	pos := l.src.Position(start, l.pos)
	l.reporter.Report(report.NewError(
		pos, report.InvalidCharacter,
		"unexpected character %q", string(data[start:l.pos]),
	).WithHelp("identifiers and punctuation must be ASCII; Unicode is only allowed in literals and comments"))
	return token.Token{Kind: token.Illegal, Text: string(data[start:l.pos]), Pos: pos}
}

func (l *Lexer) scanLineComment() {
	data := l.src.Bytes()
	l.pos += 2
	for l.pos < len(data) && data[l.pos] != '\n' {
		l.pos++
	}
}

// scanBlockComment 扫描可嵌套块注释。失败时已报告未闭合错误并消费到文件末尾。
func (l *Lexer) scanBlockComment() bool {
	data := l.src.Bytes()
	start := l.pos
	depth := 1
	l.pos += 2
	for l.pos < len(data) {
		if l.pos+1 < len(data) {
			switch {
			case data[l.pos] == '/' && data[l.pos+1] == '*':
				depth++
				l.pos += 2
				continue
			case data[l.pos] == '*' && data[l.pos+1] == '/':
				depth--
				l.pos += 2
				if depth == 0 {
					return true
				}
				continue
			}
		}
		_, size := utf8.DecodeRune(data[l.pos:])
		l.pos += size
	}

	open := l.src.Position(start, start+2)
	l.reporter.Report(report.NewError(
		open, report.UnterminatedBlockComment,
		"unterminated block comment",
	).WithHelp("close this comment with `*/`"))
	// 已扫描到文件末尾；保留当前位置，使后续 Scan 返回 Eof，而不是反复回到注释开头。
	return false
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentContinue(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
