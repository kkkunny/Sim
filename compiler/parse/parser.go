package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Parser struct {
	lexer    *lex.Lexer
	reporter *report.Reporter
	current  token.Token
	failed   bool
}

func New(lexer *lex.Lexer, reporter *report.Reporter) *Parser {
	return &Parser{lexer: lexer, reporter: reporter, current: lexer.Scan()}
}

func (p *Parser) advance() {
	p.current = p.lexer.Scan()
}

func (p *Parser) Parse() *ast.File {
	p.skipSeparators()
	file := &ast.File{}
	for p.current.Kind != token.Eof {
		if p.failed || p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		if p.current.Kind != token.Fn {
			p.unexpected("a function declaration")
			break
		}
		decl := p.parseFn()
		if p.failed {
			break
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

func (p *Parser) parseFn() *ast.FnDecl {
	fn := p.expect(token.Fn, "'fn'")
	name := p.expect(token.Ident, "function name")
	lparen := p.expect(token.LParen, "'('")
	if p.failed {
		return nil
	}

	// 圆括号内部换行按空白处理。
	p.skipNewlines()
	if p.current.Kind == token.Illegal {
		p.failed = true
		return nil
	}
	rparen := p.expect(token.RParen, "')'")
	if p.failed {
		return nil
	}

	lbrace := p.expect(token.LBrace, "'{'")
	if p.failed {
		return nil
	}
	body := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	return &ast.FnDecl{Fn: fn, Name: name, LParen: lparen, RParen: rparen, Body: body}
}

func (p *Parser) parseBlock(lbrace token.Token) *ast.Block {
	block := &ast.Block{LBrace: lbrace}
	p.skipSeparators()
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return block
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return block
		}
		if p.current.Kind != token.LBrace {
			p.unexpected("a block statement")
			return block
		}

		innerLbrace := p.current
		p.advance()
		inner := p.parseBlock(innerLbrace)
		if p.failed {
			return block
		}
		block.Stmts = append(block.Stmts, &ast.BlockStmt{Block: inner})

		if p.current.Kind == token.RBrace {
			break
		}
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return block
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return block
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Error(p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", p.current)
			p.failed = true
			return block
		}
		p.skipSeparators()
	}
	block.RBrace = p.current
	p.advance()
	return block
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
