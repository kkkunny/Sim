package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseFnParams() (token.Token, []*ast.Param, token.Token, bool) {
	lparen := p.expect(token.LParen, "`(`")
	if p.failed {
		return token.Token{}, nil, token.Token{}, false
	}
	var params []*ast.Param
	ok := false
	func() {
		restoreParen := p.enterParen()
		defer restoreParen()
		p.skipNewlines()
		if p.current.Kind == token.Illegal {
			p.failed = true
			return
		}
		if p.current.Kind != token.RParen {
			for {
				mut := false
				if p.current.Kind == token.Mut {
					mut = true
					p.advance()
				}
				var paramName token.Token
				if p.current.Kind == token.Ident || p.current.Kind == token.Self {
					paramName = p.current
					p.advance()
				} else {
					paramName = p.expect(token.Ident, "parameter name")
				}
				p.expect(token.Colon, "`:`")
				paramType := p.parseType()
				if p.failed {
					return
				}
				params = append(params, &ast.Param{
					Mut:  mut,
					Name: paramName,
					Type: paramType,
				})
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
		if p.current.Kind == token.Illegal {
			p.failed = true
			return
		}
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)`, found %s", describeToken(p.current))
			p.failed = true
			return
		}
		ok = true
	}()
	if !ok {
		return token.Token{}, nil, token.Token{}, false
	}
	rparen := p.current
	p.advance()
	return lparen, params, rparen, true
}

func (p *Parser) parseFnParamsAndResult() (token.Token, []*ast.Param, token.Token, token.Token, ast.TypeExpr, bool) {
	lparen, params, rparen, ok := p.parseFnParams()
	if !ok {
		return token.Token{}, nil, token.Token{}, token.Token{}, nil, false
	}
	var arrow token.Token
	var result ast.TypeExpr
	if p.current.Kind == token.Arrow {
		arrow = p.current
		p.advance()
		result = p.parseType()
		if p.failed {
			return token.Token{}, nil, token.Token{}, token.Token{}, nil, false
		}
	}
	return lparen, params, rparen, arrow, result, true
}

func (p *Parser) parseTypeParams() []*ast.TypeParam {
	if p.current.Kind != token.Lt {
		return nil
	}
	p.advance()
	p.skipNewlines()
	var params []*ast.TypeParam
	for {
		param := &ast.TypeParam{}
		if p.current.Kind == token.Const {
			param.Const = p.current
			param.IsConst = true
			p.advance()
		}
		param.Name = p.expect(token.Ident, "type parameter name")
		if p.failed {
			return nil
		}
		if param.IsConst {
			param.Colon = p.expect(token.Colon, "`:`")
			if p.failed {
				return nil
			}
			param.Type = p.parseType()
			if p.failed {
				return nil
			}
		} else if p.current.Kind == token.Colon {
			param.Colon = p.current
			p.advance()
			param.Bounds = p.parseTraitBounds()
			if p.failed {
				return nil
			}
		}
		params = append(params, param)
		p.skipNewlines()
		if p.current.Kind == token.Comma {
			p.advance()
			p.skipNewlines()
			if p.current.Kind == token.Gt || p.current.Kind == token.Shr {
				break
			}
			continue
		}
		break
	}
	p.skipNewlines()
	if !p.consumeTypeArgGt() {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `>`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	return params
}

func (p *Parser) parseWhereClause() []*ast.Constraint {
	if p.current.Kind != token.Where {
		return nil
	}
	p.advance()
	p.skipNewlines()
	var constraints []*ast.Constraint
	for {
		typ := p.parseType()
		if p.failed {
			return nil
		}
		colon := p.expect(token.Colon, "`:`")
		if p.failed {
			return nil
		}
		p.skipNewlines()
		bounds := p.parseTraitBounds()
		if p.failed {
			return nil
		}
		constraints = append(constraints, &ast.Constraint{Type: typ, Colon: colon, Bounds: bounds})
		if p.current.Kind == token.Comma {
			p.advance()
			p.skipNewlines()
			if p.current.Kind == token.LBrace || p.current.Kind == token.RBrace {
				break
			}
			continue
		}
		break
	}
	return constraints
}

func (p *Parser) parseWhereBeforeBody() ([]*ast.Constraint, bool) {
	p.skipNewlinesIfNext(token.Where)
	where := p.parseWhereClause()
	if p.failed {
		return nil, false
	}
	if len(where) > 0 {
		p.skipNewlinesIfNext(token.LBrace)
	}
	return where, true
}

func (p *Parser) parseTraitBounds() []*ast.TraitRef {
	first := p.parseTraitRef()
	if p.failed {
		return nil
	}
	bounds := []*ast.TraitRef{first}
	for p.current.Kind == token.BitAnd {
		p.advance()
		next := p.parseTraitRef()
		if p.failed {
			return nil
		}
		bounds = append(bounds, next)
	}
	return bounds
}

func (p *Parser) parseTraitRef() *ast.TraitRef {
	first := p.expect(token.Ident, "trait name")
	if p.failed {
		return nil
	}
	segments := p.parsePathTail(first)
	if p.failed {
		return nil
	}
	ref := &ast.TraitRef{Segments: segments}
	if p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Lt {
		p.advance()
		ref.Args = p.parseTypeArgsContext(true)
		if p.failed {
			return nil
		}
	}
	return ref
}

func (p *Parser) parseFn(allowNoBody bool) *ast.FnDecl {
	fn := p.expect(token.Fn, "`fn`")
	name := p.expect(token.Ident, "function name")
	typeParams := p.parseTypeParams()
	if p.failed {
		return nil
	}
	lparen, params, rparen, arrow, result, ok := p.parseFnParamsAndResult()
	if !ok {
		return nil
	}
	where, ok := p.parseWhereBeforeBody()
	if !ok {
		return nil
	}
	if p.current.Kind != token.LBrace {
		if allowNoBody && (isSeparator(p.current.Kind) || p.current.Kind == token.Eof) {
			// 函数体必须与签名处于同一逻辑行；`fn f()\n{}` 仍是缺少 `{` 的语法错误。
			if p.current.Kind == token.Newline && p.peekToken(1).Kind == token.LBrace {
				p.expect(token.LBrace, "`{`")
				return nil
			}
			return &ast.FnDecl{Fn: fn, Name: name, TypeParams: typeParams, LParen: lparen, Params: params, RParen: rparen, Arrow: arrow, Result: result, Where: where}
		}
		p.expect(token.LBrace, "`{`")
		return nil
	}
	lbrace := p.current
	p.advance()
	body := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	return &ast.FnDecl{Fn: fn, Name: name, TypeParams: typeParams, LParen: lparen, Params: params, RParen: rparen, Arrow: arrow, Result: result, Where: where, Body: body}
}
