package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseTypeDecl() *ast.TypeDecl {
	typeTok := p.expect(token.Type, "`type`")
	name := p.expect(token.Ident, "type name")
	typeParams := p.parseTypeParams()
	if p.failed {
		return nil
	}
	if p.current.Kind == token.Struct {
		body := p.parseStructBody()
		if p.failed {
			return nil
		}
		return &ast.TypeDecl{
			Type:       typeTok,
			Name:       name,
			TypeParams: typeParams,
			Struct:     body,
		}
	}
	if p.current.Kind == token.Enum {
		body := p.parseEnumBody()
		if p.failed {
			return nil
		}
		return &ast.TypeDecl{
			Type:       typeTok,
			Name:       name,
			TypeParams: typeParams,
			Enum:       body,
		}
	}
	if isSeparator(p.current.Kind) || p.current.Kind == token.Eof {
		return &ast.TypeDecl{
			Type:       typeTok,
			Name:       name,
			TypeParams: typeParams,
		}
	}
	var assign token.Token
	if p.current.Kind == token.Assign {
		assign = p.current
		p.advance()
	}
	var underlying ast.TypeExpr
	if assign.Kind == token.Assign && p.current.Kind == token.Const {
		expr := p.parseExpr()
		if p.failed {
			return nil
		}
		underlying = &ast.ConstArgExpr{Value: expr}
	} else {
		underlying = p.parseType()
		if p.failed {
			return nil
		}
	}
	return &ast.TypeDecl{
		Type:       typeTok,
		Name:       name,
		TypeParams: typeParams,
		Assign:     assign,
		Underlying: underlying,
	}
}

func (p *Parser) parseStructBody() *ast.StructBody {
	structTok := p.expect(token.Struct, "`struct`")
	if p.failed {
		return nil
	}
	lbrace := p.expect(token.LBrace, "`{`")
	if p.failed {
		return nil
	}
	restoreParen := p.enterParen()
	defer restoreParen()
	p.skipNewlines()
	var fields []*ast.Field
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return nil
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return nil
		}
		pub := false
		if p.current.Kind == token.Pub {
			pub = true
			p.advance()
		}
		mut := false
		if p.current.Kind == token.Mut {
			mut = true
			p.advance()
		}
		name := p.expect(token.Ident, "field name")
		if p.failed {
			return nil
		}
		colon := p.expect(token.Colon, "`:`")
		if p.failed {
			return nil
		}
		fieldType := p.parseType()
		if p.failed {
			return nil
		}
		fields = append(fields, &ast.Field{Pub: pub, Mut: mut, Name: name, Colon: colon, Type: fieldType})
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
	p.advance()
	return &ast.StructBody{Struct: structTok, LBrace: lbrace, Fields: fields, RBrace: rbrace}
}

func (p *Parser) parseEnumBody() *ast.EnumBody {
	enumTok := p.expect(token.Enum, "`enum`")
	if p.failed {
		return nil
	}
	lbrace := p.expect(token.LBrace, "`{`")
	if p.failed {
		return nil
	}
	restoreParen := p.enterParen()
	defer restoreParen()
	p.skipNewlines()
	var variants []*ast.Variant
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return nil
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return nil
		}
		name := p.expect(token.Ident, "variant name")
		if p.failed {
			return nil
		}
		var colon token.Token
		var variantType ast.TypeExpr
		if p.current.Kind == token.Colon {
			colon = p.current
			p.advance()
			variantType = p.parseType()
			if p.failed {
				return nil
			}
		}
		var assign token.Token
		var discriminant token.Token
		if p.current.Kind == token.Assign {
			assign = p.current
			p.advance()
			if p.current.Kind != token.Integer {
				p.reporter.Error(p.current.Pos, report.ExpectedToken,
					"expected integer literal after `=`, found %s", describeToken(p.current))
				p.failed = true
				return nil
			}
			discriminant = p.current
			p.advance()
		}
		variants = append(variants, &ast.Variant{
			Name:         name,
			Colon:        colon,
			Type:         variantType,
			Assign:       assign,
			Discriminant: discriminant,
		})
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
	p.advance()
	return &ast.EnumBody{Enum: enumTok, LBrace: lbrace, Variants: variants, RBrace: rbrace}
}

func (p *Parser) parseRefType() ast.TypeExpr {
	and := p.current
	// `&&` 在类型位置按两层引用解析，交由语义分析统一报告“引用不能嵌套”。
	if and.Kind == token.AndAnd {
		p.advance()
		elem := p.parseType()
		if p.failed {
			return nil
		}
		inner := &ast.RefType{And: and, Elem: elem}
		return &ast.RefType{And: and, Elem: inner}
	}
	p.advance()
	var mutTok token.Token
	mutable := false
	if p.current.Kind == token.Mut {
		mutTok = p.current
		mutable = true
		p.advance()
	}
	elem := p.parseType()
	if p.failed {
		return nil
	}
	return &ast.RefType{And: and, Mutable: mutable, Mut: mutTok, Elem: elem}
}

func (p *Parser) parseType() ast.TypeExpr {
	restoreRecursion, ok := p.enterParseRecursion("type nesting exceeds parser limit")
	if !ok {
		return nil
	}
	defer restoreRecursion()
	if p.current.Kind == token.Type {
		tok := p.current
		p.advance()
		return &ast.TypeName{Name: tok}
	}
	if p.current.Kind == token.BitAnd || p.current.Kind == token.AndAnd {
		return p.parseRefType()
	}
	if p.current.Kind == token.LBracket {
		lbracket := p.current
		restoreParen := p.enterParen()
		defer restoreParen()
		restoreTypeArg := p.resetTypeArgExpr()
		defer restoreTypeArg()
		p.advance()
		length := p.parseExpr()
		if p.failed {
			return nil
		}
		if p.current.Kind != token.RBracket {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `]` in array type, found %s", describeToken(p.current))
			p.failed = true
			return nil
		}
		rbracket := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		elem := p.parseType()
		if p.failed {
			return nil
		}
		return &ast.ArrayType{LBracket: lbracket, Length: length, RBracket: rbracket, Elem: elem}
	}
	if p.current.Kind == token.Ident || p.current.Kind == token.SelfType {
		tok := p.current
		p.advance()
		segments := p.parsePathTail(tok)
		if p.failed {
			return nil
		}
		var args []ast.TypeExpr
		if p.current.Kind == token.ColonColon && p.peekToken(1).Kind == token.Lt {
			p.advance()
			args = p.parseTypeArgs()
			if p.failed {
				return nil
			}
		}
		if len(segments) == 1 {
			return &ast.TypeName{Name: tok, Args: args}
		}
		return &ast.TypePath{Segments: segments, Args: args}
	}
	if p.current.Kind == token.LParen {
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
			if p.current.Kind == token.Arrow {
				return p.parseFunctionTypeTail(lparen, nil, rparen)
			}
			return &ast.TupleType{LParen: lparen, Elems: nil, RParen: rparen}
		}
		first := p.parseType()
		if p.failed {
			return nil
		}
		if p.current.Kind == token.RParen {
			rparen := p.current
			restoreParen()
			restoreTypeArg()
			p.advance()
			if p.current.Kind == token.Arrow {
				return p.parseFunctionTypeTail(lparen, []ast.TypeExpr{first}, rparen)
			}
			return first
		}
		if p.current.Kind != token.Comma {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `,` or `)` in tuple type, found %s", describeToken(p.current))
			p.failed = true
			return nil
		}
		elems := []ast.TypeExpr{first}
		trailingComma := false
		for p.current.Kind == token.Comma {
			p.advance()
			if p.current.Kind == token.RParen {
				trailingComma = true
				break
			}
			elem := p.parseType()
			if p.failed {
				return nil
			}
			elems = append(elems, elem)
		}
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)` in tuple type, found %s", describeToken(p.current))
			p.failed = true
			return nil
		}
		rparen := p.current
		restoreParen()
		restoreTypeArg()
		p.advance()
		if p.current.Kind == token.Arrow {
			return p.parseFunctionTypeTail(lparen, elems, rparen)
		}
		if len(elems) < 2 || (len(elems) == 1 && trailingComma) {
			p.reporter.Error(rparen.Pos, report.UnexpectedToken, "unexpected `)` in tuple type")
			p.failed = true
			return nil
		}
		return &ast.TupleType{LParen: lparen, Elems: elems, RParen: rparen}
	}
	p.reporter.Error(p.current.Pos, report.ExpectedToken, "expected a type, found %s", describeToken(p.current))
	p.failed = true
	return nil
}

func (p *Parser) parseFunctionTypeTail(lparen token.Token, params []ast.TypeExpr, rparen token.Token) ast.TypeExpr {
	arrow := p.current
	p.advance()
	result := p.parseType()
	if p.failed {
		return nil
	}
	return &ast.FunctionType{
		LParen: lparen,
		Params: params,
		RParen: rparen,
		Arrow:  arrow,
		Result: result,
	}
}
