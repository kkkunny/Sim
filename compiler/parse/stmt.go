package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseBlock(lbrace token.Token) *ast.Block {
	restoreRecursion, ok := p.enterParseRecursion("block nesting exceeds parser limit")
	if !ok {
		p.skipOverNestedBlockBody()
		return nil
	}
	defer restoreRecursion()
	restoreBlock := p.enterBlock()
	defer restoreBlock()
	restoreNoStruct := p.enterNoStructLit(false)
	defer restoreNoStruct()
	restoreTypeArg := p.resetTypeArgExpr()
	defer restoreTypeArg()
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
			if p.current.Kind == token.Eof || p.current.Kind == token.Illegal {
				return block
			}
			p.recoverStatement()
			if p.failed {
				return block
			}
			continue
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
			p.reporter.Report(report.NewError(
				p.current.Pos, report.ExpectedSeparator,
				"expected a statement separator, found %s", describeToken(p.current),
			).WithHelp("separate statements with a newline or `;`"))
			p.failed = true
			p.recoverStatement()
			if p.failed {
				return block
			}
			continue
		}
		p.skipSeparators()
	}
	block.RBrace = p.current
	restoreBlock()
	restoreTypeArg()
	p.advance()
	return block
}

// skipOverNestedBlockBody 在块嵌套超限时跳到与之匹配的 `}` 之后，
// 避免逐层回退恢复时把外层块闭合花括号误判为语句分隔错误。
func (p *Parser) skipOverNestedBlockBody() {
	depth := 1
	for {
		switch p.current.Kind {
		case token.Eof, token.Illegal:
			return
		case token.LBrace:
			depth++
		case token.RBrace:
			depth--
			if depth == 0 {
				p.current = p.nextToken()
				return
			}
		}
		p.current = p.nextToken()
	}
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
		tok := p.expect(token.Continue, "`continue`")
		if p.failed {
			return nil
		}
		return &ast.ContinueStmt{Continue: tok}
	case token.Const:
		if p.peekToken(1).Kind == token.Ident && p.peekToken(2).Kind == token.Colon {
			p.unexpected("a statement")
			return nil
		}
		value := p.parseExpr()
		if p.failed {
			return nil
		}
		return &ast.ExprStmt{Value: value}
	case token.Ident, token.Self, token.SelfType, token.Integer, token.Float, token.Char, token.String, token.True, token.False, token.LBracket,
		token.Bang, token.Minus, token.Plus, token.Star, token.BitAnd, token.AndAnd, token.LParen, token.If, token.For, token.Match, token.Fn:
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
	breakTok := p.expect(token.Break, "`break`")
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

func (p *Parser) parseReturn() *ast.ReturnStmt {
	ret := p.expect(token.Return, "`return`")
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

func (p *Parser) parseLet() *ast.LetStmt {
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
		p.reporter.Report(report.NewError(
			name.Pos, report.MissingLetTypeOrValue,
			"let binding `%s` requires a type annotation or an initializer", name.Text,
		).WithHelp("add `: type` after the name or initialize it with `= value`"))
		p.failed = true
		return nil
	}
	return &ast.LetStmt{Let: letTok, Mut: mut, Name: name, Type: typeName, Value: value}
}
