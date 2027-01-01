package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parsePostfix() ast.Expr {
	expr := p.parsePrimary()
	if p.failed {
		return nil
	}
	return p.parsePostfixTail(expr)
}

func (p *Parser) parsePostfixTail(expr ast.Expr) ast.Expr {
	for {
		switch p.current.Kind {
		case token.As:
			asTok := p.current
			p.advance()
			targetType := p.parseType()
			if p.failed {
				return nil
			}
			expr = &ast.CastExpr{Value: expr, As: asTok, Type: targetType}
		case token.Dot:
			dot := p.current
			p.advance()
			p.skipImmediateNewline()
			field := p.expect(token.Ident, "field name")
			if p.failed {
				return nil
			}
			expr = &ast.FieldExpr{Base: expr, Dot: dot, Field: field}
		case token.LBracket:
			expr = p.parseIndexPostfix(expr)
			if p.failed {
				return nil
			}
		case token.LParen:
			expr = p.parseCall(expr, nil)
			if p.failed {
				return nil
			}
		case token.Question:
			question := p.current
			p.advance()
			expr = &ast.TryExpr{Value: expr, Question: question}
		case token.ColonColon:
			if p.peekToken(1).Kind != token.Lt {
				return expr
			}
			p.advance()
			typeArgs := p.parseTypeArgs()
			if p.failed {
				return nil
			}
			if p.current.Kind != token.LParen {
				p.reporter.Error(p.current.Pos, report.ExpectedToken,
					"expected `(` after generic arguments, found %s", describeToken(p.current))
				p.failed = true
				return nil
			}
			expr = p.parseCall(expr, typeArgs)
			if p.failed {
				return nil
			}
		default:
			return expr
		}
	}
}

func (p *Parser) parseIndexPostfix(base ast.Expr) ast.Expr {
	lbracket := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	index := p.parseExprAllowStruct()
	if p.failed {
		return nil
	}
	if p.current.Kind != token.RBracket {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `]`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	rbracket := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	return &ast.IndexExpr{Base: base, LBracket: lbracket, Index: index, RBracket: rbracket}
}

func (p *Parser) parseExprAllowStruct() ast.Expr {
	defer p.enterNoStructLit(false)()
	return p.parseExpr()
}

func (p *Parser) parseStructLit(path []token.Token) ast.Expr {
	lbrace := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	var fields []*ast.StructFieldInit
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return nil
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return nil
		}
		name := p.expect(token.Ident, "field name")
		if p.failed {
			return nil
		}
		colon := p.expect(token.Colon, "`:`")
		if p.failed {
			return nil
		}
		value := p.parseExprAllowStruct()
		if p.failed {
			return nil
		}
		fields = append(fields, &ast.StructFieldInit{Name: name, Colon: colon, Value: value})
		if p.current.Kind == token.Comma {
			p.advance()
			if p.current.Kind == token.RBrace {
				break
			}
			continue
		}
		break
	}
	if p.current.Kind == token.Eof {
		p.unclosedBlock(lbrace)
		return nil
	}
	if p.current.Kind != token.RBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `}`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	rbrace := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	return &ast.StructLit{Path: path, LBrace: lbrace, Fields: fields, RBrace: rbrace}
}

func (p *Parser) parsePathTail(first token.Token) []token.Token {
	segments := []token.Token{first}
	for p.current.Kind == token.ColonColon {
		if p.peekToken(1).Kind == token.Lt {
			break
		}
		p.advance()
		segment := p.expect(token.Ident, "path segment")
		if p.failed {
			return nil
		}
		segments = append(segments, segment)
	}
	return segments
}

func (p *Parser) parsePrimary() ast.Expr {
	if p.current.Kind == token.Illegal {
		p.failed = true
		return nil
	}
	switch p.current.Kind {
	case token.Type:
		tok := p.current
		p.advance()
		return &ast.IdentExpr{Name: tok}
	case token.Ident, token.Self, token.SelfType:
		tok := p.current
		p.advance()
		if tok.Kind == token.Self {
			return &ast.IdentExpr{Name: tok}
		}
		segments := p.parsePathTail(tok)
		if p.failed {
			return nil
		}
		if p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Lt {
			p.advance()
			typeArgs := p.parseTypeArgs()
			if p.failed {
				return nil
			}
			if p.current.Kind == token.ColonColon {
				p.advance()
				segment := p.expect(token.Ident, "path segment")
				if p.failed {
					return nil
				}
				segments = append(segments, segment)
				more := p.parsePathTail(segment)
				if p.failed {
					return nil
				}
				segments = append(segments[:len(segments)-1], more...)
				path := &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
				if p.current.Kind == token.LParen {
					return p.parseCall(path, nil)
				}
				return path
			}
			var callee ast.Expr
			if len(segments) == 1 {
				callee = &ast.IdentExpr{Name: tok}
			} else {
				callee = &ast.PathExpr{Path: segments}
			}
			if p.current.Kind == token.LParen {
				return p.parseCall(callee, typeArgs)
			}
			if !p.noStructLit && p.current.Kind == token.LBrace {
				lit := p.parseStructLit(segments)
				if p.failed {
					return nil
				}
				lit.(*ast.StructLit).TypeArgs = typeArgs
				return lit
			}
			return &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
		}
		if !p.failed && !p.noStructLit && p.current.Kind == token.LBrace {
			return p.parseStructLit(segments)
		}
		if len(segments) == 1 {
			return &ast.IdentExpr{Name: tok}
		}
		return &ast.PathExpr{Path: segments}
	case token.Integer:
		tok := p.current
		p.advance()
		return &ast.IntegerLit{Value: tok}
	case token.Float:
		tok := p.current
		p.advance()
		return &ast.FloatLit{Value: tok}
	case token.Char:
		tok := p.current
		p.advance()
		return &ast.CharLit{Value: tok}
	case token.String:
		tok := p.current
		p.advance()
		return &ast.StringLit{Value: tok}
	case token.True, token.False:
		tok := p.current
		p.advance()
		return &ast.BoolLit{Value: tok}
	case token.LParen:
		return p.parseGroup()
	case token.LBracket:
		return p.parseArrayLit()
	case token.LBrace:
		lbrace := p.current
		p.advance()
		block := p.parseBlock(lbrace)
		if p.failed {
			return nil
		}
		return &ast.BlockExpr{Block: block}
	case token.If:
		return p.parseIf()
	case token.For:
		return p.parseFor()
	case token.Match:
		return p.parseMatch()
	case token.Fn:
		return p.parseFnExpr()
	default:
		p.unexpected("an expression")
		return nil
	}
}

func (p *Parser) parseArrayLit() ast.Expr {
	lbracket := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	var elems []ast.Expr
	if p.current.Kind != token.RBracket {
		for {
			if p.failed || p.current.Kind == token.Illegal {
				p.failed = true
				return nil
			}
			elem := p.parseExprAllowStruct()
			if p.failed {
				return nil
			}
			elems = append(elems, elem)
			if p.current.Kind == token.Comma {
				p.advance()
				if p.current.Kind == token.RBracket {
					break
				}
				continue
			}
			break
		}
	}
	if p.current.Kind != token.RBracket {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `]`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	rbracket := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	return &ast.ArrayLit{LBracket: lbracket, Elems: elems, RBracket: rbracket}
}

func (p *Parser) parseCall(callee ast.Expr, typeArgs []ast.TypeExpr) ast.Expr {
	lparen := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	var args []ast.Expr
	if p.current.Kind != token.RParen {
		for {
			if p.current.Kind == token.Illegal {
				p.failed = true
				return nil
			}
			arg := p.parseExprAllowStruct()
			if p.failed {
				return nil
			}
			args = append(args, arg)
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
		p.failed = true
		return nil
	}
	rparen := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	return &ast.CallExpr{Callee: callee, TypeArgs: typeArgs, LParen: lparen, Args: args, RParen: rparen}
}

func (p *Parser) parseGroup() ast.Expr {
	if p.typeArgDepth > 0 {
		key := groupMemoKey{
			cursor:      p.cursor,
			parenDepth:  p.parenDepth,
			noStructLit: p.noStructLit,
			depth:       p.typeArgDepth,
		}
		if res, ok := p.groupFailMemo[key]; ok {
			p.restoreStatePreservingReporter(res.state)
			p.copyDiagnostics(res.diags)
			p.failed = true
			return nil
		}
		limitBefore := p.typeArgLimitCount
		caller := p.reporter
		local := report.NewReporter()
		p.reporter = local
		expr := p.parseGroupUncached()
		p.reporter = caller
		diags := local.Diagnostics()
		p.copyDiagnostics(diags)
		if expr == nil || p.failed {
			if p.typeArgLimitCount == limitBefore {
				if p.groupFailMemo == nil {
					p.groupFailMemo = make(map[groupMemoKey]groupFailResult)
				}
				state := p.saveState()
				state.reporter = nil
				p.groupFailMemo[key] = groupFailResult{state: state, diags: append([]report.Diagnostic(nil), diags...)}
			}
			p.failed = true
			return nil
		}
		return expr
	}
	return p.parseGroupUncached()
}

func (p *Parser) parseGroupUncached() ast.Expr {
	lparen := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	if p.failed || p.current.Kind == token.Illegal {
		p.failed = true
		return nil
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		return &ast.TupleLit{LParen: lparen, Elems: nil, RParen: rparen}
	}
	first := p.parseExprAllowStruct()
	if p.failed {
		return nil
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		return &ast.GroupExpr{LParen: lparen, Value: first, RParen: rparen}
	}
	if p.current.Kind != token.Comma {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `)` or `,` in tuple literal, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	elems := []ast.Expr{first}
	for p.current.Kind == token.Comma {
		p.advance()
		if p.current.Kind == token.RParen {
			if len(elems) < 2 {
				p.unexpected("another tuple element")
				return nil
			}
			break
		}
		elem := p.parseExprAllowStruct()
		if p.failed {
			return nil
		}
		elems = append(elems, elem)
	}
	if p.current.Kind != token.RParen {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `)` in tuple literal, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	rparen := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	return &ast.TupleLit{LParen: lparen, Elems: elems, RParen: rparen}
}
