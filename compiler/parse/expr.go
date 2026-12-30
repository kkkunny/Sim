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
	return p.parseAssignFrom(left)
}

// parseExprFrom 从已经解析好的主表达式继续解析后缀、二元和赋值运算。
func (p *Parser) parseExprFrom(left ast.Expr) ast.Expr {
	if p.failed {
		return nil
	}
	left = p.parsePostfixTail(left)
	if p.failed {
		return nil
	}
	left = p.parseMulFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseAddFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseShiftFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseRelFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseEqFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseBitAndFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseBitXorFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseBitOrFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseAndFrom(left)
	if p.failed {
		return nil
	}
	left = p.parseOrFrom(left)
	if p.failed {
		return nil
	}
	return p.parseAssignFrom(left)
}

func (p *Parser) parseAssignFrom(left ast.Expr) ast.Expr {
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
	return p.parseOrFrom(p.parseAnd())
}

func (p *Parser) parseOrFrom(left ast.Expr) ast.Expr {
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
	return p.parseAndFrom(p.parseBitOr())
}

func (p *Parser) parseAndFrom(left ast.Expr) ast.Expr {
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
	return p.parseBitOrFrom(p.parseBitXor())
}

func (p *Parser) parseBitOrFrom(left ast.Expr) ast.Expr {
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
	return p.parseBitXorFrom(p.parseBitAnd())
}

func (p *Parser) parseBitXorFrom(left ast.Expr) ast.Expr {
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
	return p.parseBitAndFrom(p.parseEq())
}

func (p *Parser) parseBitAndFrom(left ast.Expr) ast.Expr {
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
	return p.parseEqFrom(p.parseRel())
}

func (p *Parser) parseEqFrom(left ast.Expr) ast.Expr {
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
	return p.parseRelFrom(p.parseShift())
}

func (p *Parser) parseRelFrom(left ast.Expr) ast.Expr {
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Lt || p.current.Kind == token.Le ||
		p.current.Kind == token.Gt || p.current.Kind == token.Ge {
		if p.current.Kind == token.Gt && p.typeArgExpr > 0 && !p.typeArgGtStartsOperand() {
			break
		}
		op := p.current
		p.advance()
		if op.Kind == token.Gt {
			// `>` 不在词法层统一吞掉换行（它也可能是泛型实参结束符），这里按运算符续行。
			p.skipNewlines()
		}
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
	return p.parseShiftFrom(p.parseAdd())
}

func (p *Parser) parseShiftFrom(left ast.Expr) ast.Expr {
	if p.failed {
		return nil
	}
	for p.current.Kind == token.Shl || p.current.Kind == token.Shr {
		if p.current.Kind == token.Shr && p.typeArgExpr > 0 && !p.typeArgShrStartsOperand() {
			break
		}
		op := p.current
		p.advance()
		if op.Kind == token.Shr {
			// `>>` 也可能是两层泛型实参结束符，按移位运算符使用时在此续行。
			p.skipNewlines()
		}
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
	return p.parseAddFrom(p.parseMul())
}

func (p *Parser) parseAddFrom(left ast.Expr) ast.Expr {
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
	return p.parseMulFrom(p.parseUnary())
}

func (p *Parser) parseMulFrom(left ast.Expr) ast.Expr {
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

// startsExprOperand 报告 kind 是否可以作为表达式（或右操作数）的第一个 token。
func startsExprOperand(kind token.Kind) bool {
	switch kind {
	case token.Ident, token.Self, token.SelfType, token.Type,
		token.Integer, token.Float, token.Char, token.String, token.True, token.False,
		token.Plus, token.Minus, token.Bang, token.Star, token.BitAnd, token.AndAnd,
		token.Const, token.If, token.For, token.Match, token.Fn,
		token.LParen, token.LBracket, token.LBrace:
		return true
	default:
		return false
	}
}

// startsExprComparisonOperand 报告 kind 是否常作为关系/移位比较的右操作数起始；
// 刻意不含 `{`、`&`、`[` 等，因为泛型实参 `>` 后可能紧跟块、约束 `&` 或索引。
func startsExprComparisonOperand(kind token.Kind) bool {
	switch kind {
	case token.Ident, token.Self, token.SelfType,
		token.Integer, token.Float, token.Char, token.String, token.True, token.False,
		token.Plus, token.Minus, token.Bang, token.Star, token.Const, token.If, token.LParen:
		return true
	default:
		return false
	}
}

// typeArgGtStartsOperand 在泛型实参表达式中判断当前位置的 `>` 是关系运算符还是实参列表结束符。
func (p *Parser) typeArgGtStartsOperand() bool {
	next := p.peekToken(1)
	if next.Kind == token.LParen && adjacentTokens(p.current, next) {
		// `foo::<4>()`：紧邻的 `(` 是 turbofish 调用实参列表，不是比较右操作数。
		return false
	}
	return startsExprComparisonOperand(next.Kind)
}

func adjacentTokens(left, right token.Token) bool {
	if left.Pos.Source == nil || left.Pos.Source != right.Pos.Source {
		return false
	}
	return left.Pos.End == right.Pos.Begin
}

// typeArgShrStartsOperand 在泛型实参表达式中判断当前位置的 `>>` 是移位运算符还是两层结束符。
func (p *Parser) typeArgShrStartsOperand() bool {
	next := p.peekToken(1).Kind
	if !startsExprComparisonOperand(next) {
		return false
	}
	// 嵌套泛型实参 `Foo::<Bar::<T>>(...)` 中，`>>` 结束两层实参列表，紧随其后的
	// `(` 是外层路径调用的实参列表，而不是移位右操作数。
	if p.typeArgDepth >= 2 && next == token.LParen {
		return false
	}
	return true
}

// pathContinuesExpr 报告路径之后紧跟的 token 是否使该实参成为表达式而不是类型。
func (p *Parser) pathContinuesExpr(kind token.Kind, inParen bool) bool {
	switch kind {
	case token.LParen, token.Dot, token.LBracket, token.Question, token.As:
		return true
	case token.LBrace:
		return !p.noStructLit
	case token.Plus, token.Minus, token.Star, token.Slash, token.Percent,
		token.Eq, token.Ne, token.Lt, token.Le, token.Ge,
		token.AndAnd, token.OrOr, token.BitAnd, token.BitOr, token.BitXor, token.Shl:
		return true
	case token.Gt:
		if inParen {
			return true
		}
		return p.typeArgGtStartsOperand()
	case token.Shr:
		if inParen {
			return true
		}
		return p.typeArgShrStartsOperand()
	default:
		return false
	}
}
