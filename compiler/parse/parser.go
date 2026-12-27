package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Parser struct {
	lexer       *lex.Lexer
	reporter    *report.Reporter
	current     token.Token
	buffered    []token.Token
	failed      bool
	parenDepth  int
	noStructLit bool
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

func (p *Parser) Parse() *ast.File {
	p.skipSeparators()
	file := &ast.File{}
	for p.current.Kind != token.Eof {
		if p.failed || p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		pub := false
		if p.current.Kind == token.Pub {
			pub = true
			p.advance()
		}
		var decl ast.Decl
		switch p.current.Kind {
		case token.Fn:
			decl = p.parseFn()
		case token.Const:
			decl = p.parseConst()
		case token.Type:
			decl = p.parseTypeDecl()
		case token.Use:
			decl = p.parseUse()
		default:
			p.unexpected("a top-level declaration")
		}
		if p.failed {
			break
		}
		switch d := decl.(type) {
		case *ast.FnDecl:
			d.Pub = pub
		case *ast.ConstDecl:
			d.Pub = pub
		case *ast.TypeDecl:
			d.Pub = pub
		case *ast.UseDecl:
			d.Pub = pub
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
			p.reporter.Error(p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", p.current)
			p.failed = true
			break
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
	p.reporter.Error(p.current.Pos, report.ExpectedToken, "expected %s, found %s", what, p.current)
	p.failed = true
	return p.current
}

func (p *Parser) unexpected(expected string) {
	p.reporter.Error(p.current.Pos, report.UnexpectedToken,
		"expected %s, found %s", expected, p.current)
	p.failed = true
}

func (p *Parser) unclosedBlock(lbrace token.Token) {
	p.reporter.Error(lbrace.Pos, report.UnclosedBlock, "unclosed block: expected '}'")
	p.failed = true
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

func isSeparator(kind token.Kind) bool {
	return kind == token.Newline || kind == token.Semicolon
}
