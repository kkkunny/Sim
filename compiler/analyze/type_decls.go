package analyze

import (
	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/hir/types"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
)

type typeState uint8

const (
	typeUnvisited typeState = iota
	typeResolving
	typeDone
	typeFailed
)

type typeSymbol struct {
	decl     *ast.TypeDecl
	hir      *hir.TypeDecl
	state    typeState
	resolved types.Type
	nominal  *types.Nominal
}

func (a *Analyzer) resolveType(name token.Token) types.Type {
	if t, ok := types.Builtin(name.Text); ok {
		return t
	}
	sym, ok := a.typeSymbols[name.Text]
	if !ok {
		a.reporter.Error(name.Pos, report.UnknownType, "unknown type %q", name.Text)
		return nil
	}
	return a.resolveTypeSymbol(sym, name.Pos)
}

func (a *Analyzer) resolveTypeSymbol(sym *typeSymbol, refPos reader.Position) types.Type {
	switch sym.state {
	case typeDone:
		return sym.resolved
	case typeFailed:
		return nil
	case typeResolving:
		a.reporter.Error(refPos, report.RecursiveType,
			"type %q is defined recursively", sym.decl.Name.Text)
		sym.state = typeFailed
		return nil
	}
	sym.state = typeResolving
	underlying := a.resolveType(sym.decl.Underlying.Name)
	if underlying == nil {
		sym.state = typeFailed
		return nil
	}
	sym.hir.Underlying = underlying
	if sym.decl.Assign.Kind == token.Assign {
		sym.resolved = underlying
		sym.hir.Type = underlying
		sym.hir.Aliased = true
		sym.state = typeDone
		return underlying
	}
	if sym.nominal == nil {
		sym.nominal = &types.Nominal{Name: sym.hir.Name}
	}
	sym.nominal.Underlying = underlying
	sym.resolved = sym.nominal
	sym.hir.Type = sym.nominal
	sym.hir.Aliased = false
	sym.state = typeDone
	return sym.nominal
}
