package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseBlock(lbrace token.Token) *ast.Block {
	prevNoStruct := p.noStructLit
	p.noStructLit = false
	defer func() { p.noStructLit = prevNoStruct }()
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

		stmt := p.parseStmt()
		if p.failed {
			return block
		}
		if stmt != nil {
			block.Stmts = append(block.Stmts, stmt)
		}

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

func (p *Parser) parseStmt() ast.Stmt {
	switch p.current.Kind {
	case token.LBrace:
		lbrace := p.current
		p.advance()
		return &ast.BlockStmt{Block: p.parseBlock(lbrace)}
	case token.Let:
		return p.parseLet()
	case token.Return:
		return p.parseReturn()
	case token.Break:
		return p.parseBreak()
	case token.Continue:
		tok := p.expect(token.Continue, "'continue'")
		if p.failed {
			return nil
		}
		return &ast.ContinueStmt{Continue: tok}
	case token.Ident, token.Integer, token.Float, token.Char, token.String, token.True, token.False, token.LBracket,
		token.Bang, token.Minus, token.Plus, token.LParen, token.If, token.For:
		value := p.parseExpr()
		if p.failed {
			return nil
		}
		return &ast.ExprStmt{Value: value}
	default:
		p.unexpected("a statement")
		return nil
	}
}

func (p *Parser) parseBreak() *ast.BreakStmt {
	breakTok := p.expect(token.Break, "'break'")
	if p.failed {
		return nil
	}
	var value ast.Expr
	if !isSeparator(p.current.Kind) && p.current.Kind != token.RBrace && p.current.Kind != token.Eof {
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	return &ast.BreakStmt{Break: breakTok, Value: value}
}

func (p *Parser) parseFor() ast.Expr {
	forTok := p.expect(token.For, "'for'")
	if p.current.Kind != token.LBrace {
		forIn := false
		inTok := token.Token{}
		if p.current.Kind == token.Mut {
			if p.peekToken(1).Kind == token.Ident && p.peekToken(2).Kind == token.Ident && p.peekToken(2).Text == "in" {
				forIn = true
				inTok = p.peekToken(2)
			}
		} else if p.current.Kind == token.Ident && p.peekToken(1).Kind == token.Ident && p.peekToken(1).Text == "in" {
			forIn = true
			inTok = p.peekToken(1)
		}
		if forIn {
			p.reporter.Error(inTok.Pos, report.UnsupportedForIn,
				"for-in loops are not supported until the iterator feature")
			p.failed = true
			return nil
		}
	}
	var cond ast.Expr
	if p.current.Kind != token.LBrace {
		prevNoStruct := p.noStructLit
		p.noStructLit = true
		cond = p.parseExpr()
		p.noStructLit = prevNoStruct
		if p.failed {
			return nil
		}
	}
	if p.current.Kind != token.LBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected '{', found %s", p.current)
		p.failed = true
		return nil
	}
	lbrace := p.current
	p.advance()
	body := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	return &ast.ForExpr{For: forTok, Cond: cond, Body: body}
}

func (p *Parser) parseReturn() *ast.ReturnStmt {
	ret := p.expect(token.Return, "'return'")
	if p.failed {
		return nil
	}
	var value ast.Expr
	if !isSeparator(p.current.Kind) && p.current.Kind != token.RBrace && p.current.Kind != token.Eof {
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	return &ast.ReturnStmt{Return: ret, Value: value}
}

func (p *Parser) parseLet() *ast.LetStmt {
	letTok := p.expect(token.Let, "'let'")
	mut := false
	if p.current.Kind == token.Mut {
		mut = true
		p.advance()
	}
	name := p.expect(token.Ident, "variable name")
	if p.failed {
		return nil
	}

	var typeName ast.TypeExpr
	if p.current.Kind == token.Colon {
		p.advance()
		typeName = p.parseType()
		if p.failed {
			return nil
		}
	}

	var value ast.Expr
	if p.current.Kind == token.Assign {
		p.advance()
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}

	if typeName == nil && value == nil {
		p.reporter.Error(name.Pos, report.MissingLetTypeOrValue,
			"let binding %q requires a type annotation or an initializer", name.Text)
		p.failed = true
		return nil
	}
	return &ast.LetStmt{Let: letTok, Mut: mut, Name: name, Type: typeName, Value: value}
}

// parseExpr 解析赋值表达式；赋值右结合。
