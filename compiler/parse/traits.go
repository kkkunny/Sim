package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseTrait() *ast.TraitDecl {
	traitTok := p.expect(token.Trait, "`trait`")
	name := p.expect(token.Ident, "trait name")
	typeParams := p.parseTypeParams()
	if p.failed {
		return nil
	}
	var colon token.Token
	var supertraits []*ast.TraitRef
	if p.current.Kind == token.Colon {
		colon = p.current
		p.advance()
		supertraits = p.parseTraitBounds()
		if p.failed {
			return nil
		}
	}
	where, ok := p.parseWhereBeforeBody()
	if !ok {
		return nil
	}
	lbrace := p.expect(token.LBrace, "`{`")
	if p.failed {
		return nil
	}
	trait := &ast.TraitDecl{Trait: traitTok, Name: name, TypeParams: typeParams, Colon: colon, Supertraits: supertraits, Where: where, LBrace: lbrace}
	p.skipSeparators()
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return trait
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return trait
		}
		switch p.current.Kind {
		case token.Fn:
			method := p.parseTraitMethodSig()
			if p.failed {
				return trait
			}
			trait.Items = append(trait.Items, &ast.TraitMethod{Decl: method})
		case token.Type:
			item := p.parseTraitAssocType()
			if p.failed {
				return trait
			}
			trait.Items = append(trait.Items, item)
		case token.Const:
			item := p.parseTraitConst()
			if p.failed {
				return trait
			}
			trait.Items = append(trait.Items, item)
		default:
			p.unexpected("a trait item (`fn`, `type`, or `const`)")
			return trait
		}
		if p.current.Kind == token.RBrace {
			break
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Error(p.current.Pos, report.ExpectedSeparator,
				"expected a trait item separator, found %s", describeToken(p.current))
			p.failed = true
			return trait
		}
		p.skipSeparators()
	}
	trait.RBrace = p.current
	p.advance()
	return trait
}

func (p *Parser) parseTraitConst() *ast.TraitConst {
	constTok, name, colon, constType, ok := p.parseConstSignature("associated constant name")
	if !ok {
		return nil
	}
	item := &ast.TraitConst{Const: constTok, Name: name, Colon: colon, Type: constType}
	if p.current.Kind == token.Assign {
		item.Assign = p.current
		p.advance()
		item.Value = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	return item
}

func (p *Parser) parseTraitAssocType() *ast.TraitAssocType {
	typeTok := p.expect(token.Type, "`type`")
	name := p.expect(token.Ident, "associated type name")
	if p.failed {
		return nil
	}
	item := &ast.TraitAssocType{Type: typeTok, Name: name}
	if p.current.Kind == token.Colon {
		item.Colon = p.current
		p.advance()
		item.Bounds = p.parseTraitBounds()
		if p.failed {
			return nil
		}
	}
	return item
}

func (p *Parser) parseTraitMethodSig() *ast.FnDecl {
	fn := p.expect(token.Fn, "`fn`")
	name := p.expect(token.Ident, "method name")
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
	var body *ast.Block
	if p.current.Kind == token.LBrace {
		lbrace := p.current
		p.advance()
		body = p.parseBlock(lbrace)
		if p.failed {
			return nil
		}
	}
	return &ast.FnDecl{Fn: fn, Name: name, TypeParams: typeParams, LParen: lparen, Params: params, RParen: rparen, Arrow: arrow, Result: result, Where: where, Body: body}
}
