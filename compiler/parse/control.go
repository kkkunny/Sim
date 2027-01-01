package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseIf() ast.Expr {
	restoreRecursion, ok := p.enterParseRecursion("conditional nesting exceeds parser limit")
	if !ok {
		return nil
	}
	defer restoreRecursion()
	ifTok := p.expect(token.If, "`if`")
	if p.failed {
		return nil
	}
	cond := func() ast.Expr {
		defer p.enterNoStructLit(true)()
		return p.parseExpr()
	}()
	if p.failed {
		return nil
	}
	if p.current.Kind != token.LBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `{`, found %s", describeToken(p.current))
		p.failed = true
		if p.current.Kind == token.RBrace {
			p.advance()
		}
		return nil
	}
	lbrace := p.current
	p.advance()
	thenBlock := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	var elseExpr ast.Expr
	if p.current.Kind == token.Else {
		p.advance()
		if p.current.Kind == token.If {
			elseExpr = p.parseIf()
		} else if p.current.Kind == token.LBrace {
			lbrace := p.current
			p.advance()
			block := p.parseBlock(lbrace)
			if p.failed {
				return nil
			}
			elseExpr = &ast.BlockExpr{Block: block}
		} else {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `if` or `{` after else, found %s", describeToken(p.current))
			p.failed = true
			return nil
		}
		if p.failed {
			return nil
		}
	}
	return &ast.IfExpr{If: ifTok, Cond: cond, Then: thenBlock, Else: elseExpr}
}

func (p *Parser) parseFor() ast.Expr {
	forTok := p.expect(token.For, "`for`")
	if p.failed {
		return nil
	}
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
		iter = func() ast.Expr {
			defer p.enterNoStructLit(true)()
			return p.parseExpr()
		}()
		if p.failed {
			return nil
		}
	} else if p.current.Kind != token.LBrace {
		cond = func() ast.Expr {
			defer p.enterNoStructLit(true)()
			return p.parseExpr()
		}()
		if p.failed {
			return nil
		}
	}
	if p.current.Kind != token.LBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `{`, found %s", describeToken(p.current))
		p.failed = true
		if p.current.Kind == token.RBrace {
			p.advance()
		}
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

func (p *Parser) parseFnExpr() ast.Expr {
	fn := p.expect(token.Fn, "`fn`")
	if p.failed {
		return nil
	}
	lparen, params, rparen, arrow, result, ok := p.parseFnParamsAndResult()
	if !ok {
		return nil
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
	return &ast.FnExpr{
		Fn:     fn,
		LParen: lparen,
		Params: params,
		RParen: rparen,
		Arrow:  arrow,
		Result: result,
		Body:   body,
	}
}

func (p *Parser) parseMatch() ast.Expr {
	matchTok := p.expect(token.Match, "`match`")
	if p.failed {
		return nil
	}
	prevNoStruct := p.noStructLit
	defer func() { p.noStructLit = prevNoStruct }()
	p.noStructLit = true
	scrutinee := p.parseExpr()
	if p.failed {
		return nil
	}
	if p.current.Kind != token.LBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `{`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	p.noStructLit = false
	lbrace := p.current
	baseParenDepth := p.parenDepth
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	p.skipNewlines()
	var arms []*ast.MatchArm
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return nil
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return nil
		}
		pattern := p.parsePattern()
		if p.failed {
			p.recoverMatchBody(baseParenDepth)
			return nil
		}
		arrow := p.expect(token.FatArrow, "`=>`")
		if p.failed {
			p.recoverMatchBody(baseParenDepth)
			return nil
		}
		p.skipNewlines()
		value := p.parseExpr()
		if p.failed {
			p.recoverMatchBody(baseParenDepth)
			return nil
		}
		arms = append(arms, &ast.MatchArm{Pattern: pattern, Arrow: arrow, Value: value})
		p.skipNewlines()
		if p.current.Kind == token.Comma {
			p.advance()
			p.skipNewlines()
			if p.current.Kind == token.RBrace {
				break
			}
			continue
		}
		if p.current.Kind == token.RBrace {
			break
		}
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return nil
		}
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `,` or `}` after match arm, found %s", describeToken(p.current))
		p.failed = true
		p.recoverMatchBody(baseParenDepth)
		return nil
	}
	rbrace := p.current
	restoreTypeArg()
	p.advance()
	return &ast.MatchExpr{
		Match:     matchTok,
		Scrutinee: scrutinee,
		LBrace:    lbrace,
		Arms:      arms,
		RBrace:    rbrace,
	}
}

func (p *Parser) recoverMatchBody(baseParenDepth int) {
	p.parenDepth = baseParenDepth
	depth := 1
	for p.current.Kind != token.Eof && p.current.Kind != token.Illegal {
		switch p.current.Kind {
		case token.LBrace:
			depth++
		case token.RBrace:
			depth--
			if depth == 0 {
				p.current = p.nextToken()
				return
			}
		}
		p.current = p.nextToken()
	}
}
