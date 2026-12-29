package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseFnParams() (token.Token, []*ast.Param, token.Token, bool) {
	lparen := p.expect(token.LParen, "`(`")
	if p.failed {
		return token.Token{}, nil, token.Token{}, false
	}

	// 圆括号内部换行按空白处理。
	p.parenDepth++
	p.skipNewlines()
	if p.current.Kind == token.Illegal {
		p.parenDepth--
		p.failed = true
		return token.Token{}, nil, token.Token{}, false
	}
	var params []*ast.Param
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
				p.parenDepth--
				return token.Token{}, nil, token.Token{}, false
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
		p.parenDepth--
		p.failed = true
		return token.Token{}, nil, token.Token{}, false
	}
	if p.current.Kind != token.RParen {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `)`, found %s", describeToken(p.current))
		p.parenDepth--
		p.failed = true
		return token.Token{}, nil, token.Token{}, false
	}
	rparen := p.current
	p.parenDepth--
	p.advance()
	return lparen, params, rparen, true
}

func (p *Parser) parseTypeParams() []*ast.TypeParam {
	if p.current.Kind != token.Lt {
		return nil
	}
	p.advance()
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
		if p.current.Kind == token.Comma {
			p.advance()
			if p.current.Kind == token.Gt || p.current.Kind == token.Shr {
				break
			}
			continue
		}
		break
	}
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

func (p *Parser) parseFn(allowNoBody bool) *ast.FnDecl {
	fn := p.expect(token.Fn, "`fn`")
	name := p.expect(token.Ident, "function name")
	typeParams := p.parseTypeParams()
	if p.failed {
		return nil
	}
	lparen, params, rparen, ok := p.parseFnParams()
	if !ok {
		return nil
	}

	var arrow token.Token
	var result ast.TypeExpr
	if p.current.Kind == token.Arrow {
		arrow = p.current
		p.advance()
		result = p.parseType()
		if p.failed {
			return nil
		}
	}
	p.skipNewlinesIfNext(token.Where)
	where := p.parseWhereClause()
	if p.failed {
		return nil
	}
	if len(where) > 0 {
		p.skipNewlinesIfNext(token.LBrace)
	}

	if p.current.Kind != token.LBrace {
		if allowNoBody {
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

func (p *Parser) parseFnExpr() ast.Expr {
	fn := p.expect(token.Fn, "`fn`")
	lparen, params, rparen, ok := p.parseFnParams()
	if !ok {
		return nil
	}
	var arrow token.Token
	var result ast.TypeExpr
	if p.current.Kind == token.Arrow {
		arrow = p.current
		p.advance()
		result = p.parseType()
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

func (p *Parser) parseUse() *ast.UseDecl {
	useTok := p.expect(token.Use, "`use`")
	first := p.expect(token.Ident, "package path segment")
	if p.failed {
		return nil
	}
	path := p.parsePathTail(first)
	if p.failed {
		return nil
	}
	var asTok, aliasTok token.Token
	glob := false
	if p.current.Kind == token.As {
		asTok = p.current
		p.advance()
		switch p.current.Kind {
		case token.Ident:
			aliasTok = p.current
			p.advance()
		case token.Dot:
			aliasTok = p.current
			glob = true
			p.advance()
		default:
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected alias identifier or `.`, found %s", describeToken(p.current))
			p.failed = true
			return nil
		}
	}
	return &ast.UseDecl{
		Use:   useTok,
		Path:  path,
		As:    asTok,
		Alias: aliasTok,
		Glob:  glob,
	}
}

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
	p.skipNewlinesIfNext(token.Where)
	where := p.parseWhereClause()
	if p.failed {
		return nil
	}
	if len(where) > 0 {
		p.skipNewlinesIfNext(token.LBrace)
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
	constTok := p.expect(token.Const, "`const`")
	name := p.expect(token.Ident, "associated constant name")
	if p.failed {
		return nil
	}
	colon := p.expect(token.Colon, "`:`")
	if p.failed {
		return nil
	}
	constType := p.parseType()
	if p.failed {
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
		ref.Args = p.parseTypeArgs()
		if p.failed {
			return nil
		}
	}
	return ref
}

func (p *Parser) parseTraitMethodSig() *ast.FnDecl {
	fn := p.expect(token.Fn, "`fn`")
	name := p.expect(token.Ident, "method name")
	typeParams := p.parseTypeParams()
	if p.failed {
		return nil
	}
	lparen, params, rparen, ok := p.parseFnParams()
	if !ok {
		return nil
	}
	var arrow token.Token
	var result ast.TypeExpr
	if p.current.Kind == token.Arrow {
		arrow = p.current
		p.advance()
		result = p.parseType()
		if p.failed {
			return nil
		}
	}
	p.skipNewlinesIfNext(token.Where)
	where := p.parseWhereClause()
	if p.failed {
		return nil
	}
	if len(where) > 0 {
		p.skipNewlinesIfNext(token.LBrace)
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

func (p *Parser) parseTypeDecl(allowNoBody bool) *ast.TypeDecl {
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
	if allowNoBody && (isSeparator(p.current.Kind) || p.current.Kind == token.Eof) {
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
	p.parenDepth++
	p.skipNewlines()
	var fields []*ast.Field
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.parenDepth--
			p.unclosedBlock(lbrace)
			return nil
		}
		if p.current.Kind == token.Illegal {
			p.parenDepth--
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
			p.parenDepth--
			return nil
		}
		colon := p.expect(token.Colon, "`:`")
		if p.failed {
			p.parenDepth--
			return nil
		}
		fieldType := p.parseType()
		if p.failed {
			p.parenDepth--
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
		p.parenDepth--
		p.unclosedBlock(lbrace)
		return nil
	}
	if p.current.Kind != token.RBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `}`, found %s", describeToken(p.current))
		p.parenDepth--
		p.failed = true
		return nil
	}
	rbrace := p.current
	p.parenDepth--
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
	p.parenDepth++
	p.skipNewlines()
	var variants []*ast.Variant
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.parenDepth--
			p.unclosedBlock(lbrace)
			return nil
		}
		if p.current.Kind == token.Illegal {
			p.parenDepth--
			p.failed = true
			return nil
		}
		name := p.expect(token.Ident, "variant name")
		if p.failed {
			p.parenDepth--
			return nil
		}
		var colon token.Token
		var variantType ast.TypeExpr
		if p.current.Kind == token.Colon {
			colon = p.current
			p.advance()
			variantType = p.parseType()
			if p.failed {
				p.parenDepth--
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
				p.parenDepth--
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
		p.parenDepth--
		p.unclosedBlock(lbrace)
		return nil
	}
	if p.current.Kind != token.RBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `}`, found %s", describeToken(p.current))
		p.parenDepth--
		p.failed = true
		return nil
	}
	rbrace := p.current
	p.parenDepth--
	p.advance()
	return &ast.EnumBody{Enum: enumTok, LBrace: lbrace, Variants: variants, RBrace: rbrace}
}

func (p *Parser) parseConst() *ast.ConstDecl {
	constTok := p.expect(token.Const, "`const`")
	name := p.expect(token.Ident, "constant name")
	p.expect(token.Colon, "`:`")
	constType := p.parseType()
	if p.failed {
		return nil
	}
	var assign token.Token
	var value ast.Expr
	if p.current.Kind == token.Assign {
		assign = p.current
		p.advance()
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	return &ast.ConstDecl{
		Const:  constTok,
		Name:   name,
		Type:   constType,
		Assign: assign,
		Value:  value,
	}
}

func (p *Parser) parseTopLet() *ast.LetDecl {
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
	if name.Text == "_" {
		p.reporter.Report(report.NewError(
			name.Pos, report.ExpectedToken,
			"top-level `let` requires a variable name, not `_`",
		).WithHelp("remove the discard binding or move it into a function"))
		p.failed = true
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

	var assign token.Token
	var value ast.Expr
	if p.current.Kind == token.Assign {
		assign = p.current
		p.advance()
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}

	if typeName == nil && value == nil {
		p.reporter.Report(report.NewError(
			name.Pos, report.MissingLetTypeOrValue,
			"global variable `%s` requires a type annotation or an initializer", name.Text,
		).WithHelp("add `: type` after the name or initialize it with `= value`"))
		p.failed = true
		return nil
	}
	return &ast.LetDecl{Let: letTok, Mut: mut, Name: name, Type: typeName, Assign: assign, Value: value}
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
		p.parenDepth++
		p.advance()
		length := p.parseExpr()
		if p.failed {
			p.parenDepth--
			return nil
		}
		if p.current.Kind != token.RBracket {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `]` in array type, found %s", describeToken(p.current))
			p.failed = true
			p.parenDepth--
			return nil
		}
		rbracket := p.current
		p.parenDepth--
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
		p.parenDepth++
		p.advance()
		if p.failed || p.current.Kind == token.Illegal {
			p.parenDepth--
			p.failed = true
			return nil
		}
		if p.current.Kind == token.RParen {
			rparen := p.current
			p.parenDepth--
			p.advance()
			if p.current.Kind == token.Arrow {
				return p.parseFunctionTypeTail(lparen, nil, rparen)
			}
			return &ast.TupleType{LParen: lparen, Elems: nil, RParen: rparen}
		}
		first := p.parseType()
		if p.failed {
			p.parenDepth--
			return nil
		}
		if p.current.Kind == token.RParen {
			rparen := p.current
			p.parenDepth--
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
			p.parenDepth--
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
				p.parenDepth--
				return nil
			}
			elems = append(elems, elem)
		}
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected `)` in tuple type, found %s", describeToken(p.current))
			p.failed = true
			p.parenDepth--
			return nil
		}
		rparen := p.current
		p.parenDepth--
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

func (p *Parser) parseTypeArgs() []ast.TypeExpr {
	p.expect(token.Lt, "`<`")
	if p.failed {
		return nil
	}
	var args []ast.TypeExpr
	for {
		var arg ast.TypeExpr
		if p.startsConstExprArg() {
			p.typeArgExpr++
			expr := p.parseExpr()
			p.typeArgExpr--
			if p.failed {
				return nil
			}
			arg = &ast.ConstArgExpr{Value: expr}
		} else {
			arg = p.parseType()
			if p.failed {
				return nil
			}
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
		if p.current.Kind == token.Comma {
			p.advance()
			if p.current.Kind == token.Gt || p.current.Kind == token.Shr {
				break
			}
			continue
		}
		break
	}
	if !p.consumeTypeArgGt() {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `>`, found %s", describeToken(p.current))
		p.failed = true
		return nil
	}
	return args
}

func isConstExprStarter(kind token.Kind) bool {
	switch kind {
	case token.Integer, token.Float, token.Char, token.String, token.True, token.False,
		token.Minus, token.Plus, token.Bang, token.Const, token.If, token.For, token.Match, token.Fn:
		return true
	default:
		return false
	}
}

func isConstExprContinuation(kind token.Kind) bool {
	switch kind {
	case token.Plus, token.Minus, token.Star, token.Slash, token.Percent,
		token.Eq, token.Ne, token.Le, token.Ge, token.AndAnd, token.OrOr,
		token.Shl, token.BitAnd, token.BitOr, token.BitXor,
		token.LParen, token.Dot, token.LBracket, token.LBrace,
		token.As:
		return true
	default:
		return false
	}
}

// skipTypeArgTurbofish 从 `::<` 的 `::` 位置开始跳过整个 turbofish 实参列表，
// 返回匹配 `>` 之后下一个 token 的偏移量。
func (p *Parser) skipTypeArgTurbofish(colonOffset int) int {
	depth := 0
	for i := colonOffset + 1; i < colonOffset+512; i++ {
		tok := p.peekToken(i)
		switch tok.Kind {
		case token.Lt:
			depth++
		case token.Gt:
			depth--
			if depth == 0 {
				return i + 1
			}
		case token.Shr:
			depth -= 2
			if depth <= 0 {
				return i + 1
			}
		case token.Eof, token.Illegal:
			return i + 1
		}
	}
	return colonOffset + 1
}

func (p *Parser) constArgSuffixStartsExpr(offset int) bool {
	after := p.peekToken(offset)
	return after.Kind == token.LParen || after.Kind == token.ColonColon ||
		after.Kind == token.Dot || after.Kind == token.LBracket ||
		isConstExprContinuation(after.Kind)
}

// startsConstExprArg 在解析泛型实参列表时判断当前位置是 const 值表达式还是类型。
// 对裸路径保持为类型（分析器会按参数种类将其还原成 const 标识符/路径）。
func (p *Parser) startsConstExprArg() bool {
	first := p.current.Kind
	if isConstExprStarter(first) {
		return true
	}
	if first == token.LParen {
		// 扫描配对括号内部，寻找表达式独有记号；箭头/逗号更偏向类型。
		depth := 0
		exprHint := false
		for i := 0; i < 256; i++ {
			var tok token.Token
			if i == 0 {
				tok = p.current
			} else {
				tok = p.peekToken(i)
			}
			if depth > 0 && tok.Kind == token.ColonColon && p.peekToken(i+1).Kind == token.Lt {
				afterIdx := p.skipTypeArgTurbofish(i)
				if p.constArgSuffixStartsExpr(afterIdx) {
					exprHint = true
				}
				i = afterIdx - 1
				continue
			}
			switch tok.Kind {
			case token.LParen:
				depth++
			case token.RParen:
				depth--
				if depth == 0 {
					next := p.peekToken(i + 1)
					if next.Kind == token.Arrow {
						return false
					}
					return exprHint
				}
			case token.Eof, token.Illegal:
				return exprHint
			}
			if depth > 0 && i > 0 {
				if isConstExprStarter(tok.Kind) && tok.Kind != token.Ident && tok.Kind != token.SelfType {
					exprHint = true
				}
				if isConstExprContinuation(tok.Kind) || tok.Kind == token.Gt {
					exprHint = true
				}
			}
		}
		return exprHint
	}
	if first != token.Ident && first != token.SelfType {
		return false
	}
	// 扫描路径段；路径后的表达式延续记号表明它是 const 表达式。
	i := 1
	for {
		tok := p.peekToken(i)
		if tok.Kind == token.ColonColon {
			next := p.peekToken(i + 1)
			if next.Kind == token.Lt {
				afterIdx := p.skipTypeArgTurbofish(i)
				return p.constArgSuffixStartsExpr(afterIdx)
			}
			if next.Kind == token.Ident {
				i += 2
				continue
			}
			return false
		}
		if tok.Kind == token.Lt || tok.Kind == token.Gt || tok.Kind == token.Shr || tok.Kind == token.Assign {
			return false
		}
		if isConstExprContinuation(tok.Kind) {
			return true
		}
		return false
	}
}

func (p *Parser) consumeTypeArgGt() bool {
	switch p.current.Kind {
	case token.Gt:
		gt := p.current
		p.advance()
		if p.parenDepth == 0 && gt.Pos.Source != nil && p.current.Pos.Source == gt.Pos.Source &&
			p.current.Kind != token.Newline && p.current.Kind != token.Eof &&
			p.current.Pos.Begin > gt.Pos.End {
			data := gt.Pos.Source.Bytes()
			hasNewline := false
			for _, b := range data[gt.Pos.End:p.current.Pos.Begin] {
				if b == '\n' {
					hasNewline = true
					break
				}
			}
			if hasNewline {
				next := p.current
				p.current = token.Token{
					Kind: token.Newline,
					Pos: reader.Position{
						Source: gt.Pos.Source,
						Begin:  gt.Pos.End,
						End:    next.Pos.Begin,
					},
				}
				p.buffered = append([]token.Token{next}, p.buffered...)
			}
		}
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

// parseGroup 解析分组表达式 (Expr) 或元组字面量；圆括号内的换行由 parenDepth 忽略。
