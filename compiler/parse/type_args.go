package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type parsedTypeArg struct {
	typ   ast.TypeExpr
	expr  ast.Expr
	final bool
}

// parseTypeArgs 解析 turbofish 或 trait 约束中的 `<TypeArg, ...>` 实参列表。
// 每个实参由可见 token 上下文确定地解析为类型或编译期值表达式。
func (p *Parser) parseTypeArgs() []ast.TypeExpr {
	p.expect(token.Lt, "`<`")
	if p.failed {
		return nil
	}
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
		return parsedTypeArg{expr: p.parseTypeArgExpr(inParen), final: true}
	case token.BitAnd, token.AndAnd, token.LBracket, token.Type:
		return parsedTypeArg{typ: p.parseType(), final: true}
	case token.LParen:
		node := p.parseParenTypeArg()
		if p.failed {
			return parsedTypeArg{}
		}
		return p.resolveParsedTypeArg(node, inParen)
	case token.Ident, token.SelfType:
		node := p.parsePathTypeArg(inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return p.resolveParsedTypeArg(node, inParen)
	default:
		return parsedTypeArg{typ: p.parseType(), final: true}
	}
}

func (p *Parser) parseTypeArgExpr(inParen bool) ast.Expr {
	if inParen {
		return p.parseExpr()
	}
	return p.parseTypeArgExprWithFallback(func() ast.Expr {
		return p.parseExpr()
	})
}

func (p *Parser) parseTypeArgExprFrom(primary ast.Expr, inParen bool) ast.Expr {
	if inParen {
		return p.parseExprFrom(primary)
	}
	return p.parseTypeArgExprWithFallback(func() ast.Expr {
		return p.parseExprFrom(primary)
	})
}

// parseTypeArgExprWithFallback 在不加括号的 const 实参中解析表达式。
// 先按贪婪规则把后接操作数的 `>`/`>>` 当作运算符尝试解析，只有解析结果停在
// 实参列表边界（逗号或结束符）时才采用；否则回退为在 `>`/`>>` 前停止的保守解析。
// 这样 `Buffer::<N > 0>` 中的 `>` 是比较运算符，而 `f::<i32> (1)` 中的 `>` 是结束符。
func (p *Parser) parseTypeArgExprWithFallback(parse func() ast.Expr) ast.Expr {
	start := p.saveState()
	if expr, ok := p.tryTypeArgExprGreedy(start, parse); ok {
		return expr
	}
	p.restoreState(start)
	restore := p.enterTypeArgExprMode(true)
	defer restore()
	return parse()
}

func (p *Parser) tryTypeArgExprGreedy(start parserState, parse func() ast.Expr) (ast.Expr, bool) {
	p.reporter = report.NewReporter()
	restore := p.enterTypeArgExprMode(false)
	expr := parse()
	consumed := p.cursor != start.cursor || p.current != start.current
	ok := !p.failed && expr != nil && consumed && p.atTypeArgBoundary()
	restore()
	if !ok {
		p.restoreState(start)
		return nil, false
	}
	p.restoreState(start)
	restore = p.enterTypeArgExprMode(false)
	defer restore()
	expr = parse()
	if p.failed || expr == nil {
		p.restoreState(start)
		return nil, false
	}
	return expr, true
}

// atTypeArgBoundary 报告当前 token 是否可能位于显式实参列表的边界。
func (p *Parser) atTypeArgBoundary() bool {
	switch p.current.Kind {
	case token.Gt, token.Shr, token.Comma:
		return true
	case token.Newline:
		n := 1
		for p.peekToken(n).Kind == token.Newline {
			n++
		}
		switch p.peekToken(n).Kind {
		case token.Gt, token.Shr, token.Comma:
			return true
		}
	}
	return false
}

// typeArgCloserFollowedByOperand 报告当前位置的 `>`/`>>` 后（跳过可续行的换行）
// 是否跟着可作为比较/移位右操作数的 token。
func (p *Parser) typeArgCloserFollowedByOperand() bool {
	for n := 1; ; n++ {
		tok := p.peekToken(n)
		if tok.Kind == token.Newline {
			continue
		}
		return startsExprComparisonOperand(tok.Kind)
	}
}

func (p *Parser) resolveParsedTypeArg(node parsedTypeArg, inParen bool) parsedTypeArg {
	if p.failed || node.final {
		return node
	}
	if node.expr == nil {
		return parsedTypeArg{typ: node.typ, final: true}
	}
	kind := p.current.Kind
	if inParen {
		if kind == token.Gt || kind == token.Shr || p.pathContinuesExpr(kind, true) {
			expr := p.parseTypeArgExprFrom(node.expr, true)
			if p.failed {
				return parsedTypeArg{}
			}
			return parsedTypeArg{expr: expr, final: true}
		}
		if node.typ != nil {
			return parsedTypeArg{typ: node.typ, expr: node.expr}
		}
		return parsedTypeArg{expr: node.expr}
	}
	if kind == token.Gt || kind == token.Shr {
		if node.typ == nil {
			if p.typeArgCloserFollowedByOperand() {
				expr := p.parseTypeArgExprFrom(node.expr, false)
				if p.failed {
					return parsedTypeArg{}
				}
				return parsedTypeArg{expr: expr, final: true}
			}
			return parsedTypeArg{expr: node.expr, final: true}
		}
		if p.typeArgCloserFollowedByOperand() {
			start := p.saveState()
			if expr, ok := p.tryTypeArgExprGreedy(start, func() ast.Expr {
				return p.parseExprFrom(node.expr)
			}); ok {
				return parsedTypeArg{expr: expr, final: true}
			}
		}
		return parsedTypeArg{typ: node.typ, final: true}
	}
	if p.pathContinuesExpr(kind, false) {
		expr := p.parseTypeArgExprFrom(node.expr, false)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if node.typ != nil {
		return parsedTypeArg{typ: node.typ, final: true}
	}
	return parsedTypeArg{expr: node.expr, final: true}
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
		expr := p.parseTypeArgExprFrom(primary, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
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
		expr := p.parseTypeArgExprFrom(call, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if hasTurbofish && !p.noStructLit && p.current.Kind == token.LBrace {
		lit := p.parseStructLit(segments)
		if p.failed {
			return parsedTypeArg{}
		}
		lit.(*ast.StructLit).TypeArgs = typeArgs
		expr := p.parseTypeArgExprFrom(lit, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if !hasTurbofish && p.current.Kind == token.LParen {
		var callee ast.Expr
		if len(segments) == 1 {
			callee = &ast.IdentExpr{Name: first}
		} else {
			callee = &ast.PathExpr{Path: segments}
		}
		expr := p.parseTypeArgExprFrom(callee, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	if !hasTurbofish && !p.noStructLit && p.current.Kind == token.LBrace {
		lit := p.parseStructLit(segments)
		if p.failed {
			return parsedTypeArg{}
		}
		expr := p.parseTypeArgExprFrom(lit, inParen)
		if p.failed {
			return parsedTypeArg{}
		}
		return parsedTypeArg{expr: expr, final: true}
	}
	var typ ast.TypeExpr
	var expr ast.Expr
	if hasTurbofish {
		if len(segments) == 1 {
			typ = &ast.TypeName{Name: first, Args: typeArgs}
		} else {
			typ = &ast.TypePath{Segments: segments, Args: typeArgs}
		}
		expr = &ast.PathExpr{Path: segments, TypeArgs: typeArgs}
	} else if len(segments) == 1 {
		typ = &ast.TypeName{Name: first}
		expr = &ast.IdentExpr{Name: first}
	} else {
		typ = &ast.TypePath{Segments: segments}
		expr = &ast.PathExpr{Path: segments}
	}
	return parsedTypeArg{typ: typ, expr: expr}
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
			return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, nil, rparen), final: true}
		}
		return parsedTypeArg{
			typ:  &ast.TupleType{LParen: lparen, RParen: rparen},
			expr: &ast.TupleLit{LParen: lparen, RParen: rparen},
		}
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
			if first.typ == nil {
				p.reporter.Error(rparen.Pos, report.ExpectedToken,
					"expected `)` or `,` in tuple literal, found `->`")
				p.failed = true
				return parsedTypeArg{}
			}
			return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, []ast.TypeExpr{first.typ}, rparen), final: true}
		}
		node := parsedTypeArg{}
		if first.typ != nil {
			node.typ = first.typ
		}
		if first.expr != nil {
			node.expr = &ast.GroupExpr{LParen: lparen, Value: first.expr, RParen: rparen}
		}
		return node
	}
	if p.current.Kind != token.Comma {
		message := "expected `,` or `)` in tuple type"
		if first.typ == nil && first.expr != nil {
			message = "expected `)` or `,` in tuple literal"
		}
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"%s, found %s", message, describeToken(p.current))
		p.failed = true
		return parsedTypeArg{}
	}
	elems := []parsedTypeArg{first}
	trailingComma := false
	for p.current.Kind == token.Comma {
		p.advance()
		if p.current.Kind == token.RParen {
			trailingComma = true
			break
		}
		elem := p.parseTypeArgNode(true)
		if p.failed {
			return parsedTypeArg{}
		}
		elems = append(elems, elem)
	}
	if p.current.Kind != token.RParen {
		message := "expected `)` in tuple type"
		if first.typ == nil && first.expr != nil {
			message = "expected `)` in tuple literal"
		}
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"%s, found %s", message, describeToken(p.current))
		p.failed = true
		return parsedTypeArg{}
	}
	rparen := p.current
	restoreParen()
	restoreTypeArg()
	p.advance()
	canType := true
	canExpr := true
	for _, elem := range elems {
		if elem.typ == nil {
			canType = false
		}
		if elem.expr == nil {
			canExpr = false
		}
	}
	if p.current.Kind == token.Arrow && canType {
		typElems := make([]ast.TypeExpr, len(elems))
		for i, elem := range elems {
			typElems[i] = elem.typ
		}
		return parsedTypeArg{typ: p.parseFunctionTypeTail(lparen, typElems, rparen), final: true}
	}
	if len(elems) < 2 || (len(elems) == 1 && trailingComma) {
		if canType {
			p.reporter.Error(rparen.Pos, report.UnexpectedToken, "unexpected `)` in tuple type")
		} else {
			p.reporter.Error(rparen.Pos, report.UnexpectedToken, "unexpected `)` in tuple literal: expected another tuple element")
		}
		p.failed = true
		return parsedTypeArg{}
	}
	var node parsedTypeArg
	if canType {
		typElems := make([]ast.TypeExpr, len(elems))
		for i, elem := range elems {
			typElems[i] = elem.typ
		}
		node.typ = &ast.TupleType{LParen: lparen, Elems: typElems, RParen: rparen}
	}
	if canExpr {
		exprElems := make([]ast.Expr, len(elems))
		for i, elem := range elems {
			exprElems[i] = elem.expr
		}
		node.expr = &ast.TupleLit{LParen: lparen, Elems: exprElems, RParen: rparen}
	}
	return node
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
