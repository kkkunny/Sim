package parse

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

func (p *Parser) parseImpl() *ast.ImplDecl {
	implTok := p.expect(token.Impl, "`impl`")
	if p.failed {
		return nil
	}
	typeParams := p.parseTypeParams()
	if p.failed {
		return nil
	}
	first := p.parseType()
	if p.failed {
		return nil
	}
	impl := &ast.ImplDecl{Impl: implTok, TypeParams: typeParams}
	if p.current.Kind == token.For {
		traitRef := typeExprAsTraitRef(first)
		if traitRef == nil {
			p.reporter.Report(report.NewError(
				first.Position(), report.ExpectedToken,
				"expected a trait name before `for`",
			).WithHelp("write `impl Trait for Type { ... }`"))
			p.failed = true
			return nil
		}
		impl.Trait = traitRef
		impl.For = p.current
		p.advance()
		impl.Target = p.parseType()
		if p.failed {
			return nil
		}
	} else {
		impl.Target = first
	}
	p.skipNewlinesIfNext(token.Where)
	impl.Where = p.parseWhereClause()
	if p.failed {
		return nil
	}
	if len(impl.Where) > 0 {
		p.skipNewlinesIfNext(token.LBrace)
	}
	lbrace := p.expect(token.LBrace, "`{`")
	if p.failed {
		return nil
	}
	impl.LBrace = lbrace
	p.skipSeparators()
	for p.current.Kind != token.RBrace {
		if p.current.Kind == token.Eof {
			p.unclosedBlock(lbrace)
			return impl
		}
		if p.current.Kind == token.Illegal {
			p.failed = true
			return impl
		}
		switch p.current.Kind {
		case token.Fn:
			decl := p.parseFn(false)
			if p.failed || decl == nil {
				return impl
			}
			impl.Items = append(impl.Items, &ast.ImplFn{Decl: decl})
		case token.Type:
			item := p.parseImplAssocType()
			if p.failed {
				return impl
			}
			impl.Items = append(impl.Items, item)
		case token.Const:
			item := p.parseImplConst()
			if p.failed {
				return impl
			}
			impl.Items = append(impl.Items, item)
		default:
			p.unexpected("an impl item (`fn`, `type`, or `const`)")
			return impl
		}
		if p.current.Kind == token.RBrace {
			break
		}
		if !isSeparator(p.current.Kind) {
			p.reporter.Error(p.current.Pos, report.ExpectedSeparator,
				"expected an impl item separator, found %s", describeToken(p.current))
			p.failed = true
			return impl
		}
		p.skipSeparators()
	}
	impl.RBrace = p.current
	p.advance()
	return impl
}

func typeExprAsTraitRef(expr ast.TypeExpr) *ast.TraitRef {
	switch t := expr.(type) {
	case *ast.TypeName:
		return &ast.TraitRef{Segments: []token.Token{t.Name}, Args: t.Args}
	case *ast.TypePath:
		return &ast.TraitRef{Segments: t.Segments, Args: t.Args}
	default:
		return nil
	}
}

func (p *Parser) parseImplAssocType() *ast.ImplAssocType {
	typeTok := p.expect(token.Type, "`type`")
	name := p.expect(token.Ident, "associated type name")
	if p.failed {
		return nil
	}
	assign := p.expect(token.Assign, "`=`")
	if p.failed {
		return nil
	}
	value := p.parseType()
	if p.failed {
		return nil
	}
	return &ast.ImplAssocType{Type: typeTok, Name: name, Assign: assign, Value: value}
}

func (p *Parser) parseImplConst() *ast.ImplConst {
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
	assign := p.expect(token.Assign, "`=`")
	if p.failed {
		return nil
	}
	value := p.parseExpr()
	if p.failed {
		return nil
	}
	return &ast.ImplConst{Const: constTok, Name: name, Colon: colon, Type: constType, Assign: assign, Value: value}
}
