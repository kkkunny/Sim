package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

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

func (p *Parser) parseConstSignature(nameWhat string) (token.Token, token.Token, token.Token, ast.TypeExpr, bool) {
	constTok := p.expect(token.Const, "`const`")
	name := p.expect(token.Ident, nameWhat)
	if p.failed {
		return token.Token{}, token.Token{}, token.Token{}, nil, false
	}
	colon := p.expect(token.Colon, "`:`")
	if p.failed {
		return token.Token{}, token.Token{}, token.Token{}, nil, false
	}
	constType := p.parseType()
	if p.failed {
		return token.Token{}, token.Token{}, token.Token{}, nil, false
	}
	return constTok, name, colon, constType, true
}

func (p *Parser) parseConst() *ast.ConstDecl {
	constTok, name, _, constType, ok := p.parseConstSignature("constant name")
	if !ok {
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
