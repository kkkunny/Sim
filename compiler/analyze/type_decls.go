package analyze

import (
	"strings"

	"github.com/kkkunny/Sim/compiler/ast"
	"github.com/kkkunny/Sim/compiler/consteval"
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/report"
	"github.com/kkkunny/Sim/compiler/token"
	"github.com/kkkunny/Sim/compiler/types"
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

func (a *Analyzer) resolveTypeExpr(expr ast.TypeExpr) types.Type {
	switch t := expr.(type) {
	case *ast.TypeName:
		return a.resolveType(t.Name)
	case *ast.TypePath:
		exp, nameTok, ok := a.resolveExternalPackage(t.Segments)
		if !ok {
			a.reporter.Error(pathPosition(t.Segments), report.UnknownPath,
				"unknown type path %q", strings.Join(tokenTexts(t.Segments), "::"))
			return nil
		}
		decl, ok := exp.Types[nameTok.Text]
		if !ok {
			a.reporter.Error(pathPosition(t.Segments), report.UnknownPath,
				"package %q has no type %q", exp.Path, nameTok.Text)
			return nil
		}
		if !decl.Pub {
			a.reporter.Error(pathPosition(t.Segments), report.PrivateItem,
				"type %q in package %q is private", nameTok.Text, exp.Path)
			return nil
		}
		return decl.Type
	case *ast.ArrayType:
		length, ok := a.evalArrayLength(t.Length)
		if !ok {
			return nil
		}
		elem := a.resolveTypeExpr(t.Elem)
		if elem == nil {
			return nil
		}
		if types.Equal(elem, types.UnitType) {
			a.reporter.Error(t.Elem.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type")
			return nil
		}
		return types.NewArray(length, elem)
	case *ast.TupleType:
		elems := make([]types.Type, len(t.Elems))
		for i, elemExpr := range t.Elems {
			elemType := a.resolveTypeExpr(elemExpr)
			if elemType == nil {
				return nil
			}
			if types.Equal(elemType, types.UnitType) {
				a.reporter.Error(elemExpr.Position(), report.UnitNotReturnType,
					"unit is only allowed as a function return type")
				return nil
			}
			elems[i] = elemType
		}
		return types.NewTuple(elems)
	default:
		return nil
	}
}

func (a *Analyzer) evalArrayLength(expr ast.Expr) (uint64, bool) {
	mark := a.reporter.Mark()
	prevMode := a.constMode
	prevScope := a.scope
	a.constMode = true
	a.scope = nil
	h, typ := a.analyzeExpr(expr, nil)
	a.constMode = prevMode
	a.scope = prevScope
	if h == nil || typ == nil || mark.Changed() {
		return 0, false
	}
	intType, ok := typ.(types.Int)
	if !ok {
		a.reporter.Error(expr.Position(), report.InvalidArrayLength,
			"array length must be a compile-time integer expression, found %s", typ)
		return 0, false
	}
	value, err := consteval.Eval(h)
	if err != nil || value.Kind != hir.ConstInt {
		a.reporter.Error(expr.Position(), report.InvalidArrayLength,
			"array length must be a compile-time integer expression")
		return 0, false
	}
	if intType.Signed && consteval.IsNegative(value.Int, intType) {
		a.reporter.Error(expr.Position(), report.InvalidArrayLength,
			"array length must not be negative")
		return 0, false
	}
	return value.Int, true
}

func (a *Analyzer) resolveType(name token.Token) types.Type {
	if t, ok := types.Builtin(name.Text); ok {
		return t
	}
	if t, ok := a.globTypes[name.Text]; ok {
		return t
	}
	sym, ok := a.typeSymbols[name.Text]
	if !ok {
		a.reporter.Error(name.Pos, report.UnknownType, "unknown type %q", name.Text)
		return nil
	}
	return a.resolveTypeSymbol(sym, name.Pos)
}

func (a *Analyzer) resolveStructFields(decl *ast.TypeDecl) (*types.Struct, bool) {
	seen := make(map[string]bool, len(decl.Struct.Fields))
	fields := make([]types.StructField, 0, len(decl.Struct.Fields))
	ok := true
	for _, field := range decl.Struct.Fields {
		name := field.Name.Text
		if seen[name] {
			a.reporter.Error(field.Name.Pos, report.DuplicateField,
				"struct field %q is already defined", name)
			ok = false
			continue
		}
		seen[name] = true
		fieldType := a.resolveTypeExpr(field.Type)
		if fieldType == nil {
			ok = false
			continue
		}
		if types.Equal(fieldType, types.UnitType) {
			a.reporter.Error(field.Type.Position(), report.UnitNotReturnType,
				"unit is only allowed as a function return type")
			ok = false
			continue
		}
		fields = append(fields, types.StructField{
			Name: name,
			Type: fieldType,
			Pub:  field.Pub,
		})
	}
	if !ok {
		return nil, false
	}
	return &types.Struct{PackagePath: a.packagePath, Fields: fields}, true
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
	var underlying types.Type
	if sym.decl.Struct != nil {
		structType, ok := a.resolveStructFields(sym.decl)
		if !ok {
			sym.state = typeFailed
			return nil
		}
		underlying = structType
	} else {
		underlying = a.resolveTypeExpr(sym.decl.Underlying)
		if underlying == nil {
			sym.state = typeFailed
			return nil
		}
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
