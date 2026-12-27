package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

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
		p.noStructLit = prevNoStruct
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `{`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	p.noStructLit = false
	lbrace := p.current
	baseParenDepth := p.parenDepth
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

func (p *Parser) parsePattern() ast.Pattern {
	switch p.current.Kind {
	case token.Ident:
		tok := p.current
		p.advance()
		path := p.parsePathTail(tok)
		if p.failed {
			return nil
		}
		if len(path) == 1 && p.current.Kind != token.LParen {
			if tok.Text == "_" {
				return &ast.WildcardPattern{Underscore: tok}
			}
			return &ast.IdentPattern{Name: tok}
		}
		pattern := &ast.VariantPattern{Path: path}
		if p.current.Kind == token.LParen {
			pattern.HasArgs = true
			pattern.LParen = p.current
			p.parenDepth++
			p.advance()
			if p.current.Kind != token.RParen {
				for {
					arg := p.parsePattern()
					if p.failed {
						p.parenDepth--
						return nil
					}
					pattern.Args = append(pattern.Args, arg)
					if p.current.Kind == token.Comma {
						p.advance()
						if p.current.Kind == token.RParen {
							break
						}
						continue
					}
					break
				}
			}
			if p.current.Kind != token.RParen {
				p.reporter.Error(p.current.Pos, report.ExpectedToken,
					"expected `)`, found %s", describeToken(p.current))
				p.parenDepth--
				p.failed = true
				return nil
			}
			pattern.RParen = p.current
			p.parenDepth--
			p.advance()
		}
		return pattern
	case token.Integer, token.Float, token.Char, token.String, token.True, token.False:
		value := p.current
		p.advance()
		return &ast.LiteralPattern{Value: value}
	case token.Minus, token.Plus:
		sign := p.current
		p.advance()
		if p.current.Kind != token.Integer && p.current.Kind != token.Float {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected a numeric literal after `%s` in pattern, found %s", sign.Text, describeToken(p.current))
			p.failed = true
			return nil
		}
		value := p.current
		p.advance()
		return &ast.LiteralPattern{Sign: sign, Value: value}
	case token.LParen:
		lparen := p.current
		p.parenDepth++
		p.advance()
		if p.current.Kind == token.RParen {
			rparen := p.current
			p.parenDepth--
			p.advance()
			return &ast.TuplePattern{LParen: lparen, RParen: rparen}
		}
		first := p.parsePattern()
		if p.failed {
			p.parenDepth--
			return nil
		}
		if p.current.Kind == token.RParen {
			p.parenDepth--
			p.advance()
			return first
		}
		if p.current.Kind != token.Comma {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `,` or `)` in tuple pattern, found %s", describeToken(p.current))
			p.parenDepth--
			p.failed = true
			return nil
		}
		elems := []ast.Pattern{first}
		for p.current.Kind == token.Comma {
			p.advance()
			if p.current.Kind == token.RParen {
				if len(elems) < 2 {
					p.unexpected("another tuple element")
					p.parenDepth--
					return nil
				}
				break
			}
			elem := p.parsePattern()
			if p.failed {
				p.parenDepth--
				return nil
			}
			elems = append(elems, elem)
		}
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)` in tuple pattern, found %s", describeToken(p.current))
			p.parenDepth--
			p.failed = true
			return nil
		}
		rparen := p.current
		p.parenDepth--
		p.advance()
		return &ast.TuplePattern{LParen: lparen, Elems: elems, RParen: rparen}
	case token.Mut:
		p.reporter.Error(p.current.Pos, report.InvalidPatternBinding,
			"`mut` is not allowed in a pattern binding")
		p.failed = true
		return nil
	default:
		p.unexpected("a pattern")
		return nil
	}
}
