package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type parsedTypeArg struct {
	typ  ast.TypeExpr
	expr ast.Expr
}

// parseTypeArgs 解析 turbofish 或 trait 约束中的 `<TypeArg, ...>` 实参列表。
// 每个实参由语法确定地解析为类型或编译期值表达式，不使用回溯或任意长度前瞻。
func (p *Parser) parseTypeArgs() []ast.TypeExpr {
	p.expect(token.Lt, "`<`")
	if p.failed {
		return nil
	}
	defer p.enterTypeArgs()()
	p.skipNewlines()
	var args []ast.TypeExpr
	for {
		arg := p.parseTypeArg()
		if p.failed {
			return nil
		}
		args = append(args, arg)
		if p.current.Kind == token.Assign {
			p.reporter.Report(report.NewError(
				p.current.Pos, report.InvalidTypeArguments,
				"associated type equality constraints are not supported",
			).WithHelp("use a generic method with an associated type projection instead of `Trait::<Item = T>`"))
			p.failed = true
			return nil
		}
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
	return args
}

func (p *Parser) parseTypeArg() ast.TypeExpr {
	node := p.parseTypeArgNode(false)
	if node.expr != nil {
		return &ast.ConstArgExpr{Value: node.expr}
	}
	return node.typ
}

func (p *Parser) parseTypeArgNode(inParen bool) parsedTypeArg {
	if p.current.Kind == token.Illegal {
		p.failed = true
		return parsedTypeArg{}
	}
	switch p.current.Kind {
	case token.Integer, token.Float, token.Char, token.String, token.True, token.False,
		token.Minus, token.Plus, token.Bang, token.Star, token.Const,
		token.If, token.For, token.Match, token.Fn, token.LBrace, token.Self:
		return parsedTypeArg{expr: p.parseTypeArgExpr(inParen)}
	case token.BitAnd, token.AndAnd, token.LBracket, token.Type:
		return parsedTypeArg{typ: p.parseType()}
	case token.LParen:
		node := p.parseParenTypeArg()
		if p.failed {
			return parsedTypeArg{}
		}
		if node.expr != nil {
			node.expr = p.parseTypeArgExprFrom(node.expr, inParen)
		}
		return node
	case token.Ident, token.SelfType:
		return p.parsePathTypeArg(inParen)
	default:
		return parsedTypeArg{typ: p.parseType()}
	}
}

func (p *Parser) parseTypeArgExpr(inParen bool) ast.Expr {
	if inParen {
		return p.parseExpr()
	}
	defer p.enterTypeArgExpr()()
	return p.parseExpr()
}

func (p *Parser) parseTypeArgExprFrom(primary ast.Expr, inParen bool) ast.Expr {
	if inParen {
		return p.parseExprFrom(primary)
	}
	defer p.enterTypeArgExpr()()
	return p.parseExprFrom(primary)
}

func (p *Parser) parsePathTypeArg(inParen bool) parsedTypeArg {
	first := p.current
	p.advance()
	segments := p.parsePathTail(first)
	if p.failed {
		return parsedTypeArg{}
	}
	var typeArgs []ast.TypeExpr
	hasTurbofish := false
	if p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Lt {
		p.advance()
		typeArgs = p.parseTypeArgs()
		if p.failed {
			return parsedTypeArg{}
		}
		hasTurbofish = true
	}
	if hasTurbofish && p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Ident {
		p.advance()
		segment := p.expect(token.Ident, "path segment")
		if p.failed {
			return parsedTypeArg{}
		}
		segments = append(segments, segment)
		more := p.parsePathTail(segment)
		if p.failed {
			return parsedTypeArg{}
		}
		segments = append(segments[:len(segments)-1], more...)
		primary := &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
		return parsedTypeArg{expr: p.parseTypeArgExprFrom(primary, inParen)}
	}
	if hasTurbofish && p.current.Kind == token.LParen {
		var callee ast.Expr
		if len(segments) == 1 {
			callee = &ast.IdentExpr{Name: first}
		} else {
			callee = &ast.PathExpr{Path: segments}
		}
		call := p.parseCall(callee, typeArgs)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: p.parseTypeArgExprFrom(call, inParen)}
	}
	if hasTurbofish && !p.noStructLit && p.current.Kind == token.LBrace {
		lit := p.parseStructLit(segments)
		if p.failed {
			return parsedTypeArg{}
		}
		lit.(*ast.StructLit).TypeArgs = typeArgs
		return parsedTypeArg{expr: p.parseTypeArgExprFrom(lit, inParen)}
	}
	if hasTurbofish {
		if p.pathContinuesExpr(p.current.Kind, inParen) {
			primary := &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
			return parsedTypeArg{expr: p.parseTypeArgExprFrom(primary, inParen)}
		}
		if len(segments) == 1 {
			return parsedTypeArg{typ: &ast.TypeName{Name: first, Args: typeArgs}}
		}
		return parsedTypeArg{typ: &ast.TypePath{Segments: segments, Args: typeArgs}}
	}
	if p.current.Kind == token.LParen {
		var callee ast.Expr
		if len(segments) == 1 {
			callee = &ast.IdentExpr{Name: first}
		} else {
			callee = &ast.PathExpr{Path: segments}
		}
		return parsedTypeArg{expr: p.parseTypeArgExprFrom(callee, inParen)}
	}
	if p.current.Kind == token.LBrace && !p.noStructLit {
		lit := p.parseStructLit(segments)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: p.parseTypeArgExprFrom(lit, inParen)}
	}
	if p.pathContinuesExpr(p.current.Kind, inParen) {
		var primary ast.Expr
		if len(segments) == 1 {
			primary = &ast.IdentExpr{Name: first}
		} else {
			primary = &ast.PathExpr{Path: segments}
		}
		return parsedTypeArg{expr: p.parseTypeArgExprFrom(primary, inParen)}
	}
	if len(segments) == 1 {
		return parsedTypeArg{typ: &ast.TypeName{Name: first}}
	}
	return parsedTypeArg{typ: &ast.TypePath{Segments: segments}}
}

func (p *Parser) parseParenTypeArg() parsedTypeArg {
	lparen := p.current
	restoreParen := p.enterParen()
	defer restoreParen()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
	p.advance()
	if p.failed || p.current.Kind == token.Illegal {
		p.failed = true
		return parsedTypeArg{}
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		if p.current.Kind == token.Arrow {
			return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, nil, rparen)}
		}
		return parsedTypeArg{typ: &ast.TupleType{LParen: lparen, RParen: rparen}}
	}
	first := p.parseTypeArgNode(true)
	if p.failed {
		return parsedTypeArg{}
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		if p.current.Kind == token.Arrow {
			if first.expr != nil {
				p.reporter.Error(rparen.Pos, report.ExpectedToken,
					"expected `)` or `,` in tuple literal, found `->`")
				p.failed = true
				return parsedTypeArg{}
			}
			return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, []ast.TypeExpr{first.typ}, rparen)}
		}
		if first.expr != nil {
			return parsedTypeArg{expr: &ast.GroupExpr{LParen: lparen, Value: first.expr, RParen: rparen}}
		}
		return parsedTypeArg{typ: first.typ}
	}
	if p.current.Kind != token.Comma {
		message := "expected `,` or `)` in tuple type"
		if first.expr != nil {
			message = "expected `)` or `,` in tuple literal"
		}
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"%s, found %s", message, describeToken(p.current))
		p.failed = true
		return parsedTypeArg{}
	}
	if first.expr != nil {
		elems := []ast.Expr{first.expr}
		for p.current.Kind == token.Comma {
			p.advance()
			if p.current.Kind == token.RParen {
				if len(elems) < 2 {
					p.unexpected("another tuple element")
					return parsedTypeArg{}
				}
				break
			}
			elem := p.parseExprAllowStruct()
			if p.failed {
				return parsedTypeArg{}
			}
			elems = append(elems, elem)
		}
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)` in tuple literal, found %s", describeToken(p.current))
			p.failed = true
			return parsedTypeArg{}
		}
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		return parsedTypeArg{expr: &ast.TupleLit{LParen: lparen, Elems: elems, RParen: rparen}}
	}
	elems := []ast.TypeExpr{first.typ}
	trailingComma := false
	for p.current.Kind == token.Comma {
		p.advance()
		if p.current.Kind == token.RParen {
			trailingComma = true
			break
		}
		elem := p.parseType()
		if p.failed {
			return parsedTypeArg{}
		}
		elems = append(elems, elem)
	}
	if p.current.Kind != token.RParen {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `)` in tuple type, found %s", describeToken(p.current))
		p.failed = true
		return parsedTypeArg{}
	}
	rparen := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	if p.current.Kind == token.Arrow {
		return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, elems, rparen)}
	}
	if len(elems) < 2 || (len(elems) == 1 && trailingComma) {
		p.reporter.Error(rparen.Pos, report.UnexpectedToken, "unexpected `)` in tuple type")
		p.failed = true
		return parsedTypeArg{}
	}
	return parsedTypeArg{typ: &ast.TupleType{LParen: lparen, Elems: elems, RParen: rparen}}
}

func (p *Parser) consumeTypeArgGt() bool {
	switch p.current.Kind {
	case token.Gt:
		p.advance()
		return true
	case token.Shr:
		tok := p.current
		p.current = token.Token{
			Kind: token.Gt,
			Text: ">",
			Pos: reader.Position{
				Source: tok.Pos.Source,
				Begin:  tok.Pos.Begin + 1,
				End:    tok.Pos.End,
			},
		}
		return true
	default:
		return false
	}
}
