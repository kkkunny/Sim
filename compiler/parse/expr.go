package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseExpr() ast.Expr {
	left := p.parseOr()
	if p.failed {
		return nil
	}
	if !isAssignOp(p.current.Kind) {
		return left
	}
	op := p.current
	p.advance()
	right := p.parseExpr()
	if p.failed {
		return nil
	}
	return &ast.AssignExpr{Target: left, Op: op, Value: right}
}

// parseOr 解析逻辑或（||），低于逻辑与且左结合。
func (p *Parser) parseOr() ast.Expr {
	left := p.parseAnd()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.OrOr {
		op := p.current
		p.advance()
		right := p.parseAnd()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseAnd 解析逻辑与（&&），低于比较且左结合。
func (p *Parser) parseAnd() ast.Expr {
	left := p.parseBitOr()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.AndAnd {
		op := p.current
		p.advance()
		right := p.parseBitOr()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseBitOr 解析按位或（|），左结合。
func (p *Parser) parseBitOr() ast.Expr {
	left := p.parseBitXor()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.BitOr {
		op := p.current
		p.advance()
		right := p.parseBitXor()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseBitXor 解析按位异或（^），左结合。
func (p *Parser) parseBitXor() ast.Expr {
	left := p.parseBitAnd()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.BitXor {
		op := p.current
		p.advance()
		right := p.parseBitAnd()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseBitAnd 解析按位与（&），优先级低于相等比较、高于逻辑与。
func (p *Parser) parseBitAnd() ast.Expr {
	left := p.parseEq()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.BitAnd {
		op := p.current
		p.advance()
		right := p.parseEq()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

func isComparisonKind(kind token.Kind) bool {
	switch kind {
	case token.Eq, token.Ne, token.Lt, token.Le, token.Gt, token.Ge:
		return true
	default:
		return false
	}
}

func isUngroupedComparison(expr ast.Expr) bool {
	bin, ok := expr.(*ast.BinaryExpr)
	return ok && isComparisonKind(bin.Op.Kind)
}

// parseEq 解析相等比较（== !=），低于关系比较且不允许未分组的比较链。
func (p *Parser) parseEq() ast.Expr {
	left := p.parseRel()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Eq || p.current.Kind == token.Ne {
		op := p.current
		p.advance()
		right := p.parseRel()
		if p.failed {
			return nil
		}
		if isUngroupedComparison(left) || isUngroupedComparison(right) {
			p.chainedComparison(op)
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

func (p *Parser) chainedComparison(op token.Token) {
	p.reporter.Report(report.NewError(
		op.Pos, report.ChainedComparison,
		"comparison operators cannot be chained without grouping",
	).WithHelp("group each comparison separately, for example `(a < b) && (b < c)`"))
	p.failed = true
}

// parseRel 解析大小关系比较（< <= > >=），低于加减且不允许未分组的比较链。
func (p *Parser) parseRel() ast.Expr {
	left := p.parseShift()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Lt || p.current.Kind == token.Le ||
		p.current.Kind == token.Gt || p.current.Kind == token.Ge {
		if p.typeArgExpr > 0 && p.current.Kind == token.Gt {
			break
		}
		op := p.current
		p.advance()
		right := p.parseShift()
		if p.failed {
			return nil
		}
		if isUngroupedComparison(left) || isUngroupedComparison(right) {
			p.chainedComparison(op)
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseShift 解析移位表达式（<< >>），左结合，低于加减、高于关系比较。
func (p *Parser) parseShift() ast.Expr {
	left := p.parseAdd()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Shl || p.current.Kind == token.Shr {
		if p.typeArgExpr > 0 && p.current.Kind == token.Shr {
			break
		}
		op := p.current
		p.advance()
		right := p.parseAdd()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseAdd 解析加减表达式；左结合，优先级低于乘除余。
func (p *Parser) parseAdd() ast.Expr {
	left := p.parseMul()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Plus || p.current.Kind == token.Minus {
		op := p.current
		p.advance()
		right := p.parseMul()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseMul 解析乘除余表达式；左结合，优先级低于一元运算。
func (p *Parser) parseMul() ast.Expr {
	left := p.parseUnary()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Star || p.current.Kind == token.Slash || p.current.Kind == token.Percent {
		op := p.current
		p.advance()
		right := p.parseUnary()
		if p.failed {
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseUnary 解析右结合的前缀一元表达式。
func (p *Parser) parseUnary() ast.Expr {
	if p.current.Kind == token.Illegal {
		p.failed = true
		return nil
	}
	switch p.current.Kind {
	case token.Bang, token.Minus, token.Plus:
		op := p.current
		p.advance()
		operand := p.parseUnary()
		if p.failed {
			return nil
		}
		return &ast.UnaryExpr{Op: op, Operand: operand}
	case token.Const:
		constTok := p.current
		p.advance()
		value := p.parseUnary()
		if p.failed {
			return nil
		}
		return &ast.ConstExpr{Const: constTok, Value: value}
	case token.Star:
		star := p.current
		p.advance()
		value := p.parseUnary()
		if p.failed {
			return nil
		}
		return &ast.DerefExpr{Star: star, Value: value}
	case token.BitAnd, token.AndAnd:
		and := p.current
		mutable := false
		var mutTok token.Token
		if and.Kind == token.AndAnd {
			p.reporter.Report(report.NewError(
				and.Pos, report.NestedReference,
				"nested references are not allowed in expressions",
			).WithHelp("references are single-layer; write `&r` to reborrow a reference"))
			p.failed = true
			return nil
		}
		p.advance()
		if p.current.Kind == token.Mut {
			mutTok = p.current
			mutable = true
			p.advance()
		}
		value := p.parseUnary()
		if p.failed {
			return nil
		}
		return &ast.BorrowExpr{And: and, Mut: mutTok, Mutable: mutable, Value: value}
	default:
		return p.parsePostfix()
	}
}

func (p *Parser) parsePostfix() ast.Expr {
	expr := p.parsePrimary()
	if p.failed {
		return nil
	}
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
			p.skipNewlines()
			field := p.expect(token.Ident, "field name")
			if p.failed {
				return nil
			}
			expr = &ast.FieldExpr{Base: expr, Dot: dot, Field: field}
		case token.LBracket:
			lbracket := p.current
			p.parenDepth++
			p.advance()
			index := p.parseExprAllowStruct()
			if p.failed {
				p.parenDepth--
				return nil
			}
			if p.current.Kind != token.RBracket {
				p.reporter.Error(p.current.Pos, report.ExpectedToken,
					"expected `]`, found %s", describeToken(p.current))
				p.failed = true
				p.parenDepth--
				return nil
			}
			rbracket := p.current
			p.parenDepth--
			p.advance()
			expr = &ast.IndexExpr{Base: expr, LBracket: lbracket, Index: index, RBracket: rbracket}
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

func (p *Parser) parseExprAllowStruct() ast.Expr {
	prev := p.noStructLit
	p.noStructLit = false
	expr := p.parseExpr()
	p.noStructLit = prev
	return expr
}

func (p *Parser) parseStructLit(path []token.Token) ast.Expr {
	lbrace := p.current
	p.parenDepth++
	p.advance()
	var fields []*ast.StructFieldInit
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
		value := p.parseExprAllowStruct()
		if p.failed {
			p.parenDepth--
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

func (p *Parser) parseIf() ast.Expr {
	ifTok := p.expect(token.If, "`if`")
	prevNoStruct := p.noStructLit
	p.noStructLit = true
	cond := p.parseExpr()
	p.noStructLit = prevNoStruct
	if p.failed {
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

// parseCall 解析位置实参函数调用 callee(args...)。
func (p *Parser) parseArrayLit() ast.Expr {
	lbracket := p.current
	p.parenDepth++
	p.advance()
	var elems []ast.Expr
	if p.current.Kind != token.RBracket {
		for {
			if p.failed || p.current.Kind == token.Illegal {
				p.parenDepth--
				p.failed = true
				return nil
			}
			elem := p.parseExprAllowStruct()
			if p.failed {
				p.parenDepth--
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
		p.parenDepth--
		return nil
	}
	rbracket := p.current
	p.parenDepth--
	p.advance()
	return &ast.ArrayLit{LBracket: lbracket, Elems: elems, RBracket: rbracket}
}

func (p *Parser) parseCall(callee ast.Expr, typeArgs []ast.TypeExpr) ast.Expr {
	lparen := p.current
	p.parenDepth++
	p.advance()
	var args []ast.Expr
	if p.current.Kind != token.RParen {
		for {
			if p.current.Kind == token.Illegal {
				p.failed = true
				p.parenDepth--
				return nil
			}
			arg := p.parseExprAllowStruct()
			if p.failed {
				p.parenDepth--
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
		p.parenDepth--
		return nil
	}
	rparen := p.current
	p.parenDepth--
	p.advance()
	return &ast.CallExpr{Callee: callee, TypeArgs: typeArgs, LParen: lparen, Args: args, RParen: rparen}
}

func (p *Parser) parseGroup() ast.Expr {
	lparen := p.current
	p.parenDepth++
	savedTypeArgExpr := p.typeArgExpr
	p.typeArgExpr = 0
	defer func() { p.typeArgExpr = savedTypeArgExpr }()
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
		return &ast.TupleLit{LParen: lparen, Elems: nil, RParen: rparen}
	}
	first := p.parseExprAllowStruct()
	if p.failed {
		p.parenDepth--
		return nil
	}
	if p.current.Kind == token.RParen {
		rparen := p.current
		p.parenDepth--
		p.advance()
		return &ast.GroupExpr{LParen: lparen, Value: first, RParen: rparen}
	}
	if p.current.Kind != token.Comma {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `)` or `,` in tuple literal, found %s", describeToken(p.current))
		p.failed = true
		p.parenDepth--
		return nil
	}
	elems := []ast.Expr{first}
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
		elem := p.parseExprAllowStruct()
		if p.failed {
			p.parenDepth--
			return nil
		}
		elems = append(elems, elem)
	}
	if p.current.Kind != token.RParen {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected `)` in tuple literal, found %s", describeToken(p.current))
		p.failed = true
		p.parenDepth--
		return nil
	}
	rparen := p.current
	p.parenDepth--
	p.advance()
	return &ast.TupleLit{LParen: lparen, Elems: elems, RParen: rparen}
}

func isAssignOp(kind token.Kind) bool {
	switch kind {
	case token.Assign, token.PlusAssign, token.MinusAssign, token.StarAssign, token.SlashAssign,
		token.PercentAssign, token.BitAndAssign, token.BitOrAssign, token.BitXorAssign,
		token.ShlAssign, token.ShrAssign:
		return true
	default:
		return false
	}
}
