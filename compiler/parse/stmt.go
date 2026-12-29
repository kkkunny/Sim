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
			if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
				return block
			}
			p.recoverStatement()
			if p.failed {
				return block
			}
			continue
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
			p.reporter.Report(report.NewError(
				p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", describeToken(p.current),
			).WithHelp("separate statements with a newline or `;`"))
			p.failed = true
			p.recoverStatement()
			if p.failed {
				return block
			}
			continue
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
		tok := p.expect(token.Continue, "`continue`")
		if p.failed {
			return nil
		}
		return &ast.ContinueStmt{Continue: tok}
	case token.Const:
		if p.peekToken(1).Kind == token.Ident && p.peekToken(2).Kind == token.Colon {
			p.unexpected("a statement")
			return nil
		}
		value := p.parseExpr()
		if p.failed {
			return nil
		}
		return &ast.ExprStmt{Value: value}
	case token.Ident, token.Self, token.SelfType, token.Integer, token.Float, token.Char, token.String, token.True, token.False, token.LBracket,
		token.Bang, token.Minus, token.Plus, token.Star, token.BitAnd, token.AndAnd, token.LParen, token.If, token.For, token.Match, token.Fn:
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
	breakTok := p.expect(token.Break, "`break`")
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
	forTok := p.expect(token.For, "`for`")
	mut := false
	var varTok token.Token
	var inTok token.Token
	forIn := false
	if p.current.Kind == token.Mut {
		if p.peekToken(1).Kind == token.Ident && p.peekToken(2).Kind == token.In {
			mut = true
			p.advance()
			varTok = p.expect(token.Ident, "loop variable name")
			inTok = p.expect(token.In, "`in`")
			forIn = true
		}
	} else if p.current.Kind == token.Ident && p.peekToken(1).Kind == token.In {
		varTok = p.current
		p.advance()
		inTok = p.expect(token.In, "`in`")
		forIn = true
	}
	if p.failed {
		return nil
	}
	var iter ast.Expr
	var cond ast.Expr
	if forIn {
		prevNoStruct := p.noStructLit
		p.noStructLit = true
		iter = p.parseExpr()
		p.noStructLit = prevNoStruct
		if p.failed {
			return nil
		}
	} else if p.current.Kind != token.LBrace {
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
			"expected `{`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	lbrace := p.current
	p.advance()
	body := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	return &ast.ForExpr{For: forTok, Mut: mut, Var: varTok, In: inTok, Iter: iter, Cond: cond, Body: body}
}

func (p *Parser) parseReturn() *ast.ReturnStmt {
	ret := p.expect(token.Return, "`return`")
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
	letTok := p.expect(token.Let, "`let`")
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
		p.reporter.Report(report.NewError(
			name.Pos, report.MissingLetTypeOrValue,
			"let binding `%s` requires a type annotation or an initializer", name.Text,
		).WithHelp("add `: type` after the name or initialize it with `= value`"))
		p.failed = true
		return nil
	}
	return &ast.LetStmt{Let: letTok, Mut: mut, Name: name, Type: typeName, Value: value}
}

// parseExpr 解析赋值表达式；赋值右结合。
