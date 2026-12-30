package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Parser struct {
	lexer        *lex.Lexer
	reporter     *report.Reporter
	current      token.Token
	buffered     []token.Token
	failed       bool
	parenDepth   int
	noStructLit  bool
	typeArgExpr  int
	typeArgDepth int
}

func New(lexer *lex.Lexer, reporter *report.Reporter) *Parser {
	p := &Parser{lexer: lexer, reporter: reporter}
	p.current = p.nextToken()
	return p
}

func (p *Parser) nextToken() token.Token {
	if len(p.buffered) != 0 {
		tok := p.buffered[0]
		p.buffered = p.buffered[1:]
		return tok
	}
	return p.lexer.Scan()
}

// peekToken 返回当前 token 之后第 n 个 token（n 从 1 开始），不消费。
func (p *Parser) peekToken(n int) token.Token {
	for len(p.buffered) < n {
		p.buffered = append(p.buffered, p.lexer.Scan())
	}
	return p.buffered[n-1]
}

func (p *Parser) advance() {
	for {
		p.current = p.nextToken()
		if p.parenDepth > 0 && p.current.Kind == token.Newline {
			continue
		}
		return
	}
}

func once(fn func()) func() {
	done := false
	return func() {
		if done {
			return
		}
		done = true
		fn()
	}
}

// enterParen 进入分组上下文，组内换行按空白处理；返回的恢复函数幂等。
func (p *Parser) enterParen() func() {
	p.parenDepth++
	return once(func() { p.parenDepth-- })
}

// enterBlock 进入块体，块内换行必须保留为语句分隔符；返回的恢复函数幂等。
func (p *Parser) enterBlock() func() {
	prev := p.parenDepth
	p.parenDepth = 0
	return once(func() { p.parenDepth = prev })
}

// enterNoStructLit 设置顶层 struct 字面量限制；返回的恢复函数幂等。
func (p *Parser) enterNoStructLit(disabled bool) func() {
	prev := p.noStructLit
	p.noStructLit = disabled
	return once(func() { p.noStructLit = prev })
}

// enterTypeArgExpr 标记正在解析泛型实参位置上的表达式（`>`/`>>` 可能结束实参列表）。
func (p *Parser) enterTypeArgExpr() func() {
	p.typeArgExpr++
	return once(func() { p.typeArgExpr-- })
}

// resetTypeArgExpr 在括号分组内清除“处于泛型实参表达式”状态；返回的恢复函数幂等。
func (p *Parser) resetTypeArgExpr() func() {
	prev := p.typeArgExpr
	p.typeArgExpr = 0
	return once(func() { p.typeArgExpr = prev })
}

// enterTypeArgs 标记进入一层泛型实参列表；返回的恢复函数幂等。
func (p *Parser) enterTypeArgs() func() {
	p.typeArgDepth++
	return once(func() { p.typeArgDepth-- })
}

func (p *Parser) Parse() *ast.File {
	p.skipSeparators()
	file := &ast.File{}
	for p.current.Kind != token.Eof {
		if p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		if p.failed {
			if p.current.Kind == token.Eof {
				break
			}
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
		}
		var attrs []*ast.Attr
		for p.current.Kind == token.At {
			attr := p.parseAttr()
			if p.failed {
				break
			}
			attrs = append(attrs, attr)
			p.skipNewlines()
		}
		if p.failed {
			if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
				break
			}
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
			continue
		}
		pub := false
		if p.current.Kind == token.Pub {
			pub = true
			p.advance()
		}
		var decl ast.Decl
		switch p.current.Kind {
		case token.Fn:
			decl = p.parseFn(len(attrs) > 0)
		case token.Const:
			decl = p.parseConst()
		case token.Let:
			decl = p.parseTopLet()
		case token.Type:
			decl = p.parseTypeDecl(hasAttr(attrs, "opaque"))
		case token.Trait:
			decl = p.parseTrait()
		case token.Impl:
			decl = p.parseImpl()
		case token.Use:
			decl = p.parseUse()
		default:
			p.unexpected("a top-level declaration")
		}
		if p.failed {
			if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
				break
			}
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
			continue
		}
		switch d := decl.(type) {
		case *ast.FnDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.ConstDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.LetDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.TypeDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.TraitDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.ImplDecl:
			d.Pub = pub
			d.Attrs = attrs
		case *ast.UseDecl:
			d.Pub = pub
			d.Attrs = attrs
		}
		file.Decls = append(file.Decls, decl)

		if p.current.Kind == token.Eof {
			break
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Report(report.NewError(
				p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", describeToken(p.current),
			).WithHelp("separate declarations with a newline or `;`"))
			p.failed = true
			p.synchronizeDeclaration()
			if p.current.Kind == token.Eof {
				break
			}
			continue
		}
		p.skipSeparators()
	}
	if p.current.Kind == token.Eof {
		file.EOF = p.current
	}
	return file
}

func (p *Parser) expect(kind token.Kind, what string) token.Token {
	if p.current.Kind == kind {
		tok := p.current
		p.advance()
		return tok
	}
	if p.current.Kind == token.Illegal {
		p.failed = true
		return p.current
	}
	p.reporter.Error(p.current.Pos, report.ExpectedToken,
		"expected %s, found %s", what, describeToken(p.current))
	p.failed = true
	return p.current
}

func (p *Parser) unexpected(expected string) {
	p.reporter.Error(p.current.Pos, report.UnexpectedToken,
		"expected %s, found %s", expected, describeToken(p.current))
	p.failed = true
}

func (p *Parser) unclosedBlock(lbrace token.Token) {
	p.reporter.Report(report.NewError(
		lbrace.Pos, report.UnclosedBlock,
		"unclosed block: expected `}`",
	).WithHelp("add a matching `}` to close this block"))
	p.failed = true
}

// synchronizeDeclaration 在顶层声明解析失败后跳到下一个可能的顶层声明
func (p *Parser) synchronizeDeclaration() {
	p.failed = false
	p.parenDepth = 0
	depth := 0
	for {
		if depth == 0 && startsDeclaration(p.current.Kind) {
			return
		}
		switch p.current.Kind {
		case token.Eof:
			return
		case token.LParen, token.LBracket, token.LBrace:
			depth++
			p.current = p.nextToken()
		case token.RParen, token.RBracket, token.RBrace:
			if depth > 0 {
				depth--
			}
			p.current = p.nextToken()
		default:
			p.current = p.nextToken()
		}
	}
}

// recoverStatement 在当前块内跳过出错语句，停在分隔符之后或块的 `}` 前
func (p *Parser) recoverStatement() {
	p.parenDepth = 0
	depth := 0
	for {
		switch p.current.Kind {
		case token.Eof, token.Illegal:
			p.failed = true
			return
		case token.LParen, token.LBracket, token.LBrace:
			depth++
			p.current = p.nextToken()
		case token.RParen, token.RBracket:
			if depth > 0 {
				depth--
			}
			p.current = p.nextToken()
		case token.RBrace:
			if depth == 0 {
				p.failed = false
				return
			}
			depth--
			p.current = p.nextToken()
		case token.Newline, token.Semicolon:
			if depth == 0 {
				p.current = p.nextToken()
				p.failed = false
				p.skipSeparators()
				return
			}
			p.current = p.nextToken()
		default:
			p.current = p.nextToken()
		}
	}
}

func startsDeclaration(kind token.Kind) bool {
	switch kind {
	case token.Fn, token.Const, token.Let, token.Type, token.Trait, token.Impl, token.Use, token.Pub, token.At:
		return true
	default:
		return false
	}
}

func hasAttr(attrs []*ast.Attr, name string) bool {
	for _, attr := range attrs {
		if attr != nil && attr.Name.Text == name {
			return true
		}
	}
	return false
}

func (p *Parser) parseAttr() *ast.Attr {
	at := p.expect(token.At, "`@`")
	name := p.expect(token.Ident, "attribute name")
	attr := &ast.Attr{At: at, Name: name}
	if p.failed {
		return attr
	}
	if p.current.Kind == token.LParen {
		attr.LParen = p.current
		restoreParen := p.enterParen()
		defer restoreParen()
		p.advance()
		if p.current.Kind != token.Ident {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected attribute argument, found %s", describeToken(p.current))
			p.failed = true
			return attr
		}
		attr.Arg = p.current
		attr.HasArg = true
		p.advance()
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)`, found %s", describeToken(p.current))
			p.failed = true
			return attr
		}
		attr.RParen = p.current
		restoreParen()
		p.advance()
	}
	return attr
}

func describeToken(tok token.Token) string {
	switch tok.Kind {
	case token.Eof:
		return "end of file"
	case token.Newline:
		return "newline"
	case token.Illegal:
		return "invalid token"
	}
	if tok.Text != "" {
		return "`" + tok.Text + "`"
	}
	return tok.Kind.String()
}

func (p *Parser) skipSeparators() {
	for isSeparator(p.current.Kind) {
		p.advance()
	}
}

func (p *Parser) skipNewlines() {
	for p.current.Kind == token.Newline {
		p.advance()
	}
}

func (p *Parser) skipNewlinesIfNext(kind token.Kind) {
	if p.current.Kind != token.Newline {
		return
	}
	n := 1
	for p.peekToken(n).Kind == token.Newline {
		n++
	}
	if p.peekToken(n).Kind == kind {
		p.skipNewlines()
	}
}

func isSeparator(kind token.Kind) bool {
	return kind == token.Newline || kind == token.Semicolon
}
