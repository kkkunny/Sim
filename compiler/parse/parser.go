package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/lex"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type Parser struct {
	lexer      *lex.Lexer
	reporter   *report.Reporter
	current    token.Token
	buffered   []token.Token
	failed     bool
	parenDepth int
}

func New(lexer *lex.Lexer, reporter *report.Reporter) *Parser {
	p := &Parser{lexer: lexer, reporter: reporter}
	p.current = p.nextToken()
	return p
}

func (p *Parser) nextToken() token.Token {
	if len(p.buffered) != 0 {
		tok := p.buffered[0]
		p.buffered = p.buffered[1:]
		return tok
	}
	return p.lexer.Scan()
}

// peekToken 返回当前 token 之后第 n 个 token（n 从 1 开始），不消费。
func (p *Parser) peekToken(n int) token.Token {
	for len(p.buffered) < n {
		p.buffered = append(p.buffered, p.lexer.Scan())
	}
	return p.buffered[n-1]
}

func (p *Parser) advance() {
	for {
		p.current = p.nextToken()
		if p.parenDepth > 0 && p.current.Kind == token.Newline {
			continue
		}
		return
	}
}

func (p *Parser) Parse() *ast.File {
	p.skipSeparators()
	file := &ast.File{}
	for p.current.Kind != token.Eof {
		if p.failed || p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		pub := false
		if p.current.Kind == token.Pub {
			pub = true
			p.advance()
		}
		var decl ast.Decl
		switch p.current.Kind {
		case token.Fn:
			decl = p.parseFn()
		case token.Const:
			decl = p.parseConst()
		case token.Type:
			decl = p.parseTypeDecl()
		case token.Use:
			decl = p.parseUse()
		default:
			p.unexpected("a top-level declaration")
		}
		if p.failed {
			break
		}
		switch d := decl.(type) {
		case *ast.FnDecl:
			d.Pub = pub
		case *ast.ConstDecl:
			d.Pub = pub
		case *ast.TypeDecl:
			d.Pub = pub
		case *ast.UseDecl:
			d.Pub = pub
		}
		file.Decls = append(file.Decls, decl)

		if p.current.Kind == token.Eof {
			break
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			break
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Error(p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", p.current)
			p.failed = true
			break
		}
		p.skipSeparators()
	}
	if p.current.Kind == token.Eof {
		file.EOF = p.current
	}
	return file
}

func (p *Parser) parseFn() *ast.FnDecl {
	fn := p.expect(token.Fn, "'fn'")
	name := p.expect(token.Ident, "function name")
	lparen := p.expect(token.LParen, "'('")
	if p.failed {
		return nil
	}

	// 圆括号内部换行按空白处理。
	p.parenDepth++
	p.skipNewlines()
	if p.current.Kind == token.Illegal {
		p.parenDepth--
		p.failed = true
		return nil
	}
	var params []*ast.Param
	if p.current.Kind != token.RParen {
		for {
			mut := false
			if p.current.Kind == token.Mut {
				mut = true
				p.advance()
			}
			paramName := p.expect(token.Ident, "parameter name")
			p.expect(token.Colon, "':'")
			paramType := p.parseType()
			if p.failed {
				p.parenDepth--
				return nil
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
		return nil
	}
	if p.current.Kind != token.RParen {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected ')', found %s", p.current)
		p.parenDepth--
		p.failed = true
		return nil
	}
	rparen := p.current
	p.parenDepth--
	p.advance()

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

	lbrace := p.expect(token.LBrace, "'{'")
	if p.failed {
		return nil
	}
	body := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	return &ast.FnDecl{Fn: fn, Name: name, LParen: lparen, Params: params, RParen: rparen, Arrow: arrow, Result: result, Body: body}
}

func (p *Parser) parseBlock(lbrace token.Token) *ast.Block {
	block := &ast.Block{LBrace: lbrace}
	p.skipSeparators()
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return block
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return block
		}

		stmt := p.parseStmt()
		if p.failed {
			return block
		}
		if stmt != nil {
			block.Stmts = append(block.Stmts, stmt)
		}

		if p.current.Kind == token.RBrace {
			break
		}
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return block
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return block
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Error(p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", p.current)
			p.failed = true
			return block
		}
		p.skipSeparators()
	}
	block.RBrace = p.current
	p.advance()
	return block
}

func (p *Parser) parseStmt() ast.Stmt {
	switch p.current.Kind {
	case token.LBrace:
		lbrace := p.current
		p.advance()
		return &ast.BlockStmt{Block: p.parseBlock(lbrace)}
	case token.Let:
		return p.parseLet()
	case token.Return:
		return p.parseReturn()
	case token.Break:
		return p.parseBreak()
	case token.Continue:
		tok := p.expect(token.Continue, "'continue'")
		if p.failed {
			return nil
		}
		return &ast.ContinueStmt{Continue: tok}
	case token.Ident, token.Integer, token.Float, token.Char, token.String, token.True, token.False, token.LBracket,
		token.Bang, token.Minus, token.Plus, token.LParen, token.If, token.For:
		value := p.parseExpr()
		if p.failed {
			return nil
		}
		return &ast.ExprStmt{Value: value}
	default:
		p.unexpected("a statement")
		return nil
	}
}

func (p *Parser) parseBreak() *ast.BreakStmt {
	breakTok := p.expect(token.Break, "'break'")
	if p.failed {
		return nil
	}
	var value ast.Expr
	if !isSeparator(p.current.Kind) && p.current.Kind != token.RBrace && p.current.Kind != token.Eof {
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	return &ast.BreakStmt{Break: breakTok, Value: value}
}

func (p *Parser) parseFor() ast.Expr {
	forTok := p.expect(token.For, "'for'")
	if p.current.Kind != token.LBrace {
		forIn := false
		inTok := token.Token{}
		if p.current.Kind == token.Mut {
			if p.peekToken(1).Kind == token.Ident && p.peekToken(2).Kind == token.Ident && p.peekToken(2).Text == "in" {
				forIn = true
				inTok = p.peekToken(2)
			}
		} else if p.current.Kind == token.Ident && p.peekToken(1).Kind == token.Ident && p.peekToken(1).Text == "in" {
			forIn = true
			inTok = p.peekToken(1)
		}
		if forIn {
			p.reporter.Error(inTok.Pos, report.UnsupportedForIn,
				"for-in loops are not supported until the iterator feature")
			p.failed = true
			return nil
		}
	}
	var cond ast.Expr
	if p.current.Kind != token.LBrace {
		cond = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	if p.current.Kind != token.LBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected '{', found %s", p.current)
		p.failed = true
		return nil
	}
	lbrace := p.current
	p.advance()
	body := p.parseBlock(lbrace)
	if p.failed {
		return nil
	}
	return &ast.ForExpr{For: forTok, Cond: cond, Body: body}
}

func (p *Parser) parseReturn() *ast.ReturnStmt {
	ret := p.expect(token.Return, "'return'")
	if p.failed {
		return nil
	}
	var value ast.Expr
	if !isSeparator(p.current.Kind) && p.current.Kind != token.RBrace && p.current.Kind != token.Eof {
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}
	return &ast.ReturnStmt{Return: ret, Value: value}
}

func (p *Parser) parseUse() *ast.UseDecl {
	useTok := p.expect(token.Use, "'use'")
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
				"expected alias identifier or '.', found %s", p.current)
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

func (p *Parser) parseTypeDecl() *ast.TypeDecl {
	typeTok := p.expect(token.Type, "'type'")
	name := p.expect(token.Ident, "type name")
	var assign token.Token
	if p.current.Kind == token.Assign {
		assign = p.current
		p.advance()
	}
	underlying := p.parseType()
	if p.failed {
		return nil
	}
	return &ast.TypeDecl{
		Type:       typeTok,
		Name:       name,
		Assign:     assign,
		Underlying: underlying,
	}
}

func (p *Parser) parseConst() *ast.ConstDecl {
	constTok := p.expect(token.Const, "'const'")
	name := p.expect(token.Ident, "constant name")
	p.expect(token.Colon, "':'")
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

func (p *Parser) parseLet() *ast.LetStmt {
	letTok := p.expect(token.Let, "'let'")
	mut := false
	if p.current.Kind == token.Mut {
		mut = true
		p.advance()
	}
	name := p.expect(token.Ident, "variable name")
	if p.failed {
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

	var value ast.Expr
	if p.current.Kind == token.Assign {
		p.advance()
		value = p.parseExpr()
		if p.failed {
			return nil
		}
	}

	if typeName == nil && value == nil {
		p.reporter.Error(name.Pos, report.MissingLetTypeOrValue,
			"let binding %q requires a type annotation or an initializer", name.Text)
		p.failed = true
		return nil
	}
	return &ast.LetStmt{Let: letTok, Mut: mut, Name: name, Type: typeName, Value: value}
}

// parseExpr 解析赋值表达式；赋值右结合。
func (p *Parser) parseExpr() ast.Expr {
	left := p.parseOr()
	if p.failed {
		return nil
	}
	if p.current.Kind != token.Assign {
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
			p.reporter.Error(op.Pos, report.ChainedComparison,
				"comparison operators cannot be chained without grouping")
			p.failed = true
			return nil
		}
		left = &ast.BinaryExpr{Left: left, Op: op, Right: right}
	}
	return left
}

// parseRel 解析大小关系比较（< <= > >=），低于加减且不允许未分组的比较链。
func (p *Parser) parseRel() ast.Expr {
	left := p.parseShift()
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Lt || p.current.Kind == token.Le ||
		p.current.Kind == token.Gt || p.current.Kind == token.Ge {
		op := p.current
		p.advance()
		right := p.parseShift()
		if p.failed {
			return nil
		}
		if isUngroupedComparison(left) || isUngroupedComparison(right) {
			p.reporter.Error(op.Pos, report.ChainedComparison,
				"comparison operators cannot be chained without grouping")
			p.failed = true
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
		case token.LBracket:
			lbracket := p.current
			p.parenDepth++
			p.advance()
			index := p.parseExpr()
			if p.failed {
				p.parenDepth--
				return nil
			}
			if p.current.Kind != token.RBracket {
				p.reporter.Error(p.current.Pos, report.ExpectedToken,
					"expected ']', found %s", p.current)
				p.failed = true
				p.parenDepth--
				return nil
			}
			rbracket := p.current
			p.parenDepth--
			p.advance()
			expr = &ast.IndexExpr{Base: expr, LBracket: lbracket, Index: index, RBracket: rbracket}
		default:
			return expr
		}
	}
}

func (p *Parser) parsePathTail(first token.Token) []token.Token {
	segments := []token.Token{first}
	for p.current.Kind == token.ColonColon {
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
	case token.Ident:
		tok := p.current
		p.advance()
		segments := p.parsePathTail(tok)
		if p.failed {
			return nil
		}
		if !p.failed && p.current.Kind == token.LParen {
			return p.parseCall(segments)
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
	default:
		p.unexpected("an expression")
		return nil
	}
}

func (p *Parser) parseIf() ast.Expr {
	ifTok := p.expect(token.If, "'if'")
	cond := p.parseExpr()
	if p.failed {
		return nil
	}
	if p.current.Kind != token.LBrace {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected '{', found %s", p.current)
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
				"expected 'if' or '{' after else, found %s", p.current)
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
			elem := p.parseExpr()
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
			"expected ']', found %s", p.current)
		p.failed = true
		p.parenDepth--
		return nil
	}
	rbracket := p.current
	p.parenDepth--
	p.advance()
	return &ast.ArrayLit{LBracket: lbracket, Elems: elems, RBracket: rbracket}
}

func (p *Parser) parseCall(path []token.Token) ast.Expr {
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
			arg := p.parseExpr()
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
			"expected ')', found %s", p.current)
		p.failed = true
		p.parenDepth--
		return nil
	}
	rparen := p.current
	p.parenDepth--
	p.advance()
	return &ast.CallExpr{Callee: path[0], Path: path, LParen: lparen, Args: args, RParen: rparen}
}

func (p *Parser) parseType() ast.TypeExpr {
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
				"expected ']' in array type, found %s", p.current)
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
	if p.current.Kind == token.Ident {
		tok := p.current
		p.advance()
		segments := p.parsePathTail(tok)
		if p.failed {
			return nil
		}
		if len(segments) == 1 {
			return &ast.TypeName{Name: tok}
		}
		return &ast.TypePath{Segments: segments}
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
			return &ast.TupleType{LParen: lparen, Elems: nil, RParen: rparen}
		}
		first := p.parseType()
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
				"expected ',' or ')' in tuple type, found %s", p.current)
			p.failed = true
			p.parenDepth--
			return nil
		}
		elems := []ast.TypeExpr{first}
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
			elem := p.parseType()
			if p.failed {
				p.parenDepth--
				return nil
			}
			elems = append(elems, elem)
		}
		if p.current.Kind != token.RParen {
			p.reporter.Error(p.current.Pos, report.ExpectedToken,
				"expected ')' in tuple type, found %s", p.current)
			p.failed = true
			p.parenDepth--
			return nil
		}
		rparen := p.current
		p.parenDepth--
		p.advance()
		return &ast.TupleType{LParen: lparen, Elems: elems, RParen: rparen}
	}
	p.reporter.Error(p.current.Pos, report.ExpectedToken, "expected a type, found %s", p.current)
	p.failed = true
	return nil
}

// parseGroup 解析分组表达式 (Expr) 或元组字面量；圆括号内的换行由 parenDepth 忽略。
func (p *Parser) parseGroup() ast.Expr {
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
		return &ast.TupleLit{LParen: lparen, Elems: nil, RParen: rparen}
	}
	first := p.parseExpr()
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
			"expected ')' or ',' in tuple literal, found %s", p.current)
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
		elem := p.parseExpr()
		if p.failed {
			p.parenDepth--
			return nil
		}
		elems = append(elems, elem)
	}
	if p.current.Kind != token.RParen {
		p.reporter.Error(p.current.Pos, report.ExpectedToken,
			"expected ')' in tuple literal, found %s", p.current)
		p.failed = true
		p.parenDepth--
		return nil
	}
	rparen := p.current
	p.parenDepth--
	p.advance()
	return &ast.TupleLit{LParen: lparen, Elems: elems, RParen: rparen}
}

func (p *Parser) expect(kind token.Kind, what string) token.Token {
	if p.current.Kind == kind {
		tok := p.current
		p.advance()
		return tok
	}
	if p.current.Kind == token.Illegal {
		p.failed = true
		return p.current
	}
	p.reporter.Error(p.current.Pos, report.ExpectedToken, "expected %s, found %s", what, p.current)
	p.failed = true
	return p.current
}

func (p *Parser) unexpected(expected string) {
	p.reporter.Error(p.current.Pos, report.UnexpectedToken,
		"expected %s, found %s", expected, p.current)
	p.failed = true
}

func (p *Parser) unclosedBlock(lbrace token.Token) {
	p.reporter.Error(lbrace.Pos, report.UnclosedBlock, "unclosed block: expected '}'")
	p.failed = true
}

func (p *Parser) skipSeparators() {
	for isSeparator(p.current.Kind) {
		p.advance()
	}
}

func (p *Parser) skipNewlines() {
	for p.current.Kind == token.Newline {
		p.advance()
	}
}

func isSeparator(kind token.Kind) bool {
	return kind == token.Newline || kind == token.Semicolon
}
